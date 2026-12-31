package daemon

import (
	"strings"
	"testing"
	"time"
)

func TestLoopTracker_FlagsAfterThreshold(t *testing.T) {
	lt := NewLoopTracker()
	cfg := LoopConfig{Enabled: true, RepeatThreshold: 3, WindowSeconds: 60}
	now := time.Now()

	for i := 0; i < 2; i++ {
		isLoop, count := lt.Check(cfg, "s1", "Bash:rm -rf build", now)
		if isLoop {
			t.Fatalf("call %d: flagged as loop too early (count=%d)", i+1, count)
		}
	}

	isLoop, count := lt.Check(cfg, "s1", "Bash:rm -rf build", now)
	if !isLoop {
		t.Errorf("3rd identical call should trigger the loop flag, got count=%d", count)
	}
	if count != 3 {
		t.Errorf("count = %d, want 3", count)
	}
}

func TestLoopTracker_DifferentCommandsDoNotAccumulate(t *testing.T) {
	lt := NewLoopTracker()
	cfg := LoopConfig{Enabled: true, RepeatThreshold: 3, WindowSeconds: 60}
	now := time.Now()

	cmds := []string{"Bash:ls", "Bash:pwd", "Bash:whoami"}
	for _, c := range cmds {
		if isLoop, _ := lt.Check(cfg, "s1", c, now); isLoop {
			t.Errorf("distinct commands should never trigger loop detection: %q", c)
		}
	}
}

func TestLoopTracker_DifferentSessionsTrackedIndependently(t *testing.T) {
	lt := NewLoopTracker()
	cfg := LoopConfig{Enabled: true, RepeatThreshold: 2, WindowSeconds: 60}
	now := time.Now()

	lt.Check(cfg, "session-A", "Bash:rm -rf x", now)
	// session-B's first occurrence of the same key should not inherit session-A's count.
	isLoop, count := lt.Check(cfg, "session-B", "Bash:rm -rf x", now)
	if isLoop {
		t.Errorf("session-B should start with its own fresh count, got isLoop=true count=%d", count)
	}
}

func TestLoopTracker_OldEventsOutsideWindowDoNotCount(t *testing.T) {
	lt := NewLoopTracker()
	cfg := LoopConfig{Enabled: true, RepeatThreshold: 2, WindowSeconds: 5}
	base := time.Now()

	lt.Check(cfg, "s1", "Bash:poll", base)
	// second occurrence well outside the 5s window
	isLoop, count := lt.Check(cfg, "s1", "Bash:poll", base.Add(1*time.Hour))
	if isLoop {
		t.Errorf("events outside the window should not accumulate, got count=%d", count)
	}
}

func TestLoopTracker_DisabledNeverFlags(t *testing.T) {
	lt := NewLoopTracker()
	cfg := LoopConfig{Enabled: false, RepeatThreshold: 1, WindowSeconds: 60}
	now := time.Now()

	for i := 0; i < 5; i++ {
		if isLoop, _ := lt.Check(cfg, "s1", "Bash:x", now); isLoop {
			t.Fatalf("disabled loop detection must never flag anything")
		}
	}
}

func TestLoopKey_BashUsesCommand(t *testing.T) {
	got := LoopKey(Request{Tool: "Bash", Command: "ls -la"})
	if got != "Bash:ls -la" {
		t.Errorf("LoopKey = %q", got)
	}
}

func TestLoopKey_EditUsesFilePathAndInput(t *testing.T) {
	for _, tool := range []string{"Edit", "Write", "MultiEdit", "NotebookEdit"} {
		base := Request{Tool: tool, FilePath: "/tmp/foo.txt", InputHash: "aa"}
		otherEdit, otherFile := base, base
		otherEdit.InputHash = "bb"
		otherFile.FilePath = "/tmp/bar.txt"
		if LoopKey(base) == LoopKey(otherEdit) {
			t.Errorf("%s: two different edits to one file share a key", tool)
		}
		if LoopKey(base) == LoopKey(otherFile) {
			t.Errorf("%s: edits to two files share a key", tool)
		}
		if LoopKey(base) != LoopKey(base) {
			t.Errorf("%s: the same edit must keep its key", tool)
		}
	}
}

// A loop is raised once per RepeatThreshold repeats, not on every repeat after
// the first report (#417), and a loop that keeps going is raised again.
func TestLoopTracker_ReportsOncePerThresholdRepeats(t *testing.T) {
	lt := NewLoopTracker()
	cfg := LoopConfig{Enabled: true, RepeatThreshold: 5, WindowSeconds: 300}
	now := time.Now()

	var flagged []int
	for i := 1; i <= 12; i++ {
		// Another action in between must neither reset nor add to the count.
		lt.Check(cfg, "s1", "Bash:other-"+string(rune('a'+i)), now)
		if isLoop, count := lt.Check(cfg, "s1", "Bash:npm test", now); isLoop {
			flagged = append(flagged, i)
			if count != 5 {
				t.Errorf("call %d: count = %d, want 5", i, count)
			}
		}
	}
	if len(flagged) != 2 || flagged[0] != 5 || flagged[1] != 10 {
		t.Errorf("flagged calls %v, want [5 10]", flagged)
	}
}

func TestLoopReason_NamesWhatRepeated(t *testing.T) {
	cases := []struct {
		req  Request
		want string
	}{
		{Request{Tool: "Bash", Command: "npm test"}, "the same command has been run 5 times in this session within 300s"},
		{Request{Tool: "Edit", FilePath: "/p/a.go"}, "the same change to /p/a.go has been made 5 times"},
		{Request{Tool: "WebFetch", URL: "https://example.com"}, "the same URL has been fetched 5 times"},
	}
	for _, tc := range cases {
		if got := loopReason(tc.req, 5, 300); !strings.Contains(got, tc.want) {
			t.Errorf("%s: reason %q does not contain %q", tc.req.Tool, got, tc.want)
		}
	}
}

func TestLoopKey_UnknownToolEmpty(t *testing.T) {
	got := LoopKey(Request{Tool: "mcp__something"})
	if got != "" {
		t.Errorf("LoopKey for an untracked tool should be empty, got %q", got)
	}
}
