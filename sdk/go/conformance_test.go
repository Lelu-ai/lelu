package lelu

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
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
	Request        map[string]interface{} `json:"request"`
	RawBody        string                 `json:"raw_body"`
	Expected       conformanceExpected    `json:"expected"`
	EngineResponse map[string]interface{} `json:"engine_response"`
}

type conformanceExpected struct {
	HTTPStatus            int                  `json:"http_status"`
	Decision              string               `json:"decision"`
	Allowed               *bool                `json:"allowed"`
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
	dir := filepath.Join("..", "..", "conformance", "decisions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}

	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || e.Name() == "schema.json" {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatalf("no conformance suite files found in %s", dir)
	}

	var suites []conformanceSuite
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		var s conformanceSuite
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		suites = append(suites, s)
	}
	return suites
}

func buildAuthorizeRequest(req map[string]interface{}) AuthorizeRequest {
	out := AuthorizeRequest{
		Tool: "conformance_action",
	}
	if req == nil {
		return out
	}
	if v, ok := req["action"].(string); ok && strings.TrimSpace(v) != "" {
		out.Tool = v
	}
	if v, ok := req["actor"].(string); ok {
		out.Actor = v
	}
	if v, ok := req["acting_for"].(string); ok {
		out.ActingFor = v
	}
	if v, ok := req["scope"].(string); ok {
		out.Scope = v
	}
	if v, ok := req["session_id"].(string); ok {
		out.SessionID = v
	}
	if v, ok := req["confidence"].(float64); ok {
		c := v
		out.Confidence = &c
	}
	if rawRes, ok := req["resource"].(map[string]interface{}); ok {
		res := make(map[string]string, len(rawRes))
		for k, val := range rawRes {
			if s, ok := val.(string); ok {
				res[k] = s
			}
		}
		out.Resource = res
	}
	if rawArgs, ok := req["args"].(map[string]interface{}); ok {
		out.Args = rawArgs
	}
	if rawSig, ok := req["confidence_signal"].(map[string]interface{}); ok {
		b, _ := json.Marshal(rawSig)
		var sig ConfidenceSignal
		if json.Unmarshal(b, &sig) == nil {
			out.Signal = &sig
		}
	}
	return out
}

func TestDecisionConformance(t *testing.T) {
	suites := loadConformanceSuites(t)

	for _, suite := range suites {
		suite := suite
		t.Run(suite.Suite, func(t *testing.T) {
			for _, tc := range suite.Cases {
				tc := tc
				t.Run(tc.ID, func(t *testing.T) {
					ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method != http.MethodPost || r.URL.Path != "/v1/agent/authorize" {
							t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
							http.NotFound(w, r)
							return
						}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(tc.Expected.HTTPStatus)
						_ = json.NewEncoder(w).Encode(tc.EngineResponse)
					}))
					defer ts.Close()

					client := NewClient(ClientConfig{BaseURL: ts.URL})
					dec, err := client.Authorize(context.Background(), buildAuthorizeRequest(tc.Request))

					if tc.Expected.HTTPStatus >= 400 {
						if err == nil {
							t.Fatalf("expected error for HTTP %d, got decision=%+v", tc.Expected.HTTPStatus, dec)
						}
						if dec != nil {
							t.Fatalf("expected nil decision on error, got %+v", dec)
						}
						if tc.Expected.ErrorContains != "" && !strings.Contains(err.Error(), tc.Expected.ErrorContains) {
							t.Fatalf("error %q does not contain %q", err.Error(), tc.Expected.ErrorContains)
						}
						return
					}

					if err != nil {
						t.Fatalf("unexpected error: %v", err)
					}
					if dec.Decision != tc.Expected.Decision {
						t.Fatalf("decision = %q, want %q", dec.Decision, tc.Expected.Decision)
					}
					if tc.Expected.Allowed != nil && dec.Allowed() != *tc.Expected.Allowed {
						t.Fatalf("Allowed() = %v, want %v", dec.Allowed(), *tc.Expected.Allowed)
					}
					if tc.Expected.RequiresHumanReview != nil && dec.RequiresHumanReview() != *tc.Expected.RequiresHumanReview {
						t.Fatalf("RequiresHumanReview() = %v, want %v", dec.RequiresHumanReview(), *tc.Expected.RequiresHumanReview)
					}
					if tc.Expected.Computed != nil && dec.Computed() != *tc.Expected.Computed {
						t.Fatalf("Computed() = %v, want %v", dec.Computed(), *tc.Expected.Computed)
					}
					if dec.DowngradedScope != tc.Expected.DowngradedScope {
						t.Fatalf("DowngradedScope = %q, want %q", dec.DowngradedScope, tc.Expected.DowngradedScope)
					}
					if tc.Expected.ReviewIDPresent != nil {
						if *tc.Expected.ReviewIDPresent && dec.ReviewID == "" {
							t.Fatalf("expected non-empty ReviewID")
						}
						if !*tc.Expected.ReviewIDPresent && dec.ReviewID != "" {
							t.Fatalf("expected empty ReviewID, got %q", dec.ReviewID)
						}
					}
					if tc.Expected.ProviderSignalPresent != nil && dec.ProviderSignalPresent != *tc.Expected.ProviderSignalPresent {
						t.Fatalf("ProviderSignalPresent = %v, want %v", dec.ProviderSignalPresent, *tc.Expected.ProviderSignalPresent)
					}
					if tc.Expected.Redirect != nil {
						if dec.SafeTool == nil || *dec.SafeTool != tc.Expected.Redirect.Tool {
							t.Fatalf("SafeTool = %v, want %q", dec.SafeTool, tc.Expected.Redirect.Tool)
						}
						if tc.Expected.Redirect.Args != nil && !reflect.DeepEqual(dec.SafeArgs, tc.Expected.Redirect.Args) {
							t.Fatalf("SafeArgs = %#v, want %#v", dec.SafeArgs, tc.Expected.Redirect.Args)
						}
					} else if dec.SafeTool != nil {
						t.Fatalf("expected nil SafeTool, got %q", *dec.SafeTool)
					}
					if tc.Expected.ReasonContains != "" && !strings.Contains(dec.Reason, tc.Expected.ReasonContains) {
						t.Fatalf("Reason %q does not contain %q", dec.Reason, tc.Expected.ReasonContains)
					}
				})
			}
		})
	}
}
