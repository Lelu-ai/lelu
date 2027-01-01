// Package simulate evaluates an authorization request against a policy
// without side effects: no audit event, no review queue item, no metrics.
//
// It backs both POST /v1/simulator/replay and `lelu-cli policy replay`. It
// runs the confidence gate and the policy evaluator only. The live engine
// also applies the prompt-injection screen, the risk model, MCP tool pinning
// and the missing-signal mode, so a simulated decision can differ from what
// the engine returned for the same request.
package simulate

import (
	"context"
	"fmt"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/exactjson"
)

// Trace is one request to simulate.
type Trace struct {
	ID         string             `json:"id,omitempty"`
	Kind       string             `json:"kind"` // "human" | "agent"
	TenantID   string             `json:"tenant_id"`
	UserID     string             `json:"user_id,omitempty"`
	Actor      string             `json:"actor,omitempty"`
	Action     string             `json:"action"`
	Resource   map[string]string  `json:"resource,omitempty"`
	ActingFor  string             `json:"acting_for,omitempty"`
	Scope      string             `json:"scope,omitempty"`
	Confidence *float64           `json:"confidence,omitempty"`
	Signal     *confidence.Signal `json:"confidence_signal,omitempty"`
	// Args are the call's structured arguments, for policies whose rules
	// read args (when: conditions, Rego input.args). Optional: without them
	// such a rule sees {}.
	Args exactjson.Args `json:"args,omitempty"`
	// ProviderSignalPresent simulates a confidence that came from a provider
	// signal when only a confidence number is given (replay reads it from the
	// audit event). A confidence_signal implies it.
	ProviderSignalPresent bool `json:"provider_signal_present,omitempty"`
	// ConfidenceSource simulates where a bare confidence number came from:
	// "logprobs", "consistency" (gated against the consistency thresholds,
	// #378) or "self_reported". A confidence_signal sets it from the signal.
	ConfidenceSource string `json:"confidence_source,omitempty"`
	// InjectionScore simulates the prompt-injection screen's 0–1 score that
	// policies read as injection_score (#217). The screen itself does not
	// run; this only feeds the value to the policy.
	InjectionScore float64 `json:"injection_score,omitempty"`
	// ValueLabels and CanaryTriggered simulate what the MCP proxy recognized
	// in the arguments (#219). As in the engine, a canary sends an otherwise
	// allowed call to review.
	ValueLabels     []string `json:"value_labels,omitempty"`
	CanaryTriggered bool     `json:"canary_triggered,omitempty"`
}

// Decision is the simulated result.
type Decision struct {
	Allowed             bool    `json:"allowed"`
	RequiresHumanReview bool    `json:"requires_human_review"`
	DowngradedScope     string  `json:"downgraded_scope,omitempty"`
	Reason              string  `json:"reason"`
	Outcome             string  `json:"outcome"` // allow | review | deny
	ConfidenceUsed      float64 `json:"confidence_used,omitempty"`
	// Compute is true when the policy redirected the action to a safe tool.
	// Not serialized, so the simulator endpoint's response is unchanged.
	Compute bool `json:"-"`
}

// Evaluator holds the confidence stages a simulation runs before policy.
type Evaluator struct {
	Gate *confidence.Gate
	// Calibrator maps a raw score to a calibrated one. Nil means no
	// calibration, the same as an unfitted calibrator.
	Calibrator *confidence.GateCalibrator
	// Consistency holds the thresholds a consistency signal is gated
	// against. Zero values take the defaults.
	Consistency confidence.ConsistencyConfig
}

// Outcome maps a decision's flags to allow, review or deny.
func Outcome(allowed, requiresReview bool) string {
	if requiresReview {
		return "review"
	}
	if allowed {
		return "allow"
	}
	return "deny"
}

// Evaluate simulates one trace against eval.
func (s *Evaluator) Evaluate(ctx context.Context, eval *evaluator.Evaluator, tr Trace) (Decision, error) {
	kind := strings.ToLower(strings.TrimSpace(tr.Kind))
	switch kind {
	case "human":
		dec, err := eval.Evaluate(ctx, evaluator.AuthRequest{
			TenantID: tr.TenantID,
			UserID:   tr.UserID,
			Action:   tr.Action,
			Resource: tr.Resource,
		})
		if err != nil {
			return Decision{}, err
		}
		return Decision{
			Allowed: dec.Allowed,
			Reason:  dec.Reason,
			Outcome: Outcome(dec.Allowed, false),
		}, nil

	case "agent":
		if strings.TrimSpace(tr.Actor) == "" {
			return Decision{}, fmt.Errorf("actor is required for agent traces")
		}
		confidenceScore, source, err := resolveConfidence(tr, s.Consistency.MinSamples)
		if err != nil {
			return Decision{}, err
		}

		calibrated := confidenceScore
		if s.Calibrator != nil {
			// extract → calibrate → gate (no-op until the calibrator is fitted).
			calibrated = s.Calibrator.Calibrate(confidenceScore)
		}
		gate := s.Gate
		if gate == nil {
			gate = confidence.New()
		}
		confDec, err := gate.EvaluateSource(ctx, calibrated, source, s.Consistency)
		if err != nil {
			return Decision{}, err
		}
		if confDec.Level == confidence.LevelHardDeny {
			return Decision{
				Allowed:        false,
				Reason:         confDec.Reason,
				Outcome:        "deny",
				ConfidenceUsed: confidenceScore,
			}, nil
		}

		evalDec, err := eval.EvaluateAgent(ctx, evaluator.AgentAuthRequest{
			TenantID:   tr.TenantID,
			Actor:      tr.Actor,
			Action:     tr.Action,
			Resource:   tr.Resource,
			Confidence: confidenceScore,
			ActingFor:  tr.ActingFor,
			Scope:      tr.Scope,
			Args:       tr.Args,
			// As in the engine: a submitted confidence_signal is a provider
			// signal; a bare confidence number is self-reported.
			ProviderSignalPresent: source == confidence.SourceLogProbs,
			ConfidenceSource:      string(source),
			InjectionScore:        tr.InjectionScore,
			ValueLabels:           tr.ValueLabels,
			CanaryTriggered:       tr.CanaryTriggered,
		})
		if err != nil {
			return Decision{}, err
		}

		requiresReview := evalDec.RequiresHumanReview || confDec.RequiresHumanReview
		reason := evalDec.Reason
		// As in the engine: a canary turns anything short of a deny into a
		// review.
		if tr.CanaryTriggered && !requiresReview && (evalDec.Allowed || evalDec.DowngradedScope != "") {
			requiresReview = true
			reason = "the arguments contain a canary token from untrusted tool output"
		}
		return Decision{
			Allowed:             evalDec.Allowed,
			RequiresHumanReview: requiresReview,
			DowngradedScope:     evalDec.DowngradedScope,
			Reason:              reason,
			Outcome:             Outcome(evalDec.Allowed, requiresReview),
			ConfidenceUsed:      confidenceScore,
			Compute:             evalDec.Compute && evalDec.Allowed && !requiresReview,
		}, nil

	default:
		return Decision{}, fmt.Errorf("kind must be one of: human, agent")
	}
}

func resolveConfidence(tr Trace, minSamples int) (float64, confidence.Source, error) {
	if tr.Signal != nil {
		return confidence.Extract(tr.Signal, minSamples)
	}
	if tr.Confidence != nil {
		switch src := confidence.Source(tr.ConfidenceSource); src {
		case confidence.SourceLogProbs, confidence.SourceConsistency, confidence.SourceSelfReported:
			return *tr.Confidence, src, nil
		case "":
			if tr.ProviderSignalPresent {
				return *tr.Confidence, confidence.SourceLogProbs, nil
			}
			return *tr.Confidence, confidence.SourceSelfReported, nil
		default:
			return 0, confidence.SourceNone, fmt.Errorf("confidence_source must be logprobs, consistency or self_reported")
		}
	}
	return 0, confidence.SourceNone, fmt.Errorf("agent trace requires confidence or confidence_signal")
}
