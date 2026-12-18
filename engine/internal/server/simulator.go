package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/simulate"
)

// ─── Policy Simulator / Replay ──────────────────────────────────────────────

type simulatorReplayRequest struct {
	ProposedPolicyYAML string               `json:"proposed_policy_yaml"`
	Traces             []simulatorTraceItem `json:"traces"`
}

// The simulator's trace and decision types live in internal/simulate, shared
// with `lelu-cli policy replay`.
type simulatorTraceItem = simulate.Trace

type simulatorDecision = simulate.Decision

type simulatorReplayDelta struct {
	ID      string            `json:"id,omitempty"`
	Index   int               `json:"index"`
	Kind    string            `json:"kind"`
	Action  string            `json:"action"`
	Actor   string            `json:"actor,omitempty"`
	UserID  string            `json:"user_id,omitempty"`
	Changed bool              `json:"changed"`
	Before  simulatorDecision `json:"before"`
	After   simulatorDecision `json:"after"`
}

type simulatorReplaySummary struct {
	Total         int `json:"total"`
	Changed       int `json:"changed"`
	AllowToDeny   int `json:"allow_to_deny"`
	AllowToReview int `json:"allow_to_review"`
	ReviewToDeny  int `json:"review_to_deny"`
	DenyToAllow   int `json:"deny_to_allow"`
	ReviewToAllow int `json:"review_to_allow"`
	DenyToReview  int `json:"deny_to_review"`
	OtherChanges  int `json:"other_changes"`
}

type simulatorReplayResponse struct {
	Summary simulatorReplaySummary `json:"summary"`
	Items   []simulatorReplayDelta `json:"items"`
}

func (h *Handler) handleSimulatorReplay(w http.ResponseWriter, r *http.Request) {
	var req simulatorReplayRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.ProposedPolicyYAML) == "" {
		writeError(w, http.StatusBadRequest, "proposed_policy_yaml is required")
		return
	}

	proposed := evaluator.New()
	if err := proposed.LoadPolicyBytes([]byte(req.ProposedPolicyYAML)); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid proposed_policy_yaml: %v", err))
		return
	}

	resp := simulatorReplayResponse{
		Summary: simulatorReplaySummary{Total: len(req.Traces)},
		Items:   make([]simulatorReplayDelta, 0, len(req.Traces)),
	}

	for i, tr := range req.Traces {
		before, err := h.evaluateTraceForSimulator(r.Context(), h.eval, tr)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("trace[%d]: %v", i, err))
			return
		}
		after, err := h.evaluateTraceForSimulator(r.Context(), proposed, tr)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("trace[%d] against proposed policy: %v", i, err))
			return
		}

		changed := before.Outcome != after.Outcome || before.DowngradedScope != after.DowngradedScope
		if changed {
			resp.Summary.Changed++
			h.incrementTransitionCounter(&resp.Summary, before.Outcome, after.Outcome)
		}

		resp.Items = append(resp.Items, simulatorReplayDelta{
			ID:      tr.ID,
			Index:   i,
			Kind:    strings.ToLower(strings.TrimSpace(tr.Kind)),
			Action:  tr.Action,
			Actor:   tr.Actor,
			UserID:  tr.UserID,
			Changed: changed,
			Before:  before,
			After:   after,
		})
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) evaluateTraceForSimulator(ctx context.Context, eval *evaluator.Evaluator, tr simulatorTraceItem) (simulatorDecision, error) {
	sim := simulate.Evaluator{Gate: h.confGate, Calibrator: h.confCalibrator, Consistency: h.confCfg.Consistency}
	return sim.Evaluate(ctx, eval, tr)
}

func (h *Handler) incrementTransitionCounter(summary *simulatorReplaySummary, before, after string) {
	transition := before + "->" + after
	switch transition {
	case "allow->deny":
		summary.AllowToDeny++
	case "allow->review":
		summary.AllowToReview++
	case "review->deny":
		summary.ReviewToDeny++
	case "deny->allow":
		summary.DenyToAllow++
	case "review->allow":
		summary.ReviewToAllow++
	case "deny->review":
		summary.DenyToReview++
	default:
		summary.OtherChanges++
	}
}
