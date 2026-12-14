package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEngine_ToolRules(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		want Outcome
	}{
		{"MultiEdit on a protected path", Request{Tool: "MultiEdit", FilePath: "/home/testuser/project/.env"}, OutcomeDeny},
		{"NotebookEdit on a protected path", Request{Tool: "NotebookEdit", FilePath: "/home/testuser/project/.env"}, OutcomeDeny},
		{"MultiEdit on an ordinary file", Request{Tool: "MultiEdit", FilePath: "/home/testuser/project/main.go"}, OutcomeAllow},
		{"Read of an SSH key", Request{Tool: "Read", FilePath: "/home/testuser/.ssh/id_ed25519"}, OutcomeAsk},
		{"Read of AWS credentials", Request{Tool: "Read", FilePath: "/home/testuser/.aws/credentials"}, OutcomeAsk},
		{"Read of an ordinary file", Request{Tool: "Read", FilePath: "/home/testuser/project/main.go"}, OutcomeAllow},
		{"WebFetch to an allowed host", Request{Tool: "WebFetch", URL: "https://pkg.go.dev/net/url"}, OutcomeAllow},
		{"WebFetch to an allowed host's subdomain", Request{Tool: "WebFetch", URL: "https://gist.github.com/x"}, OutcomeAllow},
		{"WebFetch to another host", Request{Tool: "WebFetch", URL: "https://attacker.example/upload?d=secret"}, OutcomeAsk},
		{"WebFetch to a lookalike host", Request{Tool: "WebFetch", URL: "https://evilgithub.com/x"}, OutcomeAsk},
		{"WebFetch with a non-http URL", Request{Tool: "WebFetch", URL: "file:///etc/passwd"}, OutcomeAsk},
		{"WebFetch with no URL", Request{Tool: "WebFetch"}, OutcomeAsk},
		{"Task is allowed (sub-agent calls are hooked too)", Request{Tool: "Task"}, OutcomeAllow},
		{"Grep of ordinary files is allowed", Request{Tool: "Grep", Path: "src", Glob: "*.go"}, OutcomeAllow},
		{"MCP tool keeps current behaviour", Request{Tool: "mcp__github__create_issue"}, OutcomeAllow},
		{"unknown tool asks", Request{Tool: "SomeNewTool"}, OutcomeAsk},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, _ := newTestEngine(t, false)
			tc.req.SessionID = "s-" + tc.name
			tc.req.Cwd = "/home/testuser/project"
			tc.req.Env = map[string]string{"HOME": "/home/testuser"}
			if got := engine.Decide(tc.req); got.Outcome != tc.want {
				t.Errorf("outcome = %q, want %q; response=%+v", got.Outcome, tc.want, got)
			}
		})
	}
}

func TestMerge_LocalToolAndHostAllowLists(t *testing.T) {
	ps := loadTestPolicy(t)
	ps.Merge(&PolicySet{Tools: ToolPolicy{Allow: []string{"SomeNewTool"}, WebFetchAllowedHosts: []string{"internal.example"}}})
	if !ps.toolAllowed("SomeNewTool") {
		t.Error("a tool added in the local file should be allowed")
	}
	if _, ok := ps.webFetchHostAllowed("https://wiki.internal.example/page"); !ok {
		t.Error("a host added in the local file should be allowed, with its subdomains")
	}
	if !ps.toolAllowed("LS") {
		t.Error("merging must keep the default allow list")
	}
}

// MultiEdit, NotebookEdit and Read get the same path rules as Edit and Write,
// and Read asks on each secret location (#119).
func TestEngine_FileToolsOnSecretPaths(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		want Outcome
	}{
		{"MultiEdit .env.local", Request{Tool: "MultiEdit", FilePath: "/home/testuser/project/.env.local"}, OutcomeDeny},
		{"MultiEdit SSH key", Request{Tool: "MultiEdit", FilePath: "/home/testuser/.ssh/id_ed25519"}, OutcomeDeny},
		{"MultiEdit AWS credentials", Request{Tool: "MultiEdit", FilePath: "/home/testuser/.aws/credentials"}, OutcomeDeny},
		{"MultiEdit Lelu mode file", Request{Tool: "MultiEdit", FilePath: "/home/testuser/.lelu/claude-plugin/mode"}, OutcomeAsk},
		{"MultiEdit .env.example", Request{Tool: "MultiEdit", FilePath: "/home/testuser/project/.env.example"}, OutcomeAllow},
		{"NotebookEdit notebook", Request{Tool: "NotebookEdit", FilePath: "/home/testuser/project/analysis.ipynb"}, OutcomeAllow},
		{"NotebookEdit in .ssh", Request{Tool: "NotebookEdit", FilePath: "/home/testuser/.ssh/x.ipynb"}, OutcomeDeny},
		{"NotebookEdit in Lelu data dir", Request{Tool: "NotebookEdit", FilePath: "/home/testuser/.lelu/n.ipynb"}, OutcomeAsk},
		{"NotebookEdit relative path into .git", Request{Tool: "NotebookEdit", FilePath: ".git/n.ipynb"}, OutcomeDeny},

		{"Read ~/.ssh/id_ed25519", Request{Tool: "Read", FilePath: "/home/testuser/.ssh/id_ed25519"}, OutcomeAsk},
		{"Read ~/.ssh/config", Request{Tool: "Read", FilePath: "/home/testuser/.ssh/config"}, OutcomeAsk},
		{"Read ~/.aws/credentials", Request{Tool: "Read", FilePath: "/home/testuser/.aws/credentials"}, OutcomeAsk},
		{"Read ~/.aws/config", Request{Tool: "Read", FilePath: "/home/testuser/.aws/config"}, OutcomeAsk},
		{"Read .env", Request{Tool: "Read", FilePath: "/home/testuser/project/.env"}, OutcomeAsk},
		{"Read .env.local", Request{Tool: "Read", FilePath: "/home/testuser/project/.env.local"}, OutcomeAsk},
		{"Read .env.production", Request{Tool: "Read", FilePath: "/home/testuser/project/.env.production"}, OutcomeAsk},
		{"Read .env.example", Request{Tool: "Read", FilePath: "/home/testuser/project/.env.example"}, OutcomeAllow},
		{"Read ~/.lelu/engine.key", Request{Tool: "Read", FilePath: "/home/testuser/.lelu/engine.key"}, OutcomeAsk},
		{"Read ~/.lelu/engine.reviewer.key", Request{Tool: "Read", FilePath: "/home/testuser/.lelu/engine.reviewer.key"}, OutcomeAsk},
		{"Read ~/.lelu/signing.key.pem", Request{Tool: "Read", FilePath: "/home/testuser/.lelu/signing.key.pem"}, OutcomeAsk},
		{"Read ~/.lelu ledger", Request{Tool: "Read", FilePath: "/home/testuser/.lelu/claude-plugin/ledger.jsonl"}, OutcomeAllow},
		{"Read ordinary file", Request{Tool: "Read", FilePath: "/home/testuser/project/README.md"}, OutcomeAllow},

		// Path forms: "~", relative paths and ".." are resolved first.
		{"Read with ~", Request{Tool: "Read", FilePath: "~/.ssh/id_rsa"}, OutcomeAsk},
		{"Read relative .env", Request{Tool: "Read", FilePath: ".env"}, OutcomeAsk},
		{"Read relative ../ into ~/.aws", Request{Tool: "Read", FilePath: "../.aws/credentials"}, OutcomeAsk},
		{"Read relative ordinary file", Request{Tool: "Read", FilePath: "src/main.go"}, OutcomeAllow},
		{"Edit through .. into Lelu data dir", Request{Tool: "Edit", FilePath: "/home/testuser/project/../.lelu/claude-plugin/mode"}, OutcomeAsk},
		{"MultiEdit relative into Lelu data dir", Request{Tool: "MultiEdit", FilePath: "../.lelu/claude-plugin/policy.local.json"}, OutcomeAsk},
		{"Edit that only passes through .ssh", Request{Tool: "Edit", FilePath: "/home/testuser/.ssh/../project/main.go"}, OutcomeAllow},
		{"Read that only passes through .ssh", Request{Tool: "Read", FilePath: "/home/testuser/.ssh/../project/main.go"}, OutcomeAllow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := decideAs(t, false, tc.req); got.Outcome != tc.want {
				t.Errorf("outcome = %q, want %q; response=%+v", got.Outcome, tc.want, got)
			}
		})
	}
}

// A symlink in the project that points at a secret is checked as the secret,
// including a dangling one that a Write would create through.
func TestEngine_FileToolsFollowSymlinks(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "project")
	sshDir := filepath.Join(home, ".ssh")
	for _, d := range []string{proj, sshDir, filepath.Join(home, ".lelu", "claude-plugin")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(sshDir, "id_ed25519"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"key.txt":   filepath.Join(sshDir, "id_ed25519"),
		"keys":      sshDir,
		"mode.txt":  filepath.Join(home, ".lelu", "claude-plugin", "mode"), // dangling
		"notes.txt": filepath.Join(proj, "real-notes.txt"),                 // dangling, harmless
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(proj, name)); err != nil {
			t.Skipf("symlinks not available: %v", err)
		}
	}
	cases := []struct {
		req  Request
		want Outcome
	}{
		{Request{Tool: "Read", FilePath: filepath.Join(proj, "key.txt")}, OutcomeAsk},
		{Request{Tool: "Read", FilePath: "keys/id_ed25519"}, OutcomeAsk},
		{Request{Tool: "Write", FilePath: filepath.Join(proj, "keys", "new")}, OutcomeDeny},
		{Request{Tool: "Write", FilePath: filepath.Join(proj, "mode.txt")}, OutcomeAsk},
		{Request{Tool: "Write", FilePath: filepath.Join(proj, "notes.txt")}, OutcomeAllow},
		{Request{Tool: "Read", FilePath: filepath.Join(proj, "missing.go")}, OutcomeAllow},
	}
	for _, tc := range cases {
		t.Run(tc.req.Tool+" "+tc.req.FilePath, func(t *testing.T) {
			engine, _ := newTestEngine(t, false)
			tc.req.SessionID = "s"
			tc.req.Cwd = proj
			tc.req.Env = map[string]string{"HOME": home}
			if got := engine.Decide(tc.req); got.Outcome != tc.want {
				t.Errorf("outcome = %q, want %q; response=%+v", got.Outcome, tc.want, got)
			}
		})
	}
}

// On a case-insensitive file system ~/.SSH/id_rsa is the key, and .ENV.local
// is the env file.
func TestEngine_FoldPathCase(t *testing.T) {
	old := foldPathCase
	foldPathCase = true
	t.Cleanup(func() { foldPathCase = old })
	cases := []struct {
		req  Request
		want Outcome
	}{
		{Request{Tool: "Read", FilePath: "/home/testuser/.SSH/id_rsa"}, OutcomeAsk},
		{Request{Tool: "Read", FilePath: "/home/testuser/.Aws/Credentials"}, OutcomeAsk},
		{Request{Tool: "Read", FilePath: "/home/testuser/project/.ENV.Local"}, OutcomeAsk},
		{Request{Tool: "Read", FilePath: "/home/testuser/.LELU/Engine.Reviewer.KEY"}, OutcomeAsk},
		{Request{Tool: "Read", FilePath: "/home/testuser/project/.Env.Example"}, OutcomeAllow},
		{Request{Tool: "MultiEdit", FilePath: "/home/testuser/project/.ENV"}, OutcomeDeny},
		{Request{Tool: "NotebookEdit", FilePath: "/home/testuser/.Lelu/claude-plugin/mode"}, OutcomeAsk},
		{Request{Tool: "Read", FilePath: "/home/testuser/project/Main.go"}, OutcomeAllow},
	}
	for _, tc := range cases {
		t.Run(tc.req.Tool+" "+tc.req.FilePath, func(t *testing.T) {
			if got := decideAs(t, false, tc.req); got.Outcome != tc.want {
				t.Errorf("outcome = %q, want %q; response=%+v", got.Outcome, tc.want, got)
			}
		})
	}
}
