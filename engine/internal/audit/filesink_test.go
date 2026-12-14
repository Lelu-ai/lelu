package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// readEvents decodes the audit file line by line. Every non-empty line must
// be one whole JSON event; a line that is not fails the test, which is how
// the tests below notice two events run together on one line.
func readEvents(t *testing.T, path string) []Event {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open audit file: %v", err)
	}
	defer f.Close()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("line is not one JSON event: %v\nline: %s", err, line)
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read audit file: %v", err)
	}
	return out
}

// runWriter logs n events through a Writer that writes to the file at
// logPath, the way the engine does when LELU_AUDIT_LOG_PATH is set.
func runWriter(t *testing.T, logPath, statePath string, n int) {
	t.Helper()
	sink, err := OpenFileSink(logPath)
	if err != nil {
		t.Fatalf("OpenFileSink: %v", err)
	}
	w := New(Config{BatchSize: 1, FlushEvery: time.Hour, Sink: sink, StatePath: statePath})
	key := testKey(t)
	kid, err := DeriveKeyID(&key.PublicKey)
	if err != nil {
		t.Fatalf("DeriveKeyID: %v", err)
	}
	w.SetSigner(key, kid)
	for _, e := range chainOf(n) {
		w.Log(e)
	}
	w.Close()
	if err := sink.Close(); err != nil {
		t.Fatalf("close sink: %v", err)
	}
}

func TestFileSink_EventsLandInTheFile(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "audit.jsonl")
	runWriter(t, logPath, filepath.Join(dir, "state.json"), 5)

	events := readEvents(t, logPath)
	if len(events) != 5 {
		t.Fatalf("file holds %d events, want 5", len(events))
	}
	rep := VerifyChainReport(events, &testKey(t).PublicKey, "")
	if rep.FirstInvalidIndex != -1 || rep.Missing != 0 {
		t.Fatalf("file does not verify: %+v", rep)
	}
}

func TestFileSink_CreatedOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits")
	}
	// A permissive umask must not widen the mode: the file is created 0600.
	logPath := filepath.Join(t.TempDir(), "audit.jsonl")
	sink, err := OpenFileSink(logPath)
	if err != nil {
		t.Fatalf("OpenFileSink: %v", err)
	}
	defer sink.Close()
	st, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := st.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %o, want 600", got)
	}

	// An existing file keeps the mode its owner gave it.
	sink.Close()
	if err := os.Chmod(logPath, 0o640); err != nil {
		t.Fatal(err)
	}
	again, err := OpenFileSink(logPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer again.Close()
	if st, _ := os.Stat(logPath); st.Mode().Perm() != 0o640 {
		t.Fatalf("reopening changed the mode to %o, want 640", st.Mode().Perm())
	}
}

func TestFileSink_UnopenablePathIsAnError(t *testing.T) {
	_, err := OpenFileSink(filepath.Join(t.TempDir(), "no-such-dir", "audit.jsonl"))
	if err == nil {
		t.Fatal("OpenFileSink succeeded on a path whose directory does not exist")
	}
	if _, err := OpenFileSink(""); err == nil {
		t.Fatal("OpenFileSink succeeded on an empty path")
	}
}

// Two engines pointed at one file would interleave two chains. The second
// one to open the file must be refused, and must leave the file untouched.
func TestFileSink_SecondOpenIsRefused(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "audit.jsonl")
	first, err := OpenFileSink(logPath)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	if !first.Locked() {
		_ = first.Close()
		t.Skip("no file lock on this platform")
	}
	if _, err := first.Write([]byte(`{"seq":1}`)); err != nil { // no newline: an unfinished line
		t.Fatalf("write: %v", err)
	}

	second, err := OpenFileSink(logPath)
	if err == nil {
		_ = second.Close()
		t.Fatal("second open succeeded while the first holds the lock")
	}
	if !errors.Is(err, ErrFileInUse) {
		t.Fatalf("second open error = %v, want ErrFileInUse", err)
	}
	if !strings.Contains(err.Error(), logPath) {
		t.Fatalf("error does not name the file: %v", err)
	}
	got, _ := os.ReadFile(logPath)
	if string(got) != `{"seq":1}` {
		t.Fatalf("refused open changed the file: %q", got)
	}

	// Once the first one lets go, the file can be opened again.
	if err := first.Close(); err != nil {
		t.Fatalf("close first: %v", err)
	}
	third, err := OpenFileSink(logPath)
	if err != nil {
		t.Fatalf("open after close: %v", err)
	}
	_ = third.Close()
}

// A writer that was killed part-way through a line leaves a file with no
// final newline. The next open must finish that line, so the next event does
// not run into the broken one.
func TestFileSink_UnfinishedLastLineIsClosedOff(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "audit.jsonl")
	statePath := filepath.Join(dir, "state.json")
	runWriter(t, logPath, statePath, 3)

	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":4,"actor":"cut off he`); err != nil {
		t.Fatal(err)
	}
	f.Close()

	sink, err := OpenFileSink(logPath)
	if err != nil {
		t.Fatalf("OpenFileSink: %v", err)
	}
	if _, err := sink.Write([]byte("{\"seq\":5}\n")); err != nil {
		t.Fatal(err)
	}
	sink.Close()

	raw, _ := os.ReadFile(logPath)
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("file has %d lines, want 5:\n%s", len(lines), raw)
	}
	if lines[3] != `{"seq":4,"actor":"cut off he` || lines[4] != `{"seq":5}` {
		t.Fatalf("the unfinished line and the next event are not on separate lines:\n%s", raw)
	}

	// A file that already ends in a newline gets nothing added.
	before, _ := os.ReadFile(logPath)
	sink, err = OpenFileSink(logPath)
	if err != nil {
		t.Fatal(err)
	}
	sink.Close()
	after, _ := os.ReadFile(logPath)
	if !bytes.Equal(before, after) {
		t.Fatal("opening a file that ends in a newline changed it")
	}
}

// A restart appends to the same file, and the file as a whole verifies as one
// chain that reaches the high-water mark in the state file.
func TestFileSink_RestartAppendsAndTheWholeFileVerifies(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "audit.jsonl")
	statePath := filepath.Join(dir, "state.json")

	runWriter(t, logPath, statePath, 4)
	runWriter(t, logPath, statePath, 3)

	events := readEvents(t, logPath)
	if len(events) != 7 {
		t.Fatalf("file holds %d events after a restart, want 7", len(events))
	}
	st, err := loadChainState(statePath)
	if err != nil {
		t.Fatalf("load chain state: %v", err)
	}
	rep := VerifyChainReportAt(events, &testKey(t).PublicKey, "", st.NextSeq)
	if rep.FirstInvalidIndex != -1 || rep.Missing != 0 || rep.Truncated != 0 {
		t.Fatalf("file does not verify as one whole chain: %+v", rep)
	}
}

// A new file that starts part-way through the chain verifies on its own when
// the verifier is given the prev_hash the Writer reports at startup.
func TestWriter_ChainStartVerifiesAFileThatStartsMidChain(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	runWriter(t, filepath.Join(dir, "old.jsonl"), statePath, 4)

	fresh := New(Config{BatchSize: 1, FlushEvery: time.Hour, Sink: &bytes.Buffer{}})
	if prev, first := fresh.ChainStart(); prev != "" || first != 1 {
		t.Fatalf("new chain: ChainStart = (%q, %d), want (\"\", 1)", prev, first)
	}
	fresh.Close()

	newPath := filepath.Join(dir, "new.jsonl")
	sink, err := OpenFileSink(newPath)
	if err != nil {
		t.Fatal(err)
	}
	w := New(Config{BatchSize: 1, FlushEvery: time.Hour, Sink: sink, StatePath: statePath})
	key := testKey(t)
	kid, _ := DeriveKeyID(&key.PublicKey)
	w.SetSigner(key, kid)
	prev, first := w.ChainStart()
	if prev == "" || first != 5 {
		t.Fatalf("continued chain: ChainStart = (%q, %d), want a hash and 5", prev, first)
	}
	for _, e := range chainOf(2) {
		w.Log(e)
	}
	w.Close()
	sink.Close()

	events := readEvents(t, newPath)
	if len(events) != 2 || events[0].Seq != first {
		t.Fatalf("new file: %d events, first seq %d; want 2 events starting at %d", len(events), events[0].Seq, first)
	}
	if rep := VerifyChainReport(events, &key.PublicKey, prev); rep.FirstInvalidIndex != -1 {
		t.Fatalf("new file does not verify with the reported prev_hash: %+v", rep)
	}
	if rep := VerifyChainReport(events, &key.PublicKey, ""); rep.FirstInvalidIndex != 0 {
		t.Fatalf("new file verified without the prev_hash, which it should not: %+v", rep)
	}
}

// tornSink fails one write after accepting only part of it, the way a full
// disk does.
type tornSink struct {
	bytes.Buffer
	failOn int // 1-based index of the Write call to cut short
	calls  int
}

func (s *tornSink) Write(p []byte) (int, error) {
	s.calls++
	if s.calls == s.failOn {
		half := len(p) / 2
		s.Buffer.Write(p[:half])
		return half, errors.New("no space left on device")
	}
	return s.Buffer.Write(p)
}

// After a write that stopped part-way through a line, the next event must
// start on a new line. Without that, the broken line swallows the event that
// follows it.
func TestWriter_PartialWriteDoesNotSwallowTheNextEvent(t *testing.T) {
	sink := &tornSink{failOn: 2}
	w := New(Config{BatchSize: 1, FlushEvery: time.Hour, Sink: sink})
	for _, e := range chainOf(4) {
		w.Log(e)
	}
	w.Close()

	if got := w.WriteErrors(); got != 1 {
		t.Fatalf("WriteErrors = %d, want 1", got)
	}
	lines := strings.Split(strings.TrimRight(sink.String(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("sink has %d lines, want 4 (3 whole events and 1 broken line):\n%s", len(lines), sink.String())
	}
	var seqs []uint64
	for i, line := range lines {
		var e Event
		err := json.Unmarshal([]byte(line), &e)
		if i == 1 {
			if err == nil {
				t.Fatalf("line 2 should be the broken one, but it parsed: %s", line)
			}
			continue
		}
		if err != nil {
			t.Fatalf("line %d is not a whole event: %v\n%s", i+1, err, line)
		}
		seqs = append(seqs, e.Seq)
	}
	if len(seqs) != 3 || seqs[0] != 1 || seqs[1] != 3 || seqs[2] != 4 {
		t.Fatalf("whole events have seq %v, want [1 3 4]", seqs)
	}
}
