package hook

// Codex CLI adapter (#153). Codex runs PreToolUse command hooks with a stdin
// payload shaped like Claude Code's and reads the same hookSpecificOutput
// JSON back. The format implemented here follows openai/codex at commit
// 312c85a399a2387ee777bb37eca063c34aedde10:
//
//   - codex-rs/hooks/schema/generated/pre-tool-use.command.input.schema.json
//   - codex-rs/hooks/schema/generated/pre-tool-use.command.output.schema.json
//   - codex-rs/hooks/src/events/pre_tool_use.rs (how the output is parsed)
//   - codex-rs/core/src/tools/handlers/{unified_exec/exec_command,apply_patch,mcp}.rs
//     (what each tool sends as tool_name and tool_input)
//
// Two differences from Claude Code shape this adapter:
//
//  1. Codex has no "ask". A PreToolUse hook that returns
//     permissionDecision "ask" is logged as a failed hook and the tool runs
//     (pre_tool_use.rs, unsupported_permission_decision_fails_open). So every
//     outcome Lelu would route to a human is a "deny" here, with a reason
//     that says a person has to run or approve it. Shadow mode still blocks
//     nothing, because the daemon already turns its outcomes into allow.
//  2. File edits arrive as one apply_patch call whose tool_input.command is
//     the whole patch. The adapter pulls every path out of the patch and
//     checks each one as an Edit (or a Write for a new file), so the same
//     protected- and guarded-path rules apply as for Claude Code's edit tools.
//
// Like the Claude Code adapter, this one never emits an explicit "allow":
// Codex treats permissionDecision "allow" without updatedInput as an
// unsupported decision anyway.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lelu-ai/lelu/plugin-claude-code-src/daemon"
)

// codexInput mirrors Codex's pre-tool-use.command.input schema. tool_input is
// any JSON value: {"command": "..."} for Bash and apply_patch, the raw
// arguments for MCP tools.
type codexInput struct {
	SessionID      string          `json:"session_id"`
	TurnID         string          `json:"turn_id"`
	Cwd            string          `json:"cwd"`
	TranscriptPath *string         `json:"transcript_path"`
	HookEventName  string          `json:"hook_event_name"`
	ToolName       string          `json:"tool_name"`
	ToolUseID      string          `json:"tool_use_id"`
	ToolInput      json.RawMessage `json:"tool_input"`
}

// codexCommandInput is tool_input for apply_patch: the patch text.
type codexCommandInput struct {
	Command string `json:"command"`
}

// codexAskPrefix explains why an outcome Lelu routes to a person is a block
// in Codex.
const codexAskPrefix = "Lelu routes this to human review, and Codex hooks cannot ask for approval, so it is blocked. Do not try another way to do this. Stop and tell the user, who can run it themselves if they want it. Reason: "

// MainCodex is the Codex CLI PreToolUse adapter: `lelu-hook --codex`.
func MainCodex() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		print_(codexCannotCheck("could not read hook input: "+err.Error(), failClosed()))
		return
	}
	var in codexInput
	if err := json.Unmarshal(raw, &in); err != nil {
		print_(codexCannotCheck("could not parse hook input JSON: "+err.Error(), failClosed()))
		return
	}
	out, ok := codexOutputFor(in, askDaemon)
	if ok {
		print_(out)
	}
}

// codexOutputFor checks every request the call turns into and returns the
// output for the strictest outcome. ok is false when there is nothing to
// print, which leaves Codex's own approval policy in charge.
func codexOutputFor(in codexInput, ask func(daemon.Request) (daemon.Response, error)) (hookOutput, bool) {
	var strictest daemon.Response
	rank := -1
	for _, req := range codexRequests(in) {
		resp, err := ask(req)
		if err != nil {
			return codexCannotCheck(unreachableMessage(err), failClosed()), true
		}
		// The strictest outcome wins; among equals, keep one with a reason
		// so a shadow-mode note for any file of a patch is not lost.
		if r := outcomeRank(resp.Outcome); r > rank || (r == rank && strictest.Reason == "" && resp.Reason != "") {
			strictest, rank = resp, r
		}
	}
	return codexDecisionFor(strictest)
}

// codexRequests turns one Codex tool call into daemon requests. An
// apply_patch call becomes one request per file it touches. A patch Lelu
// cannot read is passed on as an apply_patch request, which the daemon has no
// rule for and so routes to a person (a block in Codex).
func codexRequests(in codexInput) []daemon.Request {
	base := daemon.Request{
		SessionID: in.SessionID,
		Cwd:       in.Cwd,
		Env:       currentEnv(),
	}
	if in.TranscriptPath != nil {
		base.TranscriptPath = *in.TranscriptPath
	}

	switch {
	case in.ToolName == "Bash":
		req := base
		cmd, ok := codexShellCommand(in.ToolInput)
		if !ok {
			// An empty command would be allowed, so a command Lelu cannot
			// read goes to the daemon under a name it has no rule for.
			req.Tool = "Bash (unreadable command)"
			return []daemon.Request{req}
		}
		req.Tool = "Bash"
		req.Command = cmd
		return []daemon.Request{req}

	case in.ToolName == "apply_patch":
		var ci codexCommandInput
		_ = json.Unmarshal(in.ToolInput, &ci)
		files := patchFiles(ci.Command)
		if len(files) == 0 {
			req := base
			req.Tool = "apply_patch"
			return []daemon.Request{req}
		}
		reqs := make([]daemon.Request, 0, len(files))
		for _, f := range files {
			req := base
			req.Tool = f.tool
			req.FilePath = resolvePatchPath(f.path, in.Cwd)
			reqs = append(reqs, req)
		}
		return reqs

	case in.ToolName == "spawn_agent":
		// Codex's sub-agent tool; Claude Code's equivalent is Agent, which
		// the default policy allows. The sub-agent's own tool calls run
		// through this hook too.
		req := base
		req.Tool = "Agent"
		return []daemon.Request{req}
	}

	// MCP tools keep their mcp__server__tool name, which the daemon allows
	// (MCP checks are #147). Any other name reaches the daemon as is, and
	// one it has no rule for goes to a person.
	req := base
	req.Tool = in.ToolName
	return []daemon.Request{req}
}

// codexShellCommand reads tool_input.command for Bash. Current Codex sends a
// string (exec_command's cmd). An argv array, as older shell tools used, is
// joined with each argument quoted so the shell analysis sees the same words.
func codexShellCommand(raw json.RawMessage) (string, bool) {
	var in struct {
		Command json.RawMessage `json:"command"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || len(in.Command) == 0 {
		return "", false
	}
	var s string
	if err := json.Unmarshal(in.Command, &s); err == nil {
		return s, strings.TrimSpace(s) != ""
	}
	var argv []string
	if err := json.Unmarshal(in.Command, &argv); err == nil && len(argv) > 0 {
		// Older Codex shell tools wrapped every command as
		// [bash, -lc, script]. The shell analysis does not look inside a
		// -c string, so check the script itself.
		if script, ok := shellScriptArg(argv); ok {
			return script, strings.TrimSpace(script) != ""
		}
		quoted := make([]string, len(argv))
		for i, a := range argv {
			quoted[i] = shellQuote(a)
		}
		return strings.Join(quoted, " "), true
	}
	return "", false
}

// shellScriptArg returns the script of an argv of the form
// [bash|sh|zsh, -c|-lc, script].
func shellScriptArg(argv []string) (string, bool) {
	if len(argv) != 3 {
		return "", false
	}
	switch filepath.Base(argv[0]) {
	case "bash", "sh", "zsh":
	default:
		return "", false
	}
	switch argv[1] {
	case "-c", "-lc":
		return argv[2], true
	}
	return "", false
}

// shellQuote quotes s for a POSIX shell unless it only has characters that
// need no quoting.
func shellQuote(s string) string {
	safe := s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(strings.ContainsRune("-_./=:,@+", r) ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	}) < 0
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

type patchFile struct {
	path string
	tool string // "Write" for a new file, "Edit" otherwise
}

// patchFiles lists the files a Codex patch adds, updates, deletes or moves to.
// The patch format is codex-rs/apply-patch: lines such as
// "*** Add File: path", "*** Update File: path", "*** Delete File: path" and
// "*** Move to: path".
func patchFiles(patch string) []patchFile {
	headers := []struct {
		prefix string
		tool   string
	}{
		{"*** Add File: ", "Write"},
		{"*** Update File: ", "Edit"},
		{"*** Delete File: ", "Edit"},
		{"*** Move to: ", "Write"},
	}
	var files []patchFile
	for _, line := range strings.Split(patch, "\n") {
		line = strings.TrimRight(line, "\r")
		for _, h := range headers {
			if strings.HasPrefix(line, h.prefix) {
				if p := strings.TrimSpace(strings.TrimPrefix(line, h.prefix)); p != "" {
					files = append(files, patchFile{path: p, tool: h.tool})
				}
				break
			}
		}
	}
	return files
}

// resolvePatchPath makes a patch path absolute against the call's working
// directory, as Claude Code's edit tools send absolute paths.
func resolvePatchPath(p, cwd string) string {
	if filepath.IsAbs(p) || cwd == "" {
		return filepath.Clean(p)
	}
	return filepath.Join(cwd, p)
}

func outcomeRank(o daemon.Outcome) int {
	switch o {
	case daemon.OutcomeDeny:
		return 2
	case daemon.OutcomeAsk:
		return 1
	default:
		return 0
	}
}

// codexDecisionFor maps a daemon response to Codex's output. Deny and ask
// both block. Anything else prints nothing, or only the shadow-mode note.
func codexDecisionFor(resp daemon.Response) (hookOutput, bool) {
	out := hookSpecificOutput{HookEventName: "PreToolUse"}
	switch resp.Outcome {
	case daemon.OutcomeDeny:
		out.PermissionDecision = "deny"
		out.PermissionDecisionReason = formatDenyReason(resp.Reason, resp.Guidance)
	case daemon.OutcomeAsk:
		out.PermissionDecision = "deny"
		out.PermissionDecisionReason = codexAskPrefix + resp.Reason
	default:
		if !(resp.Shadow && resp.Reason != "") {
			return hookOutput{}, false
		}
		out.AdditionalContext = resp.Reason
	}
	return hookOutput{HookSpecificOutput: out}, true
}

// codexCannotCheck reports that Lelu could not check the action. Failing
// closed blocks it, because Codex cannot ask; otherwise the user and the
// model are told and Codex's own approval policy decides.
func codexCannotCheck(msg string, closed bool) hookOutput {
	out := warningOutput(msg)
	if closed {
		out.HookSpecificOutput.PermissionDecision = "deny"
		out.HookSpecificOutput.PermissionDecisionReason = "Lelu could not check this action, and it is enforcing, so it is blocked: " + msg
	}
	return out
}
