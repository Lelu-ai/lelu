package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPolicyEvaluate_DenyGuidancePropagated(t *testing.T) {
	ps := &PolicySet{
		DestructiveCommands: []destructiveRule{
			{
				Name:         "recursive-force-delete",
				Command:      "rm",
				RequireFlags: []string{"r"},
				Severity:     "deny_if_protected",
				Guidance:     "Remove only specific temporary files inside the workspace instead.",
			},
		},
		ProtectedPaths: []protectedPathRule{
			{Name: ".env"},
		},
	}

	a := AnalyzeCommand("rm -rf .env", "/tmp/project", nil)
	d := ps.Evaluate(a, "/Users/test")
	if d.Outcome != OutcomeDeny {
		t.Fatalf("outcome = %q, want deny", d.Outcome)
	}
	if d.Guidance != "Remove only specific temporary files inside the workspace instead." {
		t.Errorf("guidance = %q, want rule guidance", d.Guidance)
	}
}

// The issue's case (#477): a force push is blocked, the agent is told to use a
// branch instead, and that push goes through without asking anyone.
func TestEngine_ForcePushGuidesToANewBranch(t *testing.T) {
	engine, dir := newTestEngine(t, false)
	bash := func(cmd string) Response {
		return engine.Decide(Request{
			SessionID: "s1", Tool: "Bash", Command: cmd, Cwd: "/home/testuser/project",
			Env: map[string]string{"HOME": "/home/testuser"},
		})
	}

	r := bash("git push --force origin main")
	if r.Outcome != OutcomeDeny || r.Guidance != "Push to a new branch and open a pull request instead." {
		t.Fatalf("force push = %+v, want deny with guidance", r)
	}
	if strings.Contains(r.Reason, stopAndTell) {
		t.Errorf("reason tells the agent to stop, but the guidance names another way: %q", r.Reason)
	}
	if r := bash("git push -u origin fix/new-branch"); r.Outcome != OutcomeAllow {
		t.Errorf("push to a new branch = %+v, want allow", r)
	}
	// A person can still approve a rewrite with the safer flag.
	if r := bash("git push --force-with-lease origin fix/new-branch"); r.Outcome != OutcomeAsk {
		t.Errorf("force-with-lease = %+v, want ask", r)
	}
	// A deny without guidance still tells the agent to stop.
	if r := bash("rm -rf ~/"); r.Outcome != OutcomeDeny || !strings.HasSuffix(r.Reason, stopAndTell) {
		t.Errorf("home delete = %+v, want deny ending in %q", r, stopAndTell)
	}

	data, err := os.ReadFile(filepath.Join(dir, "ledger.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if first := strings.SplitN(string(data), "\n", 2)[0]; !strings.Contains(first, `"guidance":"Push to a new branch and open a pull request instead."`) {
		t.Errorf("ledger should record the guidance; got: %s", first)
	}
}
