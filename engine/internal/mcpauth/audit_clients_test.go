package mcpauth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

// seededClient is a row written straight into oauth_clients, the way a client
// registered before redirect URI validation would sit in an existing database.
type seededClient struct {
	id        string
	secret    string
	redirects any // []string, or a raw string for a malformed column
	revoked   bool
}

func newSeededServer(t *testing.T, clients ...seededClient) (*Server, *sql.DB, http.Handler) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "lelu.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{DB: db, SigningKey: key})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range clients {
		var redirects string
		switch v := c.redirects.(type) {
		case string:
			redirects = v
		default:
			b, _ := json.Marshal(v)
			redirects = string(b)
		}
		var revokedAt any
		if c.revoked {
			revokedAt = 1
		}
		if _, err := db.Exec(`
			INSERT INTO oauth_clients
			  (client_id, client_secret, client_name, redirect_uris, grant_types, scopes,
			   token_endpoint_auth_method, created_at, owner, revoked_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.id, c.secret, c.id, redirects, `["authorization_code"]`,
			"agent:read", "none", 0, "tester", revokedAt,
		); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	return srv, db, mux
}

func legacySeed() []seededClient {
	return []seededClient{
		{id: "good", secret: "s3cret-good", redirects: []string{"https://app.example/cb", "http://localhost:8080/cb"}},
		{id: "js", secret: "s3cret-js", redirects: []string{"javascript:alert(document.cookie)"}},
		{id: "plainhttp", secret: "s3cret-http", redirects: []string{"https://ok.example/cb", "http://evil.example/cb"}},
		{id: "wildcard", secret: "s3cret-wild", redirects: []string{"https://*.example.com/cb"}},
		{id: "fragment", secret: "s3cret-frag", redirects: []string{"https://app.example/cb#frag"}},
		{id: "malformed", secret: "s3cret-mal", redirects: `not json`},
		{id: "revoked-js", secret: "s3cret-rev", redirects: []string{"javascript:void(0)"}, revoked: true},
	}
}

func TestFindUnsafeClientsNamesLegacyClients(t *testing.T) {
	srv, _, _ := newSeededServer(t, legacySeed()...)
	unsafe, err := srv.FindUnsafeClients(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]UnsafeRedirect{}
	for _, c := range unsafe {
		got[c.ClientID] = c.Redirects
	}
	for _, id := range []string{"js", "plainhttp", "wildcard", "fragment", "malformed"} {
		if _, ok := got[id]; !ok {
			t.Errorf("client %q not reported as unsafe", id)
		}
	}
	if _, ok := got["good"]; ok {
		t.Error("client with only valid redirect URIs reported as unsafe")
	}
	if _, ok := got["revoked-js"]; ok {
		t.Error("revoked client reported; it can no longer authorize")
	}
	if r := got["plainhttp"]; len(r) != 1 || r[0].URI != "http://evil.example/cb" {
		t.Errorf("plainhttp: want only the http URI reported, got %+v", r)
	}
}

func TestAuditStoredRedirectURIsLogsWithoutSecretsAndKeepsClients(t *testing.T) {
	srv, db, _ := newSeededServer(t, legacySeed()...)
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }

	unsafe := srv.AuditStoredRedirectURIs(context.Background(), false, logf)
	if len(unsafe) != 5 {
		t.Fatalf("want 5 unsafe clients, got %d", len(unsafe))
	}
	out := strings.Join(lines, "\n")
	for _, want := range []string{
		"OAuth client js has a stored redirect_uri",
		`"javascript:alert(document.cookie)" uses a scheme that is not allowed`,
		"OAuth client wildcard", "OAuth client fragment", "OAuth client malformed",
		`"http://evil.example/cb" must use https`,
		"5 OAuth client(s)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "s3cret") {
		t.Errorf("log contains a client secret:\n%s", out)
	}
	if strings.Contains(out, "OAuth client good ") {
		t.Errorf("valid client logged:\n%s", out)
	}

	var n int
	db.QueryRow(`SELECT COUNT(*) FROM oauth_clients`).Scan(&n)
	if n != 7 {
		t.Errorf("without purge no client may be deleted; have %d rows, want 7", n)
	}
}

func TestAuditStoredRedirectURIsPurge(t *testing.T) {
	srv, db, _ := newSeededServer(t, legacySeed()...)
	if _, err := db.Exec(`INSERT INTO oauth_tokens (token_id, client_id, access_token, refresh_token, created_at)
		VALUES ('t1', 'js', 'at-js', 'rt-js', 0), ('t2', 'good', 'at-good', 'rt-good', 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO oauth_codes (code, client_id, expires_at, created_at) VALUES ('c1', 'js', 9999999999, 0)`); err != nil {
		t.Fatal(err)
	}

	var lines []string
	srv.AuditStoredRedirectURIs(context.Background(), true, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })

	rows, err := db.Query(`SELECT client_id FROM oauth_clients ORDER BY client_id`)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		left = append(left, id)
	}
	rows.Close()
	if got := strings.Join(left, ","); got != "good,revoked-js" {
		t.Errorf("after purge want good,revoked-js left, got %s", got)
	}
	var revoked sql.NullInt64
	db.QueryRow(`SELECT revoked_at FROM oauth_tokens WHERE token_id = 't1'`).Scan(&revoked)
	if !revoked.Valid {
		t.Error("purged client's token was not revoked")
	}
	db.QueryRow(`SELECT revoked_at FROM oauth_tokens WHERE token_id = 't2'`).Scan(&revoked)
	if revoked.Valid {
		t.Error("valid client's token was revoked")
	}
	var codes int
	db.QueryRow(`SELECT COUNT(*) FROM oauth_codes WHERE client_id = 'js'`).Scan(&codes)
	if codes != 0 {
		t.Error("purged client's authorization code was kept")
	}
	if !strings.Contains(strings.Join(lines, "\n"), "OAuth client js purged") {
		t.Errorf("purge not logged:\n%s", strings.Join(lines, "\n"))
	}
}

func TestAuditStoredRedirectURIsSurvivesDBError(t *testing.T) {
	srv, db, _ := newSeededServer(t, legacySeed()...)
	db.Close()
	var lines []string
	got := srv.AuditStoredRedirectURIs(context.Background(), true, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
	if got != nil {
		t.Errorf("want no clients on DB error, got %+v", got)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "audit skipped") {
		t.Errorf("want one 'audit skipped' line, got %q", lines)
	}
}

func TestAuditTruncatesLongURIs(t *testing.T) {
	long := "javascript:" + strings.Repeat("a", 5000)
	srv, _, _ := newSeededServer(t, seededClient{id: "long", redirects: []string{long}})
	var lines []string
	srv.AuditStoredRedirectURIs(context.Background(), false, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
	if len(lines) == 0 || len(lines[0]) > 400 || !strings.Contains(lines[0], "(truncated)") {
		t.Errorf("long URI not truncated: %d bytes", len(lines[0]))
	}
}

// TestAuthorizeRefusesUnsafeStoredRedirect: per RFC 6749 §4.1.2.1 the server
// must not redirect to an invalid redirect URI, and it must not issue a code.
func TestAuthorizeRefusesUnsafeStoredRedirect(t *testing.T) {
	_, db, h := newSeededServer(t, legacySeed()...)
	cases := []struct {
		client, redirect string
	}{
		{"js", "javascript:alert(document.cookie)"},
		{"js", ""}, // defaults to the first stored URI
		{"plainhttp", "http://evil.example/cb"},
		{"wildcard", "https://*.example.com/cb"},
		{"fragment", "https://app.example/cb#frag"},
	}
	for _, tc := range cases {
		params := url.Values{
			"client_id":             {tc.client},
			"response_type":         {"code"},
			"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
			"code_challenge_method": {"S256"},
			"scope":                 {"agent:read"},
			"state":                 {"xyz"},
		}
		if tc.redirect != "" {
			params.Set("redirect_uri", tc.redirect)
		}
		rec := authorize(t, h, params)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s %q: want 400, got %d", tc.client, tc.redirect, rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Errorf("%s %q: redirected to %q", tc.client, tc.redirect, loc)
		}
		if strings.Contains(rec.Body.String(), `"code"`) {
			t.Errorf("%s %q: response carries a code: %s", tc.client, tc.redirect, rec.Body.String())
		}
	}
	var codes int
	db.QueryRow(`SELECT COUNT(*) FROM oauth_codes`).Scan(&codes)
	if codes != 0 {
		t.Errorf("authorization codes were issued for unsafe redirects: %d", codes)
	}

	// The same client's valid URI still works.
	rec := authorize(t, h, url.Values{
		"client_id":             {"plainhttp"},
		"redirect_uri":          {"https://ok.example/cb"},
		"response_type":         {"code"},
		"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
		"code_challenge_method": {"S256"},
		"scope":                 {"agent:read"},
	})
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), "https://ok.example/cb?") {
		t.Errorf("valid redirect on the same client: got %d %q", rec.Code, rec.Header().Get("Location"))
	}
}
