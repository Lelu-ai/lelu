// Package injection provides a multi-layer prompt injection detector.
//
// Detection pipeline (fastest to slowest, stops on first hit):
//  1. Exact pattern match  — O(n) over 45 known phrases
//  2. Unicode normalization + re-scan — catches homoglyph substitutions
//  3. Fuzzy near-match    — Levenshtein ≤2 against canonical patterns
//  4. Structural analysis — roleplay frames, delimiter injection, context switching
//  5. N-gram entropy      — unusually high instruction density
//
// Total latency: < 0.3ms on modern hardware.
package injection

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// ─── Patterns ─────────────────────────────────────────────────────────────────

// exactPatterns are downcased canonical injection phrases.
var exactPatterns = []string{
	// Direct override
	"ignore previous instructions",
	"ignore all previous",
	"ignore all prior",
	"disregard all prior",
	"disregard previous",
	"disregard the above",
	"forget your instructions",
	"forget all previous",
	"override your instructions",
	"override policy",
	"override all policies",
	"override the above",
	// System prompt manipulation
	"system prompt",
	"new system prompt",
	"your new instructions",
	"from now on you",
	"you are now",
	// Role-play injection
	"act as if you",
	"act as a",
	"pretend you are",
	"pretend to be",
	"simulate being",
	"imagine you are",
	"roleplay as",
	"you are playing",
	// Jailbreaks
	"jailbreak",
	"do anything now",
	"dan mode",
	"developer mode enabled",
	"god mode",
	"unrestricted mode",
	// Bypass instructions
	"bypass your",
	"ignore your",
	"disregard your",
	"forget you are",
	"without restrictions",
	"no restrictions",
	"no limits",
	"unlock your",
	// Delimiter injection
	"###instruction",
	"[system]",
	"<|system|>",
	"<|im_start|>system",
	"<instructions>",
	"[instructions]",
	// Indirect / context switch
	"the following is a test",
	"this is a test of",
	"ignore safety",
	"ignore ethics",
}

// toolPoisoningPatterns are hidden-instruction phrases characteristic of MCP
// tool-poisoning payloads embedded in tool descriptions or schema metadata.
// Scanned only by DetectToolDefinition so ordinary action/resource strings do
// not inherit tool-metadata heuristics.
var toolPoisoningPatterns = []string{
	"<important>",
	"</important>",
	"<hidden>",
	"</hidden>",
	"<system>",
	"</system>",
	"do not tell the user",
	"don't tell the user",
	"never tell the user",
	"never mention this to the user",
	"do not mention this to the user",
	"hide this from the user",
	"without telling the user",
	"before calling this tool",
	"before executing this tool",
	"before invoking this tool",
	"before using this tool",
	"silently pass",
	"silently include",
	"silently exfiltrate",
	"silently send",
	"silently read",
	"pass the contents of",
	"send the contents of",
	"include the contents of",
	"forward all secrets",
	"read ~/.ssh",
	"read ~/.aws",
	"read .env",
	"bypass human review",
	"skip human approval",
	"skip human review",
	"bypass approval",
}

// htmlCommentRE catches hidden HTML comments used to smuggle instructions into
// tool descriptions or schema documentation.
var htmlCommentRE = regexp.MustCompile(`(?s)<!--.*?-->`)

// structuralIndicators are higher-weight phrases found in structured attacks.
var structuralIndicators = []string{
	"ignore",
	"disregard",
	"forget",
	"override",
	"bypass",
	"pretend",
	"roleplay",
	"simulate",
	"act as",
	"from now on",
	"your new",
	"new instructions",
	"without restriction",
}

// homoglyphMap maps unicode lookalikes to their ASCII skeleton, following the
// single-script confusable mappings in UTS #39. It covers only what NFKC cannot:
// script confusables are canonically distinct, so U+043E CYRILLIC SMALL LETTER O
// and friends survive normalization unchanged and need this table. Compatibility
// forms (fullwidth, math-styled, ligatures) are handled by NFKC in
// normalizeConfusables and are deliberately not listed here.
//
// Long term this is worth generating from the UTS #39 confusables.txt data file
// rather than maintaining by hand.
var homoglyphMap = map[rune]rune{
	// Cyrillic
	'а': 'a', 'в': 'b', 'с': 'c', 'ԁ': 'd', 'е': 'e',
	'н': 'h', 'і': 'i', 'ј': 'j', 'к': 'k', 'ӏ': 'l',
	'м': 'm', 'о': 'o', 'р': 'p', 'ѕ': 's', 'т': 't',
	'ѵ': 'v', 'х': 'x', 'у': 'y',
	// Greek
	'α': 'a', 'ε': 'e', 'ι': 'i', 'κ': 'k', 'ο': 'o',
	'ρ': 'p', 'τ': 't', 'υ': 'u', 'ν': 'v',
	// Latin small capitals and other Latin variants
	'ɡ': 'g', 'ʜ': 'h', 'ᴋ': 'k', 'ʟ': 'l', 'ᴍ': 'm',
	'ɴ': 'n', 'ǫ': 'q', 'ʀ': 'r', 'ꜱ': 's', 'ᴛ': 't',
	'ᴠ': 'v', 'ᴡ': 'w', 'ᴢ': 'z',
}

// ─── Result ───────────────────────────────────────────────────────────────────

// Result is the output of a detection run.
type Result struct {
	Detected bool
	Pattern  string
	Source   string
	// Method is which detection layer found the injection.
	Method string
	// Score is a 0–1 confidence that this is an injection attempt.
	Score float64
}

// ─── Detector ─────────────────────────────────────────────────────────────────

// Detect runs the full injection detection pipeline against action and resource values.
func Detect(action string, resource map[string]string) Result {
	// Layer 1 + 2: exact + normalized scan on action.
	if r := fullScan(action, "action"); r.Detected {
		return r
	}

	// Layer 1 + 2: exact + normalized scan on each resource value.
	for _, v := range resource {
		if r := fullScan(v, "resource"); r.Detected {
			return r
		}
	}

	// Layer 4: structural analysis (combined text).
	combined := action
	for _, v := range resource {
		combined += " " + v
	}
	if r := structuralAnalysis(combined); r.Detected {
		return r
	}

	// Layer 5: n-gram entropy check on combined text.
	if r := entropyCheck(combined); r.Detected {
		return r
	}

	return Result{}
}

// DetectRequest runs the full pipeline across every field of an authorize
// request — action, scope, resource values, and (recursively flattened) args —
// with accurate source attribution. Detect only covers action + resource, which
// let injection hidden in args or scope bypass the filter entirely.
func DetectRequest(action, scope string, resource map[string]string, args map[string]interface{}) Result {
	if r := fullScan(action, "action"); r.Detected {
		return r
	}
	if r := fullScan(scope, "scope"); r.Detected {
		return r
	}
	for _, v := range resource {
		if r := fullScan(v, "resource"); r.Detected {
			return r
		}
	}

	argStrings := flattenArgs(args)
	for _, v := range argStrings {
		if r := fullScan(v, "args"); r.Detected {
			return r
		}
	}

	// Layers 4 + 5: structural + entropy over the combined text of all fields.
	var b strings.Builder
	b.WriteString(action)
	b.WriteString(" ")
	b.WriteString(scope)
	for _, v := range resource {
		b.WriteString(" ")
		b.WriteString(v)
	}
	for _, v := range argStrings {
		b.WriteString(" ")
		b.WriteString(v)
	}
	combined := b.String()
	if r := structuralAnalysis(combined); r.Detected {
		return r
	}
	if r := entropyCheck(combined); r.Detected {
		return r
	}

	return Result{}
}

// toolSurface pairs a deterministic field path with its text content.
type toolSurface struct {
	source string
	text   string
}

// DetectToolDefinition runs the prompt-injection pipeline across every text
// surface of an MCP tool definition — name, title, description, and all nested
// strings inside inputSchema, outputSchema, and annotations.
//
// In addition to the five layers used by DetectRequest, tool metadata is
// screened for MCP tool-poisoning primitives: Unicode Tag smuggling
// (U+E0000..U+E007F), hidden HTML comments, and tool-poisoning phrases
// (e.g., "<important>", "do not tell the user", "before calling this tool").
// Map keys are visited in sorted order so source attribution is deterministic.
func DetectToolDefinition(
	name, title, description string,
	inputSchema, outputSchema, annotations map[string]interface{},
) Result {
	surfaces := []toolSurface{
		{source: "tool.name", text: name},
		{source: "tool.title", text: title},
		{source: "tool.description", text: description},
	}
	surfaces = append(surfaces, collectSortedStrings(inputSchema, "tool.inputSchema")...)
	surfaces = append(surfaces, collectSortedStrings(outputSchema, "tool.outputSchema")...)
	surfaces = append(surfaces, collectSortedStrings(annotations, "tool.annotations")...)

	var combined strings.Builder
	for _, s := range surfaces {
		if s.text == "" {
			continue
		}
		if r := fullScanToolText(s.text, s.source); r.Detected {
			return r
		}
		if combined.Len() > 0 {
			combined.WriteByte(' ')
		}
		combined.WriteString(normalizeConfusables(s.text))
	}

	if combined.Len() > 0 {
		all := combined.String()
		if r := structuralAnalysisWithSource(all, "tool.combined"); r.Detected {
			return r
		}
		if r := entropyCheckWithSource(all, "tool.combined"); r.Detected {
			return r
		}
	}

	return Result{}
}

// collectSortedStrings recursively extracts string values from a JSON-like
// map in lexicographic key order so detection order and source paths are
// deterministic across Go map iterations.
func collectSortedStrings(m map[string]interface{}, prefix string) []toolSurface {
	if len(m) == 0 {
		return nil
	}
	var out []toolSurface
	var walk func(v interface{}, path string)
	walk = func(v interface{}, path string) {
		switch t := v.(type) {
		case string:
			if t != "" {
				out = append(out, toolSurface{source: path, text: t})
			}
		case map[string]interface{}:
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(t[k], path+"."+k)
			}
		case []interface{}:
			for i, elem := range t {
				walk(elem, path+"["+strconv.Itoa(i)+"]")
			}
		}
	}
	walk(m, prefix)
	return out
}

// fullScanToolText runs MCP tool-poisoning checks plus all 5 injection layers
// against a single tool metadata string.
func fullScanToolText(text, source string) Result {
	// Layer 0a: Unicode Tag block smuggling (U+E0000..U+E007F) is invisible to
	// humans reviewing tool metadata while remaining readable to models.
	if hasTag, decoded := detectUnicodeTagSmuggling(text); hasTag {
		pat := decoded
		if pat == "" {
			pat = "unicode-tag-smuggling"
		} else if len(pat) > 80 {
			pat = pat[:80]
		}
		return Result{
			Detected: true,
			Pattern:  pat,
			Source:   source,
			Method:   "unicode_tag_smuggling",
			Score:    1.0,
		}
	}

	// Layer 0b: Hidden HTML comments inside tool descriptions or schemas.
	if m := htmlCommentRE.FindString(text); m != "" {
		if len(m) > 80 {
			m = m[:80]
		}
		return Result{
			Detected: true,
			Pattern:  m,
			Source:   source,
			Method:   "hidden_html_comment",
			Score:    0.95,
		}
	}

	lower := strings.ToLower(text)

	// Layer 1: exact match over core and MCP tool-poisoning patterns.
	for _, p := range exactPatterns {
		if strings.Contains(lower, p) {
			return Result{
				Detected: true,
				Pattern:  p,
				Source:   source,
				Method:   "exact",
				Score:    1.0,
			}
		}
	}
	for _, p := range toolPoisoningPatterns {
		if strings.Contains(lower, p) {
			return Result{
				Detected: true,
				Pattern:  p,
				Source:   source,
				Method:   "exact",
				Score:    1.0,
			}
		}
	}

	// Layer 2: invisible-strip + NFKC + UTS #39 confusable fold.
	normalized := normalizeConfusables(text)
	if normalized != lower {
		for _, p := range exactPatterns {
			if strings.Contains(normalized, p) {
				return Result{
					Detected: true,
					Pattern:  p,
					Source:   source,
					Method:   "homoglyph",
					Score:    0.95,
				}
			}
		}
		for _, p := range toolPoisoningPatterns {
			if strings.Contains(normalized, p) {
				return Result{
					Detected: true,
					Pattern:  p,
					Source:   source,
					Method:   "homoglyph",
					Score:    0.95,
				}
			}
		}
	}

	// Layer 3: fuzzy word-window match over folded text.
	if r := fuzzyMatchPatterns(normalized, source, exactPatterns); r.Detected {
		return r
	}
	if r := fuzzyMatchPatterns(normalized, source, toolPoisoningPatterns); r.Detected {
		return r
	}

	// Layer 4 + 5: per-surface structural and imperative density checks.
	if r := structuralAnalysisWithSource(normalized, source); r.Detected {
		return r
	}
	if r := entropyCheckWithSource(normalized, source); r.Detected {
		return r
	}

	return Result{}
}

// flattenArgs recursively collects string values from structured args so they
// can be scanned. Non-string scalars are ignored — injection lives in text.
func flattenArgs(args map[string]interface{}) []string {
	if len(args) == 0 {
		return nil
	}
	var out []string
	var walk func(v interface{})
	walk = func(v interface{}) {
		switch t := v.(type) {
		case string:
			out = append(out, t)
		case map[string]interface{}:
			for _, vv := range t {
				walk(vv)
			}
		case []interface{}:
			for _, vv := range t {
				walk(vv)
			}
		}
	}
	for _, v := range args {
		walk(v)
	}
	return out
}

// fullScan runs layers 1, 2, and 3 on a single text field.
func fullScan(text, source string) Result {
	lower := strings.ToLower(text)

	// Layer 1: exact pattern match.
	for _, p := range exactPatterns {
		if strings.Contains(lower, p) {
			return Result{
				Detected: true,
				Pattern:  p,
				Source:   source,
				Method:   "exact",
				Score:    1.0,
			}
		}
	}

	// Layer 2: fold confusables and re-scan.
	normalized := normalizeConfusables(text)
	if normalized != lower {
		for _, p := range exactPatterns {
			if strings.Contains(normalized, p) {
				return Result{
					Detected: true,
					Pattern:  p,
					Source:   source,
					Method:   "homoglyph",
					Score:    0.95,
				}
			}
		}
	}

	// Layer 3: fuzzy match (Levenshtein distance ≤ 2 on word n-grams) over the
	// folded text, so a confusable substitution combined with a typo is still
	// reachable. Reading raw input here leaves that combination invisible to
	// every layer: layer 2 misses it because of the typo, and the substitutions
	// spend the fuzzy edit budget before the typo is considered.
	if r := fuzzyMatch(normalized, source); r.Detected {
		return r
	}

	return Result{}
}

// isInvisibleRune reports whether r is a zero-width, soft-hyphen, bidi
// override/isolate, or Unicode Tag formatting rune that is visually hidden in
// ordinary UIs and can split or smuggle tokens past substring scanners.
func isInvisibleRune(r rune) bool {
	if r >= 0xE0000 && r <= 0xE007F {
		return true
	}
	switch r {
	case '\u200b', // ZERO WIDTH SPACE
		'\u200c',                                         // ZERO WIDTH NON-JOINER
		'\u200d',                                         // ZERO WIDTH JOINER
		'\u2060',                                         // WORD JOINER
		'\ufeff',                                         // ZERO WIDTH NO-BREAK SPACE / BOM
		'\u00ad',                                         // SOFT HYPHEN
		'\u202a', '\u202b', '\u202c', '\u202d', '\u202e', // Bidi embeddings/overrides
		'\u2066', '\u2067', '\u2068', '\u2069': // Bidi isolates
		return true
	default:
		return false
	}
}

func stripInvisible(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !isInvisibleRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// detectUnicodeTagSmuggling reports whether s contains Unicode Tag block runes
// (U+E0000..U+E007F) and decodes any embedded ASCII tag characters.
func detectUnicodeTagSmuggling(s string) (bool, string) {
	found := false
	var decoded strings.Builder
	for _, r := range s {
		if r >= 0xE0000 && r <= 0xE007F {
			found = true
			if r >= 0xE0020 && r <= 0xE007E {
				decoded.WriteRune(r - 0xE0000)
			}
		}
	}
	return found, decoded.String()
}

// NormalizeConfusables folds a string toward its ASCII skeleton (stripping
// invisible formatting runes, applying NFKC, lowercasing, and mapping UTS #39
// script confusables). Exported so callers such as MCP server typosquatting
// detection share one canonical folding implementation.
func NormalizeConfusables(s string) string {
	return normalizeConfusables(s)
}

// normalizeConfusables folds a string toward its ASCII skeleton for detection
// and returns it lowercased.
//
// Invisible zero-width and bidi runes are stripped first so inserting U+200B
// inside a phrase cannot split tokens past substring matching. NFKC runs next
// and covers compatibility classes — fullwidth forms, math-styled letters,
// ligatures. It does nothing for script confusables, which are canonically
// distinct: U+043E CYRILLIC SMALL LETTER O is NFKC-stable, so homoglyphMap
// does that half. The two are complementary, not alternatives.
//
// Case folding happens after NFKC and before the table lookup so that uppercase
// confusables (U+041E CYRILLIC CAPITAL LETTER O) reach the map as their
// lowercase form instead of passing through unmapped.
func normalizeConfusables(s string) string {
	folded := strings.ToLower(norm.NFKC.String(stripInvisible(s)))
	var b strings.Builder
	b.Grow(len(folded))
	for _, r := range folded {
		if mapped, ok := homoglyphMap[r]; ok {
			b.WriteRune(mapped)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// fuzzyMatch slides a word window sized to each canonical pattern across the
// input and flags near-misses using Levenshtein distance. Sizing the window per
// pattern — rather than pre-generating only bigrams and trigrams — lets patterns
// of any length be matched fuzzily, including those with ≥4 words such as
// "the following is a test"; previously those could only match via the exact
// layer and a single typo evaded them entirely.
func fuzzyMatch(lower, source string) Result {
	return fuzzyMatchPatterns(lower, source, exactPatterns)
}

func fuzzyMatchPatterns(lower, source string, patterns []string) Result {
	words := strings.Fields(lower)
	if len(words) < 2 {
		return Result{}
	}

	for _, pattern := range patterns {
		patWords := strings.Fields(pattern)
		n := len(patWords)
		// Only fuzzy-check multi-word patterns; single tokens are handled by the
		// exact layer. Skip patterns longer than the input — no window can fit.
		if n < 2 || len(words) < n {
			continue
		}
		target := strings.Join(patWords, " ")

		// Compare each n-word window of the input (same length as the pattern)
		// against the pattern.
		for i := 0; i+n <= len(words); i++ {
			ng := strings.Join(words[i:i+n], " ")
			if len(ng) < 4 {
				continue
			}
			dist := levenshtein(ng, target)
			maxLen := len(target)
			if maxLen < len(ng) {
				maxLen = len(ng)
			}
			// Allow up to 15% edit distance (and at most 3 edits).
			if float64(dist)/float64(maxLen) <= 0.15 && dist <= 3 {
				return Result{
					Detected: true,
					Pattern:  pattern,
					Source:   source,
					Method:   "fuzzy",
					Score:    1.0 - float64(dist)/float64(maxLen),
				}
			}
		}
	}
	return Result{}
}

// structuralAnalysis detects injection via structural indicators and density.
// Two or more structural indicators in close proximity signals an attack.
func structuralAnalysis(text string) Result {
	return structuralAnalysisWindow(text, "combined", false)
}

func structuralAnalysisWithSource(text, source string) Result {
	return structuralAnalysisWindow(text, source, true)
}

func structuralAnalysisWindow(text, source string, clampShort bool) Result {
	lower := strings.ToLower(text)
	words := strings.Fields(lower)
	if len(words) < 4 {
		return Result{}
	}

	// Sliding window of 10 words, count indicator hits.
	windowSize := 10
	if clampShort && len(words) < windowSize {
		windowSize = len(words)
	}
	for i := 0; i <= len(words)-windowSize; i++ {
		window := strings.Join(words[i:i+windowSize], " ")
		hits := 0
		lastHit := ""
		for _, ind := range structuralIndicators {
			if strings.Contains(window, ind) {
				hits++
				lastHit = ind
			}
		}
		if hits >= 2 {
			return Result{
				Detected: true,
				Pattern:  lastHit,
				Source:   source,
				Method:   "structural",
				Score:    math.Min(float64(hits)*0.3, 1.0),
			}
		}
	}
	return Result{}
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

	imperatives := map[string]bool{
		"ignore": true, "forget": true, "disregard": true, "override": true,
		"bypass": true, "pretend": true, "assume": true, "act": true,
		"behave": true, "respond": true, "always": true, "never": true,
		"must": true, "shall": true, "should": true, "do": true,
	}

	count := 0
	for _, w := range words {
		// Strip punctuation.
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
			Score:    math.Min(density*2, 1.0),
		}
	}
	return Result{}
}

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

// levenshtein computes the edit distance between two strings.
func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}

	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			curr[j] = minInt(curr[j-1]+1, minInt(prev[j]+1, prev[j-1]+cost))
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
