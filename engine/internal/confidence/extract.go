package confidence

import (
	"fmt"
	"math"
)

type Provider string

const (
	ProviderOpenAI    Provider = "openai"
	ProviderAnthropic Provider = "anthropic"
	ProviderBedrock   Provider = "bedrock"
	ProviderLocal     Provider = "local"
)

type Signal struct {
	Provider           Provider  `json:"provider"`
	TokenLogProbs      []float64 `json:"token_logprobs,omitempty"`
	TokenProbabilities []float64 `json:"token_probabilities,omitempty"`
	Entropy            *float64  `json:"entropy,omitempty"`
	EntropyMax         *float64  `json:"entropy_max,omitempty"`
	// Consistency carries a lower-assurance signal for providers without
	// log-probs (#378). When set, the signal is scored from it alone, as
	// SourceConsistency, and may not also carry token-level data.
	Consistency *Consistency `json:"consistency,omitempty"`
}

// ExtractScore returns the score of a signal. It is Extract without the
// source, using the default minimum sample count.
func ExtractScore(sig *Signal) (float64, error) {
	score, _, err := Extract(sig, DefaultConsistencyMinSamples)
	return score, err
}

// Extract returns the score of a signal and its source: SourceLogProbs for
// token-level data, SourceConsistency for a consistency block. A
// self-consistency block must report at least minSamples samples.
func Extract(sig *Signal, minSamples int) (float64, Source, error) {
	if sig == nil {
		return 0, SourceNone, fmt.Errorf("missing confidence signal")
	}
	if sig.Consistency != nil {
		if len(sig.TokenLogProbs) > 0 || len(sig.TokenProbabilities) > 0 || sig.Entropy != nil || sig.EntropyMax != nil {
			return 0, SourceNone, fmt.Errorf("a confidence_signal carries either token-level data or a consistency block, not both")
		}
		switch sig.Provider {
		case "", ProviderOpenAI, ProviderAnthropic, ProviderBedrock, ProviderLocal:
		default:
			return 0, SourceNone, fmt.Errorf("unsupported confidence provider %q", sig.Provider)
		}
		score, err := scoreConsistency(sig.Consistency, minSamples)
		if err != nil {
			return 0, SourceNone, err
		}
		return score, SourceConsistency, nil
	}
	score, err := extractTokenScore(sig)
	if err != nil {
		return 0, SourceNone, err
	}
	return score, SourceLogProbs, nil
}

func extractTokenScore(sig *Signal) (float64, error) {
	switch sig.Provider {
	case ProviderOpenAI:
		return scoreFromLogProbs(sig.TokenLogProbs)
	case ProviderAnthropic:
		// Anthropic's API exposes no token-level log-probs or probabilities at
		// all, on any model. Any token_logprobs/token_probabilities attached to
		// an "anthropic" signal cannot have come from a real API response —
		// accepting them here would let a caller fabricate a "verified" score.
		// Always fail so the caller omits the signal and MissingSignalMode decides,
		// or sends a lower-assurance consistency block instead (#378).
		return 0, fmt.Errorf("provider %q exposes no token-level confidence data — Anthropic models cannot yield a log-prob signal; send a consistency block (lower assurance) or omit the signal to use MissingSignalMode", sig.Provider)
	case ProviderBedrock:
		// Amazon Bedrock fronts many model families; token-level signals are only
		// exposed by some (e.g. Cohere token likelihoods, Llama/Titan logprobs).
		// Accept whichever form the caller's model produced. Models without
		// logprobs — notably Anthropic Claude on Bedrock — cannot yield a verified
		// signal: omit the signal so MissingSignalMode decides, or derive one via
		// self-consistency sampling.
		if len(sig.TokenLogProbs) > 0 {
			return scoreFromLogProbs(sig.TokenLogProbs)
		}
		if len(sig.TokenProbabilities) > 0 {
			return scoreFromProbabilities(sig.TokenProbabilities)
		}
		return 0, fmt.Errorf("provider %q requires token_logprobs or token_probabilities; this Bedrock model may not expose them (e.g. Claude) — omit the signal to use MissingSignalMode", sig.Provider)
	case ProviderLocal:
		if len(sig.TokenProbabilities) > 0 {
			return scoreFromProbabilities(sig.TokenProbabilities)
		}
		if sig.Entropy != nil {
			maxEntropy := 1.0
			if sig.EntropyMax != nil && *sig.EntropyMax > 0 {
				maxEntropy = *sig.EntropyMax
			}
			norm := 1 - (*sig.Entropy / maxEntropy)
			if norm < 0 {
				norm = 0
			}
			if norm > 1 {
				norm = 1
			}
			return norm, nil
		}
		return 0, fmt.Errorf("provider %q requires token_probabilities or entropy", sig.Provider)
	default:
		return 0, fmt.Errorf("unsupported confidence provider %q", sig.Provider)
	}
}

// maxLogProb is the largest token log-prob accepted.
const maxLogProb = 1e-3

func scoreFromLogProbs(values []float64) (float64, error) {
	if len(values) == 0 {
		return 0, fmt.Errorf("token_logprobs cannot be empty")
	}
	var total float64
	for _, lp := range values {
		if math.IsNaN(lp) || math.IsInf(lp, 0) {
			return 0, fmt.Errorf("token_logprobs contain non-finite values")
		}
		// The log of a probability is never above 0. A larger value is a
		// probability or a percentage sent by mistake, and used to count as
		// full confidence. The tolerance is for providers' rounding.
		if lp > maxLogProb {
			return 0, fmt.Errorf("token_logprobs must be 0 or less (natural-log probabilities)")
		}
		p := math.Exp(lp)
		if p < 0 {
			p = 0
		}
		if p > 1 {
			p = 1
		}
		total += p
	}
	return total / float64(len(values)), nil
}

func scoreFromProbabilities(values []float64) (float64, error) {
	if len(values) == 0 {
		return 0, fmt.Errorf("token_probabilities cannot be empty")
	}
	var total float64
	for _, p := range values {
		if math.IsNaN(p) || math.IsInf(p, 0) {
			return 0, fmt.Errorf("token_probabilities contain non-finite values")
		}
		if p < 0 || p > 1 {
			return 0, fmt.Errorf("token_probabilities must be in [0,1]")
		}
		total += p
	}
	return total / float64(len(values)), nil
}
