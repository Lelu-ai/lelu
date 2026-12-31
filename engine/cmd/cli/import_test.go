package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

// The fixtures are the examples in Anthropic's Compliance API reference (the
// chat one shortened): see the links in import.go.
func importFixture(name string) string { return filepath.Join("testdata", "import", name) }

func runImp(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runImport(append([]string{"--source", "claude"}, args...), &out, &errb)
	return code, out.String(), errb.String()
}

func importEvents(t *testing.T, args ...string) []audit.Event {
	t.Helper()
	code, out, errOut := runImp(t, args...)
	require.Equal(t, importOK, code, errOut)
	log, err := parseAuditLog(strings.NewReader(out))
	require.NoError(t, err)
	return log.events
}

func tempFile(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	return p
}

// chatWith returns a chat messages response holding one tool_use block.
func chatWith(tool, input string, truncated bool) string {
	return fmt.Sprintf(`{"id":"chat_1","organization_uuid":"org-uuid","user":{"id":"user_1","email_address":"u@example.com"},`+
		`"chat_messages":[{"id":"msg_1","role":"assistant","created_at":"2026-12-01T10:00:00Z","content":[`+
		`{"type":"tool_use","id":"toolu_1","name":%q,"input":%q,"truncated":%t}]}]}`, tool, input, truncated)
}

const importPolicy = `version: "1.0"
rules:
  - id: no-drop
    match: "run_sql"
    when: 'has(args.query) && args.query.contains("DROP")'
    decision: deny
    reason: "DROP is not allowed"
  - id: sql
    match: "run_sql"
    decision: allow
  - id: refunds
    match: "refund"
    when: "args.amount > 1000"
    decision: human_review
    reason: "large refund"
agent_scopes:
  hosted_assistant:
    inherits: reader
    constraints: []
roles:
  reader:
    allow: ["search_*"]
`

func importReplay(t *testing.T, input string, extra ...string) (int, importReport) {
	t.Helper()
	args := append([]string{"--input", tempFile(t, "in.jsonl", input), "--policy", tempFile(t, "p.yaml", importPolicy), "--json"}, extra...)
	code, out, errOut := runImp(t, args...)
	require.NotEqual(t, importUsage, code, errOut)
	var rep importReport
	require.NoError(t, json.Unmarshal([]byte(out), &rep), out)
	return code, rep
}

func TestImport_ClaudeChatExample(t *testing.T) {
	events := importEvents(t, "--input", importFixture("claude-chat.json"))
	require.Len(t, events, 1)
	e := events[0]
	assert.Equal(t, "abcdef01-2345-6789-abcd-ef0123456789", e.TenantID)
	assert.Equal(t, "user_xyz456", e.Actor)
	assert.Equal(t, "search_tickets", e.Action)
	assert.Equal(t, "toolu_01Abc", e.TraceID)
	assert.Equal(t, time.Date(2025, 6, 7, 8, 10, 5, 0, time.UTC), e.Timestamp)
	assert.Equal(t, "observed", e.Decision)
	assert.Equal(t, audit.SourceClaudeCompliance, e.Source)
	require.NotNil(t, e.Enforced)
	assert.False(t, *e.Enforced)
	assert.Equal(t, map[string]string{
		"chat_id": "claude_chat_abc123", "message_id": "claude_chat_msg_jkl012", "project_id": "claude_proj_xyz789",
		"model": "claude-opus-5", "user_email": "user@example.com",
		"connector": "Example Integration", "mcp_server_url": "https://mcp.example.com",
	}, e.Resource, "arguments are not copied into the log")
}

func TestImport_ClaudeActivityExample(t *testing.T) {
	events := importEvents(t, "--input", importFixture("claude-activities.json"))
	require.Len(t, events, 1)
	e := events[0]
	assert.Equal(t, "claude_chat_created", e.Action)
	assert.Equal(t, "user_01TuVwXyZaBcDeFgH2JkLmN4", e.Actor)
	assert.Equal(t, "abcdef01-2345-6789-abcd-ef0123456789", e.TenantID)
	assert.Equal(t, "claude_chat_01CdEfGhJkMnPqRsTuVwXyZa", e.Resource["claude_chat_id"])
	assert.Equal(t, "user_actor", e.Resource["actor_type"])
	assert.False(t, e.IsEnforced())
}

func TestImport_ClaudeActorTypes(t *testing.T) {
	for actor, want := range map[string]string{
		`{"type":"api_actor","api_key_id":"apikey_1","ip_address":"192.0.2.1"}`:                        "apikey_1",
		`{"type":"admin_api_key_actor","admin_api_key_id":"admin_1"}`:                                  "admin_1",
		`{"type":"unauthenticated_user_actor","unauthenticated_email_address":"someone@example.com"}`:  "unauthenticated_user_actor",
		`{"type":"anthropic_actor","email_address":null}`:                                              "anthropic_actor",
		`{"type":"system_actor","service":null}`:                                                       "system_actor",
		`{"type":"system_actor","service":"retention"}`:                                                "retention",
		`{"type":"scim_directory_sync_actor","directory_id":"directory_1","idp_connection_type":null}`: "directory_1",
		`{"type":"some_future_actor","n":{"x":1}}`:                                                     "some_future_actor",
	} {
		in := `{"id":"activity_1","type":"x","created_at":"2026-12-01T10:00:00Z","actor":` + actor + `}`
		events := importEvents(t, "--input", tempFile(t, "in.json", in))
		require.Len(t, events, 1, actor)
		assert.Equal(t, want, events[0].Actor, actor)
	}
}

// Pages, arrays, JSONL and responses saved one after another all import, and
// --tenant only fills in a missing organization.
func TestImport_InputShapes(t *testing.T) {
	a := `{"id":"a1","type":"x","created_at":"2026-12-01T10:00:00Z","actor":{"type":"system_actor"}}`
	page := `{"data":[` + a + `],"has_more":true}`
	pretty, err := os.ReadFile(importFixture("claude-chat.json"))
	require.NoError(t, err)
	for name, c := range map[string]struct {
		in   string
		want int
	}{
		"array": {`[` + a + `,` + a + `]`, 2},
		"jsonl": {a + "\n\n" + a + "\n", 2},
		"pages": {page + "\n" + page, 2},
		"mixed": {string(pretty) + "\n" + page, 2},
		"empty": {`{"data":[],"has_more":false}`, 0},
	} {
		events := importEvents(t, "--tenant", "acme", "--input", tempFile(t, "in", c.in))
		assert.Len(t, events, c.want, name)
		if name == "mixed" {
			assert.Equal(t, "abcdef01-2345-6789-abcd-ef0123456789", events[0].TenantID)
			assert.Equal(t, "acme", events[1].TenantID)
		}
	}
}

func TestImport_BadInputImportsNothing(t *testing.T) {
	good := chatWith("run_sql", `{}`, false)
	for name, c := range map[string]struct{ in, want string }{
		"bad chat time":     {strings.Replace(good, "2026-12-01T10:00:00Z", "yesterday", 1), `"yesterday" is not an RFC 3339 time`},
		"no activity time":  {`{"id":"a1","type":"x","actor":{"type":"system_actor"}}`, "not an RFC 3339 time"},
		"chat list":         {`{"data":[{"id":"chat_1","name":"no messages here"}]}`, "neither a chat messages response"},
		"not an object":     {`[1]`, "not a JSON object"},
		"cut off":           {good + "\n" + good[:40], "after 1 record(s)"},
		"tool without name": {chatWith("", `{}`, false), "without a name"},
	} {
		out := filepath.Join(t.TempDir(), "out.jsonl")
		code, stdout, errOut := runImp(t, "--input", tempFile(t, "in", c.in), "--out", out)
		assert.Equal(t, importUsage, code, name)
		assert.Contains(t, errOut, c.want, name)
		assert.Empty(t, stdout, name)
		assert.NoFileExists(t, out, name)
	}
}

func TestImport_ReplayListsViolations(t *testing.T) {
	activities, err := os.ReadFile(importFixture("claude-activities.json"))
	require.NoError(t, err)
	in := strings.Join([]string{
		chatWith("run_sql", `{"query":"SELECT 1"}`, false),
		chatWith("run_sql", `{"query":"DROP TABLE users"}`, false),
		chatWith("refund", `{"amount":2500}`, false),
		string(activities),
	}, "\n")
	code, rep := importReplay(t, in, "--fail-on-violation")
	assert.Equal(t, importViolation, code)
	assert.False(t, rep.Enforced)
	assert.Equal(t, 4, rep.Events)
	assert.Equal(t, 3, rep.ToolCalls)
	assert.Equal(t, 1, rep.Skipped)
	assert.Equal(t, 1, rep.Allow)
	require.Len(t, rep.Violations, 2)
	assert.Equal(t, "deny", rep.Violations[0].Outcome)
	assert.Contains(t, rep.Violations[0].Reason, "DROP is not allowed")
	assert.Equal(t, "review", rep.Violations[1].Outcome)
	assert.Equal(t, "refund", rep.Violations[1].Action)
}

// A call whose arguments are missing must not pass as allowed: the full
// record of the first one is denied above.
func TestImport_UnknownArgumentsAreNotEvaluable(t *testing.T) {
	for name, in := range map[string]string{
		"truncated":              chatWith("run_sql", `{"query":"SELECT 1; DR`, true),
		"truncated but parses":   chatWith("run_sql", `{}`, true),
		"unparseable, unflagged": chatWith("run_sql", `{"query":"DR`, false),
		"not an object":          chatWith("run_sql", `["DROP"]`, false),
		"null":                   chatWith("run_sql", `null`, false),
		"absent":                 strings.Replace(chatWith("run_sql", `{}`, false), `"input":"{}",`, "", 1),
	} {
		code, rep := importReplay(t, in, "--fail-on-violation")
		assert.Equal(t, importViolation, code, name)
		assert.Equal(t, 1, rep.NotEvaluable, name)
		assert.Zero(t, rep.Allow, name)
		assert.Empty(t, rep.Violations, name)
		require.Len(t, rep.NotEvaluated, 1, name)

		_, out, _ := runImp(t, "--input", tempFile(t, "in", in), "--policy", tempFile(t, "p.yaml", importPolicy))
		assert.NotContains(t, out, "No policy violations found", name)
		assert.Contains(t, importEvents(t, "--input", tempFile(t, "in", in))[0].Reason, "tool input", name)
	}
}

func TestImport_ChatWithoutToolCallIsNotAViolation(t *testing.T) {
	in := `{"id":"chat_1","user":{"id":"user_1"},"chat_messages":[{"id":"m","role":"user","created_at":"2026-12-01T10:00:00Z","content":[{"type":"text","text":"hello"}]}]}`
	code, rep := importReplay(t, in, "--fail-on-violation")
	assert.Equal(t, importOK, code)
	assert.Zero(t, rep.Events)
	_, _, errOut := runImp(t, "--input", tempFile(t, "in", in))
	assert.Contains(t, errOut, "1 chat response(s) held no tool call")
}

func TestImport_ActorFlag(t *testing.T) {
	in := chatWith("search_tickets", `{}`, false)
	_, rep := importReplay(t, in)
	require.Len(t, rep.Violations, 1)
	assert.Contains(t, rep.Violations[0].Reason, "unknown agent scope")

	_, rep = importReplay(t, in, "--actor", "hosted_assistant")
	assert.Equal(t, 1, rep.Allow)
	assert.Empty(t, rep.Violations)
}

func TestImport_OutIsNewPrivateFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.jsonl")
	in := importFixture("claude-chat.json")
	code, stdout, errOut := runImp(t, "--input", in, "--out", out)
	require.Equal(t, importOK, code, errOut)
	assert.Empty(t, stdout)
	if runtime.GOOS != "windows" {
		st, err := os.Stat(out)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	}

	require.NoError(t, os.WriteFile(out, []byte("an engine's log\n"), 0o600))
	code, _, errOut = runImp(t, "--input", in, "--out", out)
	assert.Equal(t, importUsage, code)
	assert.Contains(t, errOut, "does not overwrite")
	assert.Equal(t, "an engine's log\n", mustRead(t, out))
}

func TestImport_PayloadModes(t *testing.T) {
	const query = `{"query":"DROP TABLE payroll","password":"hunter2-secret"}`
	in := tempFile(t, "in", chatWith("run_sql", query, false))
	pol := tempFile(t, "p.yaml", importPolicy)
	for mode, absent := range map[string][]string{
		"full":   {"payroll", "hunter2-secret"}, // arguments are never stored
		"redact": {"payroll", "hunter2-secret", "u@example.com"},
		"hash":   {"payroll", "hunter2-secret", "u@example.com", "chat_1"},
	} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv(audit.EnvPayloadMode, mode)
			out := filepath.Join(t.TempDir(), "out.jsonl")
			code, report, errOut := runImp(t, "--input", in, "--out", out, "--policy", pol)
			require.Equal(t, importOK, code, errOut)
			written := mustRead(t, out)
			for _, s := range absent {
				assert.NotContains(t, written, s)
				assert.NotContains(t, report, s)
			}
			assert.Contains(t, report, "deny")
			if mode == "hash" {
				var e audit.Event
				require.NoError(t, json.Unmarshal([]byte(written), &e))
				assert.NotEmpty(t, e.PayloadHash)
				assert.Contains(t, e.PayloadKeys, "args.query")
			}
		})
	}
	t.Setenv(audit.EnvPayloadMode, "bogus")
	code, _, _ := runImp(t, "--input", in)
	assert.Equal(t, importUsage, code)
}

// The rest of the CLI must not count an imported event as a Lelu decision,
// even one whose decision says "allowed".
func TestImport_OtherCommandsDoNotCountImportedEvents(t *testing.T) {
	e := audit.Event{Seq: 1, Actor: "user_1", Action: "run_sql", Decision: "allowed", Origin: audit.OriginCaller, InputHash: "x",
		Source: audit.SourceClaudeCompliance, Enforced: audit.BoolPtr(false), Timestamp: time.Unix(1700000000, 0).UTC()}
	assert.Equal(t, kindImported, classifyEvent(e))

	line, err := json.Marshal(e)
	require.NoError(t, err)
	code, rep := runReplayJSON(t, "--audit", tempFile(t, "a.jsonl", string(line)), "--policy", tempFile(t, "p.yaml", importPolicy))
	assert.Equal(t, replayOK, code)
	assert.Zero(t, rep.Summary.Decisions)
	assert.Equal(t, 1, rep.Summary.NotDecisions)
}

func TestImport_UsageErrors(t *testing.T) {
	in := importFixture("claude-chat.json")
	pol := tempFile(t, "p.yaml", importPolicy)
	for _, args := range [][]string{
		{},
		{"--source", "claude"},
		{"--input", in},
		{"--source", "chatgpt", "--input", in},
		{"--source", "other", "--input", in},
		{"--source", "claude", "--input", in, "extra"},
		{"--source", "claude", "--input", "missing.json"},
		{"--source", "claude", "--input", in, "--fail-on-violation"},
		{"--source", "claude", "--input", in, "--json"},
		{"--source", "claude", "--input", in, "--actor", "x"},
		{"--source", "claude", "--input", in, "--policy", pol, "--out", "-"},
	} {
		var out, errb bytes.Buffer
		assert.Equal(t, importUsage, runImport(args, &out, &errb), "%v", args)
		assert.Empty(t, out.String(), "%v", args)
		assert.NotEmpty(t, errb.String(), "%v", args)
	}

	// A policy that does not load leaves no --out file behind.
	out := filepath.Join(t.TempDir(), "out.jsonl")
	code, _, _ := runImp(t, "--input", in, "--out", out, "--policy", "missing.yaml")
	assert.Equal(t, importUsage, code)
	assert.NoFileExists(t, out)
}
