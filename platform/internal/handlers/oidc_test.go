package handlers

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeIssuer is an in-process OpenID provider: discovery and JWKS over
// httptest, tokens signed with a key generated per test run.
type fakeIssuer struct {
	srv *httptest.Server
	key *rsa.PrivateKey
}

func newFakeIssuer(t *testing.T) *fakeIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIssuer{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.srv.URL,
			"authorization_endpoint":                f.srv.URL + "/authorize",
			"token_endpoint":                        f.srv.URL + "/token",
			"jwks_uri":                              f.srv.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
			"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIssuer) sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	input := enc(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"}) + "." + enc(claims)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (f *fakeIssuer) claims(over map[string]any) map[string]any {
	now := time.Now().Unix()
	c := map[string]any{
		"iss": f.srv.URL, "sub": "user-123", "aud": "lelu-platform",
		"iat": now, "exp": now + 300, "email": "Ada@Acme.example", "groups": []string{"lelu-reviewers"},
	}
	for k, v := range over {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	return c
}

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func newAuthHandler(t *testing.T, f *fakeIssuer, vars map[string]string) *Handler {
	t.Helper()
	mapping, err := SSOMappingFromEnv(env(vars))
	if err != nil {
		t.Fatal(err)
	}
	skew, err := ClockSkewFromEnv(env(vars))
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewOIDCAuth(context.Background(), f.srv.URL, "lelu-platform", mapping, skew)
	if err != nil {
		t.Fatal(err)
	}
	return New(nil, nil, "the-api-key", auth, "", "", "")
}

// call runs a request through authRole(min) and returns the status and the
// identity the handler saw.
func call(h *Handler, min, token string) (int, *Identity) {
	var seen *Identity
	next := func(w http.ResponseWriter, r *http.Request) {
		seen = IdentityFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/policies", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.authRole(min, next)(rec, req)
	return rec.Code, seen
}

var roles = map[string]string{"LELU_SSO_GROUP_ROLES": "lelu-admins:admin,lelu-reviewers:reviewer"}

func TestOIDC_SuccessMapsIdentity(t *testing.T) {
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, roles)
	code, id := call(h, RoleMember, f.sign(t, f.claims(nil)))
	if code != http.StatusOK || id == nil {
		t.Fatalf("status %d, identity %v", code, id)
	}
	if id.Issuer != f.srv.URL || id.Subject != "user-123" || id.Email != "ada@acme.example" || id.Role != RoleReviewer {
		t.Fatalf("unexpected identity %+v", id)
	}
}

func TestOIDC_WrongAudience(t *testing.T) {
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, roles)
	if code, _ := call(h, RoleMember, f.sign(t, f.claims(map[string]any{"aud": "someone-else"}))); code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", code)
	}
}

func TestOIDC_ExpiredAndSkew(t *testing.T) {
	f := newFakeIssuer(t)
	now := time.Now().Unix()
	h := newAuthHandler(t, f, roles) // default skew 60s
	if code, _ := call(h, RoleMember, f.sign(t, f.claims(map[string]any{"exp": now - 300}))); code != http.StatusUnauthorized {
		t.Fatalf("expired token: want 401, got %d", code)
	}
	if code, _ := call(h, RoleMember, f.sign(t, f.claims(map[string]any{"exp": now - 20}))); code != http.StatusOK {
		t.Fatalf("token within skew: want 200, got %d", code)
	}
	strict := newAuthHandler(t, f, map[string]string{"LELU_SSO_GROUP_ROLES": roles["LELU_SSO_GROUP_ROLES"], "LELU_SSO_CLOCK_SKEW_SECONDS": "0"})
	if code, _ := call(strict, RoleMember, f.sign(t, f.claims(map[string]any{"exp": now - 20}))); code != http.StatusUnauthorized {
		t.Fatalf("skew 0: want 401, got %d", code)
	}
}

func TestOIDC_BadSignatureAndIssuer(t *testing.T) {
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, roles)
	tok := f.sign(t, f.claims(nil))
	tampered := tok[:strings.LastIndex(tok, ".")] + ".AAAA"
	if code, _ := call(h, RoleMember, tampered); code != http.StatusUnauthorized {
		t.Fatalf("bad signature: want 401, got %d", code)
	}
	if code, _ := call(h, RoleMember, f.sign(t, f.claims(map[string]any{"iss": "https://evil.example"}))); code != http.StatusUnauthorized {
		t.Fatalf("wrong issuer: want 401, got %d", code)
	}
}

func TestOIDC_GroupRoleMapping(t *testing.T) {
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, roles)
	reviewer := f.sign(t, f.claims(nil))
	admin := f.sign(t, f.claims(map[string]any{"groups": []string{"staff", "lelu-reviewers", "lelu-admins"}}))
	member := f.sign(t, f.claims(map[string]any{"groups": []string{"staff"}}))

	if code, _ := call(h, RoleAdmin, reviewer); code != http.StatusForbidden {
		t.Fatalf("reviewer on an admin route: want 403, got %d", code)
	}
	if code, id := call(h, RoleAdmin, admin); code != http.StatusOK || id.Role != RoleAdmin {
		t.Fatalf("admin: want 200 admin, got %d %+v", code, id)
	}
	if code, id := call(h, RoleMember, member); code != http.StatusOK || id.Role != RoleMember {
		t.Fatalf("unmapped groups get the default member role: got %d %+v", code, id)
	}
	if code, _ := call(h, RoleAdmin, member); code != http.StatusForbidden {
		t.Fatalf("member on an admin route: want 403, got %d", code)
	}
}

func TestOIDC_DefaultRoleNoneRefusesUnmapped(t *testing.T) {
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, map[string]string{"LELU_SSO_GROUP_ROLES": roles["LELU_SSO_GROUP_ROLES"], "LELU_SSO_DEFAULT_ROLE": "none"})
	if code, _ := call(h, RoleMember, f.sign(t, f.claims(map[string]any{"groups": []string{"staff"}}))); code != http.StatusForbidden {
		t.Fatalf("want 403, got %d", code)
	}
	if code, _ := call(h, RoleMember, f.sign(t, f.claims(map[string]any{"groups": nil}))); code != http.StatusForbidden {
		t.Fatalf("no groups claim: want 403, got %d", code)
	}
}

func TestOIDC_AllowedDomains(t *testing.T) {
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, map[string]string{"LELU_SSO_ALLOWED_DOMAINS": "acme.example"})
	if code, _ := call(h, RoleMember, f.sign(t, f.claims(nil))); code != http.StatusOK {
		t.Fatalf("allowed domain: want 200, got %d", code)
	}
	if code, _ := call(h, RoleMember, f.sign(t, f.claims(map[string]any{"email": "eve@evil.example"}))); code != http.StatusForbidden {
		t.Fatalf("other domain: want 403, got %d", code)
	}
}

func TestOIDC_RolesOffKeepsFullAccess(t *testing.T) {
	// Without LELU_SSO_GROUP_ROLES the token keeps the full access it had
	// before role mapping existed, so existing deployments don't break.
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, nil)
	if code, id := call(h, RoleAdmin, f.sign(t, f.claims(map[string]any{"groups": nil}))); code != http.StatusOK || id.Role != RoleAdmin {
		t.Fatalf("want 200 admin, got %d %+v", code, id)
	}
}

func TestOIDC_APIKeyStillWorks(t *testing.T) {
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, roles)
	if code, id := call(h, RoleAdmin, "the-api-key"); code != http.StatusOK || id != nil {
		t.Fatalf("api key: want 200 with no OIDC identity, got %d %+v", code, id)
	}
	if code, _ := call(h, RoleMember, "not-a-token"); code != http.StatusUnauthorized {
		t.Fatalf("garbage: want 401, got %d", code)
	}
}

func TestSSOMappingFromEnv_Errors(t *testing.T) {
	for _, vars := range []map[string]string{
		{"LELU_SSO_GROUP_ROLES": "admins:owner"},
		{"LELU_SSO_GROUP_ROLES": "nocolon"},
		{"LELU_SSO_DEFAULT_ROLE": "root"},
	} {
		if _, err := SSOMappingFromEnv(env(vars)); err == nil {
			t.Fatalf("want an error for %v", vars)
		}
	}
	if _, err := ClockSkewFromEnv(env(map[string]string{"LELU_SSO_CLOCK_SKEW_SECONDS": "-1"})); err == nil {
		t.Fatal("want an error for a negative skew")
	}
	m, err := SSOMappingFromEnv(env(map[string]string{"LELU_SSO_GROUP_ROLES": "team:lelu:admin", "LELU_SSO_ALLOWED_DOMAINS": "@Acme.example, corp.example"}))
	if err != nil || m.GroupRoles["team:lelu"] != RoleAdmin || len(m.AllowedDomains) != 2 || m.AllowedDomains[0] != "acme.example" {
		t.Fatalf("parse: %v %+v", err, m)
	}
}
