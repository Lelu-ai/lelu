package identity

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyTokenRejectsAlgorithmConfusion(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)
	a, err := r.Register(ctx, RegisterRequest{TenantID: "acme", Name: "bot", Scopes: []string{"read:x"}})
	require.NoError(t, err)

	pub := &r.SigningKey().PublicKey
	pkixDER, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	pkixPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkixDER})
	pkcs1DER := x509.MarshalPKCS1PublicKey(pub)
	pkcs1PEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: pkcs1DER})

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	signHMAC := func(t *testing.T, method jwt.SigningMethod, secret []byte) string {
		t.Helper()
		tok := jwt.NewWithClaims(method, validClaims(r, a.ID))
		tok.Header["kid"] = r.KeyID()
		s, err := tok.SignedString(secret)
		require.NoError(t, err)
		return s
	}

	craftUnsigned := func(t *testing.T, alg string) string {
		t.Helper()
		hdr, err := json.Marshal(map[string]any{"alg": alg, "typ": "JWT", "kid": r.KeyID()})
		require.NoError(t, err)
		pay, err := json.Marshal(validClaims(r, a.ID))
		require.NoError(t, err)
		return base64.RawURLEncoding.EncodeToString(hdr) + "." +
			base64.RawURLEncoding.EncodeToString(pay) + "."
	}

	esTok, err := jwt.NewWithClaims(jwt.SigningMethodES256, validClaims(r, a.ID)).SignedString(ecKey)
	require.NoError(t, err)

	cases := []struct {
		name  string
		token string
	}{
		{"HS256 signed with PKIX DER public key", signHMAC(t, jwt.SigningMethodHS256, pkixDER)},
		{"HS256 signed with PKIX PEM public key", signHMAC(t, jwt.SigningMethodHS256, pkixPEM)},
		{"HS256 signed with PKCS1 DER public key", signHMAC(t, jwt.SigningMethodHS256, pkcs1DER)},
		{"HS256 signed with PKCS1 PEM public key", signHMAC(t, jwt.SigningMethodHS256, pkcs1PEM)},
		{"HS256 signed with arbitrary HMAC secret", signHMAC(t, jwt.SigningMethodHS256, []byte("arbitrary-hmac-secret"))},
		{"HS384 signed with PKIX PEM public key", signHMAC(t, jwt.SigningMethodHS384, pkixPEM)},
		{"HS512 signed with PKIX PEM public key", signHMAC(t, jwt.SigningMethodHS512, pkixPEM)},
		{"ES256 signed with ECDSA key", esTok},
		{"alg none unsigned raw token", craftUnsigned(t, "none")},
		{"alg None mixed-case unsigned raw token", craftUnsigned(t, "None")},
		{"alg NONE uppercase unsigned raw token", craftUnsigned(t, "NONE")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := r.VerifyToken(ctx, tc.token)
			require.Error(t, err)
			assert.Nil(t, v)
		})
	}
}

func TestVerifyTokenRejectsMalformedAndTamperedTokens(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)

	a1, err := r.Register(ctx, RegisterRequest{TenantID: "acme", Name: "bot-1", Scopes: []string{"read:x"}})
	require.NoError(t, err)
	a2, err := r.Register(ctx, RegisterRequest{TenantID: "acme", Name: "bot-2", Scopes: []string{"read:x", "write:y"}})
	require.NoError(t, err)

	wt, err := r.IssueToken(ctx, a1.ID)
	require.NoError(t, err)

	// Confirm baseline token verifies before mutating it.
	_, err = r.VerifyToken(ctx, wt.Token)
	require.NoError(t, err)

	parts := strings.Split(wt.Token, ".")
	require.Len(t, parts, 3)

	reencodeHeader := func(t *testing.T, hdr map[string]any) string {
		t.Helper()
		b, err := json.Marshal(hdr)
		require.NoError(t, err)
		return base64.RawURLEncoding.EncodeToString(b)
	}

	rawPayload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)

	reencodePayload := func(t *testing.T, mut func(map[string]any)) string {
		t.Helper()
		var m map[string]any
		require.NoError(t, json.Unmarshal(rawPayload, &m))
		mut(m)
		b, err := json.Marshal(m)
		require.NoError(t, err)
		return base64.RawURLEncoding.EncodeToString(b)
	}

	cases := []struct {
		name  string
		token string
	}{
		{"missing signature segment", parts[0] + "." + parts[1]},
		{"extra segment", wt.Token + ".extra"},
		{"invalid base64 header", "!!!." + parts[1] + "." + parts[2]},
		{"invalid base64 payload", parts[0] + ".!!!." + parts[2]},
		{"invalid base64 signature", parts[0] + "." + parts[1] + ".!!!"},
		{"non-json header", base64.RawURLEncoding.EncodeToString([]byte("not-json")) + "." + parts[1] + "." + parts[2]},
		{"empty json header", base64.RawURLEncoding.EncodeToString([]byte("{}")) + "." + parts[1] + "." + parts[2]},
		{"stripped signature", parts[0] + "." + parts[1] + "."},
		{"header alg downgraded to HS256", reencodeHeader(t, map[string]any{"alg": "HS256", "typ": "JWT", "kid": r.KeyID()}) + "." + parts[1] + "." + parts[2]},
		{"header alg downgraded to none with empty sig", reencodeHeader(t, map[string]any{"alg": "none", "typ": "JWT", "kid": r.KeyID()}) + "." + parts[1] + "."},
		{"header kid altered", reencodeHeader(t, map[string]any{"alg": "RS256", "typ": "JWT", "kid": "other-kid"}) + "." + parts[1] + "." + parts[2]},
		{"payload agent id swapped to another active agent", parts[0] + "." + reencodePayload(t, func(m map[string]any) { m["lelu_agent_id"] = a2.ID }) + "." + parts[2]},
		{"payload scope escalated", parts[0] + "." + reencodePayload(t, func(m map[string]any) { m["scope"] = "read:x admin:*" }) + "." + parts[2]},
		{"payload exp extended", parts[0] + "." + reencodePayload(t, func(m map[string]any) { m["exp"] = time.Now().Add(24 * time.Hour).Unix() }) + "." + parts[2]},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := r.VerifyToken(ctx, tc.token)
			require.Error(t, err)
			assert.Nil(t, v)
		})
	}
}

func TestVerifyTokenRevocationPersistsAcrossRegistryInstances(t *testing.T) {
	ctx := context.Background()
	key, _ := keys(t)

	for _, status := range []AgentStatus{AgentStatusRevoked, AgentStatusSuspended} {
		t.Run(string(status), func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "identity-persist.db")

			db1, err := sql.Open("sqlite3", dbPath)
			require.NoError(t, err)
			defer db1.Close()

			r1, err := New(Config{DB: db1, SigningKey: key, Issuer: "https://issuer.test"})
			require.NoError(t, err)

			a, err := r1.Register(ctx, RegisterRequest{TenantID: "acme", Name: "bot", Scopes: []string{"read:x"}})
			require.NoError(t, err)

			wt, err := r1.IssueToken(ctx, a.ID)
			require.NoError(t, err)

			v, err := r1.VerifyToken(ctx, wt.Token)
			require.NoError(t, err)
			assert.Equal(t, a.ID, v.AgentID)

			require.NoError(t, r1.SetStatus(ctx, a.ID, status))

			// Rejected immediately on the original Registry instance.
			v, err = r1.VerifyToken(ctx, wt.Token)
			require.Error(t, err)
			assert.Nil(t, v)

			// Re-open the same SQLite database in a fresh Registry instance with
			// the same signing key: status must persist and token remain rejected.
			db2, err := sql.Open("sqlite3", dbPath)
			require.NoError(t, err)
			defer db2.Close()

			r2, err := New(Config{DB: db2, SigningKey: key, Issuer: "https://issuer.test"})
			require.NoError(t, err)

			v, err = r2.VerifyToken(ctx, wt.Token)
			require.Error(t, err)
			assert.Nil(t, v)

			// Minting a new token on the fresh instance is also blocked.
			_, err = r2.IssueToken(ctx, a.ID)
			require.Error(t, err)
		})
	}
}

func TestVerifyTokenRevocationInvalidatesAllPreviouslyIssuedTokens(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)

	a, err := r.Register(ctx, RegisterRequest{Name: "bot", Scopes: []string{"read:x"}})
	require.NoError(t, err)

	tokens := make([]string, 3)
	for i := range tokens {
		wt, err := r.IssueToken(ctx, a.ID)
		require.NoError(t, err)
		tokens[i] = wt.Token
		_, err = r.VerifyToken(ctx, wt.Token)
		require.NoError(t, err)
	}

	require.NoError(t, r.SetStatus(ctx, a.ID, AgentStatusRevoked))

	for i, raw := range tokens {
		v, err := r.VerifyToken(ctx, raw)
		require.Error(t, err, "token %d should be rejected after revocation", i)
		assert.Nil(t, v)
	}
}

func TestVerifyTokenRejectsDeletedAgentAndExpiredIssuedToken(t *testing.T) {
	ctx := context.Background()

	t.Run("agent deleted after issuance", func(t *testing.T) {
		db := openDB(t)
		r := newRegistry(t, db, nil)

		a, err := r.Register(ctx, RegisterRequest{Name: "ephemeral-bot"})
		require.NoError(t, err)
		wt, err := r.IssueToken(ctx, a.ID)
		require.NoError(t, err)

		_, err = r.VerifyToken(ctx, wt.Token)
		require.NoError(t, err)

		_, err = db.ExecContext(ctx, `DELETE FROM registered_agents WHERE id = ?`, a.ID)
		require.NoError(t, err)

		v, err := r.VerifyToken(ctx, wt.Token)
		require.Error(t, err)
		assert.Nil(t, v)
	})

	t.Run("expired token issued with negative TTL", func(t *testing.T) {
		r := newRegistry(t, openDB(t), func(c *Config) { c.TokenTTL = -time.Minute })
		a, err := r.Register(ctx, RegisterRequest{Name: "expired-bot"})
		require.NoError(t, err)

		wt, err := r.IssueToken(ctx, a.ID)
		require.NoError(t, err)

		v, err := r.VerifyToken(ctx, wt.Token)
		require.Error(t, err)
		assert.Nil(t, v)
	})
}

func TestVerifyTokenUsesAuthoritativeRegistryTenantAndPolicyScope(t *testing.T) {
	ctx := context.Background()
	r := newRegistry(t, openDB(t), nil)

	a, err := r.Register(ctx, RegisterRequest{
		TenantID: "tenant-real",
		Name:     "bot",
		Scopes:   []string{"read:x"},
		Metadata: map[string]any{"policy_scope": "finance"},
	})
	require.NoError(t, err)

	claims := validClaims(r, a.ID)
	claims["lelu_tenant_id"] = "tenant-spoofed"
	claims["policy_scope"] = "admin"
	tok := signWith(t, r.SigningKey(), r.KeyID(), claims)

	v, err := r.VerifyToken(ctx, tok)
	require.NoError(t, err)
	assert.Equal(t, a.ID, v.AgentID)
	assert.Equal(t, "tenant-real", v.TenantID)
	assert.Equal(t, "finance", v.PolicyScope)
}
