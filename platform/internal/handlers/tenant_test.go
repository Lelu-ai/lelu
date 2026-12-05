package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	auditstore "github.com/lelu/platform/internal/audit"
	"github.com/lelu/platform/internal/policy"
)

const testTrace = "6f1c2a8e-0000-4000-8000-000000000001"

// tenantOf runs a request through authRole and returns the status and the
// tenant the handler saw.
func tenantOf(h *Handler, min string, mutate func(*http.Request)) (int, string) {
	var tenant string
	next := func(w http.ResponseWriter, r *http.Request) {
		tenant = TenantFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/audit", nil)
	mutate(req)
	rec := httptest.NewRecorder()
	h.authRole(min, next)(rec, req)
	return rec.Code, tenant
}

func bearer(tok string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

func with(fs ...func(*http.Request)) func(*http.Request) {
	return func(r *http.Request) {
		for _, f := range fs {
			f(r)
		}
	}
}

func header(k, v string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set(k, v) }
}

// ─── P-H1: tenant comes from the identity, not the header ────────────────────

func TestTenant_APIKeyMayChooseTenant(t *testing.T) {
	h := New(nil, nil, "the-api-key", nil, nil, "")
	if code, tenant := tenantOf(h, RoleAdmin, bearer("the-api-key")); code != 200 || tenant != "default" {
		t.Fatalf("api key, no header: got %d %q", code, tenant)
	}
	if code, tenant := tenantOf(h, RoleAdmin, with(bearer("the-api-key"), header("X-Tenant-ID", "acme"))); code != 200 || tenant != "acme" {
		t.Fatalf("api key with X-Tenant-ID: got %d %q", code, tenant)
	}
}

func TestTenant_OIDCIgnoresHeaderAndRefusesMismatch(t *testing.T) {
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, roles)
	tok := f.sign(t, f.claims(nil))
	if code, tenant := tenantOf(h, RoleMember, bearer(tok)); code != 200 || tenant != DefaultSSOTenant {
		t.Fatalf("oidc: want 200 %q, got %d %q", DefaultSSOTenant, code, tenant)
	}
	if code, _ := tenantOf(h, RoleMember, with(bearer(tok), header("X-Tenant-ID", "victim"))); code != http.StatusForbidden {
		t.Fatalf("oidc caller naming another tenant: want 403, got %d", code)
	}
	if code, tenant := tenantOf(h, RoleMember, with(bearer(tok), header("X-Tenant-ID", DefaultSSOTenant))); code != 200 || tenant != DefaultSSOTenant {
		t.Fatalf("oidc caller naming its own tenant: got %d %q", code, tenant)
	}
}

func TestTenant_OIDCFixedTenant(t *testing.T) {
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, map[string]string{"LELU_SSO_TENANT": "acme"})
	if code, tenant := tenantOf(h, RoleMember, bearer(f.sign(t, f.claims(nil)))); code != 200 || tenant != "acme" {
		t.Fatalf("want 200 acme, got %d %q", code, tenant)
	}
}

func TestTenant_OIDCTenantClaim(t *testing.T) {
	f := newFakeIssuer(t)
	h := newAuthHandler(t, f, map[string]string{"LELU_SSO_TENANT_CLAIM": "org_id"})
	tok := f.sign(t, f.claims(map[string]any{"org_id": "acme"}))
	if code, tenant := tenantOf(h, RoleMember, bearer(tok)); code != 200 || tenant != "acme" {
		t.Fatalf("tenant claim: want 200 acme, got %d %q", code, tenant)
	}
	if code, _ := tenantOf(h, RoleMember, with(bearer(tok), header("X-Tenant-ID", "globex"))); code != http.StatusForbidden {
		t.Fatalf("header naming another tenant: want 403, got %d", code)
	}
	// A token without the configured claim is refused, not put in "default".
	if code, _ := tenantOf(h, RoleMember, bearer(f.sign(t, f.claims(nil)))); code != http.StatusForbidden {
		t.Fatalf("missing tenant claim: want 403, got %d", code)
	}
}

// ─── P-H2: the trusted header needs proof it came from the proxy ─────────────

func trustedEnv(extra map[string]string) func(string) string {
	m := map[string]string{"SSO_TRUSTED_HEADER": "X-Forwarded-Email"}
	for k, v := range extra {
		m[k] = v
	}
	return env(m)
}

func TestTrustedProxyFromEnv_FailsClosed(t *testing.T) {
	if tp, err := TrustedProxyFromEnv(env(nil)); tp != nil || err != nil {
		t.Fatalf("unset: want nil, nil; got %v %v", tp, err)
	}
	for name, vars := range map[string]map[string]string{
		"no secret or cidrs": nil,
		"short secret":       {"SSO_TRUSTED_PROXY_SECRET": "short"},
		"bad cidr":           {"SSO_TRUSTED_PROXY_CIDRS": "10.0.0.0/99"},
		"bad ip":             {"SSO_TRUSTED_PROXY_CIDRS": "proxy.internal"},
	} {
		if _, err := TrustedProxyFromEnv(trustedEnv(vars)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := TrustedProxyFromEnv(env(map[string]string{"SSO_TRUSTED_HEADER": "Authorization", "SSO_TRUSTED_PROXY_SECRET": strings.Repeat("s", 32)})); err == nil {
		t.Error("Authorization as the trusted header: want an error")
	}
}

func TestTrustedHeader_RequiresSecret(t *testing.T) {
	secret := strings.Repeat("s", 32)
	tp, err := TrustedProxyFromEnv(trustedEnv(map[string]string{"SSO_TRUSTED_PROXY_SECRET": secret, "SSO_TRUSTED_EMAIL_DOMAIN": "acme.example"}))
	if err != nil {
		t.Fatal(err)
	}
	h := New(nil, nil, "the-api-key", nil, tp, "")
	email := header("X-Forwarded-Email", "ada@acme.example")

	// The audit's exploit: the header plus any Authorization value.
	if code, _ := tenantOf(h, RoleAdmin, with(email, bearer("anything"))); code != http.StatusUnauthorized {
		t.Fatalf("header + junk Authorization: want 401, got %d", code)
	}
	if code, _ := tenantOf(h, RoleAdmin, with(email, header(TrustedProxySecretHeader, "wrong-secret-wrong-secret"))); code != http.StatusUnauthorized {
		t.Fatalf("wrong secret: want 401, got %d", code)
	}
	if code, tenant := tenantOf(h, RoleAdmin, with(email, header(TrustedProxySecretHeader, secret))); code != 200 || tenant != DefaultSSOTenant {
		t.Fatalf("right secret: want 200 %q, got %d %q", DefaultSSOTenant, code, tenant)
	}
	if code, _ := tenantOf(h, RoleAdmin, with(email, header(TrustedProxySecretHeader, secret), header("X-Tenant-ID", "victim"))); code != http.StatusForbidden {
		t.Fatalf("trusted caller naming another tenant: want 403, got %d", code)
	}
	if code, _ := tenantOf(h, RoleAdmin, with(header("X-Forwarded-Email", "eve@evil.example"), header(TrustedProxySecretHeader, secret))); code != http.StatusForbidden {
		t.Fatalf("other domain: want 403, got %d", code)
	}
	// The API key still works alongside the trusted header.
	if code, _ := tenantOf(h, RoleAdmin, bearer("the-api-key")); code != 200 {
		t.Fatalf("api key: want 200, got %d", code)
	}
}

func TestTrustedHeader_CIDRs(t *testing.T) {
	tp, err := TrustedProxyFromEnv(trustedEnv(map[string]string{"SSO_TRUSTED_PROXY_CIDRS": "10.1.0.0/16, 192.0.2.7"}))
	if err != nil {
		t.Fatal(err)
	}
	h := New(nil, nil, "the-api-key", nil, tp, "")
	email := header("X-Forwarded-Email", "ada@acme.example")
	from := func(addr string) func(*http.Request) { return func(r *http.Request) { r.RemoteAddr = addr } }

	if code, _ := tenantOf(h, RoleAdmin, with(email, from("10.1.2.3:5555"))); code != 200 {
		t.Fatalf("peer in CIDR: want 200, got %d", code)
	}
	if code, _ := tenantOf(h, RoleAdmin, with(email, from("192.0.2.7:5555"))); code != 200 {
		t.Fatalf("peer is the listed IP: want 200, got %d", code)
	}
	if code, _ := tenantOf(h, RoleAdmin, with(email, from("203.0.113.9:5555"), header("X-Forwarded-For", "10.1.2.3"))); code != http.StatusUnauthorized {
		t.Fatalf("outside peer with spoofed X-Forwarded-For: want 401, got %d", code)
	}
}

// ─── P-C2 and generic errors, through the real routes ────────────────────────

func newDBHandler(t *testing.T) (*Handler, sqlmock.Sqlmock, *http.ServeMux) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	h := New(policy.New(db, "k"), auditstore.New(db), "the-api-key", nil, nil, "")
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return h, mock, mux
}

func serve(mux *http.ServeMux, method, path, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	mutate(req)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestGetTrace_ScopedToCallerTenant(t *testing.T) {
	_, mock, mux := newDBHandler(t)
	mock.ExpectQuery(`WHERE tenant_id = \$1 AND trace_id = \$2`).
		WithArgs("acme", testTrace, int64(500), int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "trace_id", "timestamp", "actor", "action", "resource",
			"confidence_score", "decision", "reason", "downgraded_scope", "latency_ms", "engine_version", "policy_version", "created_at"}))

	rec := serve(mux, http.MethodGet, "/api/v1/audit/trace/"+testTrace, "", with(bearer("the-api-key"), header("X-Tenant-ID", "acme")))
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d %s", rec.Code, rec.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	rec = serve(mux, http.MethodGet, "/api/v1/audit/trace/not-a-uuid", "", bearer("the-api-key"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-UUID trace: want 400, got %d", rec.Code)
	}
}

func errorBody(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var b map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("body %q: %v", rec.Body, err)
	}
	return b["error"]
}

func TestDBErrorsAreNotLeaked(t *testing.T) {
	_, mock, mux := newDBHandler(t)
	leak := errors.New(`pq: relation "secret_internal_table" does not exist (host=db.internal)`)
	mock.ExpectQuery("FROM policies").WillReturnError(leak)
	mock.ExpectQuery("FROM policies").WillReturnError(leak)
	mock.ExpectQuery("FROM audit_events").WillReturnError(leak)
	mock.ExpectQuery("INSERT INTO policies").WillReturnError(leak)
	mock.ExpectExec("DELETE FROM policies").WillReturnError(leak)
	mock.ExpectQuery("FROM audit_events").WillReturnError(leak)
	mock.ExpectQuery("INSERT INTO audit_events").WillReturnError(leak)

	key := bearer("the-api-key")
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/policies", ""},
		{http.MethodGet, "/api/v1/policies/p1", ""},
		{http.MethodGet, "/api/v1/audit", ""},
		{http.MethodPut, "/api/v1/policies/p1", `{"content":"x"}`},
		{http.MethodDelete, "/api/v1/policies/p1", ""},
		{http.MethodGet, "/api/v1/compliance/export", ""},
		{http.MethodPost, "/api/v1/audit/ingest", `{"trace_id":"` + testTrace + `","actor":"a","action":"b","decision":"allowed"}`},
	} {
		rec := serve(mux, c.method, c.path, c.body, key)
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("%s %s: want 500, got %d", c.method, c.path, rec.Code)
		}
		if msg := errorBody(t, rec); msg != "internal error" {
			t.Errorf("%s %s: leaked %q", c.method, c.path, msg)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyNotFoundIs404(t *testing.T) {
	_, mock, mux := newDBHandler(t)
	mock.ExpectQuery("FROM policies").WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("DELETE FROM policies").WillReturnResult(sqlmock.NewResult(0, 0))
	key := bearer("the-api-key")
	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		rec := serve(mux, m, "/api/v1/policies/missing", "", key)
		if rec.Code != http.StatusNotFound || errorBody(t, rec) != "policy not found" {
			t.Errorf("%s: want 404 policy not found, got %d %s", m, rec.Code, rec.Body)
		}
	}
}

func TestIngest_SSOCallerCannotWriteAnotherTenant(t *testing.T) {
	f := newFakeIssuer(t)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mapping, _ := SSOMappingFromEnv(env(nil))
	auth, err := NewOIDCAuth(t.Context(), f.srv.URL, "lelu-platform", mapping, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	h := New(policy.New(db, "k"), auditstore.New(db), "the-api-key", auth, nil, "")
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	tok := bearer(f.sign(t, f.claims(nil)))

	body := `{"tenant_id":"victim","trace_id":"` + testTrace + `","actor":"a","action":"b","decision":"allowed"}`
	if rec := serve(mux, http.MethodPost, "/api/v1/audit/ingest", body, tok); rec.Code != http.StatusForbidden {
		t.Fatalf("oidc ingest into another tenant: want 403, got %d", rec.Code)
	}

	mock.ExpectQuery("INSERT INTO audit_events").
		WithArgs(DefaultSSOTenant, testTrace, sqlmock.AnyArg(), "a", "b", sqlmock.AnyArg(), sqlmock.AnyArg(),
			"allowed", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7)))
	body = `{"trace_id":"` + testTrace + `","actor":"a","action":"b","decision":"allowed"}`
	if rec := serve(mux, http.MethodPost, "/api/v1/audit/ingest", body, tok); rec.Code != http.StatusCreated {
		t.Fatalf("oidc ingest into own tenant: want 201, got %d %s", rec.Code, rec.Body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
