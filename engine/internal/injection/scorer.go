package injection

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ─── Pluggable scoring ────────────────────────────────────────────────────────
//
// The screen is a Detector: it reads an authorize request and returns a risk
// score from 0 to 1 with the reasons behind it. Bands turn the score into a
// decision (allow, review, deny). The built-in "heuristic" backend wraps the
// layered detector in this package; other backends (a local classifier, a
// remote service) register a Factory under a name and are chosen with
// LELU_INJECTION_DETECTORS. When several are named, the highest score wins.

// Input is the text of one authorize request.
type Input struct {
	Action   string
	Scope    string
	Resource map[string]string
	Args     map[string]interface{}
}

// Reason is one piece of evidence behind a score.
type Reason struct {
	Backend string  `json:"backend"`
	Method  string  `json:"method"`
	Pattern string  `json:"pattern,omitempty"`
	Source  string  `json:"source,omitempty"`
	Score   float64 `json:"score"`
}

// Verdict is a Detector's answer: a 0–1 score and its reasons, highest score
// first. A zero Score means nothing was found.
type Verdict struct {
	Score   float64
	Reasons []Reason
	// Errors lists backends that failed; their score is left out.
	Errors []string
}

// Top returns the reason with the highest score, if any.
func (v Verdict) Top() (Reason, bool) {
	if len(v.Reasons) == 0 {
		return Reason{}, false
	}
	return v.Reasons[0], true
}

// Detector scores an authorize request for prompt injection.
type Detector interface {
	Name() string
	Score(ctx context.Context, in Input) (Verdict, error)
}

// Factory builds a Detector. getenv reads its settings, so tests can pass
// their own.
type Factory func(getenv func(string) string) (Detector, error)

var (
	registryMu sync.RWMutex
	registry   = map[string]Factory{}
)

// Register makes a backend available under name. It panics if name is empty
// or already taken, as a duplicate registration is a programming error.
func Register(name string, f Factory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || f == nil {
		panic("injection: Register with empty name or nil factory")
	}
	if _, dup := registry[name]; dup {
		panic("injection: backend registered twice: " + name)
	}
	registry[name] = f
}

// Backends lists the registered backend names, sorted.
func Backends() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]string, 0, len(registry))
	for n := range registry {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// NewDetector builds the backends named in spec, a comma-separated list such
// as "heuristic" or "heuristic,http". An empty spec means "heuristic". More
// than one name gives an ensemble that keeps the highest score.
func NewDetector(spec string, getenv func(string) string) (Detector, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	var names []string
	seen := map[string]bool{}
	for _, n := range strings.Split(spec, ",") {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		names = append(names, n)
	}
	if len(names) == 0 {
		names = []string{HeuristicBackend}
	}
	var ds []Detector
	for _, n := range names {
		registryMu.RLock()
		f, ok := registry[n]
		registryMu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("unknown injection detector %q (registered: %s)", n, strings.Join(Backends(), ", "))
		}
		d, err := f(getenv)
		if err != nil {
			return nil, fmt.Errorf("injection detector %q: %w", n, err)
		}
		ds = append(ds, d)
	}
	if len(ds) == 1 {
		return ds[0], nil
	}
	return ensemble(ds), nil
}

// ensemble runs every backend and keeps the highest score. A backend that
// fails is recorded in Verdict.Errors and skipped; only when every backend
// fails is an error returned.
type ensemble []Detector

func (e ensemble) Name() string {
	names := make([]string, len(e))
	for i, d := range e {
		names[i] = d.Name()
	}
	return strings.Join(names, ",")
}

func (e ensemble) Score(ctx context.Context, in Input) (Verdict, error) {
	var out Verdict
	failed := 0
	for _, d := range e {
		v, err := d.Score(ctx, in)
		if err != nil {
			failed++
			out.Errors = append(out.Errors, d.Name()+": "+err.Error())
			continue
		}
		out.Errors = append(out.Errors, v.Errors...)
		out.Reasons = append(out.Reasons, v.Reasons...)
		if v.Score > out.Score {
			out.Score = v.Score
		}
	}
	if failed == len(e) {
		return out, errors.New(strings.Join(out.Errors, "; "))
	}
	sort.SliceStable(out.Reasons, func(i, j int) bool { return out.Reasons[i].Score > out.Reasons[j].Score })
	return out, nil
}

// ─── Bands ────────────────────────────────────────────────────────────────────

// Decision is what a score asks of the authorize pipeline.
type Decision int

const (
	DecisionAllow Decision = iota
	DecisionReview
	DecisionDeny
)

func (d Decision) String() string {
	switch d {
	case DecisionDeny:
		return "deny"
	case DecisionReview:
		return "review"
	default:
		return "allow"
	}
}

// Bands turn a score into a decision: at or above Deny is denied, at or above
// Review goes to a human, anything lower is allowed.
type Bands struct {
	Deny   float64
	Review float64
}

// Default band edges. With the heuristic backend they give the same decisions
// as Result.HighConfidence (deny) and Result.Detected (review).
const (
	DefaultDenyScore   = HighConfidenceScore
	DefaultReviewScore = 0.5
)

// DefaultBands returns the default band edges.
func DefaultBands() Bands { return Bands{Deny: DefaultDenyScore, Review: DefaultReviewScore} }

// Validate checks 0 < Review <= Deny <= 1.
func (b Bands) Validate() error {
	if math.IsNaN(b.Deny) || math.IsNaN(b.Review) || b.Review <= 0 || b.Review > b.Deny || b.Deny > 1 {
		return fmt.Errorf("injection score bands must satisfy 0 < review (%v) <= deny (%v) <= 1", b.Review, b.Deny)
	}
	return nil
}

// Decide maps a score to a decision.
func (b Bands) Decide(score float64) Decision {
	switch {
	case score >= b.Deny:
		return DecisionDeny
	case score >= b.Review:
		return DecisionReview
	default:
		return DecisionAllow
	}
}

// ─── Config ───────────────────────────────────────────────────────────────────

// Environment variables the screen reads.
const (
	EnvDetectors   = "LELU_INJECTION_DETECTORS"
	EnvDenyScore   = "LELU_INJECTION_DENY_SCORE"
	EnvReviewScore = "LELU_INJECTION_REVIEW_SCORE"
)

// Screen is a Detector with the bands that turn its score into a decision.
type Screen struct {
	Detector Detector
	Bands    Bands
}

// NewScreenFromEnv builds the screen from LELU_INJECTION_DETECTORS (default
// "heuristic"), LELU_INJECTION_DENY_SCORE (default 0.9) and
// LELU_INJECTION_REVIEW_SCORE (default 0.5). getenv nil means os.Getenv.
func NewScreenFromEnv(getenv func(string) string) (*Screen, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	b := DefaultBands()
	for _, s := range []struct {
		key string
		dst *float64
	}{{EnvDenyScore, &b.Deny}, {EnvReviewScore, &b.Review}} {
		raw := strings.TrimSpace(getenv(s.key))
		if raw == "" {
			continue
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.key, err)
		}
		*s.dst = v
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	d, err := NewDetector(getenv(EnvDetectors), getenv)
	if err != nil {
		return nil, err
	}
	return &Screen{Detector: d, Bands: b}, nil
}

// DefaultScreen is the heuristic backend with the default bands.
func DefaultScreen() *Screen {
	return &Screen{Detector: heuristicDetector{}, Bands: DefaultBands()}
}

// Check scores in and decides. A backend error is returned with whatever
// verdict was reached; the caller decides how to treat it.
func (s *Screen) Check(ctx context.Context, in Input) (Verdict, Decision, error) {
	v, err := s.Detector.Score(ctx, in)
	return v, s.Bands.Decide(v.Score), err
}

// ─── Heuristic backend ────────────────────────────────────────────────────────

// HeuristicBackend is the name of the built-in layered detector.
const HeuristicBackend = "heuristic"

// reviewCeiling is the highest score a low-confidence hit is given, just under
// the default deny edge, and reviewFloor the lowest, the default review edge.
const (
	reviewCeiling = 0.89
	reviewFloor   = DefaultReviewScore
)

type heuristicDetector struct{}

func init() {
	Register(HeuristicBackend, func(func(string) string) (Detector, error) { return heuristicDetector{}, nil })
}

func (heuristicDetector) Name() string { return HeuristicBackend }

func (heuristicDetector) Score(_ context.Context, in Input) (Verdict, error) {
	r := DetectRequest(in.Action, in.Scope, in.Resource, in.Args)
	if !r.Detected {
		return Verdict{}, nil
	}
	s := CalibratedScore(r)
	return Verdict{Score: s, Reasons: []Reason{{
		Backend: HeuristicBackend, Method: r.Method, Pattern: r.Pattern, Source: r.Source, Score: s,
	}}}, nil
}

// CalibratedScore maps a Result to the screen's 0–1 risk scale. A
// high-confidence hit keeps its score (0.9 or more, the deny band). Any other
// hit lands in [0.5, 0.89], the review band, whatever score its layer gave it:
// a fuzzy match can score 0.95 but is still only worth a human's look.
func CalibratedScore(r Result) float64 {
	if !r.Detected {
		return 0
	}
	if r.HighConfidence() {
		return math.Min(r.Score, 1)
	}
	return math.Max(reviewFloor, math.Min(r.Score, reviewCeiling))
}
