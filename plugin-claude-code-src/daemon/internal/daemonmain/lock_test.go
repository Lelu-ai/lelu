package daemonmain

import (
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestClaimDataDir_OneDaemonPerDirectory(t *testing.T) {
	dir := t.TempDir()
	first, ok := claimDataDir(dir, time.Second)
	if !ok {
		t.Fatal("the first daemon must get the directory")
	}
	l, err := net.Listen("unix", filepath.Join(dir, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := claimDataDir(dir, time.Second); ok {
		t.Error("a second daemon must leave while the first one answers")
	}

	// The first daemon stops: the next one gets the directory.
	l.Close()
	first.Close()
	next, ok := claimDataDir(dir, time.Second)
	if !ok {
		t.Fatal("the lock must be free once its holder is gone")
	}
	next.Close()
}

func TestClaimDataDir_TakesOverFromOneThatDoesNotAnswer(t *testing.T) {
	dir := t.TempDir()
	holder, _ := claimDataDir(dir, time.Second)
	defer holder.Close()
	next, ok := claimDataDir(dir, 50*time.Millisecond)
	if !ok {
		t.Fatal("a daemon with no working socket must not keep Lelu down")
	}
	next.Close()
}
