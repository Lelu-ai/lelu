package audit

import (
	"bytes"
	"crypto/rsa"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// GHSA-mw3g-mf9x-7m37.

func TestClaimState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "audit-chain.json")
	a, err := ClaimState(path, true, 0)
	if err != nil || a.Path() != path {
		t.Fatalf("first claim: %v %v", a, err)
	}
	if _, err := ClaimState(path, false, 0); !errors.Is(err, ErrStateInUse) {
		t.Fatalf("named file in use: err = %v", err)
	}
	b, err := ClaimState(path, true, 0)
	if err != nil || !strings.HasSuffix(b.Path(), "audit-chain-2.json") {
		t.Fatalf("second claim: %v %v", b, err)
	}
	defer b.Release()
	// An engine shutting down lets go within the wait.
	go func() { time.Sleep(100 * time.Millisecond); _ = a.Release() }()
	c, err := ClaimState(path, false, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Release()
}

// Another engine's state file must not vouch for a log with its end cut off.
func TestVerifyLog_StateFromAnotherLog(t *testing.T) {
	key := testKey(t)
	keys := KeySet{"kid-1": (*rsa.PublicKey)(&key.PublicKey)}
	run := func(n int) ([]Event, VerifyOptions) {
		var buf bytes.Buffer
		state := filepath.Join(t.TempDir(), "s.json")
		w := New(Config{Sink: &buf, StatePath: state, BlockOnFull: true})
		w.SetSigner(key, "kid-1")
		for i := 0; i < n; i++ {
			w.Log(Event{Actor: "a", Action: "x", Decision: "allowed"})
		}
		w.Close()
		events, err := decodeChain(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		hash, hw, err := ReadChainState(state)
		if err != nil {
			t.Fatal(err)
		}
		return events, VerifyOptions{HighWater: hw, HighWaterKnown: true, StateChainHash: hash}
	}
	one, own := run(30)
	_, other := run(5)
	if rep := VerifyLog(one, keys, own); !rep.Complete() {
		t.Errorf("own state: %+v", rep)
	}
	// The file can be read a flush behind the log; that is not a mismatch.
	behind := own
	behind.HighWater, behind.StateChainHash = 20, one[20].PrevHash
	if rep := VerifyLog(one, keys, behind); rep.StateMismatch {
		t.Error("a state file one flush behind was reported as another log's")
	}
	if rep := VerifyLog(one[:10], keys, other); !rep.StateMismatch || rep.Complete() {
		t.Errorf("cut log passed with another log's state: %+v", rep)
	}
	if rep := VerifyLog(one[:10], keys, own); rep.Truncated != 20 || rep.StateMismatch {
		t.Errorf("own state, cut log: %+v", rep)
	}
}

// Concurrent calls must reach the log in sequence order.
func TestLog_ConcurrentEventsStayInOrder(t *testing.T) {
	var buf bytes.Buffer
	w := New(Config{Sink: &buf, BlockOnFull: true})
	var wg sync.WaitGroup
	for g := 0; g < 64; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				w.Log(Event{Actor: "a", Action: "x", Decision: "allowed"})
			}
		}()
	}
	wg.Wait()
	w.Close()
	events, err := decodeChain(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range events {
		if e.Seq != uint64(i+1) {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
	}
}
