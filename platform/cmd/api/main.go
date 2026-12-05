// Lelu Platform — Cloud Control Plane entrypoint.
//
// Environment variables:
//
//	APP_ENV            "production" (or "prod") turns on the fail-closed
//	                   startup checks below. ENV is read when APP_ENV is unset.
//	LISTEN_ADDR        HTTP listen address (default: :9090)
//	DATABASE_URL       Postgres DSN (required)
//	PLATFORM_API_KEY   Platform admin/service key (engine and dashboard server
//	                   side). Required in production: at least 16 characters
//	                   and not a published default.
//	OIDC_ISSUER_URL    OIDC issuer URL for enterprise SSO (optional; set both
//	OIDC_AUDIENCE      OIDC audience/client ID         or neither)
//	LELU_SSO_GROUPS_CLAIM, LELU_SSO_GROUP_ROLES, LELU_SSO_DEFAULT_ROLE,
//	LELU_SSO_ALLOWED_DOMAINS, LELU_SSO_CLOCK_SKEW_SECONDS
//	                   Map OIDC token claims to a role (see docs/SSO.md)
//	LELU_SSO_TENANT_CLAIM Claim holding an OIDC caller's tenant (optional)
//	LELU_SSO_TENANT    Tenant of SSO callers when no tenant claim is
//	                   configured (default "default"). SSO callers can never
//	                   pick a tenant with X-Tenant-ID; only the platform key can.
//	SSO_TRUSTED_HEADER Trusted upstream identity header (optional). Requires
//	                   SSO_TRUSTED_PROXY_SECRET and/or SSO_TRUSTED_PROXY_CIDRS.
//	SSO_TRUSTED_PROXY_SECRET Shared secret (16+ chars) the proxy sends in
//	                   X-Lelu-Proxy-Secret
//	SSO_TRUSTED_PROXY_CIDRS Comma-separated proxy IPs/CIDRs (peer address)
//	SSO_TRUSTED_EMAIL_DOMAIN Optional email-domain restriction for trusted header mode
//	EVIDENCE_SIGNING_KEY Optional HMAC key used to sign compliance export evidence payloads
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/lelu/platform/internal/audit"
	"github.com/lelu/platform/internal/db"
	"github.com/lelu/platform/internal/handlers"
	"github.com/lelu/platform/internal/policy"
)

func main() {
	addr := envOr("LISTEN_ADDR", ":9090")
	dsn := envOr("DATABASE_URL", "postgres://lelu:lelu@localhost:5432/lelu?sslmode=disable")
	evidenceSigningKey := envOr("EVIDENCE_SIGNING_KEY", "")
	apiKey, err := platformAPIKey(os.Getenv)
	if err != nil {
		log.Fatalf("platform: %v", err)
	}
	oidcIssuer, oidcAudience, err := oidcSettings(os.Getenv)
	if err != nil {
		log.Fatalf("platform: oidc config: %v", err)
	}
	trustedProxy, err := handlers.TrustedProxyFromEnv(os.Getenv)
	if err != nil {
		log.Fatalf("platform: trusted SSO header config: %v", err)
	}

	// ── Database ──────────────────────────────────────────────────────────────
	database, err := db.Open(dsn)
	if err != nil {
		log.Fatalf("platform: db connect: %v", err)
	}
	defer database.Close()

	if err := db.Migrate(database); err != nil {
		log.Fatalf("platform: migrate: %v", err)
	}
	log.Println("platform: database migrations applied")

	// ── Stores ────────────────────────────────────────────────────────────────
	policyStore := policy.New(database, apiKey)
	auditStore := audit.New(database)

	// ── HTTP server ───────────────────────────────────────────────────────────
	mux := http.NewServeMux()
	var oidcAuth *handlers.OIDCAuth
	if oidcIssuer != "" && oidcAudience != "" {
		mapping, mapErr := handlers.SSOMappingFromEnv(os.Getenv)
		if mapErr != nil {
			log.Fatalf("platform: oidc config: %v", mapErr)
		}
		skew, skewErr := handlers.ClockSkewFromEnv(os.Getenv)
		if skewErr != nil {
			log.Fatalf("platform: oidc config: %v", skewErr)
		}
		auth, authErr := handlers.NewOIDCAuth(context.Background(), oidcIssuer, oidcAudience, mapping, skew)
		if authErr != nil {
			log.Fatalf("platform: oidc init: %v", authErr)
		}
		oidcAuth = auth
		if mapping.RolesEnforced() {
			log.Printf("platform: oidc enabled (issuer=%s, roles from claim %q)", oidcIssuer, mapping.GroupsClaim)
		} else {
			log.Printf("platform: oidc enabled (issuer=%s); LELU_SSO_GROUP_ROLES is unset, so every valid token has full access", oidcIssuer)
		}
	}
	if trustedProxy != nil {
		log.Printf("platform: trusted SSO header enabled (%s, domain=%q, tenant=%q)", trustedProxy.Header, trustedProxy.Domain, trustedProxy.Tenant)
	}
	h := handlers.New(policyStore, auditStore, apiKey, oidcAuth, trustedProxy, evidenceSigningKey)
	h.RegisterRoutes(mux)

	srv := &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		log.Printf("platform: listening on %s", addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("platform: server: %v", err)
		}
	}()

	// ── Graceful shutdown ─────────────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("platform: shutting down…")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("platform: forced shutdown: %v", err)
	}
	log.Println("platform: bye")
}

func envOr(key, fallback string) string {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	return v
}

func isProductionEnv(getenv func(string) string) bool {
	v := getenv("APP_ENV")
	if v == "" {
		v = getenv("ENV")
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "prod", "production":
		return true
	default:
		return false
	}
}

// devAPIKey is the key used outside production when PLATFORM_API_KEY is
// unset. It is public, so production refuses it.
const devAPIKey = "change-me-in-production"

const minProductionAPIKeyLen = 16

// publishedAPIKeys are defaults that appear in this repository (code, compose,
// Helm, .env.example). Anyone can read them, so production refuses them.
var publishedAPIKeys = map[string]bool{
	devAPIKey:                    true,
	"change-me-in-dev":           true,
	"platform-dev-key":           true,
	"your-platform-api-key-here": true,
	"REPLACE_ME":                 true,
}

// platformAPIKey returns PLATFORM_API_KEY. In production a missing, short or
// published key is an error; elsewhere it falls back to devAPIKey with a
// warning.
func platformAPIKey(getenv func(string) string) (string, error) {
	key := strings.TrimSpace(getenv("PLATFORM_API_KEY"))
	if isProductionEnv(getenv) {
		switch {
		case key == "":
			return "", errors.New("PLATFORM_API_KEY must be set in production")
		case publishedAPIKeys[key]:
			return "", errors.New("PLATFORM_API_KEY is a published default; set it to a random secret in production")
		case len(key) < minProductionAPIKeyLen:
			return "", fmt.Errorf("PLATFORM_API_KEY must be at least %d characters in production", minProductionAPIKeyLen)
		}
		return key, nil
	}
	if key == "" {
		key = devAPIKey
	}
	if publishedAPIKeys[key] {
		log.Printf("WARNING: PLATFORM_API_KEY is the published default %q. Anyone who knows it has full access to every tenant. Set it to a random secret, and APP_ENV=production to enforce that.", key)
	}
	return key, nil
}

// oidcSettings returns OIDC_ISSUER_URL and OIDC_AUDIENCE. Setting only one is
// an error rather than silently running without SSO.
func oidcSettings(getenv func(string) string) (issuer, audience string, err error) {
	issuer = strings.TrimSpace(getenv("OIDC_ISSUER_URL"))
	audience = strings.TrimSpace(getenv("OIDC_AUDIENCE"))
	if (issuer == "") != (audience == "") {
		return "", "", errors.New("OIDC_ISSUER_URL and OIDC_AUDIENCE must be set together")
	}
	return issuer, audience, nil
}
