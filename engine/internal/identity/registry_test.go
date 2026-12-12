package identity

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"encoding/base64"
	"math/big"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RSA-2048 generation is slow; the tests share two keys.
var (
	keysOnce          sync.Once
	testKey, otherKey *rsa.PrivateKey
)

func keys(t *testing.T) (*rsa.PrivateKey, *rsa.PrivateKey) {
	t.Helper()
	keysOnce.Do(func() {
		var err error
		if testKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if otherKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})
	return testKey, otherKey
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "identity.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

func newRegistry(t *testing.T, db *sql.DB, mut func(*Config)) *Registry {
	t.Helper()
	key, _ := keys(t)
	cfg := Config{DB: db, SigningKey: key, Issuer: "https://issuer.test"}
	if mut != nil {
		mut(&cfg)
	}
	r, err := New(cfg)
	require.NoError(t, err)
	return r
}

// signWith signs claims as RS256 with the registry's kid, so a test can vary a
// single claim and see VerifyToken reject it.
func signWith(t *testing.T, key *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(key)
	require.NoError(t, err)
	return s
}

func validClaims(r *Registry, agentID string) jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss":           r.Issuer(),
		"sub":           "agent:" + agentID,
		"aud":           []string{"lelu", "mcp"},
		"iat":           jwt.NewNumericDate(now),
		"exp":           jwt.NewNumericDate(now.Add(time.Hour)),
		"scope":         "read:x",
		"lelu_agent_id": agentID,
	}
}

func TestNewRequiresDB(t *testing.T) {
	_, err := New(Config{})
	require.Error(t, err)
}

func TestNewDefaults(t *testing.T) {
	key, _ := keys(t)
	r, err := New(Config{DB: openDB(t), SigningKey: key})
	require.NoError(t, err)
	assert.Equal(t, "https://lelu-ai.com", r.Issuer())
	assert.Equal(t, time.Hour, r.TokenTTL())
	assert.Same(t, key, r.SigningKey())
	assert.NotEmpty(t, r.KeyID())
}

func TestKeyIDIsStableForAKeyAndDiffersBetweenKeys(t *testing.T) {
	_, other := keys(t)
	a := newRegistry(t, openDB(t), nil)
	b := newRegistry(t, openDB(t), nil)
	c := newRegistry(t, openDB(t), func(c *Config) { c.SigningKey = other })
	assert.Equal(t, a.KeyID(), b.KeyID())
	assert.NotEqual(t, a.KeyID(), c.KeyID())
}

func TestNewIsIdempotentOnTheSameDatabase(t *testing.T) {
	db := openDB(t)
	r1 := newRegistry(t, db, nil)
	a, err := r1.Register(context.Background(), RegisterRequest{Name: "bot"})
	require.NoError(t, err)

	r2 := newRegistry(t, db, nil)
	got, err := r2.Get(context.Background(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, "bot", got.Name)
}

func TestRegisterAppliesDefaults(t *testing.T) {
	r := newRegistry(t, openDB(t), nil)
	a, err := r.Register(context.Background(), RegisterRequest{Name: "bot"})
	require.NoError(t, err)
	assert.NotEmpty(t, a.ID)
	assert.Equal(t, "default", a.TenantID)
	assert.Equal(t, AgentTypeAutonomous, a.AgentType)
	assert.Equal(t, AgentStatusActive, a.Status)
	assert.Equal(t, []string{}, a.Scopes)
	assert.Equal(t, map[string]any{}, a.Metadata)
}

func TestRegisterRequiresName(t *testing.T) {
	r := newRegistry(t, openDB(t), nil)
	_, err := r.Register(context.Background(), RegisterRequest{})
	require.Error(t, err)
}

func TestGetRoundTripsEveryField(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	a, err := r.Register(ctx, RegisterRequest{
		TenantID:    "acme",
		Name:        "invoice_bot",
		Description: "Processes invoices",
		AgentType:   AgentTypeWorkflow,
		OwnerEmail:  "owner@example.com",
		Scopes:      []string{"read:invoices", "write:invoices"},
		Metadata:    map[string]any{"team": "billing"},
	})
	require.NoError(t, err)

	got, err := r.Get(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, a.ID, got.ID)
	assert.Equal(t, "acme", got.TenantID)
	assert.Equal(t, "invoice_bot", got.Name)
	assert.Equal(t, "Processes invoices", got.Description)
	assert.Equal(t, AgentTypeWorkflow, got.AgentType)
	assert.Equal(t, "owner@example.com", got.OwnerEmail)
	assert.Equal(t, AgentStatusActive, got.Status)
	assert.Equal(t, []string{"read:invoices", "write:invoices"}, got.Scopes)
	assert.Equal(t, map[string]any{"team": "billing"}, got.Metadata)
	// Timestamps are stored as Unix seconds.
	assert.Equal(t, a.CreatedAt.Unix(), got.CreatedAt.Unix())
}

func TestGetUnknownAgent(t *testing.T) {
	r := newRegistry(t, openDB(t), nil)
	_, err := r.Get(context.Background(), "no-such-agent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestListFiltersByTenant(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	for _, req := range []RegisterRequest{
		{TenantID: "a", Name: "a1"},
		{TenantID: "a", Name: "a2"},
		{TenantID: "b", Name: "b1"},
	} {
		_, err := r.Register(ctx, req)
		require.NoError(t, err)
	}

	names := func(agents []*RegisteredAgent) []string {
		var out []string
		for _, a := range agents {
			out = append(out, a.Name)
		}
		return out
	}

	a, err := r.List(ctx, "a")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"a1", "a2"}, names(a))

	all, err := r.List(ctx, "")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"a1", "a2", "b1"}, names(all))

	none, err := r.List(ctx, "c")
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestSetStatus(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	a, err := r.Register(ctx, RegisterRequest{Name: "bot"})
	require.NoError(t, err)

	require.NoError(t, r.SetStatus(ctx, a.ID, AgentStatusSuspended))
	got, err := r.Get(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, AgentStatusSuspended, got.Status)

	require.Error(t, r.SetStatus(ctx, "no-such-agent", AgentStatusRevoked))
}

func TestIssueAndVerifyToken(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), func(c *Config) { c.TokenTTL = 10 * time.Minute })
	a, err := r.Register(ctx, RegisterRequest{
		TenantID: "acme",
		Name:     "bot",
		Scopes:   []string{"read:x", "write:y"},
		Metadata: map[string]any{"policy_scope": "  billing  "},
	})
	require.NoError(t, err)

	wt, err := r.IssueToken(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, a.ID, wt.AgentID)
	assert.Equal(t, []string{"read:x", "write:y"}, wt.Scopes)
	assert.Equal(t, 10*time.Minute, wt.ExpiresAt.Sub(wt.IssuedAt))

	v, err := r.VerifyToken(ctx, wt.Token)
	require.NoError(t, err)
	assert.Equal(t, a.ID, v.AgentID)
	assert.Equal(t, "acme", v.TenantID)
	assert.Equal(t, []string{"read:x", "write:y"}, v.Scopes)
	assert.Equal(t, "billing", v.PolicyScope, "policy_scope comes from metadata, trimmed")
}

func TestIssuedTokenClaims(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	a, err := r.Register(ctx, RegisterRequest{TenantID: "acme", Name: "bot", AgentType: AgentTypeAssistant, Scopes: []string{"s1"}})
	require.NoError(t, err)
	wt, err := r.IssueToken(ctx, a.ID)
	require.NoError(t, err)

	var claims jwt.MapClaims
	tok, err := jwt.ParseWithClaims(wt.Token, &claims, func(*jwt.Token) (any, error) {
		return &r.SigningKey().PublicKey, nil
	})
	require.NoError(t, err)
	assert.Equal(t, "RS256", tok.Header["alg"])
	assert.Equal(t, r.KeyID(), tok.Header["kid"])
	assert.Equal(t, "https://issuer.test", claims["iss"])
	assert.Equal(t, "agent:"+a.ID, claims["sub"])
	assert.ElementsMatch(t, []any{"lelu", "mcp"}, claims["aud"])
	assert.NotEmpty(t, claims["jti"])
	assert.Equal(t, "s1", claims["scope"])
	assert.Equal(t, a.ID, claims["lelu_agent_id"])
	assert.Equal(t, "acme", claims["lelu_tenant_id"])
	assert.Equal(t, "bot", claims["lelu_agent_name"])
	assert.Equal(t, "assistant", claims["lelu_agent_type"])
}

func TestTokensHaveUniqueIDs(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	a, err := r.Register(ctx, RegisterRequest{Name: "bot"})
	require.NoError(t, err)
	t1, err := r.IssueToken(ctx, a.ID)
	require.NoError(t, err)
	t2, err := r.IssueToken(ctx, a.ID)
	require.NoError(t, err)
	assert.NotEqual(t, t1.Token, t2.Token)
}

func TestVerifyTokenWithNoScopes(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	a, err := r.Register(ctx, RegisterRequest{Name: "bot"})
	require.NoError(t, err)
	wt, err := r.IssueToken(ctx, a.ID)
	require.NoError(t, err)
	v, err := r.VerifyToken(ctx, wt.Token)
	require.NoError(t, err)
	assert.Empty(t, v.Scopes)
	assert.Empty(t, v.PolicyScope)
}

func TestIssueTokenRefusesInactiveOrUnknownAgents(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)

	_, err := r.IssueToken(ctx, "no-such-agent")
	require.Error(t, err)

	for _, st := range []AgentStatus{AgentStatusSuspended, AgentStatusRevoked} {
		a, err := r.Register(ctx, RegisterRequest{Name: "bot"})
		require.NoError(t, err)
		require.NoError(t, r.SetStatus(ctx, a.ID, st))
		_, err = r.IssueToken(ctx, a.ID)
		require.Error(t, err, string(st))
	}
}

// A token issued while the agent was active stops verifying once the agent is
// suspended or revoked, before it expires.
func TestVerifyTokenRejectsAfterStatusChange(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	for _, st := range []AgentStatus{AgentStatusSuspended, AgentStatusRevoked} {
		a, err := r.Register(ctx, RegisterRequest{Name: "bot"})
		require.NoError(t, err)
		wt, err := r.IssueToken(ctx, a.ID)
		require.NoError(t, err)
		_, err = r.VerifyToken(ctx, wt.Token)
		require.NoError(t, err)

		require.NoError(t, r.SetStatus(ctx, a.ID, st))
		_, err = r.VerifyToken(ctx, wt.Token)
		require.Error(t, err, string(st))

		// Reactivation restores it: the check reads current status.
		require.NoError(t, r.SetStatus(ctx, a.ID, AgentStatusActive))
		_, err = r.VerifyToken(ctx, wt.Token)
		require.NoError(t, err)
	}
}

func TestVerifyTokenRejectsWrongKey(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	_, other := keys(t)
	r := newRegistry(t, db, nil)
	imposter := newRegistry(t, db, func(c *Config) { c.SigningKey = other })

	a, err := r.Register(ctx, RegisterRequest{Name: "bot"})
	require.NoError(t, err)
	wt, err := imposter.IssueToken(ctx, a.ID)
	require.NoError(t, err)

	_, err = r.VerifyToken(ctx, wt.Token)
	require.Error(t, err)

	// Same claims, re-signed with another key under this registry's kid.
	_, err = r.VerifyToken(ctx, signWith(t, other, r.KeyID(), validClaims(r, a.ID)))
	require.Error(t, err)
}

func TestVerifyTokenRejectsWrongIssuer(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	r := newRegistry(t, db, nil)
	elsewhere := newRegistry(t, db, func(c *Config) { c.Issuer = "https://elsewhere.test" })

	a, err := r.Register(ctx, RegisterRequest{Name: "bot"})
	require.NoError(t, err)
	wt, err := elsewhere.IssueToken(ctx, a.ID)
	require.NoError(t, err)

	_, err = r.VerifyToken(ctx, wt.Token)
	require.Error(t, err)
}

func TestVerifyTokenRejectsBadClaims(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	a, err := r.Register(ctx, RegisterRequest{Name: "bot"})
	require.NoError(t, err)

	// The baseline token verifies, so each case below fails on its own change.
	_, err = r.VerifyToken(ctx, signWith(t, r.SigningKey(), r.KeyID(), validClaims(r, a.ID)))
	require.NoError(t, err)

	cases := map[string]func(jwt.MapClaims){
		"wrong audience":   func(c jwt.MapClaims) { c["aud"] = []string{"mcp"} },
		"no audience":      func(c jwt.MapClaims) { delete(c, "aud") },
		"no issuer":        func(c jwt.MapClaims) { delete(c, "iss") },
		"expired":          func(c jwt.MapClaims) { c["exp"] = jwt.NewNumericDate(time.Now().Add(-time.Minute)) },
		"not yet valid":    func(c jwt.MapClaims) { c["nbf"] = jwt.NewNumericDate(time.Now().Add(time.Hour)) },
		"no agent id":      func(c jwt.MapClaims) { delete(c, "lelu_agent_id") },
		"unknown agent id": func(c jwt.MapClaims) { c["lelu_agent_id"] = "no-such-agent" },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			c := validClaims(r, a.ID)
			mut(c)
			_, err := r.VerifyToken(ctx, signWith(t, r.SigningKey(), r.KeyID(), c))
			require.Error(t, err)
		})
	}
}

func TestVerifyTokenRejectsNonRSAAlgorithms(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	a, err := r.Register(ctx, RegisterRequest{Name: "bot"})
	require.NoError(t, err)

	// HS256 keyed with the public modulus: the classic RS/HS confusion.
	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, validClaims(r, a.ID))
	hsTok, err := hs.SignedString(r.SigningKey().PublicKey.N.Bytes())
	require.NoError(t, err)
	_, err = r.VerifyToken(ctx, hsTok)
	require.Error(t, err)

	none := jwt.NewWithClaims(jwt.SigningMethodNone, validClaims(r, a.ID))
	noneTok, err := none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)
	_, err = r.VerifyToken(ctx, noneTok)
	require.Error(t, err)
}

func TestVerifyTokenRejectsGarbage(t *testing.T) {
	r := newRegistry(t, openDB(t), nil)
	for _, raw := range []string{"", "not-a-jwt", "a.b.c"} {
		_, err := r.VerifyToken(context.Background(), raw)
		require.Error(t, err, raw)
	}
}

func TestVerifyTokenRejectsTamperedPayload(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	a, err := r.Register(ctx, RegisterRequest{TenantID: "acme", Name: "bot"})
	require.NoError(t, err)
	wt, err := r.IssueToken(ctx, a.ID)
	require.NoError(t, err)

	parts := strings.Split(wt.Token, ".")
	require.Len(t, parts, 3)
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	tampered := strings.Replace(string(payload), `"acme"`, `"evil"`, 1)
	require.NotEqual(t, string(payload), tampered)
	parts[1] = base64.RawURLEncoding.EncodeToString([]byte(tampered))

	_, err = r.VerifyToken(ctx, strings.Join(parts, "."))
	require.Error(t, err)
}

func TestJWKSPublishesTheSigningKey(t *testing.T) {
	r := newRegistry(t, openDB(t), nil)
	jwks := r.JWKSResponse()
	ks, ok := jwks["keys"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, ks, 1)
	k := ks[0]
	assert.Equal(t, "RSA", k["kty"])
	assert.Equal(t, "sig", k["use"])
	assert.Equal(t, "RS256", k["alg"])
	assert.Equal(t, r.KeyID(), k["kid"])

	nb, err := base64.RawURLEncoding.DecodeString(k["n"].(string))
	require.NoError(t, err)
	eb, err := base64.RawURLEncoding.DecodeString(k["e"].(string))
	require.NoError(t, err)
	pub := &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: int(new(big.Int).SetBytes(eb).Int64())}
	assert.True(t, pub.Equal(&r.SigningKey().PublicKey))

	// A token the registry issues verifies against the published key alone.
	ctx := context.Background()
	a, err := r.Register(ctx, RegisterRequest{Name: "bot"})
	require.NoError(t, err)
	wt, err := r.IssueToken(ctx, a.ID)
	require.NoError(t, err)
	_, err = jwt.Parse(wt.Token, func(*jwt.Token) (any, error) { return pub, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(r.Issuer()), jwt.WithAudience("lelu"))
	require.NoError(t, err)
}

func TestEncodeExponent(t *testing.T) {
	assert.Equal(t, []byte{0x01, 0x00, 0x01}, encodeExponent(65537))
	assert.Equal(t, []byte{0x03}, encodeExponent(3))
	assert.Equal(t, []byte{0x00}, encodeExponent(0))
}

func TestMetadataDocumentsUseTheIssuer(t *testing.T) {
	r := newRegistry(t, openDB(t), nil)
	iss := "https://issuer.test"

	d := r.OIDCDiscovery()
	assert.Equal(t, iss, d["issuer"])
	assert.Equal(t, iss+"/.well-known/jwks.json", d["jwks_uri"])
	assert.Equal(t, iss+"/oauth/token", d["token_endpoint"])
	assert.Equal(t, []string{"RS256"}, d["id_token_signing_alg_values_supported"])

	m := r.MCPAuthServerMetadata()
	assert.Equal(t, iss, m["issuer"])
	assert.Equal(t, iss+"/oauth/authorize", m["authorization_endpoint"])
	assert.Equal(t, []string{"S256"}, m["code_challenge_methods_supported"])

	p := r.MCPProtectedResourceMetadata()
	assert.Equal(t, iss, p["resource"])
	assert.Equal(t, []string{iss}, p["authorization_servers"])
}
