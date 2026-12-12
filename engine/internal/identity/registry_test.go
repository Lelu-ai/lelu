package identity

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"encoding/base64"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/mcpauth"
)

func setupTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func generateTestRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return key
}

func newTestRegistry(t *testing.T, key *rsa.PrivateKey) *Registry {
	t.Helper()
	if key == nil {
		key = generateTestRSAKey(t)
	}
	reg, err := New(Config{
		DB:         setupTestDB(t),
		SigningKey: key,
		Issuer:     "https://lelu.test",
		TokenTTL:   30 * time.Minute,
	})
	require.NoError(t, err)
	return reg
}

func TestNewConfigValidationAndDefaults(t *testing.T) {
	t.Run("missing DB returns error", func(t *testing.T) {
		reg, err := New(Config{})
		assert.Nil(t, reg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "DB is required")
	})

	t.Run("defaults when optional fields omitted", func(t *testing.T) {
		reg, err := New(Config{DB: setupTestDB(t)})
		require.NoError(t, err)
		assert.Equal(t, "https://lelu-ai.com", reg.Issuer())
		assert.Equal(t, time.Hour, reg.TokenTTL())
		assert.NotNil(t, reg.SigningKey())
		assert.NotEmpty(t, reg.KeyID())
	})

	t.Run("explicit config values preserved", func(t *testing.T) {
		key := generateTestRSAKey(t)
		reg, err := New(Config{
			DB:         setupTestDB(t),
			SigningKey: key,
			Issuer:     "https://auth.example.com",
			TokenTTL:   15 * time.Minute,
		})
		require.NoError(t, err)
		assert.Equal(t, "https://auth.example.com", reg.Issuer())
		assert.Equal(t, 15*time.Minute, reg.TokenTTL())
		assert.Same(t, key, reg.SigningKey())
		assert.NotEmpty(t, reg.KeyID())
	})

	t.Run("closed DB fails schema initialization", func(t *testing.T) {
		db := setupTestDB(t)
		require.NoError(t, db.Close())
		reg, err := New(Config{DB: db, SigningKey: generateTestRSAKey(t)})
		assert.Nil(t, reg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "init schema")
	})
}

func TestRegisterGetListSetStatus(t *testing.T) {
	ctx := context.Background()
	reg := newTestRegistry(t, nil)

	t.Run("register requires name", func(t *testing.T) {
		agent, err := reg.Register(ctx, RegisterRequest{})
		assert.Nil(t, agent)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "name is required")
	})

	// Register with defaults.
	a1, err := reg.Register(ctx, RegisterRequest{Name: "billing-agent"})
	require.NoError(t, err)
	assert.NotEmpty(t, a1.ID)
	assert.Equal(t, "default", a1.TenantID)
	assert.Equal(t, AgentTypeAutonomous, a1.AgentType)
	assert.Equal(t, AgentStatusActive, a1.Status)
	assert.Empty(t, a1.Scopes)
	assert.NotNil(t, a1.Scopes)
	assert.NotNil(t, a1.Metadata)

	// Register with explicit fields.
	a2, err := reg.Register(ctx, RegisterRequest{
		TenantID:    "tenant-acme",
		Name:        "support-bot",
		Description: "Handles support tickets",
		AgentType:   AgentTypeAssistant,
		OwnerEmail:  "sec@acme.test",
		Scopes:      []string{"tickets:read", "tickets:write"},
		Metadata:    map[string]any{"policy_scope": "support_tier_1", "env": "prod"},
	})
	require.NoError(t, err)

	// Get round-trip.
	got, err := reg.Get(ctx, a2.ID)
	require.NoError(t, err)
	assert.Equal(t, a2.ID, got.ID)
	assert.Equal(t, "tenant-acme", got.TenantID)
	assert.Equal(t, "support-bot", got.Name)
	assert.Equal(t, "Handles support tickets", got.Description)
	assert.Equal(t, AgentTypeAssistant, got.AgentType)
	assert.Equal(t, "sec@acme.test", got.OwnerEmail)
	assert.Equal(t, AgentStatusActive, got.Status)
	assert.Equal(t, []string{"tickets:read", "tickets:write"}, got.Scopes)
	assert.Equal(t, "support_tier_1", got.Metadata["policy_scope"])

	// Get missing agent.
	_, err = reg.Get(ctx, "does-not-exist")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// List all tenants.
	all, err := reg.List(ctx, "")
	require.NoError(t, err)
	assert.Len(t, all, 2)

	// List filtered by tenant.
	acmeOnly, err := reg.List(ctx, "tenant-acme")
	require.NoError(t, err)
	require.Len(t, acmeOnly, 1)
	assert.Equal(t, a2.ID, acmeOnly[0].ID)

	emptyTenant, err := reg.List(ctx, "tenant-none")
	require.NoError(t, err)
	assert.Empty(t, emptyTenant)

	// SetStatus transitions.
	require.NoError(t, reg.SetStatus(ctx, a1.ID, AgentStatusSuspended))
	gotA1, err := reg.Get(ctx, a1.ID)
	require.NoError(t, err)
	assert.Equal(t, AgentStatusSuspended, gotA1.Status)

	require.NoError(t, reg.SetStatus(ctx, a1.ID, AgentStatusRevoked))
	gotA1, err = reg.Get(ctx, a1.ID)
	require.NoError(t, err)
	assert.Equal(t, AgentStatusRevoked, gotA1.Status)

	// SetStatus on nonexistent agent.
	err = reg.SetStatus(ctx, "nonexistent", AgentStatusRevoked)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestIssueAndVerifyTokenHappyPathAndActorBinding(t *testing.T) {
	ctx := context.Background()
	reg := newTestRegistry(t, nil)

	agent, err := reg.Register(ctx, RegisterRequest{
		TenantID:  "tenant-1",
		Name:      "invoice-worker",
		AgentType: AgentTypeWorkflow,
		Scopes:    []string{"invoices:read", "invoices:pay"},
		Metadata:  map[string]any{"policy_scope": "  finance_agent  "},
	})
	require.NoError(t, err)

	wt, err := reg.IssueToken(ctx, agent.ID)
	require.NoError(t, err)
	assert.NotEmpty(t, wt.Token)
	assert.Equal(t, agent.ID, wt.AgentID)
	assert.Equal(t, []string{"invoices:read", "invoices:pay"}, wt.Scopes)
	assert.WithinDuration(t, time.Now().UTC().Add(30*time.Minute), wt.ExpiresAt, 5*time.Second)

	// Inspect JWT header & claims directly.
	parsed, _, err := jwt.NewParser().ParseUnverified(wt.Token, jwt.MapClaims{})
	require.NoError(t, err)
	assert.Equal(t, "RS256", parsed.Header["alg"])
	assert.Equal(t, reg.KeyID(), parsed.Header["kid"])
	claims := parsed.Claims.(jwt.MapClaims)
	assert.Equal(t, "https://lelu.test", claims["iss"])
	assert.Equal(t, "agent:"+agent.ID, claims["sub"])
	assert.Equal(t, agent.ID, claims["lelu_agent_id"])
	assert.Equal(t, "tenant-1", claims["lelu_tenant_id"])
	assert.Equal(t, "invoice-worker", claims["lelu_agent_name"])
	assert.Equal(t, string(AgentTypeWorkflow), claims["lelu_agent_type"])
	assert.Equal(t, "invoices:read invoices:pay", claims["scope"])
	assert.NotEmpty(t, claims["jti"])

	// VerifyToken succeeds and binds actor + trimmed policy_scope.
	verified, err := reg.VerifyToken(ctx, wt.Token)
	require.NoError(t, err)
	assert.Equal(t, agent.ID, verified.AgentID)
	assert.Equal(t, "tenant-1", verified.TenantID)
	assert.Equal(t, []string{"invoices:read", "invoices:pay"}, verified.Scopes)
	assert.Equal(t, "finance_agent", verified.PolicyScope)

	// Agent with no scopes and no policy_scope still verifies cleanly.
	minimal, err := reg.Register(ctx, RegisterRequest{Name: "minimal-agent"})
	require.NoError(t, err)
	wtMin, err := reg.IssueToken(ctx, minimal.ID)
	require.NoError(t, err)
	verifiedMin, err := reg.VerifyToken(ctx, wtMin.Token)
	require.NoError(t, err)
	assert.Equal(t, minimal.ID, verifiedMin.AgentID)
	assert.Equal(t, "default", verifiedMin.TenantID)
	assert.Empty(t, verifiedMin.Scopes)
	assert.Empty(t, verifiedMin.PolicyScope)
}

func TestIssueTokenRejectsInactiveOrUnknownAgent(t *testing.T) {
	ctx := context.Background()
	reg := newTestRegistry(t, nil)

	_, err := reg.IssueToken(ctx, "missing-agent")
	require.Error(t, err)

	agent, err := reg.Register(ctx, RegisterRequest{Name: "temp-agent"})
	require.NoError(t, err)

	require.NoError(t, reg.SetStatus(ctx, agent.ID, AgentStatusSuspended))
	_, err = reg.IssueToken(ctx, agent.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "suspended")

	require.NoError(t, reg.SetStatus(ctx, agent.ID, AgentStatusRevoked))
	_, err = reg.IssueToken(ctx, agent.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "revoked")
}

func TestVerifyTokenRevocationAndSuspensionAfterIssuance(t *testing.T) {
	ctx := context.Background()
	reg := newTestRegistry(t, nil)

	agent, err := reg.Register(ctx, RegisterRequest{Name: "revokable-agent", Scopes: []string{"read"}})
	require.NoError(t, err)

	wt, err := reg.IssueToken(ctx, agent.ID)
	require.NoError(t, err)

	// Valid while active.
	_, err = reg.VerifyToken(ctx, wt.Token)
	require.NoError(t, err)

	// Suspending invalidates already-issued tokens immediately.
	require.NoError(t, reg.SetStatus(ctx, agent.ID, AgentStatusSuspended))
	_, err = reg.VerifyToken(ctx, wt.Token)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "suspended")

	// Revoking also rejects.
	require.NoError(t, reg.SetStatus(ctx, agent.ID, AgentStatusRevoked))
	_, err = reg.VerifyToken(ctx, wt.Token)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "revoked")
}

func TestVerifyTokenSecurityFailures(t *testing.T) {
	ctx := context.Background()
	primaryKey := generateTestRSAKey(t)
	otherKey := generateTestRSAKey(t)

	reg := newTestRegistry(t, primaryKey)
	agent, err := reg.Register(ctx, RegisterRequest{Name: "checked-agent", Scopes: []string{"tools:run"}})
	require.NoError(t, err)

	signWith := func(key *rsa.PrivateKey, claims jwt.MapClaims) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		tok.Header["kid"] = reg.KeyID()
		signed, err := tok.SignedString(key)
		require.NoError(t, err)
		return signed
	}

	now := time.Now().UTC()

	t.Run("expired token rejected", func(t *testing.T) {
		raw := signWith(primaryKey, jwt.MapClaims{
			"iss":           reg.Issuer(),
			"sub":           "agent:" + agent.ID,
			"aud":           []string{"lelu", "mcp"},
			"iat":           jwt.NewNumericDate(now.Add(-2 * time.Hour)),
			"exp":           jwt.NewNumericDate(now.Add(-1 * time.Minute)),
			"lelu_agent_id": agent.ID,
		})
		_, err := reg.VerifyToken(ctx, raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expired")
	})

	t.Run("wrong signing key rejected", func(t *testing.T) {
		raw := signWith(otherKey, jwt.MapClaims{
			"iss":           reg.Issuer(),
			"sub":           "agent:" + agent.ID,
			"aud":           []string{"lelu", "mcp"},
			"iat":           jwt.NewNumericDate(now),
			"exp":           jwt.NewNumericDate(now.Add(time.Hour)),
			"lelu_agent_id": agent.ID,
		})
		_, err := reg.VerifyToken(ctx, raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "verify token")
	})

	t.Run("wrong signing algorithm (HS256) rejected", func(t *testing.T) {
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"iss":           reg.Issuer(),
			"sub":           "agent:" + agent.ID,
			"aud":           []string{"lelu"},
			"iat":           jwt.NewNumericDate(now),
			"exp":           jwt.NewNumericDate(now.Add(time.Hour)),
			"lelu_agent_id": agent.ID,
		})
		raw, err := tok.SignedString([]byte("shared-secret"))
		require.NoError(t, err)
		_, err = reg.VerifyToken(ctx, raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unexpected signing method")
	})

	t.Run("wrong audience rejected", func(t *testing.T) {
		raw := signWith(primaryKey, jwt.MapClaims{
			"iss":           reg.Issuer(),
			"sub":           "agent:" + agent.ID,
			"aud":           []string{"other-service"},
			"iat":           jwt.NewNumericDate(now),
			"exp":           jwt.NewNumericDate(now.Add(time.Hour)),
			"lelu_agent_id": agent.ID,
		})
		_, err := reg.VerifyToken(ctx, raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "audience")
	})

	t.Run("wrong issuer rejected", func(t *testing.T) {
		raw := signWith(primaryKey, jwt.MapClaims{
			"iss":           "https://evil.example",
			"sub":           "agent:" + agent.ID,
			"aud":           []string{"lelu"},
			"iat":           jwt.NewNumericDate(now),
			"exp":           jwt.NewNumericDate(now.Add(time.Hour)),
			"lelu_agent_id": agent.ID,
		})
		_, err := reg.VerifyToken(ctx, raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "issuer")
	})

	t.Run("tampered payload rejected", func(t *testing.T) {
		wt, err := reg.IssueToken(ctx, agent.ID)
		require.NoError(t, err)
		parts := strings.Split(wt.Token, ".")
		require.Len(t, parts, 3)
		// Flip a character in the payload segment.
		payload := []byte(parts[1])
		if payload[0] == 'A' {
			payload[0] = 'B'
		} else {
			payload[0] = 'A'
		}
		tampered := parts[0] + "." + string(payload) + "." + parts[2]
		_, err = reg.VerifyToken(ctx, tampered)
		require.Error(t, err)
	})

	t.Run("empty and malformed tokens rejected", func(t *testing.T) {
		for _, bad := range []string{"", "not-a-jwt", "a.b", "a.b.c"} {
			_, err := reg.VerifyToken(ctx, bad)
			require.Error(t, err, "expected error for token %q", bad)
		}
	})

	t.Run("missing lelu_agent_id claim rejected", func(t *testing.T) {
		raw := signWith(primaryKey, jwt.MapClaims{
			"iss": reg.Issuer(),
			"sub": "agent:unknown",
			"aud": []string{"lelu"},
			"iat": jwt.NewNumericDate(now),
			"exp": jwt.NewNumericDate(now.Add(time.Hour)),
		})
		_, err := reg.VerifyToken(ctx, raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing lelu_agent_id claim")
	})

	t.Run("unknown agent in lelu_agent_id rejected", func(t *testing.T) {
		raw := signWith(primaryKey, jwt.MapClaims{
			"iss":           reg.Issuer(),
			"sub":           "agent:ghost-id",
			"aud":           []string{"lelu"},
			"iat":           jwt.NewNumericDate(now),
			"exp":           jwt.NewNumericDate(now.Add(time.Hour)),
			"lelu_agent_id": "ghost-id",
		})
		_, err := reg.VerifyToken(ctx, raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestOIDCAndJWKSMetadata(t *testing.T) {
	ctx := context.Background()
	reg := newTestRegistry(t, nil)

	agent, err := reg.Register(ctx, RegisterRequest{Name: "jwks-agent", Scopes: []string{"read"}})
	require.NoError(t, err)
	wt, err := reg.IssueToken(ctx, agent.ID)
	require.NoError(t, err)

	// Reconstruct RSA public key from JWKSResponse and verify the issued JWT offline.
	jwks := reg.JWKSResponse()
	keys, ok := jwks["keys"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, keys, 1)
	k := keys[0]
	assert.Equal(t, "RSA", k["kty"])
	assert.Equal(t, "sig", k["use"])
	assert.Equal(t, "RS256", k["alg"])
	assert.Equal(t, reg.KeyID(), k["kid"])

	nBytes, err := base64.RawURLEncoding.DecodeString(k["n"].(string))
	require.NoError(t, err)
	eBytes, err := base64.RawURLEncoding.DecodeString(k["e"].(string))
	require.NoError(t, err)
	eInt := 0
	for _, b := range eBytes {
		eInt = (eInt << 8) | int(b)
	}
	pub := &rsa.PublicKey{
		N: new(big.Int).SetBytes(nBytes),
		E: eInt,
	}

	parsed, err := jwt.Parse(wt.Token, func(tok *jwt.Token) (any, error) {
		return pub, nil
	})
	require.NoError(t, err)
	assert.True(t, parsed.Valid)

	// OIDC discovery metadata.
	oidc := reg.OIDCDiscovery()
	assert.Equal(t, "https://lelu.test", oidc["issuer"])
	assert.Equal(t, "https://lelu.test/.well-known/jwks.json", oidc["jwks_uri"])
	assert.Equal(t, "https://lelu.test/oauth/token", oidc["token_endpoint"])
	assert.Equal(t, mcpauth.SupportedScopes, oidc["scopes_supported"])

	// MCP Auth Server Metadata (RFC 8414).
	authMeta := reg.MCPAuthServerMetadata()
	assert.Equal(t, "https://lelu.test", authMeta["issuer"])
	assert.Equal(t, "https://lelu.test/oauth/authorize", authMeta["authorization_endpoint"])
	assert.Equal(t, "https://lelu-ai.com/docs", authMeta["service_documentation"])

	// MCP Protected Resource Metadata (RFC 9728).
	resMeta := reg.MCPProtectedResourceMetadata()
	assert.Equal(t, "https://lelu.test", resMeta["resource"])
	assert.Equal(t, []string{"https://lelu.test"}, resMeta["authorization_servers"])
	assert.Equal(t, []string{"header"}, resMeta["bearer_methods_supported"])
}

func TestEncodeExponent(t *testing.T) {
	assert.Equal(t, []byte{0x01, 0x00, 0x01}, encodeExponent(65537))
	assert.Equal(t, []byte{0x03}, encodeExponent(3))
	assert.Equal(t, []byte{0x00}, encodeExponent(0))
}
