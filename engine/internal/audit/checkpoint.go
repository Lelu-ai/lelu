package audit

// Signed checkpoints (#252).
//
// A checkpoint is a signed statement by the engine: "after the event with
// sequence number seq, whose chain hash is head_hash, the log's Merkle tree
// had tree_size leaves and root merkle_root". The writer emits one every N
// events or T seconds and hands it to destinations outside the engine (a
// separate append-only file, a webhook).
//
// The point is where the checkpoint ends up, not the signature on it. Whoever
// holds the engine's signing key can rewrite or truncate the log and re-sign
// it, and the hash chain verifies again. They cannot change a checkpoint that
// was already delivered somewhere they do not control. A verifier holding
// those checkpoints detects:
//
//   - truncation: the log has fewer leaves than a checkpoint committed to;
//   - rewrites: the first tree_size leaves no longer hash to the root, or the
//     event at the head is not the one the checkpoint named.
//
// Everything up to the newest checkpoint that still matches is proven; events
// after it are covered only by the chain until the next checkpoint.

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"
)

// CheckpointType identifies a checkpoint document and its format version. It
// is part of the signed bytes, so a checkpoint signature can never be
// mistaken for a receipt signature over a different JSON shape.
const CheckpointType = "lelu.audit.checkpoint.v1"

// InclusionProofType identifies an inclusion proof document.
const InclusionProofType = "lelu.audit.inclusion_proof.v1"

// Checkpoint is a signed commitment to a prefix of the audit log.
type Checkpoint struct {
	Type string `json:"type"`
	// Seq and HeadHash name the last event the tree covers: its sequence
	// number and its chain hash (the prev_hash of the event after it).
	Seq      uint64 `json:"seq"`
	HeadHash string `json:"head_hash"`
	// TreeSize is how many events the tree covers; MerkleRoot is the RFC 6962
	// root over their leaf hashes (unpadded base64url, like chain hashes).
	TreeSize   uint64 `json:"tree_size"`
	MerkleRoot string `json:"merkle_root"`
	// FirstSeq is the sequence number of the tree's first leaf. It lets a
	// verifier find where the tree starts in a log: at seq 1 for a chain the
	// writer started, or later when the tree began after the chain did (an
	// engine upgraded from a version without checkpoints, or a state file
	// whose tree could not be read).
	FirstSeq uint64    `json:"first_seq"`
	Time     time.Time `json:"time"`
	// KeyID and Signature: RS256 over the SHA-256 of the canonical JSON of
	// every other field, with the same key as the event receipts.
	KeyID     string `json:"kid"`
	Signature string `json:"signature"`
}

// checkpointCore is the signed part of a checkpoint: every field except the
// signature, in a fixed order.
type checkpointCore struct {
	Type       string    `json:"type"`
	Seq        uint64    `json:"seq"`
	HeadHash   string    `json:"head_hash"`
	TreeSize   uint64    `json:"tree_size"`
	MerkleRoot string    `json:"merkle_root"`
	FirstSeq   uint64    `json:"first_seq"`
	Time       time.Time `json:"time"`
	KeyID      string    `json:"kid"`
}

func checkpointDigest(c Checkpoint) ([32]byte, error) {
	b, err := json.Marshal(checkpointCore{
		Type: c.Type, Seq: c.Seq, HeadHash: c.HeadHash, TreeSize: c.TreeSize,
		MerkleRoot: c.MerkleRoot, FirstSeq: c.FirstSeq, Time: c.Time, KeyID: c.KeyID,
	})
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(b), nil
}

// SignCheckpoint fills in Type, KeyID and Signature.
func SignCheckpoint(c Checkpoint, key *rsa.PrivateKey, keyID string) (Checkpoint, error) {
	c.Type = CheckpointType
	c.KeyID = keyID
	d, err := checkpointDigest(c)
	if err != nil {
		return c, err
	}
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
	if err != nil {
		return c, fmt.Errorf("audit: sign checkpoint: %w", err)
	}
	c.Signature = base64.RawURLEncoding.EncodeToString(sig)
	return c, nil
}

// VerifyCheckpointSignature checks a checkpoint's type and signature against
// the key named by its kid.
func VerifyCheckpointSignature(c Checkpoint, keys KeySet) error {
	if c.Type != CheckpointType {
		return fmt.Errorf("not a checkpoint (type %q)", c.Type)
	}
	pub := keys.lookup(c.KeyID)
	if pub == nil {
		return fmt.Errorf("no key matches kid %q", c.KeyID)
	}
	d, err := checkpointDigest(c)
	if err != nil {
		return err
	}
	sig, err := base64.RawURLEncoding.DecodeString(c.Signature)
	if err != nil || rsa.VerifyPKCS1v15(pub, crypto.SHA256, d[:], sig) != nil {
		return errors.New("signature does not match the checkpoint")
	}
	if _, err := decodeHash(c.MerkleRoot); err != nil {
		return fmt.Errorf("merkle_root: %w", err)
	}
	return nil
}

// CheckpointSink receives each checkpoint the writer emits. It is called on
// the writer's flush goroutine, after the events the checkpoint covers have
// been written and synced, so it must not block for long: a network
// destination should queue and deliver in the background.
type CheckpointSink interface {
	PublishCheckpoint(Checkpoint) error
}

// CheckpointLineSink writes checkpoints as JSON lines to an io.Writer (in the
// engine, an append-only FileSink of their own), syncing after each one when
// the writer supports it.
type CheckpointLineSink struct{ W io.Writer }

// PublishCheckpoint writes c as one JSON line.
func (s CheckpointLineSink) PublishCheckpoint(c Checkpoint) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if _, err := s.W.Write(append(b, '\n')); err != nil {
		return err
	}
	if sy, ok := s.W.(syncer); ok {
		return sy.Sync()
	}
	return nil
}

// ─── Verifying a log against checkpoints ─────────────────────────────────────

// Checkpoint statuses in a CheckpointReport.
const (
	// CheckpointOK: the log contains exactly what the checkpoint committed to.
	CheckpointOK = "ok"
	// CheckpointBadSignature: the checkpoint itself does not verify, so it
	// proves nothing either way.
	CheckpointBadSignature = "bad_signature"
	// CheckpointTreeStartMissing: the log does not contain the tree's first
	// event, so the root cannot be recomputed. The head of the log was cut,
	// or this is a later segment of it.
	CheckpointTreeStartMissing = "tree_start_missing"
	// CheckpointTruncated: the log has fewer events than the checkpoint
	// committed to.
	CheckpointTruncated = "truncated"
	// CheckpointRewritten: the log has enough events, but they are not the
	// ones the checkpoint committed to.
	CheckpointRewritten = "rewritten"
)

// CheckpointResult is the outcome for one checkpoint.
type CheckpointResult struct {
	Index    int    `json:"index"`
	Seq      uint64 `json:"seq"`
	TreeSize uint64 `json:"tree_size"`
	Time     string `json:"time,omitempty"`
	Status   string `json:"status"`
	// Missing is how many committed events the log lacks (truncated only).
	Missing uint64 `json:"missing,omitempty"`
	// ChangedAfterSeq and ChangedThroughSeq bound where a rewrite happened
	// (rewritten only): an earlier checkpoint of the same tree still matches
	// through ChangedAfterSeq, so the change is in an event after it and at
	// or before ChangedThroughSeq (this checkpoint's seq).
	ChangedAfterSeq   uint64 `json:"changed_after_seq,omitempty"`
	ChangedThroughSeq uint64 `json:"changed_through_seq,omitempty"`
	Detail            string `json:"detail,omitempty"`
}

// CheckpointReport is the result of checking a log against checkpoints.
type CheckpointReport struct {
	Checkpoints int                `json:"checkpoints"`
	Results     []CheckpointResult `json:"results"`
	Failed      int                `json:"failed"`
	// LastProvenSeq is the seq of the newest checkpoint that matches the log:
	// every event up to it is the event the engine committed to when that
	// checkpoint left the engine. Zero when no checkpoint matched.
	LastProvenSeq      uint64 `json:"last_proven_seq"`
	LastProvenTreeSize uint64 `json:"last_proven_tree_size"`
	// Unproven is how many events in the log come after the last proven
	// one: covered by the chain, not yet by any checkpoint supplied.
	Unproven int `json:"unproven"`
}

// treeLeaves is the log seen as a Merkle tree starting at one event.
type treeLeaves struct {
	start  int // index in events of leaf 0, -1 when absent
	leaves [][32]byte
	seqs   []uint64
	heads  []string
	err    error
}

// leavesFrom computes the leaves of the tree whose first leaf is the event
// with sequence number firstSeq, in log order. An event that cannot be
// canonicalized ends the tree there. match gives, for the event at an index of
// events, the check receiptDigest uses to pick the digest that was signed.
func leavesFrom(events []Event, firstSeq uint64, match func(i int) func([32]byte) bool) treeLeaves {
	t := treeLeaves{start: -1}
	for i, e := range events {
		if e.Seq == firstSeq && firstSeq != 0 {
			t.start = i
			break
		}
	}
	if t.start < 0 {
		return t
	}
	for i := t.start; i < len(events); i++ {
		e := events[i]
		d, _, err := receiptDigest(e, match(i))
		if err != nil {
			t.err = fmt.Errorf("seq %d: %w", e.Seq, err)
			break
		}
		t.leaves = append(t.leaves, MerkleLeafHash(d[:]))
		t.seqs = append(t.seqs, e.Seq)
		t.heads = append(t.heads, encodeHash(d))
	}
	return t
}

// VerifyCheckpoints checks a log (in file order) against checkpoints held
// outside the engine. Each checkpoint's signature is checked against keys;
// then the log must contain at least TreeSize events from the tree's first
// event on, those events must hash to MerkleRoot, and the last of them must
// be the event named by Seq and HeadHash.
func VerifyCheckpoints(events []Event, cps []Checkpoint, keys KeySet) CheckpointReport {
	rep := CheckpointReport{Checkpoints: len(cps), Results: make([]CheckpointResult, len(cps))}
	trees := map[uint64]*treeLeaves{}
	// Roots are computed by appending leaves to a frontier in tree-size order,
	// so checking k checkpoints costs one pass over the log, not k.
	byTree := map[uint64][]int{}

	for i, c := range cps {
		r := CheckpointResult{Index: i, Seq: c.Seq, TreeSize: c.TreeSize}
		if !c.Time.IsZero() {
			r.Time = c.Time.UTC().Format(time.RFC3339)
		}
		if err := VerifyCheckpointSignature(c, keys); err != nil {
			r.Status, r.Detail = CheckpointBadSignature, err.Error()
			rep.Results[i] = r
			continue
		}
		t, ok := trees[c.FirstSeq]
		if !ok {
			lt := leavesFrom(events, c.FirstSeq, func(i int) func([32]byte) bool {
				return signedBy(keys.lookup(events[i].KeyID), events[i].Signature)
			})
			t = &lt
			trees[c.FirstSeq] = t
		}
		switch {
		case t.start < 0:
			r.Status = CheckpointTreeStartMissing
			r.Detail = fmt.Sprintf("the log does not contain seq %d, where this checkpoint's tree starts", c.FirstSeq)
		case uint64(len(t.leaves)) < c.TreeSize:
			r.Status = CheckpointTruncated
			r.Missing = c.TreeSize - uint64(len(t.leaves))
			r.Detail = fmt.Sprintf("the checkpoint covers %d event(s) from seq %d; the log has %d", c.TreeSize, c.FirstSeq, len(t.leaves))
			if t.err != nil {
				r.Detail += " (stopped at an event that cannot be encoded: " + t.err.Error() + ")"
			}
		case c.TreeSize == 0:
			r.Status, r.Detail = CheckpointRewritten, "checkpoint has tree_size 0"
		default:
			byTree[c.FirstSeq] = append(byTree[c.FirstSeq], i)
			continue
		}
		rep.Results[i] = r
	}

	for first, idxs := range byTree {
		t := trees[first]
		sort.SliceStable(idxs, func(a, b int) bool { return cps[idxs[a]].TreeSize < cps[idxs[b]].TreeSize })
		var f merkleFrontier
		var provenSeq uint64 // newest matching checkpoint of this tree so far
		for _, i := range idxs {
			c := cps[i]
			for f.size < c.TreeSize {
				f.append(t.leaves[f.size])
			}
			r := CheckpointResult{Index: i, Seq: c.Seq, TreeSize: c.TreeSize, Status: CheckpointOK}
			if !c.Time.IsZero() {
				r.Time = c.Time.UTC().Format(time.RFC3339)
			}
			head := int(c.TreeSize) - 1
			switch {
			case encodeHash(f.root()) != c.MerkleRoot:
				r.Status = CheckpointRewritten
				r.Detail = fmt.Sprintf("the first %d event(s) from seq %d do not hash to the checkpoint's merkle_root", c.TreeSize, first)
			case t.seqs[head] != c.Seq || t.heads[head] != c.HeadHash:
				r.Status = CheckpointRewritten
				r.Detail = fmt.Sprintf("event %d of the tree is seq %d, not the head the checkpoint names (seq %d)", c.TreeSize, t.seqs[head], c.Seq)
			}
			if r.Status == CheckpointRewritten {
				r.ChangedAfterSeq = provenSeq
				r.ChangedThroughSeq = c.Seq
			} else {
				provenSeq = c.Seq
				if c.Seq >= rep.LastProvenSeq {
					rep.LastProvenSeq, rep.LastProvenTreeSize = c.Seq, c.TreeSize
					rep.Unproven = len(t.leaves) - int(c.TreeSize)
				}
			}
			rep.Results[i] = r
		}
	}

	for _, r := range rep.Results {
		if r.Status != CheckpointOK {
			rep.Failed++
		}
	}
	if rep.LastProvenSeq == 0 {
		rep.Unproven = len(events)
	}
	return rep
}

// ParseCheckpoints reads a JSONL checkpoint file. Blank lines are skipped;
// anything else that is not a checkpoint is an error, since a checkpoint file
// is written only by the engine.
func ParseCheckpoints(data []byte) ([]Checkpoint, error) {
	var out []Checkpoint
	for i, l := range bytes.Split(data, []byte{'\n'}) {
		line := i + 1
		l = bytes.TrimSpace(l)
		if len(l) == 0 {
			continue
		}
		var c Checkpoint
		if err := json.Unmarshal(l, &c); err != nil {
			return nil, fmt.Errorf("checkpoint line %d: %w", line, err)
		}
		if c.Type != CheckpointType {
			return nil, fmt.Errorf("checkpoint line %d: type %q is not %q", line, c.Type, CheckpointType)
		}
		out = append(out, c)
	}
	return out, nil
}

// ─── Inclusion proofs ────────────────────────────────────────────────────────

// InclusionProof proves that one event is in the log a checkpoint committed
// to. It carries the event and the checkpoint, so a third party needs only
// this document and the engine's public key — and, to rule out a checkpoint
// made up for the occasion, a copy of the checkpoint obtained independently.
type InclusionProof struct {
	Type       string     `json:"type"`
	Event      Event      `json:"event"`
	LeafIndex  uint64     `json:"leaf_index"`
	TreeSize   uint64     `json:"tree_size"`
	Hashes     []string   `json:"hashes"`
	Checkpoint Checkpoint `json:"checkpoint"`
}

// ProveInclusion builds an inclusion proof for the event with sequence number
// seq against checkpoint c, from the log. The log must still match c: a proof
// against a root the log no longer produces would prove nothing.
func ProveInclusion(events []Event, c Checkpoint, seq uint64) (InclusionProof, error) {
	// There is no key here, so the chain itself says which digest an event was
	// signed with: the next event's prev_hash, or the checkpoint's head_hash
	// for the last event it covers.
	t := leavesFrom(events, c.FirstSeq, func(i int) func([32]byte) bool {
		return func(d [32]byte) bool {
			h := encodeHash(d)
			return i+1 < len(events) && events[i+1].PrevHash == h || events[i].Seq == c.Seq && c.HeadHash == h
		}
	})
	if t.start < 0 {
		return InclusionProof{}, fmt.Errorf("the log does not contain seq %d, where the checkpoint's tree starts", c.FirstSeq)
	}
	if uint64(len(t.leaves)) < c.TreeSize {
		return InclusionProof{}, fmt.Errorf("the log has %d event(s) from seq %d; the checkpoint covers %d (truncated)", len(t.leaves), c.FirstSeq, c.TreeSize)
	}
	leaves := t.leaves[:c.TreeSize]
	if encodeHash(MerkleRoot(leaves)) != c.MerkleRoot {
		return InclusionProof{}, errors.New("the log does not match the checkpoint's merkle_root (rewritten)")
	}
	idx := -1
	for i, s := range t.seqs[:c.TreeSize] {
		if s == seq {
			idx = i
			break
		}
	}
	if idx < 0 {
		return InclusionProof{}, fmt.Errorf("seq %d is not among the %d event(s) the checkpoint covers (seq %d to %d)", seq, c.TreeSize, c.FirstSeq, c.Seq)
	}
	path, err := MerkleInclusionProof(leaves, idx)
	if err != nil {
		return InclusionProof{}, err
	}
	p := InclusionProof{
		Type:       InclusionProofType,
		Event:      events[t.start+idx],
		LeafIndex:  uint64(idx),
		TreeSize:   c.TreeSize,
		Hashes:     make([]string, len(path)),
		Checkpoint: c,
	}
	for i, h := range path {
		p.Hashes[i] = encodeHash(h)
	}
	return p, nil
}

// VerifyInclusionProof checks an inclusion proof without the log: the
// checkpoint's signature, the event's receipt signature, and that the event's
// leaf hash and the proof's hashes reproduce the checkpoint's root.
func VerifyInclusionProof(p InclusionProof, keys KeySet) error {
	if p.Type != InclusionProofType {
		return fmt.Errorf("not an inclusion proof (type %q)", p.Type)
	}
	if err := VerifyCheckpointSignature(p.Checkpoint, keys); err != nil {
		return fmt.Errorf("checkpoint: %w", err)
	}
	if p.TreeSize != p.Checkpoint.TreeSize {
		return fmt.Errorf("proof is for tree size %d, the checkpoint is for %d", p.TreeSize, p.Checkpoint.TreeSize)
	}
	e := p.Event
	pub := keys.lookup(e.KeyID)
	if pub == nil {
		return fmt.Errorf("event: no key matches kid %q", e.KeyID)
	}
	d, signed, err := receiptDigest(e, signedBy(pub, e.Signature))
	if err != nil {
		return fmt.Errorf("event: %w", err)
	}
	if !signed {
		return errors.New("event: receipt signature does not match its content")
	}
	root, err := decodeHash(p.Checkpoint.MerkleRoot)
	if err != nil {
		return fmt.Errorf("checkpoint merkle_root: %w", err)
	}
	path := make([][32]byte, len(p.Hashes))
	for i, s := range p.Hashes {
		if path[i], err = decodeHash(s); err != nil {
			return fmt.Errorf("proof hash %d: %w", i, err)
		}
	}
	return VerifyMerkleInclusion(MerkleLeafHash(d[:]), p.LeafIndex, p.TreeSize, path, root)
}
