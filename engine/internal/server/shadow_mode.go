package server

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func (h *Handler) applyShadowMode(resp agentAuthorizeResponse) agentAuthorizeResponse {
	if h.mode != EnforcementModeShadow {
		return resp
	}
	h.shadow.record(outcomeFrom(resp.Allowed || resp.Redirect != nil, resp.RequiresHumanReview))
	resp.ShadowMode = true
	resp.WouldHaveAllowed = boolPtr(resp.Allowed)
	resp.WouldHaveReason = resp.Reason
	resp.WouldHaveRequiresHumanReview = boolPtr(resp.RequiresHumanReview)
	resp.Allowed = true
	resp.RequiresHumanReview = false
	resp.RequiresJustification = false
	resp.JustificationPrompt = ""
	resp.JustificationToken = ""
	resp.DowngradedScope = ""
	resp.EffectiveScope = ""
	resp.Reason = "shadow mode: action allowed (observation only)"
	return resp
}

type shadowOutcome string

const (
	shadowOutcomeAllow  shadowOutcome = "allow"
	shadowOutcomeReview shadowOutcome = "review"
	shadowOutcomeDeny   shadowOutcome = "deny"
)

type shadowBucket struct {
	Allow  int `json:"allow"`
	Review int `json:"review"`
	Deny   int `json:"deny"`
}

type shadowStats struct {
	mu       sync.Mutex
	byMinute map[time.Time]*shadowBucket
}

func newShadowStats() *shadowStats {
	return &shadowStats{byMinute: make(map[time.Time]*shadowBucket)}
}

func (s *shadowStats) record(outcome shadowOutcome) {
	now := time.Now().UTC().Truncate(time.Minute)
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.byMinute[now]
	if !ok {
		b = &shadowBucket{}
		s.byMinute[now] = b
	}
	switch outcome {
	case shadowOutcomeAllow:
		b.Allow++
	case shadowOutcomeReview:
		b.Review++
	case shadowOutcomeDeny:
		b.Deny++
	default:
		b.Deny++
	}
}

type shadowSummaryBucket struct {
	Minute string `json:"minute"`
	Allow  int    `json:"allow"`
	Review int    `json:"review"`
	Deny   int    `json:"deny"`
}

type shadowSummaryResponse struct {
	Mode          EnforcementMode       `json:"mode"`
	WindowMinutes int                   `json:"window_minutes"`
	GeneratedAt   string                `json:"generated_at"`
	Totals        shadowBucket          `json:"totals"`
	Buckets       []shadowSummaryBucket `json:"buckets"`
}

func (h *Handler) handleShadowSummary(w http.ResponseWriter, r *http.Request) {
	windowMinutes := 60
	if raw := strings.TrimSpace(r.URL.Query().Get("window_minutes")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 || v > 24*60 {
			writeError(w, http.StatusBadRequest, "window_minutes must be an integer between 1 and 1440")
			return
		}
		windowMinutes = v
	}

	resp := shadowSummaryResponse{
		Mode:          h.mode,
		WindowMinutes: windowMinutes,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Totals:        shadowBucket{},
		Buckets:       []shadowSummaryBucket{},
	}

	if h.mode != EnforcementModeShadow {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	cutoff := time.Now().UTC().Add(-time.Duration(windowMinutes) * time.Minute).Truncate(time.Minute)
	h.shadow.mu.Lock()
	minutes := make([]time.Time, 0, len(h.shadow.byMinute))
	for minute := range h.shadow.byMinute {
		if !minute.Before(cutoff) {
			minutes = append(minutes, minute)
		}
	}
	sort.Slice(minutes, func(i, j int) bool { return minutes[i].Before(minutes[j]) })

	for _, minute := range minutes {
		b := h.shadow.byMinute[minute]
		resp.Totals.Allow += b.Allow
		resp.Totals.Review += b.Review
		resp.Totals.Deny += b.Deny
		resp.Buckets = append(resp.Buckets, shadowSummaryBucket{
			Minute: minute.Format(time.RFC3339),
			Allow:  b.Allow,
			Review: b.Review,
			Deny:   b.Deny,
		})
	}
	h.shadow.mu.Unlock()

	writeJSON(w, http.StatusOK, resp)
}

func outcomeFrom(allowed, requiresReview bool) shadowOutcome {
	if requiresReview {
		return shadowOutcomeReview
	}
	if allowed {
		return shadowOutcomeAllow
	}
	return shadowOutcomeDeny
}
