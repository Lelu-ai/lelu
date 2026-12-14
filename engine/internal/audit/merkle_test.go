package audit

import (
	"encoding/hex"
	"testing"
)

// The Certificate Transparency reference leaves and roots (RFC 6962 test
// data, as used by certificate-transparency-go and Trillian).
var ctLeaves = []string{
	"",
	"00",
	"10",
	"2021",
	"3031",
	"40414243",
	"5051525354555657",
	"606162636465666768696a6b6c6d6e6f",
}

var ctRoots = []string{
	"6e340b9cffb37a989ca544e6bb780a2c78901d3fb33738768511a30617afa01d",
	"fac54203e7cc696cf0dfcb42c92a1d9dbaf70ad9e621f4bd8d98662f00e3c125",
	"aeb6bcfe274b70a14fb067a5e5578264db0fa9b51af5e0ba159158f329e06e77",
	"d37ee418976dd95753c1c73862b9398fa2a2cf9b4ff0fdfe8b30cd95209614b7",
	"4e3bbb1f7b478dcfe71fb631631519a3bca12c9aefca1612bfce4c13a86264d4",
	"76e67dadbcdf1e10e1b74ddc608abd2f98dfb16fbce75277b5232a127f2087ef",
	"ddb89be403809e325750d3d263cd78929c2942b7942a34b77e122c9594a74c8c",
	"5dc9da79a70659a9ad559cb701ded9a2ab9d823aad2f4960cfe370eff4604328",
}

func ctLeafHashes(t *testing.T) [][32]byte {
	t.Helper()
	out := make([][32]byte, len(ctLeaves))
	for i, s := range ctLeaves {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = MerkleLeafHash(b)
	}
	return out
}

func mustHex32(t *testing.T, s string) [32]byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		t.Fatalf("bad hex %q", s)
	}
	var h [32]byte
	copy(h[:], b)
	return h
}

func TestMerkleRoot_RFC6962Vectors(t *testing.T) {
	leaves := ctLeafHashes(t)
	if got := hex.EncodeToString(func() []byte { r := MerkleRoot(nil); return r[:] }()); got != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Errorf("empty root = %s", got)
	}
	var f merkleFrontier
	for n := 1; n <= len(leaves); n++ {
		want := ctRoots[n-1]
		got := MerkleRoot(leaves[:n])
		if hex.EncodeToString(got[:]) != want {
			t.Errorf("root of %d leaves = %x, want %s", n, got, want)
		}
		f.append(leaves[n-1])
		if fr := f.root(); hex.EncodeToString(fr[:]) != want {
			t.Errorf("frontier root of %d leaves = %x, want %s", n, fr, want)
		}
	}
}

func TestMerkleInclusion_RFC6962Vectors(t *testing.T) {
	leaves := ctLeafHashes(t)
	cases := []struct {
		index, size int
		path        []string
	}{
		{0, 1, nil},
		{0, 8, []string{
			"96a296d224f285c67bee93c30f8a309157f0daa35dc5b87e410b78630a09cfc7",
			"5f083f0a1a33ca076a95279832580db3e0ef4584bdff1f54c8a360f50de3031e",
			"6b47aaf29ee3c2af9af889bc1fb9254dabd31177f16232dd6aab035ca39bf6e4",
		}},
		{5, 8, []string{
			"bc1a0643b12e4d2d7c77918f44e0f4f79a838b6cf9ec5b5c283e1f4d88599e6b",
			"ca854ea128ed050b41b35ffc1b87b8eb2bde461e9e3b5596ece6b9d5975a0ae0",
			"d37ee418976dd95753c1c73862b9398fa2a2cf9b4ff0fdfe8b30cd95209614b7",
		}},
		{2, 3, []string{
			"fac54203e7cc696cf0dfcb42c92a1d9dbaf70ad9e621f4bd8d98662f00e3c125",
		}},
		{1, 5, []string{
			"6e340b9cffb37a989ca544e6bb780a2c78901d3fb33738768511a30617afa01d",
			"5f083f0a1a33ca076a95279832580db3e0ef4584bdff1f54c8a360f50de3031e",
			"bc1a0643b12e4d2d7c77918f44e0f4f79a838b6cf9ec5b5c283e1f4d88599e6b",
		}},
	}
	for _, c := range cases {
		got, err := MerkleInclusionProof(leaves[:c.size], c.index)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(c.path) {
			t.Fatalf("leaf %d of %d: path has %d hashes, want %d", c.index, c.size, len(got), len(c.path))
		}
		for i := range got {
			if hex.EncodeToString(got[i][:]) != c.path[i] {
				t.Errorf("leaf %d of %d: path[%d] = %x, want %s", c.index, c.size, i, got[i], c.path[i])
			}
		}
		root := mustHex32(t, ctRoots[c.size-1])
		if err := VerifyMerkleInclusion(leaves[c.index], uint64(c.index), uint64(c.size), got, root); err != nil {
			t.Errorf("leaf %d of %d: %v", c.index, c.size, err)
		}
	}
}

// Every leaf of every tree up to 70 leaves (so many sizes that are not powers
// of two): the frontier agrees with the recursive root, every proof verifies,
// and a proof with any change does not.
func TestMerkle_AllSizes(t *testing.T) {
	var leaves [][32]byte
	var f merkleFrontier
	for n := 1; n <= 70; n++ {
		leaves = append(leaves, MerkleLeafHash([]byte{byte(n), byte(n >> 8)}))
		f.append(leaves[n-1])
		root := MerkleRoot(leaves)
		if f.root() != root {
			t.Fatalf("size %d: frontier root differs from recursive root", n)
		}
		rt, err := decodeFrontier(f.size, f.encode())
		if err != nil || rt.root() != root {
			t.Fatalf("size %d: frontier does not round-trip: %v", n, err)
		}
		for i := 0; i < n; i++ {
			p, err := MerkleInclusionProof(leaves, i)
			if err != nil {
				t.Fatal(err)
			}
			if err := VerifyMerkleInclusion(leaves[i], uint64(i), uint64(n), p, root); err != nil {
				t.Fatalf("size %d leaf %d: %v", n, i, err)
			}
			if n > 1 {
				if VerifyMerkleInclusion(leaves[(i+1)%n], uint64(i), uint64(n), p, root) == nil {
					t.Fatalf("size %d leaf %d: proof accepted for the wrong leaf", n, i)
				}
				bad := append([][32]byte(nil), p...)
				bad[0][0] ^= 1
				if VerifyMerkleInclusion(leaves[i], uint64(i), uint64(n), bad, root) == nil {
					t.Fatalf("size %d leaf %d: tampered proof accepted", n, i)
				}
			}
		}
	}
}

func TestMerkle_LeafAndNodeAreDomainSeparated(t *testing.T) {
	a, b := MerkleLeafHash([]byte("a")), MerkleLeafHash([]byte("b"))
	node := merkleNodeHash(a, b)
	// A leaf whose data is the two child hashes must not hash to the node.
	if MerkleLeafHash(append(a[:], b[:]...)) == node {
		t.Fatal("leaf and node hashes collide")
	}
}

func TestDecodeFrontier_RejectsWrongNodeCount(t *testing.T) {
	var f merkleFrontier
	for i := 0; i < 5; i++ {
		f.append(MerkleLeafHash([]byte{byte(i)}))
	}
	if _, err := decodeFrontier(7, f.encode()); err == nil {
		t.Fatal("frontier of size 5 accepted as size 7")
	}
}
