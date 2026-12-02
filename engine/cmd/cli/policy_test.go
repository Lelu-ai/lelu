package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/simulate"
)

const (
	replayLog      = "testdata/replay/shadow-audit.jsonl"
	replayCurrent  = "testdata/replay/current.yaml"
	replayProposed = "testdata/replay/proposed.yaml"
	replayJWKS     = "testdata/replay/jwks.json"
)

func runReplay(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runPolicyReplay(args, &out, &errb, time.Now())
	return code, out.String(), errb.String()
}

type replayJSON struct {
	Before string `json:"before_source"`
	Verify string `json:"verify"`
	simulate.ReplayResult
}

func runReplayJSON(t *testing.T, args ...string) (int, replayJSON) {
	t.Helper()
	code, out, errs := runReplay(t, append(args, "--json")...)
	var r replayJSON
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("decode JSON (exit %d, stderr %q): %v\n%s", code, errs, err, out)
	}
	return code, r
}

func changeCount(r replayJSON, action, before, after string) int {
	for _, g := range r.Changes {
		if g.Action == action && g.Before == before && g.After == after {
			return g.Count
		}
	}
	return 0
}

func TestPolicyReplay_AgainstRecordedDecisions(t *testing.T) {
	code, r := runReplayJSON(t, "--audit", replayLog, "--policy", replayProposed)
	if code != replayOK {
		t.Fatalf("exit %d", code)
	}
	s := r.Summary
	if r.Before != "recorded" {
		t.Errorf("before_source = %q", r.Before)
	}
	if s.Decisions != 15 || s.Replayed != 12 || s.NotReplayable != 3 {
		t.Errorf("decisions/replayed/not replayable = %d/%d/%d, want 15/12/3", s.Decisions, s.Replayed, s.NotReplayable)
	}
	if s.NewlyDenied != 4 || s.Changed != 4 {
		t.Errorf("newly denied %d, changed %d; want 4 and 4", s.NewlyDenied, s.Changed)
	}
	if got := changeCount(r, "send_email", "review", "deny"); got != 2 {
		t.Errorf("send_email review→deny = %d, want 2", got)
	}
	if got := changeCount(r, "close_ticket", "allow", "deny"); got != 2 {
		t.Errorf("close_ticket allow→deny = %d, want 2", got)
	}
	// The recorded column is what the shadow-mode engine would have enforced.
	if s.Recorded["allow"] != 7 || s.Recorded["review"] != 4 || s.Recorded["deny"] != 3 || s.Recorded["read_only"] != 1 {
		t.Errorf("recorded = %v", s.Recorded)
	}
	// Under the proposed policy: the three recorded denials plus four new ones.
	if s.Proposed["deny"] != 7 || s.Proposed["review"] != 2 {
		t.Errorf("proposed = %v, want deny 7 and review 2", s.Proposed)
	}
	for _, g := range r.Changes {
		if len(g.Examples) == 0 {
			t.Errorf("change %s %s→%s has no example trace ids", g.Action, g.Before, g.After)
		}
	}
}

func TestPolicyReplay_NotReplayableReasons(t *testing.T) {
	_, r := runReplayJSON(t, "--audit", replayLog, "--policy", replayProposed)
	reasons := map[string]string{}
	for _, it := range r.Items {
		if it.NotReplayed != "" {
			reasons[it.Action+"/"+it.Recorded] = it.NotReplayed
		}
	}
	if !strings.Contains(reasons["refund_payment/review"], "max_refund_amount") {
		t.Errorf("refund reason = %q", reasons["refund_payment/review"])
	}
	// The injection denial and the missing-confidence denial carry no input_hash.
	if !strings.Contains(reasons["read_ticket/deny"], "outside the policy pipeline") {
		t.Errorf("injection reason = %q", reasons["read_ticket/deny"])
	}
	if !strings.Contains(reasons["update_ticket/deny"], "outside the policy pipeline") {
		t.Errorf("missing-confidence reason = %q", reasons["update_ticket/deny"])
	}
}

func TestPolicyReplay_WithCurrentPolicy(t *testing.T) {
	code, r := runReplayJSON(t, "--audit", replayLog, "--policy", replayProposed, "--current", replayCurrent)
	if code != replayOK {
		t.Fatalf("exit %d", code)
	}
	if r.Before != "current_policy" {
		t.Errorf("before_source = %q", r.Before)
	}
	if r.Summary.NewlyDenied != 4 {
		t.Errorf("newly denied = %d, want 4", r.Summary.NewlyDenied)
	}
	// Current against itself changes nothing.
	_, same := runReplayJSON(t, "--audit", replayLog, "--policy", replayCurrent, "--current", replayCurrent)
	if same.Summary.Changed != 0 || same.Summary.Replayed != 12 {
		t.Errorf("current vs current: changed %d, replayed %d", same.Summary.Changed, same.Summary.Replayed)
	}
}

func TestPolicyReplay_FailOnNewDeny(t *testing.T) {
	code, out, _ := runReplay(t, "--audit", replayLog, "--policy", replayProposed, "--fail-on-new-deny")
	if code != replayFailed {
		t.Fatalf("exit %d, want %d", code, replayFailed)
	}
	if !strings.Contains(out, "--fail-on-new-deny: 4 decision(s) would become deny") {
		t.Errorf("output:\n%s", out)
	}
	if code, _, _ := runReplay(t, "--audit", replayLog, "--policy", replayCurrent, "--fail-on-new-deny"); code != replayOK {
		t.Errorf("unchanged policy: exit %d", code)
	}
}

func TestPolicyReplay_Filters(t *testing.T) {
	_, byAction := runReplayJSON(t, "--audit", replayLog, "--policy", replayProposed, "--action", "send_*")
	if byAction.Summary.Decisions != 2 || byAction.Summary.NewlyDenied != 2 {
		t.Errorf("--action send_*: %+v", byAction.Summary)
	}
	_, byActor := runReplayJSON(t, "--audit", replayLog, "--policy", replayProposed, "--actor", "triage_bot")
	if byActor.Summary.Decisions != 1 {
		t.Errorf("--actor triage_bot: decisions %d", byActor.Summary.Decisions)
	}
	_, future := runReplayJSON(t, "--audit", replayLog, "--policy", replayProposed, "--since", "2999-01-01T00:00:00Z")
	if future.Summary.Decisions != 0 {
		t.Errorf("--since in the future: decisions %d", future.Summary.Decisions)
	}
}

func TestPolicyReplay_RegoReadingArgsIsNotReplayable(t *testing.T) {
	code, r := runReplayJSON(t, "--audit", replayLog, "--policy", "testdata/replay/args.rego")
	if code != replayOK {
		t.Fatalf("exit %d", code)
	}
	if r.Summary.Replayed != 0 || r.Summary.NotReplayable != 15 {
		t.Errorf("replayed %d, not replayable %d; want 0 and 15", r.Summary.Replayed, r.Summary.NotReplayable)
	}
}

func TestPolicyReplay_Verify(t *testing.T) {
	code, r := runReplayJSON(t, "--audit", replayLog, "--policy", replayProposed, "--verify", "--jwks", replayJWKS)
	if code != replayOK || !strings.HasPrefix(r.Verify, "OK") {
		t.Fatalf("exit %d, verify %q", code, r.Verify)
	}

	// Flip one recorded decision: verification fails, the replay still runs.
	raw, err := os.ReadFile(replayLog)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(raw), `"decision":"denied"`, `"decision":"allowed"`, 1)
	if tampered == string(raw) {
		t.Fatal("fixture has no denied decision to flip")
	}
	p := filepath.Join(t.TempDir(), "tampered.jsonl")
	if err := os.WriteFile(p, []byte(tampered), 0o644); err != nil {
		t.Fatal(err)
	}
	code, r = runReplayJSON(t, "--audit", p, "--policy", replayProposed, "--verify", "--jwks", replayJWKS)
	if code != replayFailed || !strings.HasPrefix(r.Verify, "FAILED") {
		t.Errorf("tampered: exit %d, verify %q", code, r.Verify)
	}
	if r.Summary.Decisions != 15 {
		t.Errorf("tampered log should still be replayed, decisions %d", r.Summary.Decisions)
	}
}

func TestPolicyReplay_HumanOutput(t *testing.T) {
	code, out, _ := runReplay(t, "--audit", replayLog, "--policy", replayProposed)
	if code != replayOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{
		"Before: the decision the engine recorded",
		"newly deny:   4",
		"Stopped or held (deny, review, compute): 7 recorded, 9 under the proposed policy.",
		"send_email",
		"Not replayable",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestPolicyReplay_UsageErrors(t *testing.T) {
	cases := [][]string{
		{},
		{"--audit", replayLog},
		{"--policy", replayProposed},
		{"--audit", replayLog, "--policy", "testdata/replay/missing.yaml"},
		{"--audit", replayLog, "--policy", replayProposed, "--verify"},
		{"--audit", replayLog, "--policy", replayProposed, "--since", "yesterday"},
		{"--audit", replayLog, "--policy", replayProposed, "extra"},
	}
	for _, c := range cases {
		if code, _, _ := runReplay(t, c...); code != replayUsage {
			t.Errorf("%v: exit %d, want %d", c, code, replayUsage)
		}
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	got, err := parseSince("720h", now)
	if err != nil || !got.Equal(now.Add(-720*time.Hour)) {
		t.Errorf("720h: %v %v", got, err)
	}
	got, err = parseSince("2026-11-01T00:00:00Z", now)
	if err != nil || got.Month() != time.November {
		t.Errorf("rfc3339: %v %v", got, err)
	}
	if _, err := parseSince("-1h", now); err == nil {
		t.Error("negative duration accepted")
	}
}
