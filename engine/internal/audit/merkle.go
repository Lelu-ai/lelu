package audit

// An RFC 6962 (Certificate Transparency) Merkle tree over the audit log.
//
// The hash chain proves that a log was not changed *relative to itself*. It
// cannot prove anything to someone who holds only an earlier commitment: a
// party with the signing key can rewrite or truncate the tail, re-sign it, and
// the chain verifies again. A Merkle root published outside the engine fixes
// that. Given a checkpoint (tree size + root) held elsewhere, anyone can check
// that the log still contains exactly the events the checkpoint committed to,
// and a single event can be proven to be in the log with a proof of
// O(log n) hashes, without handing over the log.
//
// Hashing follows RFC 6962 §2.1, with its domain separation, so leaf and
// interior-node hashes can never be confused:
//
//	leaf hash = SHA-256(0x00 || leaf data)
//	node hash = SHA-256(0x01 || left || right)
//	empty tree root = SHA-256("")
//
// The leaf data for an audit event is its 32-byte chain digest: the SHA-256 of
// the event's canonical receipt (the same digest the receipt signature signs
// and the next event's prev_hash names). Leaves are in the order events were
// written to the log.

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
)

const (
	merkleLeafPrefix = 0x00
	merkleNodePrefix = 0x01
)

// MerkleLeafHash returns the RFC 6962 leaf hash of data.
func MerkleLeafHash(data []byte) [32]byte {
	h := sha256.New()
	h.Write([]byte{merkleLeafPrefix})
	h.Write(data)
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func merkleNodeHash(left, right [32]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte{merkleNodePrefix})
	h.Write(left[:])
	h.Write(right[:])
	var out [32]byte
	h.Sum(out[:0])
	return out
}

// largestPowerOfTwoBelow returns the largest power of two strictly less than
// n, for n >= 2: the size of the left subtree in RFC 6962's MTH.
func largestPowerOfTwoBelow(n int) int {
	k := 1
	for k<<1 < n {
		k <<= 1
	}
	return k
}

// MerkleRoot returns the RFC 6962 Merkle tree hash over leaf hashes (already
// passed through MerkleLeafHash).
func MerkleRoot(leaves [][32]byte) [32]byte {
	switch len(leaves) {
	case 0:
		return sha256.Sum256(nil)
	case 1:
		return leaves[0]
	}
	k := largestPowerOfTwoBelow(len(leaves))
	return merkleNodeHash(MerkleRoot(leaves[:k]), MerkleRoot(leaves[k:]))
}

// MerkleInclusionProof returns the RFC 6962 audit path for the leaf at index in
// the tree made of leaves.
func MerkleInclusionProof(leaves [][32]byte, index int) ([][32]byte, error) {
	if index < 0 || index >= len(leaves) {
		return nil, fmt.Errorf("leaf index %d out of range for tree size %d", index, len(leaves))
	}
	return merklePath(leaves, index), nil
}

func merklePath(leaves [][32]byte, m int) [][32]byte {
	if len(leaves) <= 1 {
		return nil
	}
	k := largestPowerOfTwoBelow(len(leaves))
	if m < k {
		return append(merklePath(leaves[:k], m), MerkleRoot(leaves[k:]))
	}
	return append(merklePath(leaves[k:], m-k), MerkleRoot(leaves[:k]))
}

// VerifyMerkleInclusion checks an RFC 6962 audit path, using the algorithm of
// RFC 9162 §2.1.3.2: the leaf hash at index, combined with proof, must
// reproduce root for a tree of treeSize leaves.
func VerifyMerkleInclusion(leafHash [32]byte, index, treeSize uint64, proof [][32]byte, root [32]byte) error {
	if index >= treeSize {
		return fmt.Errorf("leaf index %d is outside a tree of size %d", index, treeSize)
	}
	fn, sn := index, treeSize-1
	r := leafHash
	for _, p := range proof {
		if sn == 0 {
			return errors.New("inclusion proof is longer than the tree is deep")
		}
		if fn&1 == 1 || fn == sn {
			r = merkleNodeHash(p, r)
			if fn&1 == 0 {
				for fn&1 == 0 && fn != 0 {
					fn >>= 1
					sn >>= 1
				}
			}
		} else {
			r = merkleNodeHash(r, p)
		}
		fn >>= 1
		sn >>= 1
	}
	if sn != 0 {
		return errors.New("inclusion proof is too short for the tree size")
	}
	if r != root {
		return errors.New("inclusion proof does not lead to the checkpoint's root")
	}
	return nil
}

// merkleFrontier is the compact state of an append-only Merkle tree: the roots
// of its maximal perfect subtrees, left to right (one per set bit of size). It
// is enough to append leaves and compute the root, in O(log n) space, so the
// writer can keep the tree across restarts without keeping the log.
type merkleFrontier struct {
	size  uint64
	nodes [][32]byte
}

func (f *merkleFrontier) append(leaf [32]byte) {
	f.nodes = append(f.nodes, leaf)
	for s := f.size; s&1 == 1; s >>= 1 {
		n := len(f.nodes)
		f.nodes[n-2] = merkleNodeHash(f.nodes[n-2], f.nodes[n-1])
		f.nodes = f.nodes[:n-1]
	}
	f.size++
}

func (f *merkleFrontier) root() [32]byte {
	if len(f.nodes) == 0 {
		return sha256.Sum256(nil)
	}
	r := f.nodes[len(f.nodes)-1]
	for i := len(f.nodes) - 2; i >= 0; i-- {
		r = merkleNodeHash(f.nodes[i], r)
	}
	return r
}

func (f *merkleFrontier) clone() merkleFrontier {
	return merkleFrontier{size: f.size, nodes: append([][32]byte(nil), f.nodes...)}
}

// encode returns the frontier's nodes as base64url strings, for the chain
// state file.
func (f *merkleFrontier) encode() []string {
	out := make([]string, len(f.nodes))
	for i, n := range f.nodes {
		out[i] = encodeHash(n)
	}
	return out
}

// decodeFrontier rebuilds a frontier from the chain state file. It refuses a
// node count that does not match size, so a damaged state file starts a new
// tree rather than producing roots nobody can reproduce.
func decodeFrontier(size uint64, nodes []string) (merkleFrontier, error) {
	want := 0
	for s := size; s != 0; s >>= 1 {
		want += int(s & 1)
	}
	if len(nodes) != want {
		return merkleFrontier{}, fmt.Errorf("frontier has %d nodes, a tree of size %d needs %d", len(nodes), size, want)
	}
	f := merkleFrontier{size: size, nodes: make([][32]byte, len(nodes))}
	for i, s := range nodes {
		h, err := decodeHash(s)
		if err != nil {
			return merkleFrontier{}, err
		}
		f.nodes[i] = h
	}
	return f, nil
}

// encodeHash and decodeHash use the encoding of chain hashes: unpadded
// base64url.
func encodeHash(h [32]byte) string { return base64.RawURLEncoding.EncodeToString(h[:]) }

func decodeHash(s string) ([32]byte, error) {
	var h [32]byte
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		return h, fmt.Errorf("not a 32-byte base64url hash: %q", s)
	}
	copy(h[:], b)
	return h, nil
}

// EventDigest returns the chain digest of a signed event: the SHA-256 of its
// canonical receipt. It is the event's Merkle leaf data, and its base64url
// form is the prev_hash of the event written after it.
func EventDigest(e Event) ([32]byte, error) {
	core, err := canonicalizeReceipt(e, e.PrevHash)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(core), nil
}

// EventLeafHash returns the Merkle leaf hash of a signed event.
func EventLeafHash(e Event) ([32]byte, error) {
	d, err := EventDigest(e)
	if err != nil {
		return [32]byte{}, err
	}
	return MerkleLeafHash(d[:]), nil
}
