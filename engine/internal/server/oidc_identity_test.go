package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify/oidctest"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

// Verified agent identity from external OIDC issuers (#230).

const oidcAud = "https://lelu.test"

// The GitHub Actions deployer may deploy only from acme/deploy; every other
// verified CI identity may only read.
const oidcPolicy = `
version: "1.0"
rules:
  - id: deploy-only-from-deploy-repo
    match: "deploy*"
    when: 'agent.claims.repository != "acme/deploy"'
    decision: deny
    reason: "only acme/deploy may deploy"
  - id: explicit-read
    match: "read_explicit"
    decision: allow
roles:
  ci:
    allow: [read_*, deploy]
  reading:
    allow: [read_*]
agent_scopes:
  ci_deployer:
    inherits: ci
  reader:
    inherits: reading
  legacy:
    inherits: reading
`

type oidcHarness struct {
	h      *Handler
	srv    http.Handler
	ti     *oidctest.TestIssuer
	audit  *bytes.Buffer
	writer *audit.Writer
}

func newOIDCHarness(t *testing.T, mode, policy string, issuers ...oidcverify.IssuerConfig) *oidcHarness {
	t.Helper()
	clearRiskEnv(t)
	t.Setenv("LELU_REQUIRE_VERIFIED_ACTOR", mode)
	ti := oidctest.NewTestIssuer()
	t.Cleanup(ti.Close)
	if len(issuers) == 0 {
		issuers = []oidcverify.IssuerConfig{{
			Name:        "github-actions",
			Issuer:      ti.URL(),
			Audiences:   []string{oidcAud},
			Actor:       "github:{repository}",
			PolicyScope: "ci_deployer",
			Require:     map[string]oidcverify.StringList{"repository_owner": {"acme"}},
		}}
	}
	for i := range issuers {
		if issuers[i].Issuer == "" {
			issuers[i].Issuer = ti.URL()
		}
		if len(issuers[i].Audiences) == 0 {
			issuers[i].Audiences = []string{oidcAud}
		}
	}
	v, err := oidcverify.New(oidcverify.Config{Issuers: issuers})
	require.NoError(t, err)

	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes([]byte(policy)))
	buf := &bytes.Buffer{}
	aw := audit.New(audit.Config{Sink: buf, FlushEvery: time.Hour})
	tokSvc := tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"})
	h, err := New(eval, tokSvc, confidence.New(), aw, queue.NewInMemory(), "legacy-api-key-123456", ConfidenceConfig{AllowUnverifiedConfidence: true}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	h.SetCredentialStore(NewCredentialStore(&CredentialConfig{
		Agents:    []CredentialEntry{{Name: "reader", Secret: readerKey}},
		Reviewers: []CredentialEntry{{Name: "alice", Secret: "reviewer-alice-secret-1"}},
		AdminKey:  "admin-secret-1234567890",
	}), true)
	h.SetTokenVerifier(v)
	return &oidcHarness{h: h, srv: NewHTTPServer(":0", h).Handler, ti: ti, audit: buf, writer: aw}
}

func (o *oidcHarness) ghToken(repo string) string {
	return o.ti.Sign(o.ti.Key(), map[string]any{
		"sub": "repo:" + repo + ":ref:refs/heads/main", "aud": oidcAud,
		"repository": repo, "repository_owner": strings.Split(repo, "/")[0], "workflow": "release",
	})
}

// authorize sends an agent authorize request with optional extra headers.
func (o *oidcHarness) authorize(t *testing.T, headers map[string]string, body map[string]any) (int, map[string]any) {
	t.Helper()
	if _, ok := body["confidence"]; !ok {
		body["confidence"] = 0.99
	}
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+readerKey)
	r.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	o.srv.ServeHTTP(rec, r)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// auditEvents flushes the audit log and returns its events.
func (o *oidcHarness) auditEvents(t *testing.T) []audit.Event {
	t.Helper()
	o.writer.Close()
	var out []audit.Event
	for _, line := range strings.Split(strings.TrimSpace(o.audit.String()), "\n") {
		if line == "" {
			continue
		}
		var e audit.Event
		require.NoError(t, json.Unmarshal([]byte(line), &e))
		out = append(out, e)
	}
	return out
}

func TestOIDCActor_VerifiedTokenMapsActorAndScope(t *testing.T) {
	o := newOIDCHarness(t, "", oidcPolicy)
	code, out := o.authorize(t, map[string]string{"X-Lelu-Agent-Token": o.ghToken("acme/deploy")},
		map[string]any{"actor": "whatever-the-caller-says", "action": "deploy"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["allowed"], out)
	require.Equal(t, true, out["actor_verified"])

	evs := o.auditEvents(t)
	require.NotEmpty(t, evs)
	last := evs[len(evs)-1]
	require.Equal(t, "github:acme/deploy", last.Actor)
	require.True(t, last.ActorVerified)
	require.Equal(t, "oidc", last.ActorMethod)
	require.Equal(t, o.ti.URL(), last.ActorIssuer)
}

func TestOIDCActor_PolicyReadsAgentClaims(t *testing.T) {
	o := newOIDCHarness(t, "", oidcPolicy, oidcverify.IssuerConfig{
		Actor: "github:{repository}", PolicyScope: "ci_deployer",
	})
	// Same scope, other repository: the when: on agent.claims denies.
	code, out := o.authorize(t, map[string]string{"X-Lelu-Agent-Token": o.ghToken("acme/website")},
		map[string]any{"action": "deploy"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, false, out["allowed"])
	require.Contains(t, out["reason"], "only acme/deploy may deploy")

	// Without a token agent.claims is empty: the deny rule applies (fail
	// closed) rather than letting the call through.
	code, out = o.authorize(t, nil, map[string]any{"actor": "ci_deployer", "action": "deploy"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, false, out["allowed"])
}

func TestOIDCActor_InvalidTokensFailClosed(t *testing.T) {
	o := newOIDCHarness(t, "", oidcPolicy)
	other := oidctest.NewTestIssuer()
	defer other.Close()

	cases := map[string]string{
		"untrusted issuer":     other.Sign(other.Key(), map[string]any{"sub": "x", "aud": oidcAud, "repository": "acme/deploy", "repository_owner": "acme"}),
		"wrong audience":       o.ti.Sign(o.ti.Key(), map[string]any{"sub": "x", "aud": "https://elsewhere", "repository": "acme/deploy", "repository_owner": "acme"}),
		"failed require":       o.ghToken("evil/deploy"),
		"expired":              o.ti.Sign(o.ti.Key(), map[string]any{"sub": "x", "aud": oidcAud, "repository": "acme/deploy", "repository_owner": "acme", "iat": time.Now().Add(-2 * time.Hour).Unix(), "exp": time.Now().Add(-time.Hour).Unix()}),
		"missing mapped claim": o.ti.Sign(o.ti.Key(), map[string]any{"sub": "x", "aud": oidcAud, "repository_owner": "acme"}),
	}
	for name, tok := range cases {
		t.Run(name, func(t *testing.T) {
			code, out := o.authorize(t, map[string]string{"X-Lelu-Agent-Token": tok}, map[string]any{"actor": "reader", "action": "read_x"})
			require.Equal(t, http.StatusUnauthorized, code, out)
			require.Contains(t, out["error"], "agent token")
		})
	}
}

func TestOIDCActor_TenantMustMatch(t *testing.T) {
	o := newOIDCHarness(t, "", oidcPolicy, oidcverify.IssuerConfig{
		Actor: "github:{repository}", PolicyScope: "ci_deployer", Tenant: "{repository_owner}",
	})
	code, out := o.authorize(t, map[string]string{"X-Lelu-Agent-Token": o.ghToken("acme/deploy")},
		map[string]any{"tenant_id": "other", "action": "read_x"})
	require.Equal(t, http.StatusForbidden, code, out)
	require.Contains(t, out["error"], `tenant "acme"`)

	code, out = o.authorize(t, map[string]string{"X-Lelu-Agent-Token": o.ghToken("acme/deploy")},
		map[string]any{"tenant_id": "acme", "action": "read_x"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["allowed"])
}

func TestOIDCActor_StrictModes(t *testing.T) {
	t.Run("off keeps today's behavior", func(t *testing.T) {
		o := newOIDCHarness(t, "", oidcPolicy)
		code, out := o.authorize(t, nil, map[string]any{"actor": "legacy", "action": "read_x"})
		require.Equal(t, http.StatusOK, code, out)
		require.Equal(t, true, out["allowed"])
		require.Equal(t, false, out["actor_verified"])
	})
	for _, mode := range []string{"deny", "true"} {
		t.Run(mode, func(t *testing.T) {
			o := newOIDCHarness(t, mode, oidcPolicy)
			code, out := o.authorize(t, nil, map[string]any{"actor": "legacy", "action": "read_x"})
			require.Equal(t, http.StatusForbidden, code, out)
			// A verified token still works.
			code, out = o.authorize(t, map[string]string{"X-Lelu-Agent-Token": o.ghToken("acme/deploy")}, map[string]any{"action": "read_x"})
			require.Equal(t, http.StatusOK, code, out)
			require.Equal(t, true, out["allowed"])
			// So does a key named after the actor.
			code, out = o.authorize(t, nil, map[string]any{"actor": "reader", "action": "read_x"})
			require.Equal(t, http.StatusOK, code, out)
			require.Equal(t, true, out["allowed"])
		})
	}
	t.Run("review", func(t *testing.T) {
		o := newOIDCHarness(t, "review", oidcPolicy)
		code, out := o.authorize(t, nil, map[string]any{"actor": "legacy", "action": "read_x"})
		require.Equal(t, http.StatusOK, code, out)
		require.Equal(t, false, out["allowed"])
		require.Equal(t, true, out["requires_human_review"])
		require.Contains(t, out["reason"], "LELU_REQUIRE_VERIFIED_ACTOR=review")
		require.NotEmpty(t, out["review_id"])
		item, err := o.h.queue.Get(t.Context(), out["review_id"].(string))
		require.NoError(t, err)
		require.NotNil(t, item.Why)
		var checks []string
		for _, c := range item.Why.Checks {
			checks = append(checks, c.Check)
		}
		require.Contains(t, checks, "actor_verification")

		// A policy deny stays a deny.
		code, out = o.authorize(t, nil, map[string]any{"actor": "legacy", "action": "delete_x"})
		require.Equal(t, http.StatusOK, code, out)
		require.Equal(t, false, out["allowed"])
		require.Equal(t, false, out["requires_human_review"])

		// Verified callers are unaffected.
		code, out = o.authorize(t, map[string]string{"X-Lelu-Agent-Token": o.ghToken("acme/deploy")}, map[string]any{"action": "read_x"})
		require.Equal(t, http.StatusOK, code, out)
		require.Equal(t, true, out["allowed"])
		code, out = o.authorize(t, nil, map[string]any{"actor": "reader", "action": "read_x"})
		require.Equal(t, http.StatusOK, code, out)
		require.Equal(t, true, out["allowed"])
	})
	t.Run("review without a confidence signal", func(t *testing.T) {
		o := newOIDCHarness(t, "review", oidcPolicy)
		o.h.confCfg.MissingSignalMode = MissingConfidenceReview
		// read_explicit is explicitly allowed, which without the strict
		// mode would be allowed even with no signal (#273).
		body := map[string]any{"actor": "legacy", "action": "read_explicit"}
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+readerKey)
		rec := httptest.NewRecorder()
		o.srv.ServeHTTP(rec, r)
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.Equal(t, false, out["allowed"], out)
		require.Equal(t, true, out["requires_human_review"], out)
	})
}

func TestParseVerifiedActorMode(t *testing.T) {
	for in, want := range map[string]verifiedActorMode{"": verifiedActorOff, "false": verifiedActorOff, "TRUE": verifiedActorDeny, "deny": verifiedActorDeny, " review ": verifiedActorReview} {
		got, err := ParseVerifiedActorMode(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
	}
	got, err := ParseVerifiedActorMode("maybe")
	require.Error(t, err)
	require.Equal(t, verifiedActorDeny, got, "an unknown value fails closed")
}

func TestOIDCActor_RegoAndCedarSeeAgentClaims(t *testing.T) {
	dir := t.TempDir()

	t.Run("rego", func(t *testing.T) {
		o := newOIDCHarness(t, "", oidcPolicy)
		path := filepath.Join(dir, "p.rego")
		require.NoError(t, os.WriteFile(path, []byte(`package lelu.authz
import rego.v1
default decision := {"allowed": false, "reason": "no"}
decision := {"allowed": true, "reason": "deploy repo"} if {
	input.agent.verified
	input.agent.method == "oidc"
	input.agent.claims.repository == "acme/deploy"
}
`), 0o600))
		require.NoError(t, o.h.eval.LoadRegoPolicy(path, "data.lelu.authz.decision"))
		code, out := o.authorize(t, map[string]string{"X-Lelu-Agent-Token": o.ghToken("acme/deploy")}, map[string]any{"action": "deploy"})
		require.Equal(t, http.StatusOK, code, out)
		require.Equal(t, true, out["allowed"], out)
		code, out = o.authorize(t, map[string]string{"X-Lelu-Agent-Token": o.ghToken("acme/web")}, map[string]any{"action": "deploy"})
		require.Equal(t, http.StatusOK, code, out)
		require.Equal(t, false, out["allowed"], out)
	})

	t.Run("cedar", func(t *testing.T) {
		o := newOIDCHarness(t, "", oidcPolicy)
		path := filepath.Join(dir, "p.cedar")
		require.NoError(t, os.WriteFile(path, []byte(`permit (principal, action, resource)
when { context.agent.verified && context.agent.claims.repository == "acme/deploy" };
`), 0o600))
		require.NoError(t, o.h.eval.LoadCedarPolicy(path))
		code, out := o.authorize(t, map[string]string{"X-Lelu-Agent-Token": o.ghToken("acme/deploy")}, map[string]any{"action": "deploy"})
		require.Equal(t, http.StatusOK, code, out)
		require.Equal(t, true, out["allowed"], out)
		code, out = o.authorize(t, nil, map[string]any{"actor": "reader", "action": "deploy"})
		require.Equal(t, http.StatusOK, code, out)
		require.Equal(t, false, out["allowed"], out)
	})
}
