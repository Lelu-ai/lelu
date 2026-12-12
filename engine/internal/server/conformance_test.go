package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type conformanceSuite struct {
	Version string            `json:"version"`
	Suite   string            `json:"suite"`
	Cases   []conformanceCase `json:"cases"`
}

type conformanceCase struct {
	ID             string                 `json:"id"`
	Description    string                 `json:"description"`
	Policy         string                 `json:"policy"`
	EngineConfig   conformanceEngineCfg   `json:"engine_config"`
	Request        map[string]interface{} `json:"request"`
	RawBody        string                 `json:"raw_body"`
	Expected       conformanceExpected    `json:"expected"`
	EngineResponse map[string]interface{} `json:"engine_response"`
}

type conformanceEngineCfg struct {
	AllowUnverifiedConfidence bool   `json:"allow_unverified_confidence"`
	MissingSignalMode         string `json:"missing_signal_mode"`
	LegacyCompute             bool   `json:"legacy_compute"`
	StrictRequestFields       bool   `json:"strict_request_fields"`
}

type conformanceExpected struct {
	HTTPStatus            int                  `json:"http_status"`
	Decision              string               `json:"decision"`
	Allowed               *bool                `json:"allowed"`
	EngineWireAllowed     *bool                `json:"engine_wire_allowed"`
	RequiresHumanReview   *bool                `json:"requires_human_review"`
	Computed              *bool                `json:"computed"`
	DowngradedScope       string               `json:"downgraded_scope"`
	ReviewIDPresent       *bool                `json:"review_id_present"`
	ProviderSignalPresent *bool                `json:"provider_signal_present"`
	Redirect              *conformanceRedirect `json:"redirect"`
	ReasonContains        string               `json:"reason_contains"`
	ErrorContains         string               `json:"error_contains"`
}

type conformanceRedirect struct {
	Tool string                 `json:"tool"`
	Args map[string]interface{} `json:"args"`
}

func loadConformanceSuites(t *testing.T) []conformanceSuite {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "conformance", "decisions")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err, "read conformance/decisions directory")

	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || e.Name() == "schema.json" {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	sort.Strings(files)
	require.NotEmpty(t, files, "expected at least one conformance suite file in %s", dir)

	seenIDs := make(map[string]string)
	var suites []conformanceSuite
	for _, f := range files {
		raw, err := os.ReadFile(f)
		require.NoError(t, err, "read %s", f)
		var s conformanceSuite
		require.NoError(t, json.Unmarshal(raw, &s), "parse %s", f)
		require.Equal(t, "1.0", s.Version, "suite %s version", f)
		require.NotEmpty(t, s.Cases, "suite %s has no cases", f)
		for _, tc := range s.Cases {
			require.NotEmpty(t, tc.ID, "empty case id in %s", f)
			if prev, dup := seenIDs[tc.ID]; dup {
				t.Fatalf("duplicate conformance case id %q in %s and %s", tc.ID, prev, f)
			}
			seenIDs[tc.ID] = f
		}
		suites = append(suites, s)
	}
	return suites
}

func TestDecisionConformance(t *testing.T) {
	suites := loadConformanceSuites(t)

	for _, suite := range suites {
		suite := suite
		t.Run(suite.Suite, func(t *testing.T) {
			for _, tc := range suite.Cases {
				tc := tc
				t.Run(tc.ID, func(t *testing.T) {
					if tc.EngineConfig.LegacyCompute {
						t.Setenv("LELU_LEGACY_COMPUTE", "true")
					} else {
						t.Setenv("LELU_LEGACY_COMPUTE", "")
					}
					if tc.EngineConfig.StrictRequestFields {
						t.Setenv("LELU_STRICT_REQUEST_FIELDS", "true")
					} else {
						t.Setenv("LELU_STRICT_REQUEST_FIELDS", "")
					}

					eval := evaluator.New()
					require.NoError(t, eval.LoadPolicyBytes([]byte(tc.Policy)), "load policy for %s", tc.ID)

					confCfg := ConfidenceConfig{
						AllowUnverifiedConfidence: tc.EngineConfig.AllowUnverifiedConfidence,
						MissingSignalMode:         ParseMissingConfidenceMode(tc.EngineConfig.MissingSignalMode),
					}
					auditBuf := &bytes.Buffer{}
					h, err := New(
						eval,
						tokens.New(tokens.Config{SigningKey: "conformance-signing-key-at-least-32-chars!!"}),
						confidence.New(),
						audit.New(audit.Config{Sink: auditBuf}),
						queue.NewInMemory(),
						"conformance-test-key-123456",
						confCfg,
						EnforcementModeEnforce,
						nil, nil, nil, nil, nil,
					)
					require.NoError(t, err)

					ts := httptest.NewServer(NewHTTPServer(":0", h).Handler)
					defer ts.Close()

					var reqBody []byte
					if tc.RawBody != "" {
						reqBody = []byte(tc.RawBody)
					} else {
						reqBody, err = json.Marshal(tc.Request)
						require.NoError(t, err)
					}

					req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/agent/authorize", bytes.NewReader(reqBody))
					require.NoError(t, err)
					req.Header.Set("Authorization", "Bearer conformance-test-key-123456")
					req.Header.Set("Content-Type", "application/json")

					resp, err := ts.Client().Do(req)
					require.NoError(t, err)
					defer resp.Body.Close()

					bodyBytes, err := io.ReadAll(resp.Body)
					require.NoError(t, err)
					require.Equal(t, tc.Expected.HTTPStatus, resp.StatusCode, "unexpected HTTP status (body: %s)", string(bodyBytes))

					if tc.Expected.HTTPStatus >= 400 {
						var errPayload struct {
							Error string `json:"error"`
						}
						require.NoError(t, json.Unmarshal(bodyBytes, &errPayload), "decode error JSON: %s", string(bodyBytes))
						if tc.Expected.ErrorContains != "" {
							assert.Contains(t, errPayload.Error, tc.Expected.ErrorContains)
							// Also verify the shared SDK error fixture matches expected.error_contains.
							if fixtureErr, ok := tc.EngineResponse["error"].(string); ok {
								assert.Contains(t, fixtureErr, tc.Expected.ErrorContains, "engine_response fixture drift")
							}
						}
						return
					}

					var got agentAuthorizeResponse
					require.NoError(t, json.Unmarshal(bodyBytes, &got), "decode response JSON: %s", string(bodyBytes))

					wantWireAllowed := false
					if tc.Expected.EngineWireAllowed != nil {
						wantWireAllowed = *tc.Expected.EngineWireAllowed
					} else if tc.Expected.Allowed != nil {
						wantWireAllowed = *tc.Expected.Allowed
					}
					assert.Equal(t, wantWireAllowed, got.Allowed, "engine wire allowed mismatch (reason=%q)", got.Reason)

					if tc.Expected.RequiresHumanReview != nil {
						assert.Equal(t, *tc.Expected.RequiresHumanReview, got.RequiresHumanReview, "requires_human_review mismatch")
					}
					if tc.Expected.Computed != nil {
						assert.Equal(t, *tc.Expected.Computed, got.Compute, "compute flag mismatch")
					}
					assert.Equal(t, tc.Expected.DowngradedScope, got.DowngradedScope, "downgraded_scope mismatch")

					if tc.Expected.ReviewIDPresent != nil {
						if *tc.Expected.ReviewIDPresent {
							assert.NotEmpty(t, got.ReviewID, "expected non-empty review_id")
						} else {
							assert.Empty(t, got.ReviewID, "expected empty review_id")
						}
					}
					if tc.Expected.ProviderSignalPresent != nil {
						assert.Equal(t, *tc.Expected.ProviderSignalPresent, got.ProviderSignalPresent, "provider_signal_present mismatch")
					}

					if tc.Expected.Redirect != nil {
						require.NotNil(t, got.Redirect, "expected redirect object")
						assert.Equal(t, tc.Expected.Redirect.Tool, got.Redirect.Tool, "redirect.tool mismatch")
						assert.Equal(t, tc.Expected.Redirect.Tool, got.SafeTool, "safe_tool mismatch")
						if tc.Expected.Redirect.Args != nil {
							assert.Equal(t, tc.Expected.Redirect.Args, got.Redirect.Args, "redirect.args mismatch")
							assert.Equal(t, tc.Expected.Redirect.Args, got.SafeArgs, "safe_args mismatch")
						}
					} else {
						assert.Nil(t, got.Redirect, "expected no redirect")
					}

					if tc.Expected.ReasonContains != "" {
						assert.Contains(t, got.Reason, tc.Expected.ReasonContains, "reason mismatch")
					}

					// Lock the shared engine_response fixture to the real engine's decision fields
					// so SDK conformance suites can never drift from real engine wire semantics.
					require.NotEmpty(t, tc.EngineResponse, "engine_response fixture required for %s", tc.ID)
					fixtureBytes, err := json.Marshal(tc.EngineResponse)
					require.NoError(t, err)
					var fixture agentAuthorizeResponse
					require.NoError(t, json.Unmarshal(fixtureBytes, &fixture))

					assert.Equal(t, got.Allowed, fixture.Allowed, "fixture allowed drifted from real engine")
					assert.Equal(t, got.RequiresHumanReview, fixture.RequiresHumanReview, "fixture requires_human_review drifted from real engine")
					assert.Equal(t, got.DowngradedScope, fixture.DowngradedScope, "fixture downgraded_scope drifted from real engine")
					assert.Equal(t, got.Compute, fixture.Compute, "fixture compute drifted from real engine")
					assert.Equal(t, got.SafeTool, fixture.SafeTool, "fixture safe_tool drifted from real engine")
					assert.Equal(t, got.SafeArgs, fixture.SafeArgs, "fixture safe_args drifted from real engine")
					assert.Equal(t, got.Redirect, fixture.Redirect, "fixture redirect drifted from real engine")
					assert.Equal(t, got.ReviewID != "", fixture.ReviewID != "", "fixture review_id presence drifted from real engine")
					if tc.Expected.ProviderSignalPresent != nil {
						assert.Equal(t, got.ProviderSignalPresent, fixture.ProviderSignalPresent, "fixture provider_signal_present drifted from real engine")
					}
					if tc.Expected.ReasonContains != "" {
						assert.Contains(t, fixture.Reason, tc.Expected.ReasonContains, "fixture reason missing expected substring")
					}
				})
			}
		})
	}
}
