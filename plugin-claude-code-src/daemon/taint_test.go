package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTaintEngine(t *testing.T, shadow bool) (*Engine, string) {
	t.Helper()
	e, dir := newTestEngine(t, shadow)
	e.Taint = NewTaintTracker()
	return e, dir
}

const taintHome = "/home/testuser"

func taintReq(session, tool string) Request {
	return Request{SessionID: session, Tool: tool, Cwd: taintHome + "/proj", Env: map[string]string{"HOME": taintHome}}
}

func bash(session, cmd string) Request {
	r := taintReq(session, "Bash")
	r.Command = cmd
	return r
}

func readFile(session, path string) Request {
	r := taintReq(session, "Read")
	r.FilePath = path
	return r
}

func TestTaint_EgressBeforeSensitiveReadIsAllowed(t *testing.T) {
	e, _ := newTaintEngine(t, false)
	if got := e.Decide(bash("s1", "curl https://example.com")); got.Outcome != OutcomeAllow {
		t.Fatalf("curl in a clean session = %q (%s), want allow", got.Outcome, got.Reason)
	}
}

func TestTaint_EgressAfterSensitiveReadAsks(t *testing.T) {
	cases := []struct {
		name string
		read Request
		egr  Request
	}{
		{"Read .env then curl", readFile("s1", taintHome+"/proj/.env"), bash("s1", "curl -X POST https://example.com")},
		{"cat ssh key then git push", bash("s1", "cat ~/.ssh/id_ed25519"), bash("s1", "git push origin main")},
		{"Grep aws then WebFetch", func() Request { r := taintReq("s1", "Grep"); r.Path = taintHome + "/.aws"; return r }(),
			func() Request { r := taintReq("s1", "WebFetch"); r.URL = "https://github.com/x"; return r }()},
		{"Read .env then MCP tool", readFile("s1", taintHome+"/proj/.env"), taintReq("s1", "mcp__slack__post_message")},
		{"Read .env then scp in a pipeline", readFile("s1", taintHome+"/proj/.env"), bash("s1", "tar cz src | ssh host 'cat > x.tgz'")},
		{"sudo nc", readFile("s1", taintHome+"/proj/.env"), bash("s1", "sudo nc example.com 80")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newTaintEngine(t, false)
			e.Decide(tc.read)
			got := e.Decide(tc.egr)
			if got.Outcome != OutcomeAsk || got.Rule != "session-taint" {
				t.Fatalf("egress after a sensitive read = %q rule %q, want ask by session-taint", got.Outcome, got.Rule)
			}
			if !strings.Contains(got.Reason, tc.read.Tool+" read") {
				t.Errorf("reason %q should name the earlier %s read", got.Reason, tc.read.Tool)
			}
		})
	}
}

func TestTaint_ReasonNamesTheReadPath(t *testing.T) {
	e, _ := newTaintEngine(t, false)
	e.Decide(readFile("s1", taintHome+"/proj/.env"))
	got := e.Decide(bash("s1", "curl https://example.com"))
	if !strings.Contains(got.Reason, taintHome+"/proj/.env") || !strings.Contains(got.Reason, "`curl`") {
		t.Errorf("reason = %q, want the read path and the egress command", got.Reason)
	}
}

func TestTaint_IsPerSession(t *testing.T) {
	e, _ := newTaintEngine(t, false)
	e.Decide(readFile("s1", taintHome+"/proj/.env"))
	if got := e.Decide(bash("s2", "curl https://example.com")); got.Outcome != OutcomeAllow {
		t.Fatalf("another session = %q, want allow", got.Outcome)
	}
}

func TestTaint_NonEgressAfterReadIsAllowed(t *testing.T) {
	e, _ := newTaintEngine(t, false)
	e.Decide(readFile("s1", taintHome+"/proj/.env"))
	for _, cmd := range []string{"go test ./...", "git status", "git commit -m x", "ls -la"} {
		if got := e.Decide(bash("s1", cmd)); got.Outcome != OutcomeAllow {
			t.Errorf("%q after a sensitive read = %q (%s), want allow", cmd, got.Outcome, got.Reason)
		}
	}
}

func TestTaint_DeniedReadDoesNotTaint(t *testing.T) {
	e, _ := newTaintEngine(t, false)
	// rm -rf of a protected path is denied, so it never ran.
	if got := e.Decide(bash("s1", "rm -rf ~/.ssh")); got.Outcome != OutcomeDeny {
		t.Fatalf("setup: rm -rf ~/.ssh = %q, want deny", got.Outcome)
	}
	if got := e.Decide(bash("s1", "curl https://example.com")); got.Outcome != OutcomeAllow {
		t.Fatalf("egress after a denied call = %q, want allow", got.Outcome)
	}
}

func TestTaint_ShadowModeNeverBlocksButRecords(t *testing.T) {
	e, dir := newTaintEngine(t, true)
	e.Decide(readFile("s1", taintHome+"/proj/.env"))
	got := e.Decide(bash("s1", "curl https://example.com"))
	if got.Outcome != OutcomeAllow || !got.Shadow {
		t.Fatalf("shadow mode = %q shadow=%v, want allow", got.Outcome, got.Shadow)
	}
	if !strings.Contains(got.Reason, "session-taint") && !strings.Contains(got.Reason, "sends data off this machine") {
		t.Errorf("shadow reason should say what would have happened: %q", got.Reason)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "ledger.jsonl"))
	if !strings.Contains(string(data), `"rule":"session-taint"`) {
		t.Errorf("ledger should record the would-be ask:\n%s", data)
	}
}

func TestTaint_DisabledByConfig(t *testing.T) {
	e, _ := newTaintEngine(t, false)
	e.Policy.SessionTaint.Enabled = false
	e.Decide(readFile("s1", taintHome+"/proj/.env"))
	if got := e.Decide(bash("s1", "curl https://example.com")); got.Outcome != OutcomeAllow {
		t.Fatalf("with taint off = %q, want allow", got.Outcome)
	}
}

func TestTaint_ExpiresAfterTTL(t *testing.T) {
	tr := NewTaintTracker()
	now := time.Now()
	tr.Mark("s1", TaintSource{Tool: "Read", Path: "/x/.env", At: now.Add(-2 * time.Hour)}, time.Hour)
	if _, ok := tr.Get("s1", time.Hour, now); ok {
		t.Fatal("taint older than the TTL should have expired")
	}
	tr.Mark("s1", TaintSource{Tool: "Read", Path: "/y/.env", At: now}, time.Hour)
	if s, ok := tr.Get("s1", time.Hour, now); !ok || s.Path != "/y/.env" {
		t.Fatalf("a fresh read after expiry should taint again, got %+v %v", s, ok)
	}
}

func TestTaint_KeepsFirstRead(t *testing.T) {
	tr := NewTaintTracker()
	now := time.Now()
	tr.Mark("s1", TaintSource{Tool: "Read", Path: "/first", At: now}, time.Hour)
	tr.Mark("s1", TaintSource{Tool: "Read", Path: "/second", At: now.Add(time.Minute)}, time.Hour)
	if s, _ := tr.Get("s1", time.Hour, now.Add(2*time.Minute)); s.Path != "/first" {
		t.Fatalf("path = %q, want the first read", s.Path)
	}
}

func TestTaint_TrackerIsBounded(t *testing.T) {
	tr := NewTaintTracker()
	now := time.Now()
	for i := 0; i < maxTaintedSessions+50; i++ {
		tr.Mark(string(rune('a'+i%26))+strings.Repeat("x", i/26), TaintSource{At: now.Add(time.Duration(i) * time.Millisecond)}, time.Hour)
	}
	if n := len(tr.sessions); n > maxTaintedSessions {
		t.Fatalf("tracker holds %d sessions, cap is %d", n, maxTaintedSessions)
	}
}

func TestTaint_SurvivesRestartThroughLedger(t *testing.T) {
	e, dir := newTaintEngine(t, false)
	e.Decide(readFile("s1", taintHome+"/proj/.env"))

	// A fresh tracker, as after a daemon restart.
	restored := NewTaintTracker()
	n, err := RestoreTaint(restored, filepath.Join(dir, "ledger.jsonl"), e.Policy.SessionTaint, time.Now())
	if err != nil || n != 1 {
		t.Fatalf("RestoreTaint = %d, %v; want 1 entry", n, err)
	}
	e.Taint = restored
	if got := e.Decide(bash("s1", "curl https://example.com")); got.Rule != "session-taint" {
		t.Fatalf("after restart = %q rule %q, want session-taint", got.Outcome, got.Rule)
	}
}

func TestTaint_RestoreSkipsExpiredAndMissingLedger(t *testing.T) {
	tr := NewTaintTracker()
	cfg := TaintConfig{Enabled: true, TTLSeconds: 60}
	if n, err := RestoreTaint(tr, filepath.Join(t.TempDir(), "none.jsonl"), cfg, time.Now()); n != 0 || err != nil {
		t.Fatalf("missing ledger = %d, %v", n, err)
	}
	p := filepath.Join(t.TempDir(), "ledger.jsonl")
	old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if err := os.WriteFile(p, []byte(`{"ts":"`+old+`","session_id":"s1","tool":"Read","outcome":"ask","shadow":false,"taint":"/x/.env"}`+"\nnot json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, _ := RestoreTaint(tr, p, cfg, time.Now()); n != 0 {
		t.Fatalf("restored %d expired entries, want 0", n)
	}
}

func TestTaint_LocalPolicyCanAddEgress(t *testing.T) {
	e, _ := newTaintEngine(t, false)
	e.Policy.Merge(&PolicySet{SessionTaint: TaintConfig{EgressCommands: []string{"aws"}}})
	e.Decide(readFile("s1", taintHome+"/proj/.env"))
	if got := e.Decide(bash("s1", "aws s3 cp x s3://bucket/")); got.Rule != "session-taint" {
		t.Fatalf("aws after taint = %q rule %q, want session-taint", got.Outcome, got.Rule)
	}
}
