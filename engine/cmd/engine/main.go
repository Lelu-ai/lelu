package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3" // SQLite driver
	"github.com/redis/go-redis/v9"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/audit/siem"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/fallback"
	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/mcpauth"
	"github.com/lelu-ai/lelu/engine/internal/nhi"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/ratelimit"
	"github.com/lelu-ai/lelu/engine/internal/server"
	syncer "github.com/lelu-ai/lelu/engine/internal/sync"
	"github.com/lelu-ai/lelu/engine/internal/telemetry"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
	"github.com/lelu-ai/lelu/engine/internal/vault"
)

func main() {
	// --version / -v must answer without starting anything. Previously any
	// argument was ignored, so `lelu-engine --version` silently started a
	// second engine with an empty policy.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-version", "-v", "version":
			fmt.Printf("lelu-engine %s\n", server.Version)
			return
		}
	}

	// ── Config from environment ──────────────────────────────────────────────
	addr := envOr("LISTEN_ADDR", ":8080")
	policyPath := envOr("POLICY_PATH", "/etc/lelu/auth.yaml")
	redisAddr := envOr("REDIS_ADDR", "")
	signingKey := envOr("JWT_SIGNING_KEY", "change-me-in-production")
	cpURL := envOr("CONTROL_PLANE_URL", "")
	cpHMACSecret := envOr("CP_HMAC_SECRET", "")
	regoPolicyPath := envOr("REGO_POLICY_PATH", "")
	regoPolicyQuery := envOr("REGO_POLICY_QUERY", "data.lelu.authz")
	apiKey := envOr("API_KEY", "")
	tenantID := envOr("TENANT_ID", "default")
	allowUnverifiedConfidence := envOr("CONFIDENCE_ALLOW_UNVERIFIED", "false") == "true"
	missingConfidenceMode := server.ParseMissingConfidenceMode(envOr("CONFIDENCE_MISSING_MODE", "deny"))
	rawMode := envOr("LELU_MODE", "enforce")
	switch strings.ToLower(strings.TrimSpace(rawMode)) {
	case "", "enforce", "shadow", "observe", "observation":
	default:
		log.Printf("WARNING: unrecognized LELU_MODE=%q — defaulting to enforce (valid values: enforce, shadow)", rawMode)
	}
	enforcementMode := server.ParseEnforcementMode(rawMode)
	log.Printf("enforcement mode: %s", enforcementMode)
	otelEnabled := envOr("OTEL_ENABLED", "false") == "true"
	otelEndpoint := envOr("OTEL_EXPORTER_OTLP_ENDPOINT", "localhost:4317")
	otelSampleRate := parseFloatOr(envOr("OTEL_SAMPLE_RATE", "1.0"), 1.0)

	// Feature 2: Durable Agent Identity + MCP OAuth 2.1
	//
	// The issuer is published verbatim in /.well-known/* as the
	// authorization_endpoint, registration_endpoint and jwks_uri. Defaulting
	// it to the hosted domain means every self-hosted instance hands RFC 8414
	// clients a document directing them to register clients and fetch signing
	// keys from lelu-ai.com instead of from the engine they discovered. The
	// default is now the engine's own public URL, and the hosted value is only
	// used when an operator sets it deliberately.
	leluIssuer := envOr("LELU_ISSUER", envOr("LELU_ENGINE_PUBLIC_URL", ""))
	if leluIssuer == "" {
		leluIssuer = defaultIssuer(addr)
		log.Printf("warning: neither LELU_ISSUER nor LELU_ENGINE_PUBLIC_URL is set — publishing discovery metadata as %s, which is almost certainly not reachable by your clients", leluIssuer)
	}
	rsaKeyPath := envOr("LELU_RSA_KEY_PATH", "/var/lib/lelu/signing.key.pem")

	// Phase 2: Behavioral Analytics Database
	dbPath := envOr("DATABASE_PATH", "/var/lib/lelu/lelu.db")
	behavioralAnalyticsEnabled := envOr("BEHAVIORAL_ANALYTICS_ENABLED", "true") == "true"

	if !isProductionEnv() && (signingKey == "change-me-in-production" || signingKey == "change-me-in-dev") {
		log.Printf("WARNING: JWT_SIGNING_KEY is the published default. Tokens signed with it can be forged by anyone, and — unless VAULT_KEY is set — the OAuth token vault is encrypted under it too. Set JWT_SIGNING_KEY and VAULT_KEY to random values before storing real credentials.")
	}

	credCfg, err := server.ParseCredentialConfig(os.Getenv, isProductionEnv())
	if err != nil {
		log.Fatalf("invalid credential configuration: %v", err)
	}
	if !isProductionEnv() && !credCfg.HasAnyAuth() && !credCfg.DevInsecure {
		explicitStateDir := envOr("LELU_STATE_DIR", "")
		genCfg, usedDir, generated, gErr := server.LoadOrGenerateDevCredentialsWithFallback(explicitStateDir, rsaKeyPath)
		if gErr != nil {
			if explicitStateDir != "" {
				log.Fatalf("dev credential provisioning in %s: %v", explicitStateDir, gErr)
			}
			log.Printf("WARNING: could not auto-generate dev credentials (%v) — starting without credentials (requests will fail closed until credentials or LELU_DEV_INSECURE=true are configured)", gErr)
		} else {
			credCfg.Agents = genCfg.Agents
			credCfg.Reviewers = genCfg.Reviewers
			credCfg.AdminKey = genCfg.AdminKey
			action := "loaded"
			if generated {
				action = "generated"
			}
			log.Printf("dev credentials %s in %s/credentials.json (agents=%v, reviewers=%v, admin_fp=%s)",
				action, usedDir,
				func() []string {
					out := make([]string, len(credCfg.Agents))
					for i, a := range credCfg.Agents {
						out[i] = a.Name
					}
					return out
				}(),
				func() []string {
					out := make([]string, len(credCfg.Reviewers))
					for i, r := range credCfg.Reviewers {
						out[i] = r.Name
					}
					return out
				}(),
				server.CredentialFingerprint(credCfg.AdminKey),
			)
		}
	}
	credStore := server.NewCredentialStore(credCfg)
	if !credCfg.StrictAuth && credCfg.LegacyAPIKey != "" && !credCfg.HasRoleKeys() {
		log.Printf("SECURITY WARNING: running in legacy single-key API_KEY mode. Migrate to LELU_AGENT_KEYS, LELU_REVIEWER_KEYS, LELU_ADMIN_KEY and set LELU_STRICT_AUTH=true.")
	}
	verifiedActorMode, err := server.ParseVerifiedActorMode(os.Getenv("LELU_REQUIRE_VERIFIED_ACTOR"))
	if err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	switch {
	case verifiedActorMode == "deny":
		log.Printf("actor binding: required — agent requests need an agent token, or an agent key named after the actor; others get 403 (LELU_REQUIRE_VERIFIED_ACTOR=deny)")
	case verifiedActorMode == "review":
		log.Printf("actor binding: review — agent requests whose actor is not proven by an agent token or a matching agent key go to human review (LELU_REQUIRE_VERIFIED_ACTOR=review)")
	case len(credCfg.Agents) > 0:
		log.Printf("actor binding: optional — an actor that matches its agent key's name is verified; others are accepted unverified. Set LELU_REQUIRE_VERIFIED_ACTOR=review or deny to change that")
	}

	// Trusted OIDC issuers for agent (and user) tokens (#230).
	oidcCfg, err := oidcverify.FromEnv(os.Getenv)
	if err != nil {
		log.Fatalf("invalid trusted issuer configuration: %v", err)
	}
	var tokenVerifier *oidcverify.Verifier
	if oidcCfg != nil {
		tokenVerifier, err = oidcverify.New(*oidcCfg)
		if err != nil {
			log.Fatalf("invalid trusted issuer configuration: %v", err)
		}
		log.Printf("trusted token issuers: %s", strings.Join(tokenVerifier.Issuers(), ", "))
		go func() {
			warmCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			for name, werr := range tokenVerifier.Warm(warmCtx) {
				log.Printf("warning: trusted issuer %s: could not fetch its keys yet (will retry on first token): %v", name, werr)
			}
		}()
	}

	if isProductionEnv() {
		if signingKey == "" || signingKey == "change-me-in-production" {
			log.Fatal("JWT_SIGNING_KEY must be explicitly set to a strong secret in production")
		}
	}

	// ── Bootstrap components ─────────────────────────────────────────────────
	eval := evaluator.New()
	if err := loadStartupPolicies(eval, policyPath, regoPolicyPath, regoPolicyQuery, log.Printf); err != nil {
		log.Fatal(err)
	}

	// ── Operational fallback modes (Phase 2) ─────────────────────────────────
	fb := fallback.New(fallback.Config{
		RedisMode:        fallback.ParseMode(envOr("FALLBACK_REDIS_MODE", "closed")),
		ControlPlaneMode: fallback.ParseMode(envOr("FALLBACK_CP_MODE", "closed")),
	})
	log.Printf("fallback modes: redis=%s, control_plane=%s",
		envOr("FALLBACK_REDIS_MODE", "closed"), envOr("FALLBACK_CP_MODE", "closed"))

	// ── OpenTelemetry (Phase 2) ──────────────────────────────────────────────
	tp, err := telemetry.InitProvider(telemetry.Config{
		Enabled:        otelEnabled,
		OTLPEndpoint:   otelEndpoint,
		SampleRate:     otelSampleRate,
		ServiceVersion: server.Version,
	})
	if err != nil {
		log.Fatalf("failed to initialize telemetry: %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tp.Shutdown(shutCtx); err != nil {
			log.Printf("telemetry shutdown error: %v", err)
		}
	}()

	// ── Database (Phase 2: Behavioral Analytics) ─────────────────────────────
	var db *sql.DB
	if behavioralAnalyticsEnabled {
		// Ensure the configured database's directory exists (respects a
		// custom DATABASE_PATH rather than assuming the production default).
		if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
			log.Printf("warning: could not create database directory: %v", err)
		}

		db, err = sql.Open("sqlite3", dbPath+"?_journal_mode=WAL&_synchronous=NORMAL&_cache_size=10000&_busy_timeout=5000")
		if err != nil {
			log.Printf("warning: could not open database: %v", err)
			db = nil
		} else {
			// Run basic migrations (in production, use proper migration tool)
			if err := initDatabase(db); err != nil {
				log.Printf("warning: could not initialize database: %v", err)
				db.Close()
				db = nil
			} else {
				log.Printf("behavioral analytics database ready: %s", dbPath)
			}
		}
	}

	// ── Redis configuration validation ────────────────────────────────────────
	// REDIS_ADDR is a redis:// URL and carries the password in userinfo, so
	// neither it nor a parse error wrapping it may be logged: container
	// stdout goes to docker logs and onward to any aggregator. Report the
	// redacted form only.
	redisOpts, err := tokens.ParseRedisAddr(redisAddr)
	if err != nil {
		log.Fatalf("invalid REDIS_ADDR (%s): %v", redactRedisAddr(redisAddr), redactRedisErr(err, redisAddr))
	}

	tokenSvc := tokens.New(tokens.Config{
		SigningKey:      signingKey,
		RedisAddr:       redisAddr,
		RedisOptions:    redisOpts,
		FallbackService: fb,
	})
	confGate := confidence.New()

	// ── Audit writer ─────────────────────────────────────────────────────────
	// AuditStatePath keeps the receipt chain continuous across restarts. With
	// it unset, every process start opens a fresh genesis, and an attacker who
	// deletes one process lifetime's worth of events leaves a log that still
	// verifies — indistinguishable from an honest restart.
	auditStatePath := envOr("LELU_AUDIT_STATE_PATH", filepath.Join(filepath.Dir(dbPath), "audit-chain.json"))
	// One engine per state file (GHSA-mw3g-mf9x-7m37). A path the operator
	// set is used or refused; the default moves on to a numbered file, so
	// several local engines can share a directory.
	stateNamed := os.Getenv("LELU_AUDIT_STATE_PATH") != ""
	stateWait := time.Second
	if stateNamed {
		stateWait = 10 * time.Second
	}
	switch claim, err := audit.ClaimState(auditStatePath, !stateNamed, stateWait); {
	case errors.Is(err, audit.ErrStateInUse):
		log.Fatalf("audit: LELU_AUDIT_STATE_PATH: %v", err)
	case err != nil:
		log.Printf("audit: WARNING could not lock the chain state file (%v) — make sure no other engine uses it", err)
	default:
		// Held until the process exits.
		defer func() { _ = claim.Release() }()
		if claim.Path() != auditStatePath {
			log.Printf("audit: %s is in use by another engine; this engine's chain state is %s — pass that file to lelu-cli audit verify --state for this engine's log", auditStatePath, claim.Path())
			auditStatePath = claim.Path()
		}
	}
	// LELU_AUDIT_BLOCK_ON_FULL trades hot-path latency for the guarantee that a
	// decision is never returned to a caller without its audit event being
	// queued. It defaults to on: the log is evidence, and dropping events under
	// load is a silent fail-open (#241). Only an explicit "false" opts into
	// drop-on-full for deployments that treat the log as telemetry.
	auditBlockOnFull := !strings.EqualFold(strings.TrimSpace(envOr("LELU_AUDIT_BLOCK_ON_FULL", "true")), "false")
	// LELU_AUDIT_PAYLOAD_MODE keeps tool-call payloads out of the audit log
	// (and the SIEM export and incident webhooks fed from the same rules).
	// An unknown value is fatal: starting in full mode when the operator
	// asked for redact or hash would store exactly what they asked us not to.
	auditPayload, err := audit.PayloadPolicyFromEnv(os.Getenv)
	if err != nil {
		log.Fatalf("audit: %v", err)
	}
	// LELU_AUDIT_LOG_PATH sends audit events to a file the engine opens and
	// locks itself, instead of stdout. Failing to open it, or finding it
	// locked by another engine, is fatal: falling back to stdout would put
	// the events somewhere the operator is not looking.
	auditFile, err := openAuditFile(os.Getenv(audit.EnvLogPath))
	if err != nil {
		log.Fatalf("audit: %s: %v", audit.EnvLogPath, err)
	}
	auditCfg := audit.Config{
		StatePath:   auditStatePath,
		BlockOnFull: auditBlockOnFull,
		Payload:     auditPayload,
	}
	if auditFile != nil {
		auditCfg.Sink = auditFile
	}
	// LELU_AUDIT_CHECKPOINT_* publishes signed Merkle checkpoints outside the
	// engine (#252). An invalid setting is fatal, like LELU_AUDIT_LOG_PATH.
	auditLogPath := ""
	if auditFile != nil {
		auditLogPath = auditFile.Path()
	}
	auditCps, err := setupAuditCheckpoints(os.Getenv, auditLogPath)
	if err != nil {
		log.Fatalf("audit: %v", err)
	}
	auditCps.apply(&auditCfg)
	auditWriter := audit.New(auditCfg)
	for _, line := range auditCps.describe() {
		log.Print(line)
	}
	if auditFile != nil {
		for _, line := range describeAuditFile(auditFile, auditWriter) {
			log.Print(line)
		}
	}
	switch auditPayload.Mode() {
	case audit.PayloadModeRedact:
		log.Printf("audit: payload mode redact — values of keys matching %s are stored as %q, secret shapes are scrubbed; each event carries payload_mode=redact",
			strings.Join(auditPayload.RedactKeys(), ","), audit.RedactedMarker)
	case audit.PayloadModeHash:
		log.Printf("audit: payload mode hash — no payload values are stored, only payload_hash and payload_keys; each event carries payload_mode=hash")
	default:
		log.Printf("audit: payload mode full — resources and reasons are stored as received (set %s=redact or hash to keep payloads out of the log)", audit.EnvPayloadMode)
	}
	if auditPayload.Mode() != audit.PayloadModeRedact && strings.TrimSpace(os.Getenv(audit.EnvRedactKeys)) != "" {
		log.Printf("audit: %s is set but only applies when %s=redact", audit.EnvRedactKeys, audit.EnvPayloadMode)
	}
	if auditBlockOnFull {
		log.Printf("audit: backpressure enabled — decisions block rather than go unrecorded")
	} else {
		log.Printf("audit: WARNING drop-on-full (LELU_AUDIT_BLOCK_ON_FULL=false) — events are dropped when the queue is full; dropped events show as seq gaps")
	}
	// SIEM exporters are taps: they get each event after it reached the
	// primary sink, and they drop rather than block, so a slow or failing
	// SIEM never delays or fails a decision. LELU_AUDIT_BLOCK_ON_FULL applies
	// to the primary log only. See docs/SIEM_EXPORT.md.
	siemExporters, err := siem.FromEnv(os.Getenv, server.Version)
	if err != nil {
		log.Fatalf("siem: %v", err)
	}
	for _, ex := range siemExporters {
		auditWriter.AddTap(ex)
		log.Printf("audit: exporting to SIEM (%s)", ex.Name())
	}
	// All INCIDENT_WEBHOOK_* settings, including the Slack, Teams and
	// PagerDuty formats, come from the environment through ConfigFromEnv.
	incidentCfg := incident.ConfigFromEnv()
	incidentNotifier := incident.New(incidentCfg)
	for _, w := range incident.EnvWarnings() {
		log.Printf("warning: incident webhook: %s", w)
	}
	if incidentCfg.WebhookURL != "" {
		format := "json"
		switch {
		case incidentCfg.SlackMode:
			format = "slack"
		case incidentCfg.TeamsMode:
			format = "teams"
		case incidentCfg.PagerDutyMode:
			format = "pagerduty"
		}
		log.Printf("incident webhook: enabled (format %s)", format)
	}

	// ── Human review queue (Phase 2) ──────────────────────────────────────────
	var reviewQueue *queue.Queue
	queueDurable := false
	if redisOpts != nil {
		rdb := redis.NewClient(redisOpts)
		var qErr error
		reviewQueue, qErr = queue.New(rdb)
		if qErr != nil {
			// redisOpts.Addr is host:port only — the password lives in
			// redisOpts.Password, so this is safe to log; the wrapped error
			// is not guaranteed to be, hence the redaction.
			log.Printf("warning: could not init review queue (Redis %s): %v", redisOpts.Addr, redactRedisErr(qErr, redisAddr))
			reviewQueue = queue.NewInMemory()
		} else {
			queueDurable = true
			log.Printf("human review queue ready (Redis %s)", redisOpts.Addr)
		}
	} else {
		reviewQueue = queue.NewInMemory()
	}
	// Without Redis, keep the queue in the engine's local SQLite file so
	// pending approvals and resolved reviews (with their notes) survive a
	// restart. lelu-mcp restarts the engine with every MCP host session, so
	// a purely in-memory queue lost reviews within minutes in the zero-config
	// setup. This is durable for a single engine process, not shared across
	// replicas — that still needs Redis.
	queueLocal := false
	if !queueDurable && db != nil {
		if sq, err := queue.NewSQLite(db); err != nil {
			log.Printf("warning: could not persist review queue to SQLite (%s): %v", dbPath, err)
		} else {
			reviewQueue = sq
			queueLocal = true
			log.Printf("human review queue ready (SQLite %s; single instance — set REDIS_ADDR to share across replicas)", dbPath)
		}
	}
	// Gate on whether the queue actually ended up durable, not on whether the
	// URL parsed. Parsing succeeds and connecting fails is the common case —
	// a wrong host, a down Redis, an image that predates the URL format — and
	// that was exactly the case the old redisOpts == nil condition could not
	// see, so the one warning written to tell an operator their approvals are
	// volatile stayed silent precisely when it mattered.
	if !queueDurable && !queueLocal {
		log.Printf("WARNING: human review queue is in-memory — pending and resolved reviews WILL be lost on restart. Set REDIS_ADDR to a reachable Redis, or DATABASE_PATH with BEHAVIORAL_ANALYTICS_ENABLED=true, for durable storage")
	}

	// ── Tenant rate limiter (Phase 2) ────────────────────────────────────────
	// Non-zero defaults. A limiter that is off unless an operator opts in is
	// off in every deployment that follows the README, and an unbounded
	// caller is what lets a single API key outrun the audit writer
	// indefinitely. These ceilings are high enough not to interfere with
	// ordinary use and low enough to keep one key from saturating the log;
	// set either to 0 to disable deliberately.
	rl := newTenantRateLimiter(os.Getenv("TENANT_AUTH_RATE_LIMIT"), os.Getenv("TENANT_MINT_RATE_LIMIT"))

	// ── OAuth Token Vault ─────────────────────────────────────────────────────
	var vaultSvc *vault.Service
	if db != nil {
		vaultKey := envOr("VAULT_KEY", signingKey) // falls back to JWT signing key
		var vErr error
		vaultSvc, vErr = vault.New(vault.Config{
			DB:        db,
			VaultKey:  vaultKey,
			Providers: vault.BuiltinProviders(),
		})
		if vErr != nil {
			log.Printf("warning: vault init failed: %v", vErr)
		} else {
			log.Printf("OAuth token vault ready (providers: %v)", vaultSvc.Providers())
		}
	}

	// ── Agent Identity Registry + MCP OAuth 2.1 ──────────────────────────────
	// Load or generate the RSA signing key and persist it so it survives restarts.
	// Without this, every restart invalidates all issued agent workload JWTs.
	rsaKey, rsaErr := loadOrGenerateRSAKey(rsaKeyPath)
	if rsaErr != nil {
		log.Fatalf("RSA signing key: %v", rsaErr)
	}

	// Sign audit receipts (AARM R5/R6) with the same key, independent of
	// whether DATABASE_PATH/db is configured below — the identity registry
	// needs a DB, receipt signing doesn't.
	var receiptKeyID string
	if kid, err := audit.DeriveKeyID(&rsaKey.PublicKey); err != nil {
		log.Printf("warning: audit receipt signing disabled: %v", err)
	} else {
		auditWriter.SetSigner(rsaKey, kid)
		receiptKeyID = kid
		log.Printf("audit receipts: signing enabled (kid: %s)", kid)
	}

	var identityReg *identity.Registry
	var mcpAuthSvc *mcpauth.Server
	if db != nil {
		var iErr error
		identityReg, iErr = identity.New(identity.Config{
			DB:         db,
			Issuer:     leluIssuer,
			SigningKey: rsaKey,
		})
		if iErr != nil {
			log.Printf("warning: agent identity registry init failed: %v", iErr)
		} else {
			log.Printf("agent identity registry ready (issuer: %s)", leluIssuer)
			mcpAuthSvc, iErr = mcpauth.New(mcpauth.Config{
				DB:         db,
				SigningKey: identityReg.SigningKey(),
				Issuer:     leluIssuer,
				KeyID:      identityReg.KeyID(),
			})
			if iErr != nil {
				log.Printf("warning: MCP OAuth 2.1 server init failed: %v", iErr)
			} else {
				log.Printf("MCP OAuth 2.1 authorization server ready")
				// Clients registered before redirect URIs were validated keep
				// what they stored. Name them; /oauth/authorize refuses them.
				mcpAuthSvc.AuditStoredRedirectURIs(context.Background(),
					envOr("LELU_OAUTH_PURGE_INVALID_CLIENTS", "false") == "true", log.Printf)
			}
		}
	}

	// ── HTTP server ───────────────────────────────────────────────────────────
	h, err := server.New(eval, tokenSvc, confGate, auditWriter, reviewQueue, apiKey, server.ConfidenceConfig{
		AllowUnverifiedConfidence: allowUnverifiedConfidence,
		MissingSignalMode:         missingConfidenceMode,
		// Lower-assurance consistency signal (#378). Unset or unparseable
		// values take the defaults (0.95 / 0.80 / 0.60, 3 samples), a value
		// above 1 or out of order stops startup, and a
		// threshold below its log-prob counterpart is raised to it.
		Consistency: confidence.ConsistencyConfig{
			FullPermissionAbove: parseFloatOr(envOr("CONFIDENCE_CONSISTENCY_FULL", ""), 0),
			HumanReviewAbove:    parseFloatOr(envOr("CONFIDENCE_CONSISTENCY_REVIEW", ""), 0),
			HardDenyBelow:       parseFloatOr(envOr("CONFIDENCE_CONSISTENCY_DENY", ""), 0),
			MinSamples:          parseIntOr(envOr("CONFIDENCE_CONSISTENCY_MIN_SAMPLES", ""), 0),
		},
	}, enforcementMode, incidentNotifier, rl, fb, tp, db)
	if err != nil {
		log.Fatalf("server init: %v", err)
	}
	h.SetPolicyPath(policyPath)
	h.SetCredentialStore(credStore, credCfg.StrictAuth)
	// Publish the receipt verification key regardless of whether the identity
	// registry came up. Signing receipts against a key nobody can fetch makes
	// the receipts worthless, and the registry needs a database that the
	// receipt signer does not.
	if receiptKeyID != "" {
		h.SetReceiptKey(&rsaKey.PublicKey, receiptKeyID)
	}
	if vaultSvc != nil {
		h.SetVault(vaultSvc)
	}
	if identityReg != nil {
		h.SetIdentityRegistry(identityReg)
	}
	if tokenVerifier != nil {
		h.SetTokenVerifier(tokenVerifier)
	}
	if mcpAuthSvc != nil {
		h.SetMCPAuth(mcpAuthSvc)
	}
	if db != nil {
		nhiInv, nhiErr := nhi.New(db)
		if nhiErr != nil {
			log.Printf("warning: NHI inventory init failed: %v", nhiErr)
		} else {
			h.SetNHIInventory(nhiInv)
			log.Printf("NHI inventory ready")
		}
	}
	srv := server.NewHTTPServer(addr, h)

	// ── Policy sync worker (optional) ─────────────────────────────────────────
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stopWAL := startWALCheckpointer(ctx, db, defaultWALCheckpointEvery)

	if cpURL != "" {
		worker := syncer.New(syncer.Config{
			ControlPlaneURL: cpURL,
			HMACSecret:      cpHMACSecret,
			TenantID:        tenantID,
			APIKey:          apiKey,
		}, eval)
		go worker.Start(ctx)
		log.Printf("policy sync worker started → %s", cpURL)
	}

	// ── Start server ──────────────────────────────────────────────────────────
	go func() {
		log.Printf("Auth Permission Engine listening on %s", addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	// ── Graceful shutdown ─────────────────────────────────────────────────────
	quit := make(chan os.Signal, 1)
	// SIGHUP and SIGQUIT reach the graceful path too — every signal that can
	// be caught should drain the audit buffer rather than lose it. SIGKILL
	// cannot be caught, so the un-flushed window is bounded by FlushEvery and
	// closed only by LELU_AUDIT_BLOCK_ON_FULL plus a durable sink.
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	var parentGone <-chan struct{} // nil, so never ready, unless asked for
	if envOr("LELU_EXIT_ON_STDIN_CLOSE", "false") == "true" {
		parentGone = closedWhenEOF(os.Stdin)
	}
	select {
	case <-quit:
	case <-parentGone:
		// stdout and stderr usually went to the same parent. Without this, the
		// next log line would kill the engine with SIGPIPE before it drains.
		signal.Ignore(syscall.SIGPIPE)
		log.Println("stdin closed: the process that started this engine is gone")
	}

	log.Println("shutting down…")
	cancel()

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Printf("forced shutdown: %v", err)
	}

	h.Shutdown() // Shutdown handler components (e.g., ReputationManager)
	auditWriter.Close()
	// After the writer: its Close publishes a final checkpoint.
	auditCps.close()
	if auditFile != nil {
		// After the writer: its final flush has reached the file.
		if err := auditFile.Close(); err != nil {
			log.Printf("audit: closing %s: %v", auditFile.Path(), err)
		}
	}
	// After the writer: its final flush still reaches the exporters.
	for _, ex := range siemExporters {
		ex.Close(10 * time.Second)
		if d, f := ex.Dropped(), ex.Failed(); d > 0 || f > 0 {
			log.Printf("WARNING: SIEM export (%s) incomplete for this process lifetime: %d dropped, %d failed. The primary audit log is unaffected.", ex.Name(), d, f)
		}
	}
	if dropped, werrs := auditWriter.Dropped(), auditWriter.WriteErrors(); dropped > 0 || werrs > 0 {
		log.Printf("WARNING: audit log is incomplete for this process lifetime: %d events dropped (queue full), %d failed to write. Sequence gaps in the log identify them.", dropped, werrs)
	}
	if db != nil {
		stopWAL()
		db.Close()
	}
	log.Println("bye")
}

// initDatabase runs basic database initialization for behavioral analytics
func initDatabase(db *sql.DB) error {
	// Enable WAL mode and other optimizations
	pragmas := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA wal_autocheckpoint=1000",
		fmt.Sprintf("PRAGMA journal_size_limit=%d", defaultWALJournalSizeLimit),
		"PRAGMA cache_size=10000",
		"PRAGMA temp_store=memory",
		"PRAGMA mmap_size=268435456", // 256MB
	}

	for _, pragma := range pragmas {
		if _, err := db.Exec(pragma); err != nil {
			return fmt.Errorf("failed to set pragma %s: %w", pragma, err)
		}
	}

	// Create basic tables (simplified version of migration)
	//
	// agent_review_reputation counts human review verdicts (#74). It replaces
	// agent_reputation, which counted the engine's own allow/deny decisions;
	// an existing agent_reputation table is left in place but no longer read.
	schema := `
	CREATE TABLE IF NOT EXISTS agent_review_reputation (
		agent_id TEXT PRIMARY KEY,
		reputation_score REAL NOT NULL DEFAULT 0.5,
		decision_count INTEGER NOT NULL DEFAULT 0,
		accuracy_rate REAL NOT NULL DEFAULT 0.0,
		calibration_score REAL NOT NULL DEFAULT 0.5,
		last_updated TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		confidence_sum REAL NOT NULL DEFAULT 0.0,
		correct_decisions INTEGER NOT NULL DEFAULT 0,
		high_conf_errors INTEGER NOT NULL DEFAULT 0,
		low_conf_correct INTEGER NOT NULL DEFAULT 0,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	
	CREATE TABLE IF NOT EXISTS agent_confidence_calibration (
		agent_id TEXT NOT NULL,
		bucket INTEGER NOT NULL,
		total_count INTEGER NOT NULL DEFAULT 0,
		approved_count INTEGER NOT NULL DEFAULT 0,
		confidence_sum REAL NOT NULL DEFAULT 0.0,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (agent_id, bucket)
	);

	CREATE TABLE IF NOT EXISTS agent_trust_tiers (
		agent_id TEXT PRIMARY KEY,
		trust_tier TEXT NOT NULL DEFAULT 'supervised',
		window_total INTEGER NOT NULL DEFAULT 0,
		window_correct INTEGER NOT NULL DEFAULT 0,
		last_upgrade_at TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	
	CREATE TABLE IF NOT EXISTS behavioral_baselines (
		agent_id TEXT PRIMARY KEY,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		sample_count INTEGER NOT NULL DEFAULT 0,
		confidence_mean REAL NOT NULL DEFAULT 0.0,
		confidence_std_dev REAL NOT NULL DEFAULT 0.0,
		latency_mean REAL NOT NULL DEFAULT 0.0,
		latency_std_dev REAL NOT NULL DEFAULT 0.0,
		action_frequencies TEXT NOT NULL DEFAULT '{}',
		hourly_patterns TEXT NOT NULL DEFAULT '[0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0]',
		decision_outcomes TEXT NOT NULL DEFAULT '{}',
		confidence_distribution TEXT NOT NULL DEFAULT '[]',
		latency_percentiles TEXT NOT NULL DEFAULT '{}'
	);
	
	CREATE TABLE IF NOT EXISTS anomaly_results (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		agent_id TEXT NOT NULL,
		timestamp TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		anomaly_score REAL NOT NULL,
		is_anomaly BOOLEAN NOT NULL DEFAULT FALSE,
		severity TEXT NOT NULL DEFAULT 'none',
		features TEXT NOT NULL DEFAULT '{}',
		explanation TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL DEFAULT '',
		confidence REAL NOT NULL DEFAULT 0.0,
		latency_ms INTEGER NOT NULL DEFAULT 0,
		outcome TEXT NOT NULL DEFAULT ''
	);
	
	CREATE TABLE IF NOT EXISTS agent_decisions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		agent_id TEXT NOT NULL,
		timestamp TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		action TEXT NOT NULL,
		confidence REAL NOT NULL,
		latency_ms INTEGER NOT NULL,
		outcome TEXT NOT NULL,
		was_correct BOOLEAN,
		risk_score REAL,
		human_review_required BOOLEAN DEFAULT FALSE,
		policy_version TEXT,
		trace_id TEXT,
		span_id TEXT
	);
	
	CREATE TABLE IF NOT EXISTS alerts (
		id TEXT PRIMARY KEY,
		rule_id TEXT NOT NULL,
		agent_id TEXT NOT NULL,
		timestamp TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		title TEXT NOT NULL,
		description TEXT NOT NULL,
		severity TEXT NOT NULL DEFAULT 'medium',
		priority INTEGER NOT NULL DEFAULT 3,
		trigger_data TEXT NOT NULL DEFAULT '{}',
		context TEXT NOT NULL DEFAULT '{}',
		status TEXT NOT NULL DEFAULT 'active',
		acked_by TEXT,
		acked_at TIMESTAMP,
		resolved_at TIMESTAMP,
		group_id TEXT,
		group_count INTEGER DEFAULT 1,
		tags TEXT NOT NULL DEFAULT '{}',
		channels TEXT NOT NULL DEFAULT '[]'
	);
	
	-- Create indexes
	CREATE INDEX IF NOT EXISTS idx_agent_decisions_agent_timestamp ON agent_decisions(agent_id, timestamp);
	CREATE INDEX IF NOT EXISTS idx_anomaly_results_agent_timestamp ON anomaly_results(agent_id, timestamp);
	CREATE INDEX IF NOT EXISTS idx_alerts_agent_status ON alerts(agent_id, status);

	-- Shadow agent detection
	CREATE TABLE IF NOT EXISTS shadow_agents (
		id              TEXT PRIMARY KEY,
		tenant_id       TEXT NOT NULL DEFAULT '',
		fingerprint_hash TEXT NOT NULL UNIQUE,
		user_agent      TEXT NOT NULL DEFAULT '',
		api_key_prefix  TEXT NOT NULL DEFAULT '',
		first_seen      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		last_seen       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		request_count   INTEGER NOT NULL DEFAULT 1,
		risk_score      REAL NOT NULL DEFAULT 0.0,
		status          TEXT NOT NULL DEFAULT 'unreviewed',
		endpoints_hit   TEXT NOT NULL DEFAULT '[]',
		created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_shadow_agents_status ON shadow_agents(status);
	CREATE INDEX IF NOT EXISTS idx_shadow_agents_tenant ON shadow_agents(tenant_id);
	`

	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("failed to create schema: %w", err)
	}

	return nil
}

// redactRedisAddr renders a redis:// URL with the password removed, for use
// in operator-facing messages. REDIS_ADDR carries the password in userinfo,
// so the raw value must never reach a log line.
func redactRedisAddr(addr string) string {
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" {
		// Unparseable: say nothing about the contents rather than risk
		// echoing a secret out of a malformed string.
		return "<unparseable redis address>"
	}
	if u.User != nil {
		u.User = url.User("<redacted>")
	}
	return u.String()
}

// redactRedisErr strips any literal occurrence of the Redis password out of
// an error's text. Wrapped parse and dial errors quote the address they were
// given, so redacting the address alone is not enough — the secret comes back
// a second time inside the error.
func redactRedisErr(err error, addr string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if u, perr := url.Parse(addr); perr == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok && pw != "" {
			msg = strings.ReplaceAll(msg, pw, "<redacted>")
		}
		if name := u.User.Username(); name != "" {
			msg = strings.ReplaceAll(msg, name, "<redacted>")
		}
	}
	// Belt and braces: if the whole address still appears, redact that too.
	if addr != "" {
		msg = strings.ReplaceAll(msg, addr, redactRedisAddr(addr))
	}
	return msg
}

// defaultIssuer is the issuer published when none is configured: the
// engine's own listen address, as a client on this host would reach it.
// Prefixing "http://localhost" to the address only works for the ":8080"
// form — LISTEN_ADDR=127.0.0.1:18960 produced "http://localhost127.0.0.1:18960".
// A wildcard host (0.0.0.0, ::) is not an address a client can dial, so it
// becomes localhost too.
func defaultIssuer(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://localhost" + addr
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// closedWhenEOF returns a channel that closes when r ends. A launcher that
// starts the engine with a pipe on stdin (LELU_EXIT_ON_STDIN_CLOSE=true) has
// that pipe closed by the OS however it dies, SIGKILL included, so the engine
// can stop instead of running on with nobody to stop it.
func closedWhenEOF(r io.Reader) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(io.Discard, r)
	}()
	return done
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func parseIntOr(value string, fallback int) int {
	v, err := strconv.Atoi(value)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

// openAuditFile opens the audit log file named by LELU_AUDIT_LOG_PATH. An
// empty value means the setting is unset: it returns nil and the audit writer
// keeps its default, stdout.
func openAuditFile(value string) (*audit.FileSink, error) {
	path := strings.TrimSpace(value)
	if path == "" {
		return nil, nil
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return audit.OpenFileSink(path)
}

// describeAuditFile returns the startup log lines for an audit log file: where
// events are going, where in the chain this file picks up, and warnings an
// operator should see.
func describeAuditFile(f *audit.FileSink, w *audit.Writer) []string {
	prevHash, firstSeq := w.ChainStart()
	var lines []string
	switch {
	case prevHash != "":
		lines = append(lines, fmt.Sprintf("audit: writing events to %s (%s), not stdout; continuing the chain at seq %d, prev_hash %s",
			f.Path(), audit.EnvLogPath, firstSeq, prevHash))
		if f.ExistingBytes() == 0 {
			lines = append(lines, fmt.Sprintf("audit: %s starts part-way through the chain — to verify it on its own, pass --genesis-prev-hash %s to lelu-cli audit verify",
				f.Path(), prevHash))
		}
	case firstSeq > 1:
		// Chain state exists but holds no hash: the events so far were not
		// signed, so there is a sequence to continue and no hash to link to.
		lines = append(lines, fmt.Sprintf("audit: writing events to %s (%s), not stdout; continuing at seq %d (earlier events were unsigned, so there is no prev_hash)",
			f.Path(), audit.EnvLogPath, firstSeq))
	default:
		lines = append(lines, fmt.Sprintf("audit: writing events to %s (%s), not stdout; starting a new chain at seq %d",
			f.Path(), audit.EnvLogPath, firstSeq))
		if f.ExistingBytes() > 0 {
			lines = append(lines, fmt.Sprintf("audit: WARNING %s already has content, and no chain state was found to continue from — the new chain is appended after it, and the file will not verify as one chain",
				f.Path()))
		}
	}
	if !f.Locked() {
		lines = append(lines, fmt.Sprintf("audit: WARNING %s is not locked (file locking is not supported on this platform) — make sure no other engine writes to it",
			f.Path()))
	}
	return lines
}

// Defaults for the tenant rate limiter, in calls per minute per tenant.
const (
	defaultTenantAuthRateLimit = 6000
	defaultTenantMintRateLimit = 600
)

// parseRateLimit reads a per-minute rate limit setting. Unlike parseIntOr it
// accepts 0, which means "no limit" for these settings. An empty value means
// the setting is unset and yields the fallback silently. A value that is not
// an integer, or is negative, also yields the fallback, and a line is logged
// so the operator can see their setting was ignored.
func parseRateLimit(name, value string, fallback int) int {
	if value == "" {
		return fallback
	}
	v, err := strconv.Atoi(value)
	if err != nil || v < 0 {
		log.Printf("WARNING: ignoring %s=%q (want an integer >= 0, where 0 disables the limit); using the default of %d/min", name, value, fallback)
		return fallback
	}
	return v
}

// newTenantRateLimiter builds the tenant rate limiter from the raw values of
// TENANT_AUTH_RATE_LIMIT and TENANT_MINT_RATE_LIMIT and logs the outcome. It
// returns nil, meaning no limiting at all, only when both are 0. With one at
// 0 the limiter is built and only that endpoint is left unlimited.
func newTenantRateLimiter(authValue, mintValue string) *ratelimit.Limiter {
	authLimit := parseRateLimit("TENANT_AUTH_RATE_LIMIT", authValue, defaultTenantAuthRateLimit)
	mintLimit := parseRateLimit("TENANT_MINT_RATE_LIMIT", mintValue, defaultTenantMintRateLimit)
	rl := ratelimit.New(ratelimit.Config{
		Defaults: ratelimit.TenantLimits{
			AuthChecksPerMinute: authLimit,
			TokenMintsPerMinute: mintLimit,
		},
	})
	if rl == nil {
		log.Printf("WARNING: tenant rate limiting is DISABLED (TENANT_AUTH_RATE_LIMIT and TENANT_MINT_RATE_LIMIT are both 0) — a single credential can saturate the audit writer")
		return nil
	}
	log.Printf("tenant rate limiter enabled (auth=%s, mint=%s)", describeRateLimit(authLimit), describeRateLimit(mintLimit))
	if authLimit == 0 {
		log.Printf("WARNING: TENANT_AUTH_RATE_LIMIT is 0 — authorize calls are not rate limited, and a single credential can saturate the audit writer")
	}
	if mintLimit == 0 {
		log.Printf("WARNING: TENANT_MINT_RATE_LIMIT is 0 — token mint calls are not rate limited")
	}
	return rl
}

func describeRateLimit(limit int) string {
	if limit == 0 {
		return "unlimited"
	}
	return strconv.Itoa(limit) + "/min"
}

func parseFloatOr(value string, fallback float64) float64 {
	v, err := strconv.ParseFloat(value, 64)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

func isProductionEnv() bool {
	v := envOr("APP_ENV", envOr("ENV", ""))
	switch v {
	case "prod", "production":
		return true
	default:
		return false
	}
}

// loadOrGenerateRSAKey loads an RSA-2048 private key from path (PEM PKCS1).
// If the file does not exist, a new key is generated and saved there so the
// same key is used after restarts. Without persistence every restart would
// invalidate all issued agent workload JWTs.
func loadOrGenerateRSAKey(path string) (*rsa.PrivateKey, error) {
	if data, err := os.ReadFile(path); err == nil {
		block, _ := pem.Decode(data)
		if block != nil && block.Type == "RSA PRIVATE KEY" {
			key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
			if err == nil {
				log.Printf("RSA signing key loaded from %s", path)
				return key, nil
			}
			log.Printf("warning: could not parse key at %s: %v — generating new key", path, err)
		}
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate RSA-2048 key: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		log.Printf("warning: cannot create key dir %s, key will NOT be persisted: %v", filepath.Dir(path), err)
		return key, nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		log.Printf("warning: cannot write key to %s, key will NOT be persisted: %v", path, err)
		return key, nil
	}
	defer f.Close()
	block := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}
	if err := pem.Encode(f, block); err != nil {
		log.Printf("warning: pem encode failed: %v", err)
	}
	log.Printf("RSA signing key generated and persisted to %s", path)
	return key, nil
}
