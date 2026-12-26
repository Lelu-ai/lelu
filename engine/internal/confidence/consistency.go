package confidence

import (
	"context"
	"fmt"
	"math"
)

// A consistency signal is the lower-assurance confidence a caller can send
// when its provider exposes no token-level log-probs: Anthropic's API, and
// Claude on Bedrock (#378). It is either the agreement across k samples of
// the proposed tool call (self-consistency) or a separate verifier model's
// score. Both say less than log-probs do, so the engine scores them against
// their own, stricter thresholds, reports them as confidence_source
// "consistency", and never marks them as a provider signal.

// Source says where a confidence score came from. It is reported as
// confidence_source in the authorize response, the audit event and the
// review queue, and policies read it as context.confidence_source (when:)
// or input.confidence_source (Rego).
type Source string

const (
	// SourceObserved: confidence computed from a real upstream provider
	// response by the Lelu LLM proxy (or verified from a provider-signed
	// completion receipt), backed by a cryptographically verified receipt
	// (#377). Highest assurance: the agent never touched the score.
	SourceObserved Source = "observed"
	// SourceLogProbs: a confidence_signal with token-level data (log-probs,
	// token probabilities or entropy).
	SourceLogProbs Source = "logprobs"
	// SourceConsistency: a confidence_signal with a consistency block.
	// Lower assurance than SourceLogProbs.
	SourceConsistency Source = "consistency"
	// SourceSelfReported: a bare confidence number, accepted only when
	// CONFIDENCE_ALLOW_UNVERIFIED is set.
	SourceSelfReported Source = "self_reported"
	// SourceNone: no confidence was supplied.
	SourceNone Source = "none"
)

// Consistency methods.
const (
	MethodSelfConsistency = "self_consistency"
	MethodVerifier        = "verifier"
)

// Consistency is the consistency block of a confidence_signal.
//
// Self-consistency (the default method): the agent sampled the model
// Samples times for the next tool call and Agreeing of them proposed the
// same call. The score is Agreeing/Samples.
//
// Verifier: a second model rated the proposed call; Score is its rating in
// [0, 1].
type Consistency struct {
	Method   string   `json:"method,omitempty"`
	Samples  int      `json:"samples,omitempty"`
	Agreeing int      `json:"agreeing,omitempty"`
	Score    *float64 `json:"score,omitempty"`
}

// Default consistency thresholds. Each is above its log-prob counterpart
// (0.90 / 0.70 / 0.50): with five samples, 5/5 runs on its own, 4/5 goes to
// a human, 3/5 is downgraded to read_only and 2/5 or fewer is denied.
const (
	ConsistencyThresholdFull     = 0.95
	ConsistencyThresholdHuman    = 0.80
	ConsistencyThresholdHardDeny = 0.60
	// DefaultConsistencyMinSamples is the fewest samples a self-consistency
	// signal may report. Two samples that agree say very little.
	DefaultConsistencyMinSamples = 3
	// maxConsistencySamples bounds the sample count to something an agent
	// could actually have drawn.
	maxConsistencySamples = 1000
)

// ConsistencyConfig holds the thresholds a consistency signal is scored
// against and the fewest samples it may report. Zero values take the
// defaults above.
type ConsistencyConfig struct {
	FullPermissionAbove float64
	HumanReviewAbove    float64
	HardDenyBelow       float64
	MinSamples          int
}

// WithDefaults fills zero values with the defaults and raises any threshold
// set below its log-prob counterpart to that counterpart, so a consistency
// signal is never scored more leniently than log-probs. It returns an error
// when the thresholds are out of range or out of order.
func (c ConsistencyConfig) WithDefaults() (ConsistencyConfig, error) {
	if c.FullPermissionAbove == 0 {
		c.FullPermissionAbove = ConsistencyThresholdFull
	}
	if c.HumanReviewAbove == 0 {
		c.HumanReviewAbove = ConsistencyThresholdHuman
	}
	if c.HardDenyBelow == 0 {
		c.HardDenyBelow = ConsistencyThresholdHardDeny
	}
	if c.MinSamples <= 0 {
		c.MinSamples = DefaultConsistencyMinSamples
	}
	for _, v := range []float64{c.FullPermissionAbove, c.HumanReviewAbove, c.HardDenyBelow} {
		if math.IsNaN(v) || v < 0 || v > 1 {
			return c, fmt.Errorf("consistency thresholds must be in [0, 1]")
		}
	}
	c.FullPermissionAbove = math.Max(c.FullPermissionAbove, ThresholdFull)
	c.HumanReviewAbove = math.Max(c.HumanReviewAbove, ThresholdHuman)
	c.HardDenyBelow = math.Max(c.HardDenyBelow, ThresholdHardDeny)
	if !(c.FullPermissionAbove >= c.HumanReviewAbove && c.HumanReviewAbove >= c.HardDenyBelow) {
		return c, fmt.Errorf("consistency thresholds must satisfy full (%.2f) >= review (%.2f) >= deny (%.2f)",
			c.FullPermissionAbove, c.HumanReviewAbove, c.HardDenyBelow)
	}
	if c.MinSamples > maxConsistencySamples {
		return c, fmt.Errorf("consistency min samples must be at most %d", maxConsistencySamples)
	}
	return c, nil
}

// Policy returns the gate thresholds for a consistency signal.
func (c ConsistencyConfig) Policy() *Policy {
	d, _ := c.WithDefaults()
	return &Policy{
		FullPermissionAbove: d.FullPermissionAbove,
		HumanReviewAbove:    d.HumanReviewAbove,
		HardDenyBelow:       d.HardDenyBelow,
	}
}

// EvaluateSource runs a score through the gate with the thresholds for its
// source: a consistency score against cfg's, anything else against the
// log-prob defaults. A consistency decision's reason says it is lower
// assurance.
func (g *Gate) EvaluateSource(ctx context.Context, score float64, source Source, cfg ConsistencyConfig) (*Decision, error) {
	if source != SourceConsistency {
		return g.Evaluate(ctx, score, nil)
	}
	dec, err := g.Evaluate(ctx, score, cfg.Policy())
	if err != nil {
		return nil, err
	}
	dec.Reason = "lower-assurance consistency signal: " + dec.Reason
	return dec, nil
}

// scoreConsistency scores a consistency block.
func scoreConsistency(c *Consistency, minSamples int) (float64, error) {
	if minSamples <= 0 {
		minSamples = DefaultConsistencyMinSamples
	}
	switch c.Method {
	case "", MethodSelfConsistency:
		if c.Score != nil {
			return 0, fmt.Errorf("consistency: score is for method %q; self_consistency takes samples and agreeing", MethodVerifier)
		}
		if c.Samples < minSamples {
			return 0, fmt.Errorf("consistency: samples must be at least %d, got %d", minSamples, c.Samples)
		}
		if c.Samples > maxConsistencySamples {
			return 0, fmt.Errorf("consistency: samples must be at most %d", maxConsistencySamples)
		}
		if c.Agreeing < 0 || c.Agreeing > c.Samples {
			return 0, fmt.Errorf("consistency: agreeing must be between 0 and samples (%d)", c.Samples)
		}
		return float64(c.Agreeing) / float64(c.Samples), nil
	case MethodVerifier:
		if c.Samples != 0 || c.Agreeing != 0 {
			return 0, fmt.Errorf("consistency: samples and agreeing are for method %q; verifier takes score", MethodSelfConsistency)
		}
		if c.Score == nil {
			return 0, fmt.Errorf("consistency: verifier requires score")
		}
		s := *c.Score
		if math.IsNaN(s) || math.IsInf(s, 0) || s < 0 || s > 1 {
			return 0, fmt.Errorf("consistency: score must be in [0, 1]")
		}
		return s, nil
	default:
		return 0, fmt.Errorf("consistency: unsupported method %q (use %q or %q)", c.Method, MethodSelfConsistency, MethodVerifier)
	}
}
