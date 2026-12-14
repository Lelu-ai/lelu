package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

func TestOpenAuditFile_UnsetKeepsStdout(t *testing.T) {
	for _, v := range []string{"", "   "} {
		f, err := openAuditFile(v)
		if err != nil || f != nil {
			t.Fatalf("openAuditFile(%q) = (%v, %v), want (nil, nil)", v, f, err)
		}
	}
}

func TestOpenAuditFile_RelativePathIsMadeAbsolute(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	f, err := openAuditFile("audit.jsonl")
	if err != nil {
		t.Fatalf("openAuditFile: %v", err)
	}
	defer f.Close()
	if !filepath.IsAbs(f.Path()) {
		t.Fatalf("Path() = %q, want an absolute path", f.Path())
	}
	if _, err := os.Stat(filepath.Join(dir, "audit.jsonl")); err != nil {
		t.Fatalf("file was not created in the working directory: %v", err)
	}
}

// The engine exits when the file cannot be used, for either reason: it cannot
// be opened, or another engine already has it.
func TestOpenAuditFile_Refusals(t *testing.T) {
	dir := t.TempDir()
	if _, err := openAuditFile(filepath.Join(dir, "missing", "audit.jsonl")); err == nil {
		t.Fatal("a path in a directory that does not exist was accepted")
	}

	path := filepath.Join(dir, "audit.jsonl")
	first, err := openAuditFile(path)
	if err != nil {
		t.Fatalf("first engine: %v", err)
	}
	defer first.Close()
	if !first.Locked() {
		t.Skip("no file lock on this platform")
	}
	second, err := openAuditFile(path)
	if err == nil {
		second.Close()
		t.Fatal("a second engine was allowed to open the same audit file")
	}
	if !errors.Is(err, audit.ErrFileInUse) {
		t.Fatalf("second engine error = %v, want audit.ErrFileInUse", err)
	}
}

func TestDescribeAuditFile(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	newWriter := func(f *audit.FileSink, state string) *audit.Writer {
		w := audit.New(audit.Config{BatchSize: 1, FlushEvery: time.Hour, Sink: f, StatePath: state})
		w.SetSigner(key, "test-key")
		return w
	}

	// New file, new chain.
	pathA := filepath.Join(dir, "a.jsonl")
	f, err := openAuditFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	w := newWriter(f, statePath)
	lines := describeAuditFile(f, w)
	if len(lines) != 1 || !strings.Contains(lines[0], pathA) ||
		!strings.Contains(lines[0], "not stdout") || !strings.Contains(lines[0], "starting a new chain at seq 1") {
		t.Fatalf("new file, new chain: %q", lines)
	}
	w.Log(audit.Event{Actor: "a", Action: "x", Decision: "allowed"})
	w.Log(audit.Event{Actor: "a", Action: "x", Decision: "allowed"})
	w.Close()
	f.Close()

	// Same file, chain continues: no hint needed, the file holds the start.
	f, err = openAuditFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	w = newWriter(f, statePath)
	prev, _ := w.ChainStart()
	lines = describeAuditFile(f, w)
	if len(lines) != 1 || !strings.Contains(lines[0], "continuing the chain at seq 3, prev_hash "+prev) {
		t.Fatalf("same file, continued chain: %q", lines)
	}
	w.Close()
	f.Close()

	// New file, chain continues: the line must give the verify step.
	f, err = openAuditFile(filepath.Join(dir, "b.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	w = newWriter(f, statePath)
	prev, _ = w.ChainStart()
	lines = describeAuditFile(f, w)
	if len(lines) != 2 || !strings.Contains(lines[0], "continuing the chain at seq 3, prev_hash "+prev) ||
		!strings.Contains(lines[1], "--genesis-prev-hash "+prev) {
		t.Fatalf("new file, continued chain: %q", lines)
	}
	w.Close()
	f.Close()

	// Unsigned events leave a sequence to continue and no hash.
	unsignedState := filepath.Join(dir, "unsigned-state.json")
	pathC := filepath.Join(dir, "c.jsonl")
	for i, want := range []string{"starting a new chain at seq 1", "continuing at seq 2 (earlier events were unsigned"} {
		f, err = openAuditFile(pathC)
		if err != nil {
			t.Fatal(err)
		}
		w = audit.New(audit.Config{BatchSize: 1, FlushEvery: time.Hour, Sink: f, StatePath: unsignedState})
		lines = describeAuditFile(f, w)
		if len(lines) != 1 || !strings.Contains(lines[0], want) {
			t.Fatalf("unsigned, start %d: %q", i+1, lines)
		}
		w.Log(audit.Event{Actor: "a", Action: "x", Decision: "allowed"})
		w.Close()
		f.Close()
	}

	// File with content, no chain state: a second chain lands in the file.
	f, err = openAuditFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	w = audit.New(audit.Config{BatchSize: 1, FlushEvery: time.Hour, Sink: &bytes.Buffer{}})
	lines = describeAuditFile(f, w)
	if len(lines) != 2 || !strings.Contains(lines[1], "WARNING") || !strings.Contains(lines[1], "already has content") {
		t.Fatalf("existing file, no chain state: %q", lines)
	}
	w.Close()
	f.Close()
}
