package injection

import (
	"math/rand"
	"testing"
)

func refLevenshtein(a, b []rune) int {
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = minInt(curr[j-1]+1, minInt(prev[j]+1, prev[j-1]+cost))
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}

// The banded distance must agree with the full one whenever the full one is
// within the bound, and report "over the bound" otherwise.
func TestBoundedLevenshteinMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	alphabet := []rune("abcdeо ")
	gen := func() string {
		n := rng.Intn(14)
		r := make([]rune, n)
		for i := range r {
			r[i] = alphabet[rng.Intn(len(alphabet))]
		}
		return string(r)
	}
	for i := 0; i < 20000; i++ {
		a, b := gen(), gen()
		k := rng.Intn(4)
		want := refLevenshtein([]rune(a), []rune(b))
		got := boundedLevenshtein(a, b, k)
		if want <= k && got != want {
			t.Fatalf("bounded(%q, %q, %d) = %d, want %d", a, b, k, got, want)
		}
		if want > k && got <= k {
			t.Fatalf("bounded(%q, %q, %d) = %d, but distance is %d", a, b, k, got, want)
		}
	}
}

func TestHeuristicWindowBounds(t *testing.T) {
	s := make([]byte, 100<<10)
	for i := range s {
		s[i] = 'a'
	}
	w := heuristicWindow(string(s))
	if len(w) > heuristicHeadBytes+heuristicTailBytes+1 {
		t.Errorf("window is %d bytes", len(w))
	}
	if heuristicWindow("short") != "short" {
		t.Error("short input changed")
	}
}
