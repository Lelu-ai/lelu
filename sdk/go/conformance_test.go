package lelu

// Shared decision conformance cases (conformance/cases, #150). The engine runs
// each case for real (engine/internal/server/conformance_test.go) and checks
// that engine_response is what it sends; here that response is served by a
// stand-in engine and fed through the SDK's mapping, so both ends agree on
// what each decision means.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const conformanceDir = "../../conformance/cases"

type conformanceCase struct {
	Description string `json:"description"`
	Request     struct {
		Actor      string   `json:"actor"`
		Action     string   `json:"action"`
		Confidence *float64 `json:"confidence"`
	} `json:"request"`
	Expect struct {
		Decision        string `json:"decision"`
		Allowed         bool   `json:"allowed"`
		ReasonContains  string `json:"reason_contains"`
		DowngradedScope string `json:"downgraded_scope"`
		Redirect        *struct {
			Tool string                 `json:"tool"`
			Args map[string]interface{} `json:"args"`
		} `json:"redirect"`
	} `json:"expect"`
	EngineResponse json.RawMessage `json:"engine_response"`
}

func TestConformanceCases(t *testing.T) {
	entries, err := os.ReadDir(conformanceDir)
	if err != nil {
		t.Fatalf("read %s: %v", conformanceDir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatalf("no conformance cases in %s", conformanceDir)
	}

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(conformanceDir, name, "case.json"))
			if err != nil {
				t.Fatal(err)
			}
			var c conformanceCase
			if err := json.Unmarshal(raw, &c); err != nil {
				t.Fatalf("case.json: %v", err)
			}
			// The request as JSON, to compare with what the SDK sends.
			var asSent struct {
				Request map[string]interface{} `json:"request"`
			}
			if err := json.Unmarshal(raw, &asSent); err != nil {
				t.Fatal(err)
			}

			var sent map[string]interface{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/agent/authorize" {
					http.NotFound(w, r)
					return
				}
				b, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(b, &sent)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(c.EngineResponse)
			}))
			defer srv.Close()

			client := NewClient(ClientConfig{BaseURL: srv.URL})
			dec, err := client.Authorize(context.Background(), AuthorizeRequest{
				Tool:       c.Request.Action,
				Actor:      c.Request.Actor,
				Confidence: c.Request.Confidence,
			})
			if err != nil {
				t.Fatalf("authorize: %v", err)
			}

			// The SDK sends the case's request.
			if !reflect.DeepEqual(sent, asSent.Request) {
				t.Errorf("request body = %v, want %v", sent, asSent.Request)
			}
			if dec.Decision != c.Expect.Decision {
				t.Errorf("decision = %q, want %q", dec.Decision, c.Expect.Decision)
			}
			if dec.Allowed() != c.Expect.Allowed {
				t.Errorf("Allowed() = %v, want %v", dec.Allowed(), c.Expect.Allowed)
			}
			if !strings.Contains(dec.Reason, c.Expect.ReasonContains) {
				t.Errorf("reason = %q, want it to contain %q", dec.Reason, c.Expect.ReasonContains)
			}
			if dec.DowngradedScope != c.Expect.DowngradedScope {
				t.Errorf("downgraded scope = %q, want %q", dec.DowngradedScope, c.Expect.DowngradedScope)
			}
			if r := c.Expect.Redirect; r != nil {
				if !dec.Computed() || dec.SafeTool == nil || *dec.SafeTool != r.Tool || !reflect.DeepEqual(dec.SafeArgs, r.Args) {
					t.Errorf("want a redirect to %s %v, got computed=%v safeTool=%v safeArgs=%v", r.Tool, r.Args, dec.Computed(), dec.SafeTool, dec.SafeArgs)
				}
			} else if dec.Computed() || dec.SafeTool != nil {
				t.Errorf("want no redirect, got safeTool=%v", dec.SafeTool)
			}
		})
	}
}
