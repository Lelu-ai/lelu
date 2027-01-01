package server

// Approval workflows: standing grants, quorum checks, review escalation and
// execution receipts. The queue package stores the state; this file holds the
// HTTP handlers and the rules for when each may be used. See
// docs/APPROVALS.md.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/queue"
)

// defaultMaxGrantTTL caps how long a standing grant may last unless
// LELU_MAX_GRANT_TTL says otherwise.
const defaultMaxGrantTTL = 24 * time.Hour

// maxGrantTTL is the longest grant a reviewer may create.
func maxGrantTTL() time.Duration {
	if v := strings.TrimSpace(os.Getenv("LELU_MAX_GRANT_TTL")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
		log.Printf("warning: ignoring LELU_MAX_GRANT_TTL=%q (want a positive duration such as 8h)", v)
	}
	return defaultMaxGrantTTL
}

// reviewEscalateAfter is LELU_REVIEW_ESCALATE_AFTER, or 0 when escalation is off.
func reviewEscalateAfter() time.Duration {
	v := strings.TrimSpace(os.Getenv("LELU_REVIEW_ESCALATE_AFTER"))
	if v == "" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		log.Printf("warning: ignoring LELU_REVIEW_ESCALATE_AFTER=%q (want a positive duration such as 30m)", v)
		return 0
	}
	return d
}

// ─── Approve options ──────────────────────────────────────────────────────────

const (
	approveScopeOnce = "once"
)

// checkApproval validates an approve request against the item before any
// vote is recorded. It returns a message and HTTP status when the request
// must be refused, or status 0 to go ahead.
func checkApproval(item *queue.ReviewRequest, req resolveRequest, reviewerAuthenticated bool) (string, int) {
	// Every approval — including a single "once" approval — requires an
	// authenticated reviewer credential. Without reviewer credentials, a
	// caller holding an agent API key could approve its own review under
	// any claimed name (issue #127).
	if !reviewerAuthenticated {
		if item.ApprovalsRequired > 1 {
			return fmt.Sprintf("this item needs approvals from %d different authenticated reviewers; set LELU_REVIEWER_KEYS and approve with %s",
				item.ApprovalsRequired, reviewerHeader), http.StatusForbidden
		}
		return "an authenticated reviewer credential is required to approve a human_review item; set LELU_REVIEWER_KEYS and authenticate with a reviewer key (" + reviewerHeader + " or Bearer token)", http.StatusForbidden
	}

	scope := strings.TrimSpace(req.Scope)
	switch scope {
	case "", approveScopeOnce:
		if req.TTLSeconds != 0 {
			return "ttl_seconds applies only to scope same_call or action", http.StatusBadRequest
		}
		return "", 0
	case string(queue.GrantSameCall), string(queue.GrantAction):
	default:
		return fmt.Sprintf("scope %q is not one of once, same_call, action", scope), http.StatusBadRequest
	}

	if !reviewerAuthenticated {
		return "a standing grant needs an authenticated reviewer: set LELU_REVIEWER_KEYS and approve with " + reviewerHeader, http.StatusBadRequest
	}
	if !item.GrantEligible {
		return "this review was raised by a check a standing grant can't cover (MCP tool drift or typosquatting, a destructive tool annotation, a possible prompt injection, a denial spike, or a rule needing several approvals); approve with scope once",
			http.StatusBadRequest
	}
	if req.TTLSeconds <= 0 {
		return "a standing grant needs ttl_seconds greater than 0", http.StatusBadRequest
	}
	if max := maxGrantTTL(); time.Duration(req.TTLSeconds)*time.Second > max {
		return fmt.Sprintf("ttl_seconds is longer than the %s maximum (LELU_MAX_GRANT_TTL)", max), http.StatusBadRequest
	}
	if scope == string(queue.GrantSameCall) && item.PayloadFingerprint == "" {
		return "this review has no payload fingerprint, so a same_call grant can't be made", http.StatusBadRequest
	}
	return "", 0
}

// createGrantFromApproval stores the standing grant an approve request asked
// for, if any. Called after the item is approved.
func (h *Handler) createGrantFromApproval(ctx context.Context, item *queue.ReviewRequest, req resolveRequest, reviewer string) (*queue.Grant, error) {
	scope := queue.GrantScope(strings.TrimSpace(req.Scope))
	if scope != queue.GrantSameCall && scope != queue.GrantAction {
		return nil, nil
	}
	g := queue.Grant{
		TenantID:      item.TenantID,
		Actor:         item.Actor,
		ActorVerified: item.ActorVerified,
		Action:        item.Action,
		Scope:         scope,
		ReviewID:      item.ID,
		GrantedBy:     reviewer,
		ExpiresAt:     time.Now().UTC().Add(time.Duration(req.TTLSeconds) * time.Second),
	}
	if scope == queue.GrantSameCall {
		g.Fingerprint = item.PayloadFingerprint
	}
	created, err := h.queue.CreateGrant(ctx, g)
	if err != nil {
		return nil, err
	}
	h.audit.LogEngineDecision(ctx, item.TenantID, "reviewer:"+reviewer, "grant:create",
		map[string]string{
			"grant_id":     created.ID,
			"review_id":    item.ID,
			"scope":        string(created.Scope),
			"actor":        created.Actor,
			"grant_action": created.Action,
			"expires_at":   created.ExpiresAt.Format(time.RFC3339),
		},
		true, fmt.Sprintf("standing grant %s by %s: %s for %s on %q until %s",
			created.ID, reviewer, created.Scope, created.Actor, created.Action, created.ExpiresAt.Format(time.RFC3339)), 0, 0)
	return &created, nil
}

// ─── Grant matching on the authorize path ─────────────────────────────────────

// grantableReview reports whether a human_review decision may be satisfied by
// a standing grant. It may not when an MCP tool check flagged the call (drift,
// typosquatting, a destructive annotation, an injected description) or its
// arguments carry a canary or a secret from earlier output, when the
// actor is in a denial spike, or when the matched rule needs more than one
// approval: each of those is a reason a person should look at this call, not
// one they approved earlier.
func grantableReview(mcpFlagged bool, anomalyCount int, approvalsRequired int) bool {
	return !mcpFlagged && anomalyCount == 0 && approvalsRequired <= 1
}

// matchStandingGrant returns the grant that covers this call, or nil. A
// lookup error counts as no grant, so the call still goes to review.
func (h *Handler) matchStandingGrant(ctx context.Context, req agentAuthorizeRequest, actorVerified bool) *queue.Grant {
	if h.queue == nil {
		return nil
	}
	g, err := h.queue.FindGrant(ctx, queue.GrantQuery{
		TenantID:      req.TenantID,
		Actor:         req.Actor,
		ActorVerified: actorVerified,
		Action:        req.Action,
		Fingerprint:   effectFingerprint(req),
	})
	if err != nil {
		log.Printf("standing grant lookup for actor=%s action=%s failed, sending to review: %v", req.Actor, req.Action, err)
		return nil
	}
	return g
}

func grantReason(g *queue.Grant) string {
	return fmt.Sprintf("standing grant %s by %s (%s, from review %s, until %s)",
		g.ID, g.GrantedBy, g.Scope, g.ReviewID, g.ExpiresAt.Format(time.RFC3339))
}

// ─── Grant endpoints ──────────────────────────────────────────────────────────

// handleGrantList serves GET /v1/grants. ?active=true lists only grants that
// are still in force.
func (h *Handler) handleGrantList(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	principal, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, "unauthorized")
		return
	}
	var tenant *string
	if !principal.IsStaticAdminKey {
		tenant = &principal.UserID
	}
	grants, err := h.queue.ListGrants(r.Context(), tenant)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if active, _ := strconv.ParseBool(r.URL.Query().Get("active")); active {
		now := time.Now()
		kept := grants[:0]
		for _, g := range grants {
			if g.Active(now) {
				kept = append(kept, g)
			}
		}
		grants = kept
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": grants, "count": len(grants)})
}

// handleGrantRevoke serves DELETE /v1/grants/{id}. Revoking only narrows what
// an agent may do, so any caller of the owning account may do it.
func (h *Handler) handleGrantRevoke(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	principal, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, "unauthorized")
		return
	}
	var tenant *string
	if !principal.IsStaticAdminKey {
		tenant = &principal.UserID
	}
	by := "api-key"
	if name, ok := h.reviewerFromRequest(r); ok {
		by = "reviewer:" + name
	}
	g, err := h.queue.RevokeGrant(r.Context(), r.PathValue("id"), tenant, by)
	if err != nil {
		if errors.Is(err, queue.ErrGrantNotFound) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("grant %q not found", r.PathValue("id")))
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.audit.LogEngineDecision(r.Context(), g.TenantID, by, "grant:revoke",
		map[string]string{"grant_id": g.ID, "review_id": g.ReviewID, "actor": g.Actor, "grant_action": g.Action},
		true, fmt.Sprintf("standing grant %s revoked by %s", g.ID, by), 0, 0)
	writeJSON(w, http.StatusOK, map[string]any{"grant": g})
}

// ─── Execution receipts ───────────────────────────────────────────────────────

type executionReportRequest struct {
	Status     string `json:"status"`
	OutputHash string `json:"output_hash"`
	Error      string `json:"error"`
}

// handleQueueExecuted serves POST /v1/queue/{id}/executed: the agent reports
// what happened when it ran the call it redeemed. Accepted once, only after a
// successful redeem, from the account that owns the review.
func (h *Handler) handleQueueExecuted(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	id := r.PathValue("id")
	var req executionReportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Status != "succeeded" && req.Status != "failed" {
		writeError(w, http.StatusBadRequest, "status must be succeeded or failed")
		return
	}
	if len(req.OutputHash) > 256 {
		writeError(w, http.StatusBadRequest, "output_hash is longer than 256 characters")
		return
	}
	if len(req.Error) > 2000 {
		req.Error = req.Error[:2000]
	}
	if _, ok := h.queueItemForCaller(w, r, id); !ok {
		return
	}
	item, err := h.queue.RecordExecution(r.Context(), id, queue.ExecutionReport{
		Status: req.Status, OutputHash: req.OutputHash, Error: req.Error,
	})
	if err != nil {
		switch {
		case errors.Is(err, queue.ErrNotRedeemed):
			writeError(w, http.StatusConflict, "this review's approval has not been redeemed; report an execution only after a successful redeem")
		case errors.Is(err, queue.ErrExecutionReported):
			writeError(w, http.StatusConflict, "an execution has already been reported for this review")
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}

	approvers := make([]string, 0, len(item.Approvals))
	for _, a := range item.Approvals {
		approvers = append(approvers, a.By)
	}
	if len(approvers) == 0 && item.ResolvedBy != "" {
		approvers = append(approvers, item.ResolvedBy)
	}
	traceID := audit.NewTraceID()
	reason := fmt.Sprintf("review %s: proposed %s by %s, approved by %s, redeemed, executed: %s",
		id, item.Action, item.Actor, strings.Join(approvers, ","), req.Status)
	if req.Error != "" {
		reason += " (" + req.Error + ")"
	}
	h.audit.Log(audit.Event{
		TenantID: item.TenantID,
		TraceID:  traceID,
		Actor:    item.Actor,
		Action:   "review:executed",
		Resource: map[string]string{
			"review_id":           id,
			"reviewed_action":     item.Action,
			"approved_by":         strings.Join(approvers, ","),
			"payload_fingerprint": item.PayloadFingerprint,
			"execution_status":    req.Status,
			"output_hash":         req.OutputHash,
		},
		EngineResource: true,
		// The tool's error text can quote its input or output; payload
		// privacy modes drop it (see audit.Event.PayloadText).
		PayloadText: []string{req.Error},
		Decision:    "executed",
		Reason:      reason,
		OutputHash:  req.OutputHash,
		Timestamp:   time.Now().UTC(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"review_id": id,
		"execution": item.Execution,
		"trace_id":  traceID,
	})
}

// ─── Escalation ───────────────────────────────────────────────────────────────

// reviewDueAt is when a review enqueued now should be decided by: the rule's
// review_sla, else the engine default; nil when neither is set (#382).
func (h *Handler) reviewDueAt(ruleSLA time.Duration, now time.Time) *time.Time {
	sla := ruleSLA
	if sla <= 0 {
		sla = h.escalateAfter
	}
	if sla <= 0 {
		return nil
	}
	due := now.Add(sla)
	return &due
}

// itemDueAt is an item's deadline: its DueAt, or, for an item enqueued
// before DueAt existed, enqueue time plus after. ok is false when it has none.
func itemDueAt(item queue.ReviewRequest, after time.Duration) (due time.Time, ok bool) {
	if item.DueAt != nil {
		return *item.DueAt, true
	}
	if after > 0 {
		return item.EnqueuedAt.Add(after), true
	}
	return time.Time{}, false
}

// escalateOverdueReviews sends one review.escalated incident event, and an
// audit record, for each pending review past its deadline: its DueAt (set
// from the rule's review_sla or the default when it was enqueued), or, for
// older items, enqueue time plus after. It returns the IDs it escalated.
// Each item escalates once (queue.MarkEscalated).
func (h *Handler) escalateOverdueReviews(ctx context.Context, after time.Duration) []string {
	if h.queue == nil {
		return nil
	}
	now := time.Now()
	var escalated []string
	const pageSize = 200
	for offset := int64(0); offset < 50*pageSize; offset += pageSize {
		page, err := h.queue.ListPendingPage(ctx, pageSize, offset)
		if err != nil {
			log.Printf("review escalation: listing pending reviews failed: %v", err)
			return escalated
		}
		for _, item := range page.Items {
			age := now.Sub(item.EnqueuedAt)
			due, ok := itemDueAt(item, after)
			if !ok || now.Before(due) || item.EscalatedAt != nil {
				continue
			}
			won, err := h.queue.MarkEscalated(ctx, item.ID)
			if err != nil {
				log.Printf("review escalation: marking %s failed: %v", item.ID, err)
				continue
			}
			if !won {
				continue
			}
			escalated = append(escalated, item.ID)
			reviewSLABreachesTotal.Inc()
			reason := fmt.Sprintf("review %s has waited %s without a decision, past its deadline of %s: %s", item.ID, age.Round(time.Second), due.UTC().Format(time.RFC3339), item.Reason)
			resource := map[string]string{"review_id": item.ID, "pending_for": age.Round(time.Second).String(), "due_at": due.UTC().Format(time.RFC3339)}
			// item.Reason is the original decision's reason, which can quote
			// the call's payload; hash mode drops it whole.
			h.audit.LogEngineDecision(ctx, item.TenantID, item.Actor, "review:escalated", resource, false, reason, item.ConfidenceScore, 0, item.Reason)
			h.notifyIncidentWith(ctx, incidentPayload{Engine: true, Text: []string{item.Reason}}, incident.Event{
				Type:                "review.escalated",
				Severity:            "high",
				TenantID:            item.TenantID,
				Actor:               item.Actor,
				ActingFor:           item.ActingFor,
				Action:              item.Action,
				TraceID:             audit.NewTraceID(),
				Reason:              reason,
				Decision:            "human_review",
				RequiresHumanReview: true,
				ConfidenceUsed:      item.ConfidenceScore,
				Resource:            resource,
				// What the reviewer is being chased to decide on: the
				// item's stored copy (already capped and, under a privacy
				// mode, redacted).
				ReviewID:      item.ID,
				Scope:         item.Scope,
				Args:          item.Args,
				ArgsTruncated: item.ArgsTruncated,
			}, false, true)
		}
		if offset+pageSize >= page.Total {
			break
		}
	}
	return escalated
}

// startReviewEscalation runs escalateOverdueReviews in the background
// whenever there is a queue: a rule's review_sla can set a deadline even when
// LELU_REVIEW_ESCALATE_AFTER is unset. It runs for the life of the process.
func (h *Handler) startReviewEscalation() {
	if h.queue == nil {
		return
	}
	after := h.escalateAfter
	// Checked often enough to keep the shortest review_sla (one minute).
	interval := 15 * time.Second
	if after > 0 && after/4 < interval {
		interval = after / 4
	}
	if interval < time.Second {
		interval = time.Second
	}
	if after > 0 {
		log.Printf("review escalation: reviews pending past their review_sla, or %s without one, raise review.escalated", after)
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), interval)
			h.escalateOverdueReviews(ctx, after)
			cancel()
		}
	}()
}
