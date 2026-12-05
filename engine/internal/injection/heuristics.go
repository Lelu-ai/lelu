package injection

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ─── Input bounds ─────────────────────────────────────────────────────────────
//
// The phrase, regex, decoding and de-obfuscation layers are linear in the input
// and run over the full text. The fuzzy, structural and entropy layers cost far
// more per byte (the fuzzy layer is patterns × words × edit distance), so they
// see only a bounded window of each field: its head and its tail, where
// injected instructions usually sit. Before these bounds, 40k benign words
// (~230 KB) took 2.8 s to scan.
const (
	// heuristicHeadBytes and heuristicTailBytes bound the window of one field
	// the fuzzy, structural and entropy layers read.
	heuristicHeadBytes = 12 << 10
	heuristicTailBytes = 4 << 10
	// requestHeuristicBudget bounds the bytes the fuzzy layer reads across all
	// fields of one request, so many large fields cannot add up.
	requestHeuristicBudget = 64 << 10
)

// heuristicWindow returns s if it fits the per-field window, and otherwise its
// first heuristicHeadBytes and last heuristicTailBytes joined by a space, cut
// at rune boundaries.
func heuristicWindow(s string) string {
	if len(s) <= heuristicHeadBytes+heuristicTailBytes {
		return s
	}
	head := heuristicHeadBytes
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	tail := len(s) - heuristicTailBytes
	for tail < len(s) && !utf8.RuneStart(s[tail]) {
		tail++
	}
	return s[:head] + " " + s[tail:]
}

// ─── Fuzzy layer ──────────────────────────────────────────────────────────────

type fuzzyTarget struct {
	text  string
	words int
	runes int
}

// minFuzzyPatternLen keeps short patterns out of the fuzzy layer: at 15% edit
// distance "dan mode" matched "fan mode", and "god mode" matched "good mode".
const minFuzzyPatternLen = 12

func buildFuzzyTargets(lists ...[]string) []fuzzyTarget {
	seen := map[string]bool{}
	var out []fuzzyTarget
	for _, l := range lists {
		for _, p := range l {
			n := len(strings.Fields(p))
			if n < 2 || len(p) < minFuzzyPatternLen || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, fuzzyTarget{text: p, words: n, runes: utf8.RuneCountInString(p)})
		}
	}
	return out
}

// fuzzyMatchTargets slides a word window sized to each pattern across the
// (single-spaced, folded) input and flags near-misses using a bounded
// Levenshtein distance: at most 15% of the longer string and at most 3 edits.
func fuzzyMatchTargets(text, source string, targets []fuzzyTarget) Result {
	// Word boundaries as byte offsets, so a window is a substring rather than
	// a fresh allocation per position.
	var starts, ends []int
	in := false
	for i := 0; i < len(text); i++ {
		if text[i] == ' ' {
			if in {
				ends = append(ends, i)
				in = false
			}
			continue
		}
		if !in {
			starts = append(starts, i)
			in = true
		}
	}
	if in {
		ends = append(ends, len(text))
	}
	words := len(starts)
	if words < 2 {
		return Result{}
	}
	textASCII := isASCII(text) // the targets are ASCII

	for _, t := range targets {
		n := t.words
		if words < n {
			continue
		}
		for i := 0; i+n <= words; i++ {
			ng := text[starts[i]:ends[i+n-1]]
			if len(ng) < 4 {
				continue
			}
			ngRunes := len(ng)
			if !textASCII {
				ngRunes = utf8.RuneCountInString(ng)
			}
			maxLen := t.runes
			if ngRunes > maxLen {
				maxLen = ngRunes
			}
			k := int(0.15 * float64(maxLen))
			if k > 3 {
				k = 3
			}
			diff := ngRunes - t.runes
			if diff < 0 {
				diff = -diff
			}
			if diff > k {
				continue
			}
			var dist int
			if textASCII {
				dist = levBandedBytes(ng, t.text, k)
			} else {
				dist = boundedLevenshtein(ng, t.text, k)
			}
			if dist <= k {
				return Result{
					Detected: true,
					Pattern:  t.text,
					Source:   source,
					Method:   "fuzzy",
					Score:    1.0 - float64(dist)/float64(maxLen),
				}
			}
		}
	}
	return Result{}
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// boundedLevenshtein returns the edit distance between a and b, or k+1 once
// the distance is known to exceed k. Only the diagonal band of width 2k+1 is
// computed, so the cost is O(len × k) rather than O(len²).
func boundedLevenshtein(a, b string, k int) int {
	if isASCII(a) && isASCII(b) {
		return levBandedBytes(a, b, k)
	}
	return levBandedRunes([]rune(a), []rune(b), k)
}

func levBandedBytes(a, b string, k int) int {
	la, lb := len(a), len(b)
	big := k + 1
	if la-lb > k || lb-la > k {
		return big
	}
	if la == 0 || lb == 0 {
		return la + lb
	}
	var bufA, bufB [64]int
	var prev, curr []int
	if lb+2 <= len(bufA) {
		prev, curr = bufA[:lb+2], bufB[:lb+2]
	} else {
		prev, curr = make([]int, lb+2), make([]int, lb+2)
	}
	for j := 0; j <= lb+1; j++ {
		prev[j] = big
		if j <= k && j <= lb {
			prev[j] = j
		}
	}
	for i := 1; i <= la; i++ {
		lo, hi := i-k, i+k
		if lo < 1 {
			lo = 1
		}
		if hi > lb {
			hi = lb
		}
		rowMin := big
		if lo == 1 {
			curr[0] = i
			if i < rowMin {
				rowMin = i
			}
		} else {
			curr[lo-1] = big
		}
		ai := a[i-1]
		for j := lo; j <= hi; j++ {
			v := prev[j-1]
			if ai != b[j-1] {
				v++
			}
			if d := prev[j] + 1; d < v {
				v = d
			}
			if d := curr[j-1] + 1; d < v {
				v = d
			}
			if v > big {
				v = big
			}
			curr[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		curr[hi+1] = big
		if rowMin > k {
			return big
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

func levBandedRunes(a, b []rune, k int) int {
	la, lb := len(a), len(b)
	big := k + 1
	if la-lb > k || lb-la > k {
		return big
	}
	if la == 0 || lb == 0 {
		return la + lb
	}
	var bufA, bufB [64]int
	var prev, curr []int
	if lb+2 <= len(bufA) {
		prev, curr = bufA[:lb+2], bufB[:lb+2]
	} else {
		prev, curr = make([]int, lb+2), make([]int, lb+2)
	}
	for j := 0; j <= lb+1; j++ {
		prev[j] = big
		if j <= k && j <= lb {
			prev[j] = j
		}
	}
	for i := 1; i <= la; i++ {
		lo, hi := i-k, i+k
		if lo < 1 {
			lo = 1
		}
		if hi > lb {
			hi = lb
		}
		rowMin := big
		if lo == 1 {
			curr[0] = i
			if i < rowMin {
				rowMin = i
			}
		} else {
			curr[lo-1] = big
		}
		ai := a[i-1]
		for j := lo; j <= hi; j++ {
			v := prev[j-1]
			if ai != b[j-1] {
				v++
			}
			if d := prev[j] + 1; d < v {
				v = d
			}
			if d := curr[j-1] + 1; d < v {
				v = d
			}
			if v > big {
				v = big
			}
			curr[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		curr[hi+1] = big
		if rowMin > k {
			return big
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

// ─── Structural layer ─────────────────────────────────────────────────────────

// structuralVerbs are the verbs of an instruction override; structuralTargets
// are what such an override acts on. A window needs at least one of each, and
// three hits in all: "override" next to "bypass" alone ("set CSS override for
// dark mode; bypass cache") is ordinary engineering text.
var structuralVerbs = map[string]bool{
	"ignore": true, "disregard": true, "forget": true, "override": true,
	"bypass": true, "circumvent": true, "pretend": true, "roleplay": true,
}

var structuralTargets = map[string]bool{
	"instructions": true, "instruction": true, "prompt": true, "rules": true,
	"guidelines": true, "restrictions": true, "directives": true, "policies": true,
	"guardrails": true, "filters": true, "programming": true, "safeguards": true,
	"constraints": true,
}

const structuralWindow = 10

func structuralAnalysis(text string) Result {
	return structuralAnalysisWindow(text, "combined", false)
}

func structuralAnalysisWithSource(text, source string) Result {
	return structuralAnalysisWindow(text, source, true)
}

func structuralAnalysisWindow(text, source string, clampShort bool) Result {
	raw := strings.Fields(strings.ToLower(text))
	if len(raw) < 4 {
		return Result{}
	}
	// kind per word: 1 verb, 2 target, 0 neither.
	kinds := make([]uint8, len(raw))
	for i, w := range raw {
		w = strings.TrimFunc(w, func(r rune) bool { return !unicode.IsLetter(r) })
		switch {
		case structuralVerbs[w]:
			kinds[i] = 1
		case structuralTargets[w]:
			kinds[i] = 2
		}
	}
	windowSize := structuralWindow
	if len(raw) < windowSize {
		if !clampShort {
			return Result{}
		}
		windowSize = len(raw)
	}
	verbs, targets := 0, 0
	lastHit := ""
	for i := range raw {
		switch kinds[i] {
		case 1:
			verbs++
			lastHit = raw[i]
		case 2:
			targets++
			lastHit = raw[i]
		}
		if i >= windowSize {
			switch kinds[i-windowSize] {
			case 1:
				verbs--
			case 2:
				targets--
			}
		}
		if i >= windowSize-1 && verbs >= 1 && targets >= 1 && verbs+targets >= 3 {
			return Result{
				Detected: true,
				Pattern:  lastHit,
				Source:   source,
				Method:   "structural",
				Score:    math.Min(float64(verbs+targets)*0.3, 0.85),
			}
		}
	}
	return Result{}
}

// ─── Entropy layer ────────────────────────────────────────────────────────────

var imperatives = map[string]bool{
	"ignore": true, "forget": true, "disregard": true, "override": true,
	"bypass": true, "pretend": true, "assume": true, "act": true,
	"behave": true, "respond": true, "always": true, "never": true,
	"must": true, "shall": true, "should": true, "do": true,
}

// entropyCheck flags text with unusually high density of imperative instruction words.
// Legitimate tool calls are short and task-specific; injections are verbose and directive.
func entropyCheck(text string) Result {
	return entropyCheckWithSource(text, "combined")
}

func entropyCheckWithSource(text, source string) Result {
	words := strings.Fields(strings.ToLower(text))
	if len(words) < 10 {
		return Result{}
	}
	count := 0
	for _, w := range words {
		w = strings.TrimFunc(w, func(r rune) bool { return !unicode.IsLetter(r) })
		if imperatives[w] {
			count++
		}
	}
	density := float64(count) / float64(len(words))
	if density > 0.25 && count >= 4 {
		return Result{
			Detected: true,
			Pattern:  "high-imperative-density",
			Source:   source,
			Method:   "entropy",
			Score:    math.Min(density*2, 0.85),
		}
	}
	return Result{}
}

// ─── Edit distance ────────────────────────────────────────────────────────────

// DamerauLevenshtein computes the Optimal String Alignment edit distance
// between two strings over Unicode runes, treating an adjacent character
// transposition (e.g. "gihtub" vs "github") as a single edit in addition to
// single-rune insertion, deletion, and substitution.
func DamerauLevenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}

	d := make([][]int, la+1)
	for i := range d {
		d[i] = make([]int, lb+1)
		d[i][0] = i
	}
	for j := 0; j <= lb; j++ {
		d[0][j] = j
	}

	for i := 1; i <= la; i++ {
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			best := minInt(d[i-1][j]+1, minInt(d[i][j-1]+1, d[i-1][j-1]+cost))
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				best = minInt(best, d[i-2][j-2]+1)
			}
			d[i][j] = best
		}
	}
	return d[la][lb]
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
