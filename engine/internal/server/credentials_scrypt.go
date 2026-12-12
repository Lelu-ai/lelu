package server

import (
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/scrypt"
)

// A LELU_REVIEWER_KEY_HASHES entry may hold a salted scrypt digest instead of
// a bare SHA-256, so that a reviewer secret someone chose (rather than
// generated) can't be recovered offline from the engine's environment:
//
//	name:scrypt$<N>$<r>$<p>$<salt hex>$<key hex>
//
// N, r and p are decimal integers, the scrypt cost parameters. The salt is
// 16 to 64 random bytes and the key, scrypt(secret, salt, N, r, p, len), is
// 32 to 64 bytes, both hex encoded. For example, in Python:
//
//	hashlib.scrypt(secret.encode(), salt=salt, n=131072, r=8, p=1,
//	               maxmem=256*1024*1024, dklen=32).hex()
//
// The parameters are bounded so that one entry can't make a verification
// either cheap to brute-force or expensive enough to stall the engine:
//
//   - N is a power of two from 2^14 (scrypt's own recommendation for
//     interactive logins) to 2^17 (OWASP's, and what lelu-mcp writes);
//   - r is 8, the block size both recommendations and the cost estimates
//     assume;
//   - p is 1 to 4, and N*p is at most 2^17, so no verification costs more
//     than N=2^17, r=8, p=1 (128 MiB and a few hundred milliseconds).
const (
	scryptPrefix     = "scrypt$"
	scryptMinN       = 1 << 14
	scryptMaxN       = 1 << 17
	scryptR          = 8
	scryptMaxP       = 4
	scryptMaxNP      = 1 << 17
	scryptMinSalt    = 16
	scryptMaxSalt    = 64
	scryptMinKey     = 32
	scryptMaxKey     = 64
	maxScryptEntries = 8
)

// scryptSlots lets one scrypt verification run at a time. Reviewer checks
// with a scrypt entry are rare (approve, deny and a few reviewer routes), but
// anyone who can reach the engine can send an X-Lelu-Reviewer-Key header, so
// concurrent bogus ones queue here instead of each taking a core and up to
// 128 MiB.
var scryptSlots = make(chan struct{}, 1)

// scryptDigest is a reviewer secret's salted scrypt digest.
type scryptDigest struct {
	n, r, p int
	salt    []byte
	key     []byte
}

// matches reports whether presented is the secret, comparing the derived key
// in constant time.
func (d *scryptDigest) matches(presented string) bool {
	scryptSlots <- struct{}{}
	defer func() { <-scryptSlots }()
	key, err := scrypt.Key([]byte(presented), d.salt, d.n, d.r, d.p, len(d.key))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(key, d.key) == 1
}

// parseScryptDigest parses scrypt$N$r$p$<salt hex>$<key hex> and checks the
// bounds above. Errors never include the value.
func parseScryptDigest(s string) (*scryptDigest, error) {
	fields := strings.Split(strings.TrimPrefix(s, scryptPrefix), "$")
	if !strings.HasPrefix(s, scryptPrefix) || len(fields) != 5 {
		return nil, fmt.Errorf("must be scrypt$N$r$p$<salt hex>$<key hex>")
	}
	var params [3]int
	for i, f := range fields[:3] {
		v, err := strconv.Atoi(f)
		if err != nil || strconv.Itoa(v) != f {
			return nil, fmt.Errorf("scrypt N, r and p must be decimal integers")
		}
		params[i] = v
	}
	n, r, p := params[0], params[1], params[2]
	if n < scryptMinN || n > scryptMaxN || n&(n-1) != 0 {
		return nil, fmt.Errorf("scrypt N must be a power of two from %d to %d", scryptMinN, scryptMaxN)
	}
	if r != scryptR {
		return nil, fmt.Errorf("scrypt r must be %d", scryptR)
	}
	if p < 1 || p > scryptMaxP || n*p > scryptMaxNP {
		return nil, fmt.Errorf("scrypt p must be 1 to %d, with N*p at most %d", scryptMaxP, scryptMaxNP)
	}
	salt, err := hex.DecodeString(fields[3])
	if err != nil || len(salt) < scryptMinSalt || len(salt) > scryptMaxSalt {
		return nil, fmt.Errorf("scrypt salt must be %d to %d bytes, hex encoded", scryptMinSalt, scryptMaxSalt)
	}
	key, err := hex.DecodeString(fields[4])
	if err != nil || len(key) < scryptMinKey || len(key) > scryptMaxKey {
		return nil, fmt.Errorf("scrypt key must be %d to %d bytes, hex encoded", scryptMinKey, scryptMaxKey)
	}
	return &scryptDigest{n: n, r: r, p: p, salt: salt, key: key}, nil
}
