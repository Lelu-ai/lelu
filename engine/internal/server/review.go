package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/queue"
)

// ─── Human Approval Queue ─────────────────────────────────────────────────────

func (h *Handler) handleQueueList(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	// Pagination, and a real total. A fixed page of 50 with no cursor and no
	// count meant a reviewer could not tell "these are all of them" from
	// "these are the newest 50 of four thousand" — and an item pushed off the
	// page was invisible rather than merely on page two.
	limit := int64(50)
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	var offset int64
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			offset = n
		}
	}

	// An account-bound key sees only its own account's reviews. Every item's
	// TenantID was set from the verified principal at enqueue time, so it is
	// safe to filter on. The static admin credential and a reviewer key are
	// the operator's own and may open any item by ID, so they list the whole
	// queue, optionally narrowed with ?tenant_id=. A reviewer key carries no
	// account, so filtering it by UserID hid every tenant-tagged review from
	// the people who approve them (#409).
	principal, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, "unauthorized")
		return
	}
	var page queue.PendingPage
	var err error
	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	switch {
	case !principal.IsStaticAdminKey && principal.Class != ClassReviewer:
		page, err = h.queue.ListPendingPageForTenant(r.Context(), principal.UserID, limit, offset)
	case tenantID == "":
		page, err = h.queue.ListPendingPage(r.Context(), limit, offset)
	default:
		page, err = h.queue.ListPendingPageMatching(r.Context(), func(itemTenant string) bool {
			return sameTenant(itemTenant, tenantID)
		}, limit, offset)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  page.Items,
		"count":  len(page.Items),
		"total":  page.Total,
		"offset": page.Offset,
		"limit":  page.Limit,
	})
}

// queueItemForCaller loads a review item and checks that the caller's
// account owns it, writing the error response itself when either fails. An
// item belonging to another account is reported exactly like a missing one,
// so review IDs can't be probed across accounts.
func (h *Handler) queueItemForCaller(w http.ResponseWriter, r *http.Request, id string) (*queue.ReviewRequest, bool) {
	item, err := h.queue.Get(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return nil, false
	}
	principal, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("queue: item %q not found", id))
		return nil, false
	}
	if principal.Class == ClassAgent {
		if item.CredentialName != "" && principal.CredentialName != item.CredentialName {
			writeError(w, http.StatusNotFound, fmt.Sprintf("queue: item %q not found", id))
			return nil, false
		}
		// In non-strict mode, legacy reviews enqueued under API_KEY have no
		// CredentialName. Allowing access here preserves migration compatibility
		// while redeem still enforces the bound payload effectFingerprint.
		if item.CredentialName == "" && principal.CredentialName != "" && h.strictAuth {
			writeError(w, http.StatusNotFound, fmt.Sprintf("queue: item %q not found", id))
			return nil, false
		}
		return item, true
	}
	if principal.Class == ClassReviewer {
		return item, true
	}
	if !principalMayActAs(principal, item.TenantID) {
		writeError(w, http.StatusNotFound, fmt.Sprintf("queue: item %q not found", id))
		return nil, false
	}
	return item, true
}

func (h *Handler) handleQueueGet(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	item, ok := h.queueItemForCaller(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, item)
}

type resolveRequest struct {
	ResolvedBy string `json:"resolved_by"`
	Note       string `json:"note"`
	// Scope and TTLSeconds apply to approve only: "once" (default) approves
	// this call; "same_call" or "action" also create a standing grant for
	// TTLSeconds. See approvals.go.
	Scope      string `json:"scope,omitempty"`
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
}

func (h *Handler) handleQueueApprove(w http.ResponseWriter, r *http.Request) {
	h.handleQueueResolve(w, r, true)
}

func (h *Handler) handleQueueDeny(w http.ResponseWriter, r *http.Request) {
	h.handleQueueResolve(w, r, false)
}

// handleQueueResolve records a human decision on a flagged action.
//
// Reviewer identity comes from a reviewer credential when one is configured
// (LELU_REVIEWER_KEYS), and the request body's resolved_by is ignored in that
// mode. That is the only mode in which the pause-approve-resume guarantee
// actually holds, because it is the only one where the resolver is provably
// not the agent under review: the flagged agent holds an ordinary API key,
// the same credential this endpoint otherwise accepts.
//
// Without reviewer credentials the endpoint stays usable but is not a
// security control, and it now says so rather than implying otherwise:
// resolved_by is mandatory and non-empty, so an item can never be resolved
// with no attribution at all, and the response carries reviewer_authenticated
// so a consumer can tell an authenticated decision from a claimed one.
func (h *Handler) handleQueueResolve(w http.ResponseWriter, r *http.Request, approve bool) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	id := r.PathValue("id")
	var req resolveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	item, ok := h.queueItemForCaller(w, r, id)
	if !ok {
		return
	}

	var resolvedBy string
	reviewerAuthenticated := false

	if principal, ok := principalFromContext(r.Context()); ok && principal.Class == ClassReviewer {
		resolvedBy = principal.CredentialName
		reviewerAuthenticated = true
	} else if h.hasReviewerCredentials() {
		name, ok := h.reviewerFromRequest(r)
		if !ok {
			writeError(w, http.StatusForbidden,
				"a valid reviewer credential ("+reviewerHeader+" or Bearer token) is required to resolve a human_review item")
			return
		}
		// Identity from the credential, never from the body. The body value
		// is not merely untrusted here — accepting it at all would reopen the
		// gap the credential exists to close.
		resolvedBy = name
		reviewerAuthenticated = true
	} else {
		// No approval works without reviewer credentials, so say that before
		// asking for a resolved_by that would not help.
		if approve {
			if msg, code := checkApproval(item, req, false); code != 0 {
				writeError(w, code, msg)
				return
			}
		}
		resolvedBy = strings.TrimSpace(req.ResolvedBy)
		// Required. The guard this replaces was `resolved_by != "" && ==
		// actor`, so omitting the field skipped the check entirely: the
		// easiest possible request body was the one that both defeated the
		// self-approval check and left the item recorded as resolved by
		// nobody.
		if resolvedBy == "" {
			writeError(w, http.StatusBadRequest,
				"resolved_by is required and must name the human resolving this item")
			return
		}
		// Closes the literal case only — an actor resolving under its own
		// name. Any other string still passes, with the same key. That is
		// inherent to self-asserted identity and is why the reviewer
		// credential above exists.
		if resolvedBy == item.Actor {
			writeError(w, http.StatusForbidden, "an actor cannot resolve its own human_review item")
			return
		}
	}

	status, out := h.resolveReview(r.Context(), item, id, approve, req, resolvedBy, reviewerAuthenticated)
	writeJSON(w, status, out)
}

// reviewAuditResource is the resource of an audit event about a reviewer's
// decision: which review, which call, and the fingerprint of exactly what was
// decided on, plus extra.
func reviewAuditResource(item *queue.ReviewRequest, id string, extra map[string]string) map[string]string {
	res := map[string]string{
		"review_id":       id,
		"reviewed_actor":  item.Actor,
		"reviewed_action": item.Action,
	}
	if item.PayloadFingerprint != "" {
		res["payload_fingerprint"] = item.PayloadFingerprint
	}
	maps.Copy(res, extra)
	return res
}

// resolveReview applies an approval or denial by resolvedBy to item and
// records it: audit log, calibration, reputation, MCP pin registry, metrics
// and any standing grant. It returns the HTTP status and JSON body for the
// result. The caller has established who is resolving and whether that is
// an authenticated reviewer; the API (handleQueueResolve) and the Slack
// buttons (slack_interactions.go) both resolve through here.
func (h *Handler) resolveReview(ctx context.Context, item *queue.ReviewRequest, id string, approve bool, req resolveRequest, resolvedBy string, reviewerAuthenticated bool) (int, map[string]any) {
	// Captured before resolving so the calibrate stage can train on this real
	// reviewer outcome (approved ⇒ the action was safe).
	rawConfidence := item.ConfidenceScore

	var err error
	var vote queue.VoteResult
	if approve {
		if msg, code := checkApproval(item, req, reviewerAuthenticated); code != 0 {
			return code, errorBody(msg)
		}
		// Approving a tool-definition review also accepts the definition. If
		// that would be refused, don't record an approval the agent could
		// redeem: the item stays pending and can still be denied.
		if h.mcpTools != nil {
			principal, _ := principalFromContext(ctx)
			if cerr := h.mcpTools.CheckAcceptByReviewID(item.TenantID, principal.IsStaticAdminKey, id); cerr != nil {
				return http.StatusConflict, errorBody(fmt.Sprintf("not approved: the MCP tool definition under review can't be accepted: %v", cerr))
			}
		}
		vote, err = h.queue.ApproveVote(ctx, id, resolvedBy, req.Note)
	} else {
		err = h.queue.Deny(ctx, id, resolvedBy, req.Note)
	}
	if err != nil {
		if errors.Is(err, queue.ErrDuplicateApprover) {
			return http.StatusConflict, errorBody("you have already approved this item; it needs approvals from other reviewers")
		}
		// A resolution that lost the race must not report success. Reporting
		// {"success":true} to a reviewer whose denial was overwritten by a
		// concurrent approval is the specific failure this distinguishes.
		if errors.Is(err, queue.ErrAlreadyResolved) {
			current, cerr := h.queue.Get(ctx, id)
			status := ""
			if cerr == nil {
				status = string(current.Status)
			}
			return http.StatusConflict, map[string]any{
				"success":        false,
				"error":          "this item was already resolved; your decision was not applied",
				"current_status": status,
			}
		}
		return http.StatusBadRequest, errorBody(err.Error())
	}

	// A quorum vote that doesn't complete the quorum leaves the item pending:
	// record the vote and stop. Nothing below may run until the item is
	// actually resolved.
	if approve && !vote.Approved {
		h.audit.LogEngineDecision(ctx, item.TenantID, "reviewer:"+resolvedBy, "review:approve-vote",
			reviewAuditResource(item, id, map[string]string{
				"approvals":          strconv.Itoa(vote.Count),
				"approvals_required": strconv.Itoa(vote.Required),
			}),
			true, fmt.Sprintf("human_review %s: approval %d of %d by %s: %s", id, vote.Count, vote.Required, resolvedBy, req.Note), rawConfidence, 0, req.Note)
		return http.StatusOK, map[string]any{
			"success":                true,
			"status":                 string(queue.StatusPending),
			"approvals":              vote.Count,
			"approvals_required":     vote.Required,
			"resolved_by":            resolvedBy,
			"reviewer_authenticated": reviewerAuthenticated,
		}
	}

	h.confCalibrator.RecordReview(rawConfidence, approve)
	recordReviewDecision(item, approve, reviewerAuthenticated, resolvedBy, time.Now())

	// The resolution is a decision in its own right and goes in the signed
	// audit log, naming the resolver. Previously only the later redeem was
	// logged, attributed to the agent, so nothing in the trail said who
	// approved — or that the approver and the agent were the same key.
	verb, past := "deny", "denied"
	if approve {
		verb, past = "approve", "approved"
	}
	h.audit.LogEngineDecision(ctx, item.TenantID, "reviewer:"+resolvedBy, "review:"+verb,
		reviewAuditResource(item, id, map[string]string{
			"reviewer_authenticated": strconv.FormatBool(reviewerAuthenticated),
		}),
		approve, fmt.Sprintf("human_review %s %s by %s: %s", id, past, resolvedBy, req.Note), rawConfidence, 0, req.Note)

	// The verdict is the outcome signal for the agent's reputation (#74), but
	// only an authenticated reviewer's: a self-asserted resolved_by would let
	// an agent approve its own items under another name and raise its own
	// score. The calibrator above still takes claimed verdicts.
	if item.ReputationActor != "" && reviewerAuthenticated && h.reputationMgr != nil {
		if err := h.reputationMgr.RecordDecision(ctx, item.ReputationActor, "autonomous", rawConfidence, approve, "review:"+verb); err != nil {
			log.Printf("failed to record review verdict for reputation: %v", err)
		}
	}

	// Closes the PagerDuty incident the review opened; other formats skip it.
	h.notifyIncident(ctx, incident.Event{
		Type:     incident.EventReviewResolved,
		Severity: "info",
		TenantID: item.TenantID,
		Actor:    item.Actor,
		Action:   item.Action,
		ReviewID: id,
		Decision: past,
	}, false, false)

	// If this review item was raised for an MCP tool definition drift or
	// server typosquat, propagate the human resolution to the pin registry.
	var mcpToolErr error
	if h.mcpTools != nil {
		principal, _ := principalFromContext(ctx)
		if approve {
			if acc, found, aerr := h.mcpTools.AcceptByReviewID(ctx, item.TenantID, principal.IsStaticAdminKey, id, resolvedBy); aerr != nil {
				log.Printf("mcp tool accept on review %s failed: %v", id, aerr)
				mcpToolErr = aerr
			} else if found {
				h.logMCPToolAccepted(acc, id, reviewerAuthenticated)
			}
		} else {
			if _, rerr := h.mcpTools.RejectByReviewID(ctx, item.TenantID, principal.IsStaticAdminKey, id); rerr != nil {
				log.Printf("mcp tool reject on review %s failed: %v", id, rerr)
				mcpToolErr = rerr
			}
		}
	}

	resp := map[string]any{
		"success":                true,
		"resolved_by":            resolvedBy,
		"reviewer_authenticated": reviewerAuthenticated,
	}
	// The decision stands, but the tool's pin didn't follow it, so its calls
	// stay held for review. Say so rather than reporting a clean success.
	if mcpToolErr != nil {
		resp["mcp_tool_error"] = mcpToolErr.Error()
	}
	if approve {
		resp["approvals"] = vote.Count
		resp["approvals_required"] = vote.Required
		// The approval stands even if the grant can't be stored; say so
		// rather than failing a decision that has already been recorded.
		if grant, gerr := h.createGrantFromApproval(ctx, item, req, resolvedBy); gerr != nil {
			log.Printf("standing grant for review %s failed: %v", id, gerr)
			resp["grant_error"] = gerr.Error()
		} else if grant != nil {
			resp["grant"] = grant
		}
	}
	return http.StatusOK, resp
}

// handleQueueRedeem re-checks an approval against the payload actually about
// to be executed.
//
// Without this step, a human approval binds to a review ID and nothing more:
// the agent gets one payload approved, and can then execute a different one
// under the same ID, because no later stage ever compares the two. The gap
// isn't that the approval is forgeable — it's that it was never bound to
// anything specific in the first place. Redemption closes it by recomputing
// the effect fingerprint from the payload presented here and requiring it to
// match what was fingerprinted at enqueue time.
//
// Deliberately a separate call rather than folding this into
// /v1/agent/authorize: an authorize request asks "may I?", a redemption
// asserts "I am about to". Those are different questions, and answering the
// second one requires the caller to commit to a specific payload.
func (h *Handler) handleQueueRedeem(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	id := r.PathValue("id")

	var req agentAuthorizeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if audit.IsReservedAction(req.Action) {
		writeError(w, http.StatusBadRequest, reservedActionError(req.Action))
		return
	}

	// Another account could otherwise spend this approval: the payload it
	// needs to match is readable from the item, and a redemption consumes
	// the approval the owning agent was waiting for.
	item, ok := h.queueItemForCaller(w, r, id)
	if !ok {
		return
	}
	// The fingerprint taken at enqueue covered tenant_id after authorize had
	// replaced it with the verified account, so the same must happen here or
	// an account-bound agent's redemption never matches its own approval.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	res, err := h.queue.Redeem(r.Context(), id, effectFingerprint(req), queue.DefaultApprovalTTL)
	if err != nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("review %q not found", id))
		return
	}

	if res.PayloadMismatch {
		if fields := redeemMismatch(item, req); len(fields) > 0 {
			res.Reason += " (different: " + strings.Join(fields, ", ") + ")"
		}
	}

	traceID := audit.NewTraceID()
	decision := "denied"
	if res.Allowed {
		decision = "allowed"
		grantUserID := item.ActingFor
		if grantUserID == "" {
			grantUserID = item.TenantID
		}
		var mcpServer string
		if ref := mcpToolRef(req); ref != nil {
			mcpServer = ref.Server
		}
		h.recordInjectGrant(traceID, grantUserID, req.Actor, mcpServer)
	}
	// A redemption is a decision about whether an effect may happen, so it
	// belongs in the audit log exactly like an authorize decision does — a
	// refused redemption is the interesting record, and it would otherwise
	// leave no trace at all. The action is the caller's, so this stays a
	// caller event; evidence bundles recognise it by its reason.
	h.audit.Log(audit.Event{
		TenantID:  item.TenantID,
		TraceID:   traceID,
		Actor:     req.Actor,
		Action:    req.Action,
		Resource:  req.Resource,
		Args:      req.Args,
		Decision:  decision,
		Reason:    "redeem review " + id + ": " + res.Reason,
		Timestamp: time.Now().UTC(),
	})

	status := http.StatusOK
	if !res.Allowed {
		status = http.StatusForbidden
	}
	writeJSON(w, status, map[string]any{
		"allowed":   res.Allowed,
		"reason":    res.Reason,
		"review_id": id,
		"trace_id":  traceID,
	})
}

// redeemMismatch names the fields in which req differs from the request
// approved in item, never their values. The caller can read the item itself
// (GET /v1/queue/{id}), so the names tell it nothing new.
func redeemMismatch(item *queue.ReviewRequest, req agentAuthorizeRequest) []string {
	var fields []string
	add := func(name string, differs bool) {
		if differs {
			fields = append(fields, name)
		}
	}
	tool := mcpToolRef(req)
	add("actor", item.Actor != req.Actor)
	add("tenant_id", item.TenantID != req.TenantID)
	add("action", item.Action != req.Action)
	add("resource", !maps.Equal(item.Resource, req.Resource))
	add("acting_for", item.ActingFor != req.ActingFor)
	add("scope", item.Scope != req.Scope)
	add("mcp_tool", (item.MCPTool == nil) != (tool == nil) || (tool != nil && *item.MCPTool != *tool))

	// The stored args can be truncated, redacted or cleared, so they are
	// compared through the fingerprint: the approved request with these args.
	// It tells a missing resource from an empty one, which the item does not.
	argsMatch := false
	for _, resource := range []map[string]string{item.Resource, nil, {}} {
		if len(resource) == len(item.Resource) &&
			effectFingerprintOf(item.Actor, item.TenantID, item.Action, resource, req.Args, item.ActingFor, item.Scope, item.MCPTool) == item.PayloadFingerprint {
			argsMatch = true
		}
	}
	add("args", !argsMatch)
	return fields
}

// handleQueueWait long-polls until the item is resolved or the timeout elapses.
// Query param: timeout_ms (default 30000, max 60000).
// Returns 200 when approved/denied, 408 when still pending after timeout.
func (h *Handler) handleQueueWait(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	id := r.PathValue("id")

	timeoutMs := 30_000
	if q := r.URL.Query().Get("timeout_ms"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			if v > 60_000 {
				v = 60_000
			}
			timeoutMs = v
		}
	}

	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	// The server-wide WriteTimeout (10 s) would cut a long poll off with no
	// response. Extend the write deadline for this request only. This needs
	// every ResponseWriter wrapper between the server and here to implement
	// Unwrap; if one doesn't, the call fails and the wait is cut off at 10 s,
	// so say so in the log rather than failing silently.
	if err := http.NewResponseController(w).SetWriteDeadline(deadline.Add(5 * time.Second)); err != nil {
		log.Printf("queue wait %s: could not extend write deadline, response may be cut off by the server WriteTimeout: %v", id, err)
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	// Without this, a timeout between two ticks was answered up to 500 ms late.
	timeout := time.NewTimer(time.Until(deadline))
	defer timeout.Stop()

	for {
		item, ok := h.queueItemForCaller(w, r, id)
		if !ok {
			return
		}
		if item.Status != queue.StatusPending {
			writeJSON(w, http.StatusOK, item)
			return
		}
		if !time.Now().Before(deadline) {
			writeJSON(w, http.StatusRequestTimeout, item)
			return
		}
		select {
		case <-ticker.C:
		case <-timeout.C:
		case <-r.Context().Done():
			return
		}
	}
}

func errorBody(msg string) map[string]any { return map[string]any{"error": msg} }
