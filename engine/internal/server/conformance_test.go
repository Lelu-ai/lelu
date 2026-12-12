package server_test

// Runs the shared decision conformance cases in conformance/cases (#150)
// against the engine's real HTTP handler. Each SDK runs the same cases
// through its own mapping of the response; see conformance/README.md.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/server"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

const conformanceDir = "../../../conformance/cases"

type conformanceCase struct {
	Description    string                 `json:"description"`
	Request        map[string]any         `json:"request"`
	Expect         conformanceExpectation `json:"expect"`
	EngineResponse map[string]any         `json:"engine_response"`
}

type conformanceExpectation struct {
	Decision        string         `json:"decision"`
	Allowed         *bool          `json:"allowed"`
	ReasonContains  string         `json:"reason_contains"`
	DowngradedScope string         `json:"downgraded_scope"`
	Redirect        map[string]any `json:"redirect"`
}

// conformanceDecision derives the decision from the engine's response the way
// every SDK does: a redirect (or the legacy compute flag) with a safe tool is
// "compute", one without a safe tool is "deny", then human review, then
// allowed.
func conformanceDecision(resp map[string]any) string {
	redirect, _ := resp["redirect"].(map[string]any)
	compute, _ := resp["compute"].(bool)
	if redirect != nil || compute {
		tool, _ := resp["safe_tool"].(string)
		if redirect != nil {
			tool, _ = redirect["tool"].(string)
		}
		if strings.TrimSpace(tool) == "" {
			return "deny"
		}
		return "compute"
	}
	if review, _ := resp["requires_human_review"].(bool); review {
		return "human_review"
	}
	if allowed, _ := resp["allowed"].(bool); allowed {
		return "allow"
	}
	return "deny"
}

func newConformanceServer(t *testing.T, policy []byte) *httptest.Server {
	t.Helper()
	clearRiskEnv(t)
	t.Setenv("LELU_LEGACY_COMPUTE", "")
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes(policy))
	h, err := server.New(
		eval,
		tokens.New(tokens.Config{SigningKey: "test-key"}),
		confidence.New(),
		audit.New(audit.Config{Sink: &bytes.Buffer{}}),
		nil, // queue: a human_review decision then carries no review_id
		"",
		// The cases send a self-reported confidence, as SDK callers do.
		server.ConfidenceConfig{AllowUnverifiedConfidence: true},
		server.EnforcementModeEnforce,
		nil, // incident notifier
		nil, // rateLimit
		nil, // fallback
		nil, // telemetry
		nil, // database
	)
	require.NoError(t, err)
	srv := httptest.NewServer(server.NewHTTPServer(":0", h).Handler)
	t.Cleanup(srv.Close)
	return srv
}

func TestConformanceCases(t *testing.T) {
	entries, err := os.ReadDir(conformanceDir)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	require.NotEmpty(t, names, "no conformance cases found in %s", conformanceDir)

	seen := map[string]bool{}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(conformanceDir, name)
			policy, err := os.ReadFile(filepath.Join(dir, "policy.yaml"))
			require.NoError(t, err)
			raw, err := os.ReadFile(filepath.Join(dir, "case.json"))
			require.NoError(t, err)
			var c conformanceCase
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			require.NoError(t, dec.Decode(&c), "case.json")
			seen[c.Expect.Decision] = true
			require.NotEmpty(t, c.Expect.Decision, "expect.decision is required")
			require.NotNil(t, c.Expect.Allowed, "expect.allowed is required")
			require.NotEmpty(t, c.Expect.ReasonContains, "expect.reason_contains is required")

			srv := newConformanceServer(t, policy)
			resp := postJSON(t, srv, "/v1/agent/authorize", c.Request)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			var got map[string]any
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&got))
			gotJSON, _ := json.MarshalIndent(got, "", "  ")

			require.Equal(t, c.Expect.Decision, conformanceDecision(got), "decision; engine said:\n%s", gotJSON)
			require.Equal(t, *c.Expect.Allowed, got["allowed"], "allowed; engine said:\n%s", gotJSON)
			require.Contains(t, got["reason"], c.Expect.ReasonContains, "reason")
			gotScope, _ := got["downgraded_scope"].(string)
			require.Equal(t, c.Expect.DowngradedScope, gotScope, "downgraded_scope")
			if c.Expect.Redirect != nil {
				require.Equal(t, c.Expect.Redirect, got["redirect"], "redirect")
			} else {
				require.Nil(t, got["redirect"], "redirect")
			}

			// The SDKs map engine_response instead of calling an engine, so it
			// must be what the engine actually sends.
			for k, want := range c.EngineResponse {
				require.Truef(t, reflect.DeepEqual(want, got[k]),
					"engine_response.%s = %v, but the engine sent %v; full response:\n%s", k, want, got[k], gotJSON)
			}
			require.NotEmpty(t, c.EngineResponse, "engine_response is required: the SDKs map it")
			for _, k := range []string{"allowed", "reason", "requires_human_review"} {
				require.Contains(t, c.EngineResponse, k, "engine_response must carry %q", k)
			}
			for _, k := range []string{"downgraded_scope", "redirect", "compute", "safe_tool", "safe_args"} {
				if _, ok := got[k]; ok {
					require.Contains(t, c.EngineResponse, k, "the engine sent %q; add it to engine_response", k)
				}
			}
		})
	}

	for _, d := range []string{"allow", "deny", "human_review", "compute"} {
		require.True(t, seen[d], "no conformance case expects decision %q", d)
	}
}
