package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

// A delete is judged by the folder it really runs in, not the one the line
// started in.
func TestEvaluate_FollowsWorkingDirectory(t *testing.T) {
	ps := loadTestPolicy(t)
	// The session runs in ~/project.
	for want, cmds := range map[Outcome][]string{
		OutcomeDeny: {
			`cd ~ && rm -rf *`,
			`cd ~ && rm -rf ./*`,
			`cd ~ && rm -rf .`,
			`cd && rm -rf *`,
			`cd ~; rm -rf *`,
			`cd ~ && ls && rm -rf *`,
			`cd ~ || exit 1; rm -rf *`,
			`(cd ~ && rm -rf *)`,
			`{ cd ~; }; rm -rf *`,
			`if cd ~; then rm -rf *; fi`,
			`if ! cd ~; then exit; fi; rm -rf *`,
			`for d in ~ build; do cd "$d"; rm -rf *; done`,
			`while true; do cd ~; break; done; rm -rf *`,
			`f() { cd ~; }; f; rm -rf *`,
			`command cd ~ && rm -rf *`,
			`cd -- ~ && rm -rf *`,
			`cd -P ~ && rm -rf *`,
			`pushd ~ && rm -rf *`,
			`cd ~ && cd /tmp && cd - && rm -rf *`,
			`pushd ~ && pushd /tmp && popd && rm -rf *`,
			`eval "cd ~" && rm -rf *`,
			`eval "cd ~ && rm -rf *"`,
			`cd ~ && bash -c 'rm -rf *'`,
			`bash -c 'cd ~ && rm -rf *'`,
			`cd ~ && echo x | xargs rm -rf *`,
			`cd ~ && rm -rf "$PWD"/*`,
			`cd ~ && d=$PWD && rm -rf "$d"/*`,
			`cd / && rm -rf home`,
			`cd .. && rm -rf project`,
			`cd ~ && rm -rf project/*`,
			`cd ~ && find . -delete`,
			`cd ~ && rm -rf .ssh`,
			// A wildcard that empties a folder counts as deleting it.
			`rm -rf *`,
			`rm -rf ./*`,
			`rm -rf ../*`,
			`rm -rf ../*/`,
			`rm -rf ~/*`,
			`rm -rf ~/.*`,
			`rm -rf ~/{*,.*}`,
			`rm -rf ~/*/*`,
			`rm -rf /*`,
			`d=$HOME; rm -rf "$d"/*`,
			// If that cd fails, the delete runs here.
			`cd /nope/build; rm -rf *`,
			// Other spellings of a recursive delete.
			`rm -r ~`,
			`rm -Rf ~`,
			`rm --recursive ~`,
			`find ~ -type f -exec rm {} +`,
			`find ~ -type f -exec sudo rm -f {} \;`,
		},
		OutcomeAsk: {
			`cd "$(mktemp -d)" && rm -rf *`,
			`cd "$LELU_TEST_UNSET_VAR" && rm -rf *`,
			`cd "$LELU_TEST_UNSET_VAR" && rm -rf build`,
			`cd "$(mktemp -d)" && cd sub && rm -rf build`,
			`cd "$(mktemp -d)" && find . -delete`,
			`popd && rm -rf build`,
			`cd - && rm -rf build`,
			`rm -r "$(cat list)"`,
		},
		OutcomeAllow: {
			`cd build && rm -rf *`,
			`cd build && rm -rf ./*`,
			`mkdir -p build && cd build && rm -rf * && cmake ..`,
			`cd build || exit 1; rm -rf *`,
			`cd build || { echo no; exit 1; }; rm -rf *`,
			`for d in a b; do cd "$d" || continue; rm -rf *; done`,
			`(cd ~ && ls); rm -rf build`,
			`cd ~ | true; rm -rf build`,
			`echo "$(cd ~ && pwd)"; rm -rf build`,
			`cd /tmp/x && rm -rf *`,
			`cd ~/project/web && rm -rf node_modules && npm install`,
			`cd ../other && rm -rf dist`,
			`cd web && find . -type f -delete`,
			`cd "$(mktemp -d)" && rm -rf /tmp/x`,
			`cd "$(git rev-parse --show-toplevel)" && npm test`,
			`cd "$(mktemp -d)" && find . -name '*.pyc' -delete`,
			`rm -rf build/* dist/*`,
			`rm -rf *.log`,
			`rm -rf */node_modules`,
			`rm -rf node_modules`,
			`rm -rf ./dist build`,
			`rm -r build`,
			`rm notes.txt`,
			`find . -name '*.tmp' -exec rm {} +`,
			`find build -type f -exec rm {} +`,
		},
	} {
		for _, cmd := range cmds {
			if d := irrDecide(t, ps, cmd); d.Outcome != want {
				t.Errorf("%q = %s by %q (%s), want %s", cmd, d.Outcome, d.Rule, d.Reason, want)
			}
		}
	}
}

// A cd to a folder that exists succeeds, so what follows doesn't run in the
// starting folder. One that may not exist leaves both possible.
func TestEvaluate_CdToExistingFolder(t *testing.T) {
	ps := loadTestPolicy(t)
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	for cmd, want := range map[string]Outcome{
		"cd build; rm -rf *": OutcomeAllow,
		"cd bulid; rm -rf *": OutcomeDeny,
	} {
		if d := ps.Evaluate(AnalyzeCommand(cmd, cwd, testEnv(irrHome)), irrHome); d.Outcome != want {
			t.Errorf("%q = %s (%s), want %s", cmd, d.Outcome, d.Reason, want)
		}
	}
}

// The other rules see where a command runs too.
func TestAnalyzeCommand_PathsFollowCd(t *testing.T) {
	a := AnalyzeCommand(`cd ~/.aws && cat credentials > out.txt`, irrHome+"/project", testEnv(irrHome))
	last := a.Calls[len(a.Calls)-1]
	if len(last.ResolvedPaths) != 1 || last.ResolvedPaths[0] != irrHome+"/.aws/credentials" {
		t.Errorf("paths = %v", last.ResolvedPaths)
	}
	if len(last.RedirectPaths) != 1 || last.RedirectPaths[0] != irrHome+"/.aws/out.txt" {
		t.Errorf("redirects = %v", last.RedirectPaths)
	}
}

// Many cds must not blow up the work per line.
func TestAnalyzeCommand_BoundsDirectories(t *testing.T) {
	cmd := ""
	for i := 0; i < 40; i++ {
		cmd += "cd d" + string(rune('a'+i%26)) + "; "
	}
	a := AnalyzeCommand(cmd+"rm -rf build", irrHome+"/project", testEnv(irrHome))
	if len(a.Calls) > maxCalls {
		t.Fatalf("%d calls, want at most %d", len(a.Calls), maxCalls)
	}
}
