package audit

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// memCheckpoints collects published checkpoints.
type memCheckpoints struct {
	mu  sync.Mutex
	cps []Checkpoint
	err error
}

func (m *memCheckpoints) PublishCheckpoint(c Checkpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cps = append(m.cps, c)
	return m.err
}

func (m *memCheckpoints) all() []Checkpoint {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Checkpoint(nil), m.cps...)
}

func decodeAll(t *testing.T, buf *bytes.Buffer) []Event {
	t.Helper()
	var out []Event
	dec := json.NewDecoder(buf)
	for dec.More() {
		var e Event
		if err := dec.Decode(&e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

// checkpointedLog writes n events with a checkpoint every `every` events and
// returns the log, the checkpoints and the key set.
func checkpointedLog(t *testing.T, n, every int, statePath string) ([]Event, []Checkpoint, KeySet) {
	t.Helper()
	key := testKey(t)
	buf := &bytes.Buffer{}
	sink := &memCheckpoints{}
	w := New(Config{BatchSize: 100, FlushEvery: time.Hour, Sink: buf, StatePath: statePath,
		CheckpointSinks: []CheckpointSink{sink}, CheckpointEvery: every})
	w.SetSigner(key, "kid-1")
	for i := 0; i < n; i++ {
		w.Log(Event{Actor: "bot", Action: "act", Decision: "allowed"})
	}
	w.Close()
	return decodeAll(t, buf), sink.all(), KeySet{"kid-1": &key.PublicKey}
}

func sizes(cps []Checkpoint) []uint64 {
	out := make([]uint64, len(cps))
	for i, c := range cps {
		out[i] = c.TreeSize
	}
	return out
}

func TestCheckpoint_EveryNAndFinal(t *testing.T) {
	// One batch of 10 with every=3: checkpoints are taken at exactly 3, 6
	// and 9 inside the batch, and Close adds a final one at 10.
	events, cps, keys := checkpointedLog(t, 10, 3, "")
	if got := sizes(cps); len(got) != 4 || got[0] != 3 || got[1] != 6 || got[2] != 9 || got[3] != 10 {
		t.Fatalf("checkpoint tree sizes = %v, want [3 6 9 10]", got)
	}
	for i, c := range cps {
		if err := VerifyCheckpointSignature(c, keys); err != nil {
			t.Fatalf("checkpoint %d: %v", i, err)
		}
		if c.FirstSeq != 1 || c.Seq != events[c.TreeSize-1].Seq {
			t.Fatalf("checkpoint %d: first_seq %d seq %d", i, c.FirstSeq, c.Seq)
		}
		d, _ := EventDigest(events[c.TreeSize-1])
		if c.HeadHash != encodeHash(d) {
			t.Fatalf("checkpoint %d: head_hash is not the head event's chain hash", i)
		}
	}
}

func TestCheckpoint_NoSinksNoCheckpoints(t *testing.T) {
	key := testKey(t)
	w := New(Config{BatchSize: 1, FlushEvery: time.Hour, Sink: &bytes.Buffer{}, CheckpointEvery: 1})
	w.SetSigner(key, "kid-1")
	w.Log(Event{Actor: "a"})
	w.Close()
	if w.Checkpoints() != 0 {
		t.Fatalf("made %d checkpoints with no destination", w.Checkpoints())
	}
}

func TestCheckpoint_IntervalTrigger(t *testing.T) {
	key := testKey(t)
	sink := &memCheckpoints{}
	w := New(Config{BatchSize: 100, FlushEvery: 5 * time.Millisecond, Sink: &bytes.Buffer{},
		CheckpointSinks: []CheckpointSink{sink}, CheckpointInterval: 20 * time.Millisecond})
	w.SetSigner(key, "kid-1")
	defer w.Close()

	waitFor := func(n int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for len(sink.all()) < n {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for checkpoint %d (have %d)", n, len(sink.all()))
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	w.Log(Event{Actor: "a"})
	w.Log(Event{Actor: "b"})
	waitFor(1)
	// No new events: no new checkpoint, however many intervals pass.
	time.Sleep(100 * time.Millisecond)
	if got := len(sink.all()); got != 1 {
		t.Fatalf("checkpoints without new events: %d", got)
	}
	w.Log(Event{Actor: "c"})
	waitFor(2)
	if got := sizes(sink.all()); got[0] != 2 || got[1] != 3 {
		t.Fatalf("tree sizes = %v, want [2 3]", got)
	}
}

func TestCheckpoint_SignatureCoversEveryField(t *testing.T) {
	_, cps, keys := checkpointedLog(t, 4, 2, "")
	c := cps[0]
	mutations := map[string]func(*Checkpoint){
		"seq":         func(c *Checkpoint) { c.Seq++ },
		"head_hash":   func(c *Checkpoint) { c.HeadHash = cps[1].HeadHash },
		"tree_size":   func(c *Checkpoint) { c.TreeSize++ },
		"merkle_root": func(c *Checkpoint) { c.MerkleRoot = cps[1].MerkleRoot },
		"first_seq":   func(c *Checkpoint) { c.FirstSeq++ },
		"time":        func(c *Checkpoint) { c.Time = c.Time.Add(time.Second) },
	}
	for name, mut := range mutations {
		m := c
		mut(&m)
		if VerifyCheckpointSignature(m, keys) == nil {
			t.Errorf("changing %s did not break the signature", name)
		}
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	if VerifyCheckpointSignature(c, KeySet{"kid-1": &other.PublicKey}) == nil {
		t.Error("checkpoint verified under the wrong key")
	}
}

func TestVerifyCheckpoints_Passing(t *testing.T) {
	events, cps, keys := checkpointedLog(t, 10, 3, "")
	rep := VerifyCheckpoints(events, cps, keys)
	if rep.Failed != 0 {
		t.Fatalf("failed: %+v", rep.Results)
	}
	if rep.LastProvenSeq != 10 || rep.LastProvenTreeSize != 10 || rep.Unproven != 0 {
		t.Fatalf("last proven seq %d size %d unproven %d", rep.LastProvenSeq, rep.LastProvenTreeSize, rep.Unproven)
	}
}

func TestVerifyCheckpoints_Truncation(t *testing.T) {
	events, cps, keys := checkpointedLog(t, 10, 3, "")
	// Delete the last two events. The chain still verifies on its own: no
	// remaining event points at the deleted ones.
	cut := events[:8]
	if rep := VerifyLog(cut, keys, VerifyOptions{}); rep.FailureCount != 0 || rep.Missing != 0 {
		t.Fatalf("precondition: the cut log verifies on its own: %+v", rep)
	}
	rep := VerifyCheckpoints(cut, cps, keys)
	if rep.Failed != 2 {
		t.Fatalf("failed = %d, want 2: %+v", rep.Failed, rep.Results)
	}
	for _, r := range rep.Results[2:] {
		if r.Status != CheckpointTruncated {
			t.Fatalf("checkpoint at size %d: status %s, want truncated", r.TreeSize, r.Status)
		}
	}
	if rep.Results[3].Missing != 2 {
		t.Fatalf("missing = %d, want 2", rep.Results[3].Missing)
	}
	if rep.LastProvenSeq != 6 || rep.Unproven != 2 {
		t.Fatalf("last proven seq %d unproven %d, want 6 and 2", rep.LastProvenSeq, rep.Unproven)
	}
}

// resign rewrites the chain from index from on, re-signing every event with
// the engine's own key: what someone holding the key can do to the log.
func resign(t *testing.T, events []Event, from int) []Event {
	t.Helper()
	key := testKey(t)
	out := append([]Event(nil), events...)
	prev := ""
	if from > 0 {
		d, err := EventDigest(out[from-1])
		if err != nil {
			t.Fatal(err)
		}
		prev = encodeHash(d)
	}
	for i := from; i < len(out); i++ {
		e, h, err := signEvent(key, "kid-1", out[i], prev)
		if err != nil {
			t.Fatal(err)
		}
		out[i], prev = e, h
	}
	return out
}

func TestVerifyCheckpoints_TailRewriteResignedWithSameKey(t *testing.T) {
	events, cps, keys := checkpointedLog(t, 10, 3, "")
	forged := append([]Event(nil), events...)
	forged[7].Decision = "denied" // seq 8
	forged[7].Reason = "nothing to see"
	forged = resign(t, forged, 7)

	// The forged log is perfect by its own lights.
	if rep := VerifyLog(forged, keys, VerifyOptions{HighWater: 10, HighWaterKnown: true}); !rep.Complete() {
		t.Fatalf("precondition: re-signed log verifies: %+v", rep)
	}
	rep := VerifyCheckpoints(forged, cps, keys)
	want := []string{CheckpointOK, CheckpointOK, CheckpointRewritten, CheckpointRewritten}
	for i, r := range rep.Results {
		if r.Status != want[i] {
			t.Fatalf("checkpoint %d (size %d): %s, want %s", i, r.TreeSize, r.Status, want[i])
		}
	}
	if r := rep.Results[2]; r.ChangedAfterSeq != 6 || r.ChangedThroughSeq != 9 {
		t.Fatalf("change bounded to (%d, %d], want (6, 9]", r.ChangedAfterSeq, r.ChangedThroughSeq)
	}
	if rep.LastProvenSeq != 6 {
		t.Fatalf("last proven seq %d, want 6", rep.LastProvenSeq)
	}
}

func TestVerifyCheckpoints_TruncateAndRegrow(t *testing.T) {
	// Cut the last three events and write three fresh ones in their place,
	// with the right sequence numbers and the engine's key.
	events, cps, keys := checkpointedLog(t, 10, 3, "")
	forged := append([]Event(nil), events...)
	for i := 7; i < 10; i++ {
		forged[i].TraceID = "replacement"
	}
	forged = resign(t, forged, 7)
	rep := VerifyCheckpoints(forged, cps, keys)
	if rep.Failed != 2 || rep.Results[3].Status != CheckpointRewritten {
		t.Fatalf("results: %+v", rep.Results)
	}
}

func TestVerifyCheckpoints_ForgedCheckpoint(t *testing.T) {
	events, cps, keys := checkpointedLog(t, 4, 2, "")
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	forged, err := SignCheckpoint(cps[0], other, "kid-1")
	if err != nil {
		t.Fatal(err)
	}
	rep := VerifyCheckpoints(events, append(cps, forged), keys)
	if rep.Failed != 1 || rep.Results[len(cps)].Status != CheckpointBadSignature {
		t.Fatalf("results: %+v", rep.Results)
	}
}

func TestVerifyCheckpoints_TreeStartMissing(t *testing.T) {
	events, cps, keys := checkpointedLog(t, 6, 3, "")
	rep := VerifyCheckpoints(events[1:], cps, keys)
	for _, r := range rep.Results {
		if r.Status != CheckpointTreeStartMissing {
			t.Fatalf("status %s, want tree_start_missing", r.Status)
		}
	}
}

func TestCheckpoint_TreeSurvivesRestart(t *testing.T) {
	state := filepath.Join(t.TempDir(), "chain.json")
	first, _, keys := checkpointedLog(t, 5, 100, state)
	second, cps, _ := checkpointedLog(t, 5, 100, state)
	all := append(first, second...)
	if len(cps) != 1 {
		t.Fatalf("checkpoints = %d", len(cps))
	}
	if c := cps[0]; c.FirstSeq != 1 || c.TreeSize != 10 || c.Seq != 10 {
		t.Fatalf("checkpoint after restart: first_seq %d tree_size %d seq %d", c.FirstSeq, c.TreeSize, c.Seq)
	}
	if rep := VerifyCheckpoints(all, cps, keys); rep.Failed != 0 || rep.LastProvenSeq != 10 {
		t.Fatalf("results: %+v", rep)
	}
}

func TestCheckpoint_TreeStartsAfterUpgrade(t *testing.T) {
	// A state file from before checkpoints: a chain hash, no tree. The tree
	// starts at the next event, and the checkpoint says so.
	state := filepath.Join(t.TempDir(), "chain.json")
	first, _, keys := checkpointedLog(t, 4, 100, state)
	hash, hw, err := ReadChainState(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveChainState(state, chainState{ChainHash: hash, NextSeq: hw}); err != nil {
		t.Fatal(err)
	}
	second, cps, _ := checkpointedLog(t, 3, 100, state)
	if c := cps[0]; c.FirstSeq != 5 || c.TreeSize != 3 {
		t.Fatalf("first_seq %d tree_size %d, want 5 and 3", c.FirstSeq, c.TreeSize)
	}
	if rep := VerifyCheckpoints(append(first, second...), cps, keys); rep.Failed != 0 || rep.Unproven != 0 {
		t.Fatalf("results: %+v", rep)
	}
}

func TestCheckpoint_SinkErrorIsCountedNotFatal(t *testing.T) {
	key := testKey(t)
	buf := &bytes.Buffer{}
	sink := &memCheckpoints{err: errors.New("disk full")}
	w := New(Config{BatchSize: 1, FlushEvery: time.Hour, Sink: buf,
		CheckpointSinks: []CheckpointSink{sink}, CheckpointEvery: 1})
	w.SetSigner(key, "kid-1")
	w.Log(Event{Actor: "a"})
	w.Log(Event{Actor: "b"})
	w.Close()
	if len(decodeAll(t, buf)) != 2 {
		t.Fatal("a failing checkpoint sink affected the audit log")
	}
	if w.CheckpointErrors() != 2 {
		t.Fatalf("checkpoint errors = %d, want 2", w.CheckpointErrors())
	}
}

func TestCheckpointLineSink_RoundTrip(t *testing.T) {
	_, cps, keys := checkpointedLog(t, 4, 2, "")
	buf := &bytes.Buffer{}
	for _, c := range cps {
		if err := (CheckpointLineSink{W: buf}).PublishCheckpoint(c); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ParseCheckpoints(buf.Bytes())
	if err != nil || len(got) != len(cps) {
		t.Fatalf("parsed %d, err %v", len(got), err)
	}
	for _, c := range got {
		if err := VerifyCheckpointSignature(c, keys); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ParseCheckpoints([]byte(`{"seq":1}`)); err == nil {
		t.Fatal("a line that is not a checkpoint was accepted")
	}
}

func TestInclusionProof(t *testing.T) {
	events, cps, keys := checkpointedLog(t, 7, 100, "")
	cp := cps[len(cps)-1]
	for _, e := range events {
		p, err := ProveInclusion(events, cp, e.Seq)
		if err != nil {
			t.Fatalf("seq %d: %v", e.Seq, err)
		}
		// Round-trip through JSON: the proof is a document handed to someone.
		b, _ := json.Marshal(p)
		var q InclusionProof
		if err := json.Unmarshal(b, &q); err != nil {
			t.Fatal(err)
		}
		if err := VerifyInclusionProof(q, keys); err != nil {
			t.Fatalf("seq %d: %v", e.Seq, err)
		}
	}

	p, _ := ProveInclusion(events, cp, 3)
	edited := p
	edited.Event.Decision = "denied"
	if VerifyInclusionProof(edited, keys) == nil {
		t.Fatal("proof verified for an edited event")
	}
	// An attacker re-signs the edited event: its receipt is valid, but it is
	// not the leaf the checkpoint committed to.
	resigned := p
	var err error
	if resigned.Event, _, err = signEvent(testKey(t), "kid-1", edited.Event, p.Event.PrevHash); err != nil {
		t.Fatal(err)
	}
	if VerifyInclusionProof(resigned, keys) == nil {
		t.Fatal("proof verified for a re-signed, edited event")
	}
	moved := p
	moved.LeafIndex++
	if VerifyInclusionProof(moved, keys) == nil {
		t.Fatal("proof verified at the wrong index")
	}

	// A log that no longer matches the checkpoint yields no proof.
	forged := append([]Event(nil), events...)
	forged[5].Reason = "changed"
	forged = resign(t, forged, 5)
	if _, err := ProveInclusion(forged, cp, 2); err == nil {
		t.Fatal("proved inclusion against a rewritten log")
	}
	if _, err := ProveInclusion(events, cps[0], 99); err == nil {
		t.Fatal("proved inclusion of an event the checkpoint does not cover")
	}
}

func TestCheckpointSettingsFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	s, err := CheckpointSettingsFromEnv(env(nil))
	if err != nil || s.Enabled() || s.Every != DefaultCheckpointEvery || s.Interval != DefaultCheckpointInterval {
		t.Fatalf("defaults: %+v %v", s, err)
	}
	s, err = CheckpointSettingsFromEnv(env(map[string]string{EnvCheckpointPath: "/x", EnvCheckpointEvery: "0", EnvCheckpointInterval: "5s"}))
	if err != nil || !s.Enabled() || s.Every != 0 || s.Interval != 5*time.Second {
		t.Fatalf("explicit: %+v %v", s, err)
	}
	for _, bad := range []map[string]string{
		{EnvCheckpointEvery: "-1"},
		{EnvCheckpointEvery: "ten"},
		{EnvCheckpointInterval: "soon"},
		{EnvCheckpointPath: "/x", EnvCheckpointEvery: "0", EnvCheckpointInterval: "0"},
	} {
		if _, err := CheckpointSettingsFromEnv(env(bad)); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}
