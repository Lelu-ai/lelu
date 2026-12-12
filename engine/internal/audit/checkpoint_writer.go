package audit

// The writer's side of checkpoints: keeping the Merkle tree as events are
// written, deciding when a checkpoint is due, and handing it to the sinks.
//
// The tree is kept whenever receipts are signed, whether or not checkpoints
// are being published: it costs one hash per event and O(log n) state, and it
// means a deployment that turns checkpoints on later gets checkpoints over the
// whole tree, not over whatever was written after the switch.
//
// Everything here except the counters is touched only by the flush goroutine
// (and by New, before that goroutine starts).

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Checkpoint settings read by CheckpointSettingsFromEnv.
const (
	EnvCheckpointPath     = "LELU_AUDIT_CHECKPOINT_PATH"
	EnvCheckpointURL      = "LELU_AUDIT_CHECKPOINT_URL"
	EnvCheckpointEvery    = "LELU_AUDIT_CHECKPOINT_EVERY"
	EnvCheckpointInterval = "LELU_AUDIT_CHECKPOINT_INTERVAL"
)

// Defaults for the two checkpoint triggers. A checkpoint every 1,000 events
// or every minute, whichever comes first, bounds what an attacker with the
// key can rewrite undetected to about a minute of history, at the cost of at
// most one extra RSA signature per thousand events.
const (
	DefaultCheckpointEvery    = 1000
	DefaultCheckpointInterval = time.Minute
)

// pendingCheckpoint is the unsigned content of a checkpoint, taken when it
// became due and signed when it is published.
type pendingCheckpoint struct {
	seq, firstSeq, size uint64
	head, root          string
}

// loadTree restores the Merkle tree from persisted chain state. A missing or
// unreadable tree starts a new one at the next event written.
func (w *Writer) loadTree(st chainState) {
	if st.TreeSize == 0 || st.TreeFirstSeq == 0 {
		return
	}
	f, err := decodeFrontier(st.TreeSize, st.TreeFrontier)
	if err != nil {
		return
	}
	w.tree, w.treeFirstSeq = f, st.TreeFirstSeq
	w.lastCheckpointSize = f.size
}

// addLeaf records a written, signed event in the tree, and queues a
// checkpoint when the every-N trigger is reached. The checkpoint is taken at
// exactly this event but published only after the batch has been synced.
func (w *Writer) addLeaf(digest [32]byte, seq uint64, chainHash string) {
	if w.tree.size == 0 {
		w.treeFirstSeq = seq
	}
	w.tree.append(MerkleLeafHash(digest[:]))
	w.treeHeadSeq, w.treeHeadHash = seq, chainHash
	if len(w.cpSinks) > 0 && w.cpEvery > 0 && w.tree.size-w.lastCheckpointSize >= uint64(w.cpEvery) {
		w.takeCheckpoint()
	}
}

// takeCheckpoint snapshots the tree as it is now.
func (w *Writer) takeCheckpoint() {
	w.pendingCps = append(w.pendingCps, pendingCheckpoint{
		seq:      w.treeHeadSeq,
		firstSeq: w.treeFirstSeq,
		size:     w.tree.size,
		head:     w.treeHeadHash,
		root:     encodeHash(w.tree.root()),
	})
	w.lastCheckpointSize = w.tree.size
	w.lastCheckpointAt = time.Now()
}

// checkpointIfDue takes a checkpoint when the interval has passed (or, with
// force, at shutdown) and the tree has grown since the last one, then
// publishes everything pending.
func (w *Writer) checkpointIfDue(now time.Time, force bool) {
	if len(w.cpSinks) == 0 {
		return
	}
	grown := w.tree.size > w.lastCheckpointSize
	if grown && (force || (w.cpInterval > 0 && now.Sub(w.lastCheckpointAt) >= w.cpInterval)) {
		w.takeCheckpoint()
	}
	w.publishCheckpoints()
}

// publishCheckpoints signs the pending checkpoints and hands each to every
// sink. A sink error is counted; it never affects the audit log.
func (w *Writer) publishCheckpoints() {
	if len(w.pendingCps) == 0 {
		return
	}
	pending := w.pendingCps
	w.pendingCps = nil

	w.signerMu.RLock()
	signer, keyID := w.signer, w.keyID
	w.signerMu.RUnlock()
	if signer == nil {
		w.checkpointErrs.Add(uint64(len(pending)))
		return
	}
	for _, p := range pending {
		c, err := SignCheckpoint(Checkpoint{
			Seq: p.seq, HeadHash: p.head, TreeSize: p.size, MerkleRoot: p.root,
			FirstSeq: p.firstSeq, Time: time.Now().UTC(),
		}, signer, keyID)
		if err != nil {
			w.checkpointErrs.Add(1)
			continue
		}
		w.checkpoints.Add(1)
		for _, s := range w.cpSinks {
			if err := s.PublishCheckpoint(c); err != nil {
				w.checkpointErrs.Add(1)
			}
		}
	}
}

// Checkpoints returns how many checkpoints the writer has signed and handed to
// its sinks.
func (w *Writer) Checkpoints() uint64 { return w.checkpoints.Load() }

// CheckpointErrors returns how many checkpoint deliveries failed (a sink
// error, or a checkpoint that could not be signed).
func (w *Writer) CheckpointErrors() uint64 { return w.checkpointErrs.Load() }

// CheckpointSettings are the checkpoint options read from the environment.
type CheckpointSettings struct {
	Path     string        // LELU_AUDIT_CHECKPOINT_PATH: append-only JSONL file
	URL      string        // LELU_AUDIT_CHECKPOINT_URL: webhook each checkpoint is POSTed to
	Every    int           // LELU_AUDIT_CHECKPOINT_EVERY; 0 turns the event trigger off
	Interval time.Duration // LELU_AUDIT_CHECKPOINT_INTERVAL; 0 turns the time trigger off
}

// Enabled reports whether any checkpoint destination is configured.
// Checkpoints are only worth anything once they leave the engine, so without
// a destination none are made.
func (s CheckpointSettings) Enabled() bool { return s.Path != "" || s.URL != "" }

// CheckpointSettingsFromEnv reads the checkpoint settings. getenv is os.Getenv
// in production. An invalid value is an error: silently running without the
// checkpoints an operator asked for would leave the log unprotected.
func CheckpointSettingsFromEnv(getenv func(string) string) (CheckpointSettings, error) {
	s := CheckpointSettings{
		Path:     strings.TrimSpace(getenv(EnvCheckpointPath)),
		URL:      strings.TrimSpace(getenv(EnvCheckpointURL)),
		Every:    DefaultCheckpointEvery,
		Interval: DefaultCheckpointInterval,
	}
	if v := strings.TrimSpace(getenv(EnvCheckpointEvery)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return s, fmt.Errorf("%s: want a whole number of events (0 turns the trigger off), got %q", EnvCheckpointEvery, v)
		}
		s.Every = n
	}
	if v := strings.TrimSpace(getenv(EnvCheckpointInterval)); v != "" {
		if v == "0" {
			s.Interval = 0
		} else if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			s.Interval = d
		} else {
			return s, fmt.Errorf("%s: want a duration such as 60s (0 turns the trigger off), got %q", EnvCheckpointInterval, v)
		}
	}
	if s.Enabled() && s.Every == 0 && s.Interval == 0 {
		return s, fmt.Errorf("%s and %s are both 0: no checkpoint would ever be made", EnvCheckpointEvery, EnvCheckpointInterval)
	}
	return s, nil
}

// SameFile reports whether two paths name the same existing file. Used to
// refuse a checkpoint file that is the audit log itself.
func SameFile(a, b string) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return os.SameFile(fa, fb)
}
