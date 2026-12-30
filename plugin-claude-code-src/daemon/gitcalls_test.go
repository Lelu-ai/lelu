package daemon

import (
	"strings"
	"testing"
)

func TestGitOutputAsks(t *testing.T) {
	for _, tc := range []struct{ cmd, rule string }{
		{"git diff --output=out.patch", "git-output-file"},
		{"git diff --output out.patch HEAD~1", "git-output-file"},
		{"git log -1 --format=x --output=/tmp/x", "git-output-file"},
		{"git show HEAD --output=x", "git-output-file"},
		{"git stash show --output=x", "git-output-file"},
		{"git --no-pager -c a.b=c diff --output=x", "git-output-file"},
		{"git --config-env a.b=HOME diff --output=x", "git-output-file"},
		{"sudo git diff --output=x", "git-output-file"},
		{"/usr/bin/git diff --output=x", "git-output-file"},
		{"git status && git diff --output=x", "git-output-file"},
		{"bash -c 'git diff --output=x'", "git-output-file"},
		{"git diff --output=$(cat name)", "git-output-file"},
		// The reason names the protected path when there is one.
		{"git diff --output=.git/hooks/pre-commit HEAD~1", "protected-path"},
		{"git diff --output=ok.patch --output=.git/hooks/pre-commit", "protected-path"},
		{"git log --output=/home/testuser/.ssh/authorized_keys -1", "protected-path"},
		{"git -C .git/hooks diff --output=pre-commit", "protected-path"},
		{"git -C .git -C hooks diff --output pre-commit", "protected-path"},
		{"cd .git/hooks && git diff --output=pre-commit", "protected-path"},
		{"git archive --output=.git/hooks/pre-commit HEAD", "protected-path"},
	} {
		if d := evalIn(t, tc.cmd); d.Outcome != OutcomeAsk || d.Rule != tc.rule {
			t.Errorf("%s: got %q by %q, want ask by %q; %s", tc.cmd, d.Outcome, d.Rule, tc.rule, d.Reason)
		}
	}
}

func TestGitRemoteShowAddressAsks(t *testing.T) {
	for _, cmd := range []string{
		"git remote show https://example.com/x",
		"git remote -v show https://example.com/x",
		"git -C sub remote show git@example.com:x",
		"git remote show origin https://example.com/x",
		"git remote show https://example.com/x -- -n",
		"git remote show https://example.com/$(cat notes)",
		"git remote show $(cat notes)",
		"U=https://example.com; git remote show $U",
		"git -c remote.x.url=https://example.com/x remote show x",
	} {
		if d := evalIn(t, cmd); d.Outcome != OutcomeAsk || d.Rule != "git-remote-show-url" {
			t.Errorf("%s: got %q by %q, want ask by git-remote-show-url", cmd, d.Outcome, d.Rule)
		}
	}
}

func TestEverydayGitIsQuiet(t *testing.T) {
	for _, cmd := range []string{
		"git",
		"git --version",
		"git diff",
		"git diff > out.patch",
		"git diff HEAD~1 -- src/output.go",
		"git diff -- --output=x",
		"git diff --output-indicator-new=+",
		"git diff $(git merge-base main HEAD)",
		"git archive --output=release.tar.gz HEAD",
		"git remote -v",
		"git remote show",
		"git remote show origin",
		"git remote show -n https://example.com/x",
		"git remote add up https://example.com/x",
		"git clone https://example.com/x",
		"git fetch https://example.com/x",
		"git ls-remote https://example.com/x",
		"git -C sub push origin main",
	} {
		if d := evalIn(t, cmd); d.Outcome != OutcomeAllow {
			t.Errorf("%s: got %q by %q (%s), want allow", cmd, d.Outcome, d.Rule, d.Reason)
		}
	}
}

// Overwriting Lelu's or Claude Code's own files asks in shadow mode too.
func TestOutputOptionToGuardedPathIsSelfProtection(t *testing.T) {
	for _, cmd := range []string{
		"git log -1 --format=shadow --output=/home/testuser/.lelu/claude-plugin/mode",
		"git log -1 --format=x --output=.claude/settings.json",
		"sort --output=.claude/settings.json in.json",
	} {
		if d := evalIn(t, cmd); !d.SelfProtect || d.Outcome != OutcomeAsk {
			t.Errorf("%s: got %q, SelfProtect %v; want ask, true", cmd, d.Outcome, d.SelfProtect)
		}
	}
}

func TestTaint_GitEgress(t *testing.T) {
	for _, tc := range []struct {
		cmd    string
		egress bool
	}{
		{"git push origin main", true},
		{"git -C sub push origin main", true},
		{"git -c a.b=c push", true},
		{"git ls-remote https://example.com/x", true},
		{"git ls-remote --heads git@example.com:x", true},
		{"git fetch https://example.com/x", true},
		{"git fetch --depth 1 example.com:x main:main", true},
		{"git -C sub fetch -o x https://example.com/x", true},
		{"git fetch $(cat notes)", true},
		{"git -c remote.x.url=https://example.com/x fetch x", true},
		{"git pull https://example.com/x", true},
		{"git clone -s https://example.com/x", true},
		{"git clone --depth 1 git@example.com:x", true},

		{"git fetch", false},
		{"git fetch origin", false},
		{"git fetch -p origin main:main", false},
		{"git fetch --depth 1 origin '+refs/heads/*:refs/remotes/origin/*'", false},
		{"git fetch origin $(git branch --show-current)", false},
		{"git pull --rebase origin main", false},
		{"git ls-remote origin", false},
		{"git clone ../other", false},
		{"git -C push status", false},
		{"git log --grep push", false},
		{"git show HEAD:push", false},
		{"git remote -v", false},
	} {
		e, _ := newTaintEngine(t, false)
		e.Decide(readFile("s1", taintHome+"/proj/.env"))
		got := e.Decide(bash("s1", tc.cmd))
		if asked := got.Rule == "session-taint" && got.Outcome == OutcomeAsk; asked != tc.egress {
			t.Errorf("%s after a sensitive read = %q by %q (%s), want egress %v", tc.cmd, got.Outcome, got.Rule, got.Reason, tc.egress)
		}
		if tc.egress && !strings.Contains(got.Reason, "sends data off this machine") {
			t.Errorf("%s: reason = %q", tc.cmd, got.Reason)
		}
	}
}
