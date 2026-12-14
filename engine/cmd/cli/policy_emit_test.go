package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// `policy replay --emit-cases` (#236): replayed decisions become test cases
// that pass against the replayed policy.

func TestReplayEmitCases_RoundTripsThroughPolicyTest(t *testing.T) {
	out := filepath.Join(t.TempDir(), "cases.yaml")
	var stdout, stderr bytes.Buffer
	code := runPolicyReplay([]string{"--audit", replayLog, "--policy", replayProposed, "--emit-cases", out}, &stdout, &stderr, time.Now())
	if code != replayOK {
		t.Fatalf("replay exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "wrote ") {
		t.Fatalf("no write notice: %q", stderr.String())
	}
	body, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "# recorded: ") {
		t.Fatalf("cases lack their source comments:\n%s", body)
	}

	if code, o, e := runPT(t, "--policy", replayProposed, "--cases", out); code != policyTestOK {
		t.Fatalf("emitted cases must pass against the replayed policy (exit %d)\n%s\n%s", code, o, e)
	}
	// Against the other policy some of them fail: they pin the proposed one.
	if code, _, _ := runPT(t, "--policy", replayCurrent, "--cases", out); code != policyTestFailed {
		t.Fatalf("emitted cases should fail against a different policy, exit %d", code)
	}
}

func TestReplayEmitCases_LimitAndDedup(t *testing.T) {
	dir := t.TempDir()
	one := filepath.Join(dir, "one.yaml")
	var stdout, stderr bytes.Buffer
	if code := runPolicyReplay([]string{"--audit", replayLog, "--policy", replayProposed, "--emit-cases", one, "--emit-cases-limit", "1"}, &stdout, &stderr, time.Now()); code != replayOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	cases, err := readPolicyTestCases(one)
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 1 {
		t.Fatalf("limit 1 wrote %d cases", len(cases))
	}

	// Duplicate requests collapse to one case.
	all := filepath.Join(dir, "all.yaml")
	stderr.Reset()
	if code := runPolicyReplay([]string{"--audit", replayLog, "--policy", replayProposed, "--emit-cases", all}, &stdout, &stderr, time.Now()); code != replayOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	got, err := readPolicyTestCases(all)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range got {
		c.Name = "" // names carry the trace ID; compare the request and expectation
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if seen[string(b)] {
			t.Fatalf("duplicate case written: %s", b)
		}
		seen[string(b)] = true
	}

	stderr.Reset()
	if code := runPolicyReplay([]string{"--audit", replayLog, "--policy", replayProposed, "--emit-cases", all, "--emit-cases-limit", "0"}, &stdout, &stderr, time.Now()); code != replayUsage {
		t.Fatalf("limit 0 must be a usage error, exit %d", code)
	}
}
