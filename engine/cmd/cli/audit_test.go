package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(name string) string { return filepath.Join("testdata", "audit", name) }

func runVerify(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runAudit(append([]string{"verify"}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestAuditVerify_Fixtures(t *testing.T) {
	jwks := fixture("jwks.json")
	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantOut  []string
	}{
		{
			name:     "valid chain with high-water is verified and complete",
			args:     []string{fixture("valid.jsonl"), "--jwks", jwks, "--high-water", "5"},
			wantCode: exitVerified,
			wantOut:  []string{"Signatures and links: OK", "Gaps: none", "Tail: OK", "Result: VERIFIED and complete"},
		},
		{
			name:     "valid chain with the state file",
			args:     []string{fixture("valid.jsonl"), "--jwks", jwks, "--state", fixture("chain-state.json")},
			wantCode: exitVerified,
			wantOut:  []string{"Result: VERIFIED and complete"},
		},
		{
			name:     "valid chain without high-water is not certified",
			args:     []string{"--jwks", jwks, fixture("valid.jsonl")},
			wantCode: exitVerified,
			wantOut:  []string{"Tail: NOT CHECKED", "not certified complete"},
		},
		{
			name:     "edited event",
			args:     []string{fixture("edited.jsonl"), "--jwks", jwks},
			wantCode: exitFailed,
			wantOut:  []string{"event #3 (seq 4): signature does not match the content: this event was edited", "event #4 (seq 5): prev_hash does not match", "Result: FAILED"},
		},
		{
			name:     "removed event",
			args:     []string{fixture("gap.jsonl"), "--jwks", jwks},
			wantCode: exitFailed,
			wantOut:  []string{"1 event(s) missing between seq 2 and 4", "event #2 (seq 4): prev_hash does not match", "Result: FAILED"},
		},
		{
			name:     "reordered events",
			args:     []string{fixture("reordered.jsonl"), "--jwks", jwks},
			wantCode: exitFailed,
			wantOut:  []string{"Order: FAILED", "event #2 has seq 2 after seq 3", "Gaps: none", "Result: FAILED"},
		},
		{
			name:     "truncated tail",
			args:     []string{fixture("truncated.jsonl"), "--jwks", jwks, "--high-water", "5"},
			wantCode: exitFailed,
			wantOut:  []string{"Signatures and links: OK", "Tail: FAILED, 2 event(s) missing after the last one", "Result: FAILED"},
		},
		{
			name:     "truncation is invisible without high-water, and says so",
			args:     []string{fixture("truncated.jsonl"), "--jwks", jwks},
			wantCode: exitVerified,
			wantOut:  []string{"Tail: NOT CHECKED"},
		},
		{
			name:     "unsigned mode still sees gaps",
			args:     []string{fixture("gap.jsonl"), "--no-signatures"},
			wantCode: exitFailed,
			wantOut:  []string{"Signatures: NOT CHECKED", "1 event(s) missing between seq 2 and 4"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runVerify(t, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.wantCode, out, errOut)
			}
			for _, want := range tc.wantOut {
				if !strings.Contains(out, want) {
					t.Errorf("output missing %q\n%s", want, out)
				}
			}
		})
	}
}

func TestAuditVerify_JSON(t *testing.T) {
	code, out, _ := runVerify(t, fixture("edited.jsonl"), "--jwks", fixture("jwks.json"), "--json")
	if code != exitFailed {
		t.Fatalf("exit %d, want %d", code, exitFailed)
	}
	var rep struct {
		Verified          bool `json:"verified"`
		FirstInvalidIndex int  `json:"first_invalid_index"`
		FailureCount      int  `json:"failure_count"`
		Failures          []struct {
			Index   int      `json:"index"`
			Reasons []string `json:"reasons"`
		} `json:"failures"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if rep.Verified || rep.FirstInvalidIndex != 3 || rep.FailureCount != 2 || rep.Failures[0].Reasons[0] != "bad_signature" {
		t.Fatalf("unexpected report: %+v", rep)
	}
}

func TestAuditVerify_WriterDiagnosticsAndNoise(t *testing.T) {
	valid, err := os.ReadFile(fixture("valid.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	mixed := "engine starting up\n" + string(valid) + `{"error":"audit sign failed","seq":6,"trace_id":"t","detail":"boom"}` + "\n"
	path := filepath.Join(t.TempDir(), "mixed.jsonl")
	if err := os.WriteFile(path, []byte(mixed), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runVerify(t, path, "--jwks", fixture("jwks.json"), "--high-water", "6")
	if code != exitFailed {
		t.Fatalf("an event the writer failed to log must fail the tail check; exit %d\n%s", code, out)
	}
	for _, want := range []string{"skipped 1 line(s) that are not JSON", "audit sign failed: boom", "Tail: FAILED, 1 event(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\n%s", want, out)
		}
	}
}

func TestAuditVerify_JWKSOverHTTP(t *testing.T) {
	jwks, err := os.ReadFile(fixture("jwks.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/jwks.json" {
			http.NotFound(w, r)
			return
		}
		w.Write(jwks)
	}))
	defer srv.Close()

	code, out, errOut := runVerify(t, fixture("valid.jsonl"), "--jwks", srv.URL+"/.well-known/jwks.json", "--high-water", "5")
	if code != exitVerified {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}

	code, _, errOut = runVerify(t, fixture("valid.jsonl"), "--jwks", srv.URL+"/missing")
	if code != exitUsage || !strings.Contains(errOut, "HTTP 404") {
		t.Fatalf("missing JWKS: exit %d, stderr %q", code, errOut)
	}
}

func TestAuditVerify_RejectsPlainHTTPToRemoteHost(t *testing.T) {
	code, _, errOut := runVerify(t, fixture("valid.jsonl"), "--jwks", "http://example.com/.well-known/jwks.json")
	if code != exitUsage || !strings.Contains(errOut, "plain http is accepted only for localhost") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestAuditVerify_UsageErrors(t *testing.T) {
	jwks := fixture("jwks.json")
	for name, args := range map[string][]string{
		"no file":            {"--jwks", jwks},
		"two files":          {fixture("valid.jsonl"), fixture("gap.jsonl"), "--jwks", jwks},
		"no key":             {fixture("valid.jsonl")},
		"key and no-sigs":    {fixture("valid.jsonl"), "--jwks", jwks, "--no-signatures"},
		"high-water + state": {fixture("valid.jsonl"), "--jwks", jwks, "--high-water", "5", "--state", fixture("chain-state.json")},
		"missing log":        {"does-not-exist.jsonl", "--jwks", jwks},
		"bad jwks":           {fixture("valid.jsonl"), "--jwks", fixture("valid.jsonl")},
	} {
		t.Run(name, func(t *testing.T) {
			if code, out, errOut := runVerify(t, args...); code != exitUsage {
				t.Fatalf("exit %d, want %d\n%s\n%s", code, exitUsage, out, errOut)
			}
		})
	}
	var out, errOut bytes.Buffer
	if code := runAudit([]string{"frobnicate"}, &out, &errOut); code != exitUsage {
		t.Fatalf("unknown subcommand: exit %d", code)
	}
}

func TestAuditVerify_UnsignedBefore(t *testing.T) {
	// Without its first signature the valid log looks like one whose signing
	// began at event 2, so the check fails, names that number, and passes only
	// when the caller states it.
	raw, err := os.ReadFile(fixture("valid.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	first, rest, _ := strings.Cut(string(raw), "\n")
	var e map[string]any
	if err := json.Unmarshal([]byte(first), &e); err != nil {
		t.Fatal(err)
	}
	delete(e, "signature")
	line, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "late.jsonl")
	if err := os.WriteFile(log, []byte(string(line)+"\n"+rest), 0o600); err != nil {
		t.Fatal(err)
	}

	code, out, _ := runVerify(t, log, "--jwks", fixture("jwks.json"))
	if code != exitFailed || !strings.Contains(out, "--unsigned-before 2") {
		t.Fatalf("exit %d, want %d and a hint\n%s", code, exitFailed, out)
	}
	code, out, _ = runVerify(t, log, "--jwks", fixture("jwks.json"), "--unsigned-before", "2")
	if code != exitVerified || !strings.Contains(out, "1 event(s) from before signing began") {
		t.Fatalf("exit %d, want %d\n%s", code, exitVerified, out)
	}
	if code, _, _ = runVerify(t, log, "--no-signatures", "--unsigned-before", "2"); code != exitUsage {
		t.Fatalf("exit %d for both options, want %d", code, exitUsage)
	}
}
