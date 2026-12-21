package daemon

import "testing"

// Commands from anthropics/claude-code#118331. The project sat under
// "~/Dev/Foo Git/", so an unquoted `rm -rf $R` split at the space and
// deleted ~/Dev/Foo, a separate repository.
func TestEvaluate_WordSplitAndWorkingDirectory(t *testing.T) {
	ps := loadTestPolicy(t)
	home := "/home/testuser"
	proj := "/home/testuser/Dev/Foo Git/Proj-pack"
	env := func(pwd string) map[string]string {
		return map[string]string{"HOME": home, "PWD": pwd}
	}

	cases := []struct {
		name string
		cwd  string
		cmd  string
		want Outcome
	}{
		// The incidents.
		{"original, run from the session's start directory", "/home/testuser/Dev/Foo",
			`cd "/home/testuser/Dev/Foo Git/Proj" && H=$(mktemp -d -p .zig-cache); H=$(realpath $H); rm -rf $H`, OutcomeAsk},
		{"worker 1", proj,
			`cd "/home/testuser/Dev/Foo Git/Proj-pack" && Z=$PWD/.scratch/out/bin/zigit; R=$PWD/.scratch/r9; rm -rf $R`, OutcomeDeny},
		{"worker 2", proj,
			`W=$PWD/.scratch/rw; rm -rf $W; mkdir -p $W/bin $W/root`, OutcomeDeny},
		{"worker 3", proj,
			`cd "/home/testuser/Dev/Foo Git/Proj-sub" && W=$PWD/.scratch; rm -rf $W/v7112`, OutcomeDeny},

		// Splitting is what is refused, not unquoted variables as such.
		{"unquoted, no space in the value", "/home/testuser/project", `R=$PWD/.scratch/r9; rm -rf $R`, OutcomeAllow},
		{"quoted, space in the value", proj, `R=$PWD/.scratch/r9; rm -rf "$R"`, OutcomeAllow},
		{"quoted inline", proj, `rm -rf "$PWD/.scratch/r9"`, OutcomeAllow},
		{"glob, not a variable", "/tmp", `rm -rf lelu-test-build*`, OutcomeAllow},
		{"a deliberate list in a variable", proj, `FILES="a b"; rm -rf $FILES`, OutcomeDeny},
		{"split in a non-destructive command", proj, `R=$PWD/x; ls $R`, OutcomeAllow},
		{"split in a force-push stays an ask", proj, `B="main dev"; git push --force origin $B`, OutcomeAsk},

		// The working directory and the folders above it.
		{"delete the working directory", proj, `rm -rf .`, OutcomeDeny},
		{"delete its parent", proj, `rm -rf ..`, OutcomeDeny},
		{"delete it by absolute path", proj, `rm -rf "/home/testuser/Dev/Foo Git/Proj-pack"`, OutcomeDeny},
		{"delete a folder above it", proj, `rm -rf "/home/testuser/Dev/Foo Git"`, OutcomeDeny},
		{"a sibling whose name is a prefix", proj, `rm -rf /home/testuser/Dev/Foo`, OutcomeAllow},
		{"a subfolder", proj, `rm -rf ./build`, OutcomeAllow},
		{"its contents by glob", "/tmp", `rm -rf ./lelu-test-nothing-here*`, OutcomeAllow},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := AnalyzeCommand(tc.cmd, tc.cwd, env(tc.cwd))
			got := ps.Evaluate(a, home)
			if got.Outcome != tc.want {
				t.Errorf("Evaluate(%q) in %q = %s (%s), want %s", tc.cmd, tc.cwd, got.Outcome, got.Reason, tc.want)
			}
		})
	}
}

func TestAnalyzeCommand_RecordsSplitWords(t *testing.T) {
	a := AnalyzeCommand(`R="/a b"; rm -rf $R "$R" $R/c`, "/tmp", map[string]string{"HOME": "/home/testuser"})
	var rm CommandCall
	for _, c := range a.Calls {
		if c.Name == "rm" {
			rm = c
		}
	}
	want := []string{"$R", "$R/c"}
	if len(rm.SplitArgs) != len(want) || rm.SplitArgs[0] != want[0] || rm.SplitArgs[1] != want[1] {
		t.Fatalf("SplitArgs = %q, want %q", rm.SplitArgs, want)
	}
}
