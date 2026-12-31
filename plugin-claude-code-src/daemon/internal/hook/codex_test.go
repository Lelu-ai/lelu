package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	lelu "github.com/lelu-ai/lelu/plugin-claude-code-src/daemon"
)

// Fixtures follow codex-rs/hooks/schema/generated/pre-tool-use.command.input.schema.json
// at openai/codex 312c85a399a2387ee777bb37eca063c34aedde10. Every required
// field is present, as Codex sends it.
func codexFixture(t *testing.T, toolName string, toolInput string) codexInput {
	t.Helper()
	raw := `{
  "session_id": "019a-session",
  "turn_id": "turn-1",
  "transcript_path": null,
  "cwd": "/home/testuser/project",
  "hook_event_name": "PreToolUse",
  "model": "gpt-5-codex",
  "permission_mode": "default",
  "tool_name": "` + toolName + `",
  "tool_use_id": "call-1",
  "tool_input": ` + toolInput + `
}`
	var in codexInput
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		t.Fatalf("fixture does not parse: %v", err)
	}
	return in
}

func TestCodexRequests_Bash(t *testing.T) {
	reqs := codexRequests(codexFixture(t, "Bash", `{"command":"git status"}`))
	if len(reqs) != 1 || reqs[0].Tool != "Bash" || reqs[0].Command != "git status" {
		t.Fatalf("got %+v", reqs)
	}
	if reqs[0].SessionID != "019a-session" || reqs[0].Cwd != "/home/testuser/project" {
		t.Errorf("session or cwd not carried over: %+v", reqs[0])
	}
}

func TestCodexRequests_BashArgv(t *testing.T) {
	cases := map[string]string{
		// The [shell, -lc, script] wrapper is unwrapped to the script.
		`["bash","-lc","rm -rf ~"]`:  `rm -rf ~`,
		`["/bin/sh","-c","ls; pwd"]`: `ls; pwd`,
		// Any other argv is joined with quoting.
		`["git","commit","-m","fix it"]`: `git commit -m 'fix it'`,
		`["echo","it's"]`:                `echo 'it'\''s'`,
	}
	for argv, want := range cases {
		reqs := codexRequests(codexFixture(t, "Bash", `{"command":`+argv+`}`))
		if reqs[0].Tool != "Bash" || reqs[0].Command != want {
			t.Errorf("%s: Command = %q, want %q", argv, reqs[0].Command, want)
		}
	}
}

func TestCodexRequests_UnreadableBashIsNotAnEmptyCommand(t *testing.T) {
	// An empty Bash command is allowed, so an unreadable one must not become
	// one.
	for _, input := range []string{`{}`, `{"command":""}`, `{"command":42}`, `"not an object"`} {
		reqs := codexRequests(codexFixture(t, "Bash", input))
		if reqs[0].Tool == "Bash" {
			t.Errorf("tool_input %s became a Bash request: %+v", input, reqs[0])
		}
	}
}

func TestPatchFiles(t *testing.T) {
	patch := "*** Begin Patch\n" +
		"*** Add File: src/new.go\n+package src\n" +
		"*** Update File: README.md\n*** Move to: docs/README.md\n@@\n-old\n+new\n" +
		"*** Delete File: /home/testuser/.codex/hooks.json\n" +
		"*** End Patch\n"
	got := patchFiles(patch)
	want := []patchFile{
		{"src/new.go", "Write"},
		{"README.md", "Edit"},
		{"docs/README.md", "Write"},
		{"/home/testuser/.codex/hooks.json", "Edit"},
	}
	if len(got) != len(want) {
		t.Fatalf("patchFiles = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("file %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCodexRequests_ApplyPatchChecksEveryFileAsAnEdit(t *testing.T) {
	patch := "*** Begin Patch\\n*** Update File: main.go\\n@@\\n-a\\n+b\\n*** Add File: /tmp/x.txt\\n+x\\n*** End Patch"
	reqs := codexRequests(codexFixture(t, "apply_patch", `{"command":"`+patch+`"}`))
	if len(reqs) != 2 {
		t.Fatalf("got %d requests, want 2: %+v", len(reqs), reqs)
	}
	if reqs[0].Tool != "Edit" || reqs[0].FilePath != "/home/testuser/project/main.go" {
		t.Errorf("relative path not resolved against cwd: %+v", reqs[0])
	}
	if reqs[1].Tool != "Write" || reqs[1].FilePath != "/tmp/x.txt" {
		t.Errorf("added file: %+v", reqs[1])
	}
}

func TestCodexRequests_UnreadablePatchGoesToAPerson(t *testing.T) {
	reqs := codexRequests(codexFixture(t, "apply_patch", `{"command":"not a patch"}`))
	if len(reqs) != 1 || reqs[0].Tool != "apply_patch" {
		t.Fatalf("got %+v", reqs)
	}
}

func TestCodexRequests_MCPAndSpawnAgent(t *testing.T) {
	mcp := codexRequests(codexFixture(t, "mcp__memory__create_entities", `{"entities":[{"name":"Ada"}]}`))
	if mcp[0].Tool != "mcp__memory__create_entities" {
		t.Errorf("MCP tool name changed: %+v", mcp[0])
	}
	agent := codexRequests(codexFixture(t, "spawn_agent", `{"message":"hi"}`))
	if agent[0].Tool != "Agent" {
		t.Errorf("spawn_agent should map to Agent: %+v", agent[0])
	}
}

// Codex's output schema (pre-tool-use.command.output.schema.json) has
// additionalProperties false, and Codex fails open on "ask" and on "allow"
// without updatedInput. The adapter must only ever emit "deny".
func TestCodexDecisionFor_OnlyDenyBlocks(t *testing.T) {
	cases := []struct {
		name      string
		resp      lelu.Response
		wantPrint bool
		wantDeny  bool
		wantInRsn string
	}{
		{"deny", lelu.Response{Outcome: lelu.OutcomeDeny, Reason: "destructive"}, true, true, "destructive"},
		{"ask becomes deny", lelu.Response{Outcome: lelu.OutcomeAsk, Reason: "needs review"}, true, true, "Codex hooks cannot ask"},
		{"allow prints nothing", lelu.Response{Outcome: lelu.OutcomeAllow}, false, false, ""},
		{"shadow catch prints nothing", lelu.Response{Outcome: lelu.OutcomeAllow, Shadow: true, Reason: "[shadow mode] would have been deny: x"}, false, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, ok := codexDecisionFor(tc.resp)
			if ok != tc.wantPrint {
				t.Fatalf("print = %v, want %v", ok, tc.wantPrint)
			}
			d := out.HookSpecificOutput.PermissionDecision
			if d != "" && d != "deny" {
				t.Fatalf("emitted permissionDecision %q; Codex only honours deny", d)
			}
			if tc.wantDeny != (d == "deny") {
				t.Fatalf("deny = %v, want %v", d == "deny", tc.wantDeny)
			}
			if !strings.Contains(out.HookSpecificOutput.PermissionDecisionReason, tc.wantInRsn) {
				t.Errorf("reason %q does not contain %q", out.HookSpecificOutput.PermissionDecisionReason, tc.wantInRsn)
			}
			if ok {
				assertCodexOutputSchema(t, out)
			}
		})
	}
}

// assertCodexOutputSchema checks the JSON uses only fields Codex's output
// schema allows; it rejects anything else.
func assertCodexOutputSchema(t *testing.T, out hookOutput) {
	t.Helper()
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	allowedTop := map[string]bool{"continue": true, "decision": true, "hookSpecificOutput": true, "reason": true, "stopReason": true, "suppressOutput": true, "systemMessage": true}
	for k := range top {
		if !allowedTop[k] {
			t.Errorf("top-level field %q is not in Codex's output schema", k)
		}
	}
	var hso map[string]json.RawMessage
	if err := json.Unmarshal(top["hookSpecificOutput"], &hso); err != nil {
		t.Fatal(err)
	}
	allowedHSO := map[string]bool{"hookEventName": true, "permissionDecision": true, "permissionDecisionReason": true, "additionalContext": true, "updatedInput": true}
	for k := range hso {
		if !allowedHSO[k] {
			t.Errorf("hookSpecificOutput field %q is not in Codex's output schema", k)
		}
	}
	if string(hso["hookEventName"]) != `"PreToolUse"` {
		t.Errorf("hookEventName = %s", hso["hookEventName"])
	}
}

func TestCodexCannotCheck_ClosedBlocksAndOpenWarns(t *testing.T) {
	closed := codexCannotCheck("daemon down", true)
	if closed.HookSpecificOutput.PermissionDecision != "deny" || closed.SystemMessage == "" {
		t.Errorf("fail closed should block and tell the user: %+v", closed)
	}
	open := codexCannotCheck("daemon down", false)
	if open.HookSpecificOutput.PermissionDecision != "" || open.SystemMessage == "" {
		t.Errorf("fail open should take no decision but tell the user: %+v", open)
	}
	assertCodexOutputSchema(t, closed)
	assertCodexOutputSchema(t, open)
}

// End to end against the real engine and the shipped default policy: the
// shell analysis and path rules are the ones Claude Code gets.
func newTestEngine(t *testing.T, shadow bool) *lelu.Engine {
	t.Helper()
	policy, err := lelu.LoadPolicySet("../../../../plugin-claude-code/policies/defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := lelu.OpenLedger(filepath.Join(t.TempDir(), "ledger.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })
	return &lelu.Engine{
		Policy:     policy,
		Ledger:     ledger,
		Loop:       lelu.NewLoopTracker(),
		Budget:     lelu.NewBudgetTracker(),
		Home:       "/home/testuser",
		ShadowMode: func() bool { return shadow },
	}
}

func TestCodexOutputFor_EndToEnd(t *testing.T) {
	t.Setenv("HOME", "/home/testuser")
	t.Setenv("LELU_FAIL_CLOSED", "1")
	engine := newTestEngine(t, false)
	ask := func(r lelu.Request) (lelu.Response, error) { return engine.Decide(r), nil }

	cases := []struct {
		name      string
		tool      string
		input     string
		wantBlock bool
	}{
		{"plain command runs", "Bash", `{"command":"go test ./..."}`, false},
		{"rm -rf home is blocked", "Bash", `{"command":"rm -rf $HOME"}`, true},
		{"argv form is checked too", "Bash", `{"command":["bash","-lc","rm -rf ~/"]}`, true},
		{"ordinary patch runs", "apply_patch", `{"command":"*** Begin Patch\n*** Update File: main.go\n@@\n-a\n+b\n*** End Patch"}`, false},
		{"patch to the Codex hook config is blocked", "apply_patch", `{"command":"*** Begin Patch\n*** Update File: /home/testuser/.codex/hooks.json\n@@\n-a\n+b\n*** End Patch"}`, true},
		{"patch to Lelu's data dir is blocked", "apply_patch", `{"command":"*** Begin Patch\n*** Add File: /home/testuser/.lelu/claude-plugin/mode\n+shadow\n*** End Patch"}`, true},
		{"one bad file blocks the whole patch", "apply_patch", `{"command":"*** Begin Patch\n*** Update File: main.go\n@@\n-a\n+b\n*** Update File: /home/testuser/.codex/config.toml\n@@\n-a\n+b\n*** End Patch"}`, true},
		{"MCP tool runs", "mcp__memory__create_entities", `{"entities":[]}`, false},
		{"sub-agent runs", "spawn_agent", `{"message":"hi"}`, false},
		{"unknown tool is blocked", "some_new_tool", `{}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, ok := codexOutputFor(codexFixture(t, tc.tool, tc.input), ask)
			blocked := ok && out.HookSpecificOutput.PermissionDecision == "deny"
			if blocked != tc.wantBlock {
				t.Fatalf("blocked = %v, want %v (output %+v)", blocked, tc.wantBlock, out)
			}
		})
	}
}

func TestCodexOutputFor_ShadowModeNeverBlocksOrdinaryRules(t *testing.T) {
	t.Setenv("HOME", "/home/testuser")
	engine := newTestEngine(t, true)
	ask := func(r lelu.Request) (lelu.Response, error) { return engine.Decide(r), nil }

	out, ok := codexOutputFor(codexFixture(t, "Bash", `{"command":"rm -rf $HOME"}`), ask)
	if ok {
		t.Fatalf("shadow mode must print nothing, so the model isn't told what Lelu would have done: %+v", out)
	}
}

// Different patches to one file are not a loop; the same patch repeated is.
func TestCodexRequests_PatchHashTellsPatchesApart(t *testing.T) {
	patch := func(line string) lelu.Request {
		in := codexFixture(t, "apply_patch", `{"command":"*** Begin Patch\n*** Update File: main.go\n@@\n-a\n+`+line+`\n*** End Patch"}`)
		reqs := codexRequests(in)
		if len(reqs) != 1 {
			t.Fatalf("got %d requests, want 1", len(reqs))
		}
		return reqs[0]
	}
	if lelu.LoopKey(patch("b")) == lelu.LoopKey(patch("c")) {
		t.Error("two different patches to one file share a loop key")
	}
	if lelu.LoopKey(patch("b")) != lelu.LoopKey(patch("b")) {
		t.Error("the same patch must keep its loop key")
	}
}

func TestCodexOutputFor_DaemonDownFollowsFailMode(t *testing.T) {
	down := func(lelu.Request) (lelu.Response, error) { return lelu.Response{}, os.ErrNotExist }
	in := codexFixture(t, "Bash", `{"command":"ls"}`)

	t.Setenv("LELU_FAIL_CLOSED", "1")
	if out, _ := codexOutputFor(in, down); out.HookSpecificOutput.PermissionDecision != "deny" {
		t.Errorf("enforcing and unreachable should block: %+v", out)
	}
	t.Setenv("LELU_FAIL_CLOSED", "0")
	if out, _ := codexOutputFor(in, down); out.HookSpecificOutput.PermissionDecision != "" || out.SystemMessage == "" {
		t.Errorf("shadow and unreachable should warn without deciding: %+v", out)
	}
}

func TestDaemonPolicyEnv(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin", "lelu-daemon")
	policy := filepath.Join(root, "policies", "defaults.json")
	if err := os.MkdirAll(filepath.Dir(policy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policy, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("LELU_POLICY_PATH", "")
	t.Setenv("CLAUDE_PLUGIN_ROOT", "")
	got := daemonPolicyEnv(bin)
	if len(got) != 1 || got[0] != "LELU_POLICY_PATH="+policy {
		t.Errorf("daemonPolicyEnv = %v", got)
	}

	t.Setenv("CLAUDE_PLUGIN_ROOT", root)
	if got := daemonPolicyEnv(bin); got != nil {
		t.Errorf("CLAUDE_PLUGIN_ROOT set: want nothing added, got %v", got)
	}
}
