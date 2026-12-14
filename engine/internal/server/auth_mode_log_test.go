package server

import (
	"bytes"
	"log"
	"net/http"
	"strings"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

func newAuthLogTestHandler(t *testing.T, apiKey string) *Handler {
	t.Helper()
	clearRiskEnv(t)
	eval := evaluator.New()
	if err := eval.LoadPolicyBytes([]byte(testAuthPolicy)); err != nil {
		t.Fatalf("load policy: %v", err)
	}
	tokSvc := tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"})
	h, err := New(eval, tokSvc, confidence.New(), audit.New(audit.Config{Sink: &bytes.Buffer{}}), queue.NewInMemory(), apiKey, ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	return h
}

func captureLogs(t *testing.T, fn func()) string {
	t.Helper()
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(origOut)
	fn()
	return buf.String()
}

func TestAuthModeLog_RoleSeparatedStrict(t *testing.T) {
	t.Setenv("PLATFORM_URL", "")
	t.Setenv("LELU_REVIEWER_KEYS", "")
	t.Setenv("LELU_DEV_INSECURE", "")

	var h *Handler
	newLogs := captureLogs(t, func() {
		h = newAuthLogTestHandler(t, "legacy-secret-must-not-appear")
	})
	if strings.Contains(newLogs, "single static admin credential") {
		t.Fatalf("server.New must not prematurely log single static admin credential: %s", newLogs)
	}

	store := NewCredentialStore(&CredentialConfig{
		Agents:    []CredentialEntry{{Name: "triage", Secret: "triage-secret-123456"}},
		Reviewers: []CredentialEntry{{Name: "alice", Secret: "alice-secret-1234567"}},
		AdminKey:  "admin-secret-12345678",
	})
	h.SetCredentialStore(store, true)

	logs := captureLogs(t, func() {
		_ = NewHTTPServer(":0", h)
		// Second RegisterRoutes call must not duplicate startup auth logs.
		h.RegisterRoutes(http.NewServeMux())
	})

	wantAuth := "auth mode: role-separated keys (agents: triage; reviewers: alice; admin key set; strict)"
	if !strings.Contains(logs, wantAuth) {
		t.Fatalf("expected %q in logs, got:\n%s", wantAuth, logs)
	}
	wantReview := "human review: reviewer credentials configured for alice"
	if !strings.Contains(logs, wantReview) {
		t.Fatalf("expected %q in logs, got:\n%s", wantReview, logs)
	}
	if strings.Contains(logs, "single static admin credential") {
		t.Fatalf("unexpected legacy warning in role-separated mode:\n%s", logs)
	}
	if strings.Count(logs, "auth mode:") != 1 {
		t.Fatalf("expected auth mode to be logged exactly once, got:\n%s", logs)
	}
	for _, secret := range []string{"triage-secret-123456", "alice-secret-1234567", "admin-secret-12345678", "legacy-secret-must-not-appear"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret %q leaked into startup logs", secret)
		}
	}
}

func TestAuthModeLog_Variants(t *testing.T) {
	cases := []struct {
		name         string
		platformURL  string
		devInsecure  string
		apiKey       string
		storeCfg     *CredentialConfig
		strict       bool
		wantAuthSub  string
		wantRevSub   string
		forbidSubstr string
	}{
		{
			name:        "legacy API_KEY only",
			apiKey:      "legacy-static-key-1234",
			wantAuthSub: "auth mode: single static admin credential (PLATFORM_URL unset) — every authenticated caller has full admin authority and per-principal checks are inactive",
			wantRevSub:  "WARNING: human review has no reviewer credentials (LELU_REVIEWER_KEYS and LELU_REVIEWER_KEY_HASHES unset)",
		},
		{
			name:   "role keys non-strict with legacy API_KEY",
			apiKey: "legacy-static-key-1234",
			storeCfg: &CredentialConfig{
				Agents:    []CredentialEntry{{Name: "bot", Secret: "bot-secret-123456789"}},
				Reviewers: []CredentialEntry{{Name: "bob", Secret: "bob-secret-123456789"}},
			},
			strict:      false,
			wantAuthSub: "auth mode: role-separated keys (agents: bot; reviewers: bob; admin key unset; non-strict; legacy API_KEY also active)",
			wantRevSub:  "human review: reviewer credentials configured for bob",
		},
		{
			name: "reviewer-only without primary auth",
			storeCfg: &CredentialConfig{
				Reviewers: []CredentialEntry{{Name: "alice", Secret: "alice-secret-1234567"}},
			},
			strict:      false,
			wantAuthSub: "auth mode: reviewer-only (agents: none; reviewers: alice; admin key unset; non-strict; non-reviewer routes fail closed)",
			wantRevSub:  "human review: reviewer credentials configured for alice",
		},
		{
			name:        "reviewer-only with dev insecure bypass",
			devInsecure: "true",
			storeCfg: &CredentialConfig{
				Reviewers: []CredentialEntry{{Name: "alice", Secret: "alice-secret-1234567"}},
			},
			strict:       false,
			wantAuthSub:  "auth mode: unauthenticated dev bypass (LELU_DEV_INSECURE=true) — reviewer keys configured (agents: none; reviewers: alice; admin key unset; non-strict), but every other caller has full admin authority",
			wantRevSub:   "human review: reviewer credentials configured for alice",
			forbidSubstr: "fail closed",
		},
		{
			name:        "reviewer-only with dev insecure in strict mode still fails closed",
			devInsecure: "true",
			storeCfg: &CredentialConfig{
				Reviewers: []CredentialEntry{{Name: "alice", Secret: "alice-secret-1234567"}},
			},
			strict:      true,
			wantAuthSub: "auth mode: reviewer-only (agents: none; reviewers: alice; admin key unset; strict; non-reviewer routes fail closed)",
			wantRevSub:  "human review: reviewer credentials configured for alice",
		},
		{
			name:        "platform key verification only",
			platformURL: "https://platform.example.com",
			wantAuthSub: "auth mode: platform key verification enabled (account-bound lelu_sk_ keys accepted; per-principal authorization active)",
			wantRevSub:  "WARNING: human review has no reviewer credentials (LELU_REVIEWER_KEYS and LELU_REVIEWER_KEY_HASHES unset)",
		},
		{
			name:        "platform key verification with role keys",
			platformURL: "https://platform.example.com",
			storeCfg: &CredentialConfig{
				Reviewers: []CredentialEntry{{Name: "alice", Secret: "alice-secret-1234567"}},
				AdminKey:  "admin-secret-12345678",
			},
			strict:      true,
			wantAuthSub: "auth mode: platform key verification enabled (account-bound lelu_sk_ keys accepted; per-principal authorization active) with role-separated keys (agents: none; reviewers: alice; admin key set; strict)",
			wantRevSub:  "human review: reviewer credentials configured for alice",
		},
		{
			name:        "dev insecure bypass",
			devInsecure: "true",
			wantAuthSub: "auth mode: unauthenticated dev bypass (LELU_DEV_INSECURE=true) — every caller has full admin authority",
			wantRevSub:  "WARNING: human review has no reviewer credentials (LELU_REVIEWER_KEYS and LELU_REVIEWER_KEY_HASHES unset)",
		},
		{
			name:         "strict auth with legacy API_KEY and no role keys fails closed",
			apiKey:       "legacy-static-key-1234",
			strict:       true,
			wantAuthSub:  "auth mode: fail-closed (no active credentials configured — requests will be rejected)",
			wantRevSub:   "WARNING: human review has no reviewer credentials (LELU_REVIEWER_KEYS and LELU_REVIEWER_KEY_HASHES unset)",
			forbidSubstr: "single static admin credential",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PLATFORM_URL", tc.platformURL)
			t.Setenv("LELU_REVIEWER_KEYS", "")
			t.Setenv("LELU_DEV_INSECURE", tc.devInsecure)

			h := newAuthLogTestHandler(t, tc.apiKey)
			if tc.storeCfg != nil || tc.strict {
				h.SetCredentialStore(NewCredentialStore(tc.storeCfg), tc.strict)
			}

			logs := captureLogs(t, h.LogAuthMode)
			if !strings.Contains(logs, tc.wantAuthSub) {
				t.Fatalf("expected auth log %q, got:\n%s", tc.wantAuthSub, logs)
			}
			if !strings.Contains(logs, tc.wantRevSub) {
				t.Fatalf("expected human review log %q, got:\n%s", tc.wantRevSub, logs)
			}
			if tc.forbidSubstr != "" && strings.Contains(logs, tc.forbidSubstr) {
				t.Fatalf("forbidden log %q appeared in:\n%s", tc.forbidSubstr, logs)
			}
		})
	}
}
