package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/nhi"
	"github.com/lelu-ai/lelu/engine/internal/queue"
)

// incidentPayload says which parts of an incident event are a caller's
// payload, so incident webhooks follow the audit log's payload mode
// (LELU_AUDIT_PAYLOAD_MODE): an operator who keeps payloads out of the audit
// log should not find them in Slack or PagerDuty instead.
type incidentPayload struct {
	// Args are the call's arguments. Never sent; used to find argument
	// values echoed in the reason.
	Args map[string]any
	// Engine marks a Resource the engine built (review IDs, MCP pin
	// hashes) rather than copied from the request.
	Engine bool
	// Text lists substrings of the reason that came from a caller or tool.
	Text []string
}

// notifyIncident sends an incident whose Resource, if any, is the caller's
// request resource, or (for mcp.* events) the engine's MCP pin record.
func (h *Handler) notifyIncident(ctx context.Context, evt incident.Event, allowed, requiresReview bool) {
	h.notifyIncidentWith(ctx, incidentPayload{Engine: strings.HasPrefix(evt.Type, "mcp.")}, evt, allowed, requiresReview)
}

// notifyIncidentArgs is notifyIncident for an event about a call with args.
func (h *Handler) notifyIncidentArgs(ctx context.Context, args map[string]any, evt incident.Event, allowed, requiresReview bool) {
	h.notifyIncidentWith(ctx, incidentPayload{Args: args}, evt, allowed, requiresReview)
}

func (h *Handler) notifyIncidentWith(_ context.Context, p incidentPayload, evt incident.Event, allowed, requiresReview bool) {
	if h.mode == EnforcementModeShadow {
		return
	}
	if h.incident == nil || !h.incident.Enabled() {
		return
	}
	if allowed && !requiresReview {
		return
	}
	if h.audit != nil {
		scrubbed := h.audit.PayloadPolicy().Apply(audit.Event{
			Actor:          evt.Actor,
			Action:         evt.Action,
			Resource:       evt.Resource,
			Reason:         evt.Reason,
			Args:           p.Args,
			EngineResource: p.Engine,
			PayloadText:    p.Text,
		})
		evt.Resource, evt.Reason = scrubbed.Resource, scrubbed.Reason
	}
	h.reviewArgsForIncident(&evt)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := h.incident.Notify(ctx, evt); err != nil {
			log.Printf("incident webhook notify failed: %v", err)
		}
	}()
}

// reviewArgsForIncident prepares the args of a review event for a chat or
// webhook message. A reviewer has to see what they approve, so args are
// sent, but the message leaves the engine for a third-party service, so they
// follow the audit payload mode: as stored on the review item in full mode
// (capped at queue.MaxReviewArgsBytes), redacted the same way as the item's
// copy in redact mode, and withheld in hash mode, where the message points at
// the review item instead (which an authorised reviewer can open).
func (h *Handler) reviewArgsForIncident(evt *incident.Event) {
	if evt.Args == nil {
		return
	}
	mode := audit.PayloadModeFull
	var pol audit.PayloadPolicy
	if h.audit != nil {
		pol = h.audit.PayloadPolicy()
		mode = pol.Mode()
	}
	switch mode {
	case audit.PayloadModeHash:
		evt.Args = nil
		evt.ArgsTruncated = false
		evt.ArgsNote = "Arguments withheld from this message (LELU_AUDIT_PAYLOAD_MODE=hash). Open the review item to see them before deciding: GET /v1/queue/" + evt.ReviewID
		return
	case audit.PayloadModeRedact:
		evt.Args, _ = pol.RedactArgs(evt.Args)
	case audit.PayloadModeFull:
	}
	var cut bool
	evt.Args, cut = queue.PreviewArgs(evt.Args, queue.MaxReviewArgsBytes)
	evt.ArgsTruncated = evt.ArgsTruncated || cut
}

// reviewIncidentFields fills in the review fields of an incident event for
// a call that went to review, so the alert shows what an approval binds.
func reviewIncidentFields(evt *incident.Event, req agentAuthorizeRequest, reviewID string) {
	if reviewID == "" {
		return
	}
	evt.ReviewID = reviewID
	evt.Scope = req.Scope
	evt.Args = req.Args
}

func eventTypeFrom(allowed, requiresReview bool) string {
	if requiresReview {
		return "authorization.review_required"
	}
	if !allowed {
		return "authorization.denied"
	}
	return "authorization.allowed"
}

func severityFrom(allowed, requiresReview bool) string {
	if !allowed {
		return "high"
	}
	if requiresReview {
		return "medium"
	}
	return "low"
}

// ─── Phase 2: Behavioral Analytics API Handlers ─────────────────────────────

// handleGetReputation returns reputation information for a specific agent
func (h *Handler) handleGetReputation(w http.ResponseWriter, r *http.Request) {
	if h.reputationMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	agentID := r.PathValue("agentID")
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent ID required")
		return
	}

	reputation, err := h.reputationMgr.GetReputation(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get reputation: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, reputation)
}

// handleListReputations returns reputation information for all agents
func (h *Handler) handleListReputations(w http.ResponseWriter, r *http.Request) {
	if h.reputationMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	// Parse query parameters
	limitStr := r.URL.Query().Get("limit")
	limit := 50 // default
	if limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	sortBy := r.URL.Query().Get("sort")
	switch sortBy {
	case "top":
		agents, err := h.reputationMgr.GetTopAgents(r.Context(), limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get top agents: %v", err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"agents": agents,
			"total":  len(agents),
			"sort":   "top",
		})
	case "problematic":
		threshold := 0.4 // default threshold
		if thresholdStr := r.URL.Query().Get("threshold"); thresholdStr != "" {
			if parsed, err := strconv.ParseFloat(thresholdStr, 64); err == nil {
				threshold = parsed
			}
		}
		agents, err := h.reputationMgr.GetProblematicAgents(r.Context(), threshold)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get problematic agents: %v", err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"agents":    agents,
			"total":     len(agents),
			"sort":      "problematic",
			"threshold": threshold,
		})
	default:
		writeError(w, http.StatusBadRequest, "sort parameter must be 'top' or 'problematic'")
	}
}

// handleGetAnomalies returns recent anomalies for a specific agent
func (h *Handler) handleGetAnomalies(w http.ResponseWriter, r *http.Request) {
	if h.anomalyDetector == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	agentID := r.PathValue("agentID")
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent ID required")
		return
	}

	// Parse time window
	sinceStr := r.URL.Query().Get("since")
	since := time.Now().Add(-24 * time.Hour) // default: last 24 hours
	if sinceStr != "" {
		if parsed, err := time.Parse(time.RFC3339, sinceStr); err == nil {
			since = parsed
		}
	}

	anomalies, err := h.anomalyDetector.GetRecentAnomalies(r.Context(), agentID, since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get anomalies: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"agent_id":  agentID,
		"anomalies": anomalies,
		"total":     len(anomalies),
		"since":     since,
	})
}

// handleGetBaseline returns behavioral baseline information for a specific agent
func (h *Handler) handleGetBaseline(w http.ResponseWriter, r *http.Request) {
	if h.baselineMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	agentID := r.PathValue("agentID")
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent ID required")
		return
	}

	// Get baseline health assessment
	health, err := h.baselineMgr.AssessBaselineHealth(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to assess baseline health: %v", err))
		return
	}

	// Get drift analysis
	drift, err := h.baselineMgr.DetectDrift(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to detect drift: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"agent_id": agentID,
		"health":   health,
		"drift":    drift,
	})
}

// handleRefreshBaseline triggers a baseline refresh for a specific agent
func (h *Handler) handleRefreshBaseline(w http.ResponseWriter, r *http.Request) {
	if h.baselineMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	agentID := r.PathValue("agentID")
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent ID required")
		return
	}

	err := h.baselineMgr.RefreshBaseline(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to refresh baseline: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"agent_id": agentID,
		"status":   "baseline refreshed successfully",
	})
}

// handleGetAlerts returns active alerts
func (h *Handler) handleGetAlerts(w http.ResponseWriter, r *http.Request) {
	if h.alertMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	agentID := r.URL.Query().Get("agent_id")

	alerts, err := h.alertMgr.GetActiveAlerts(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get alerts: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"alerts": alerts,
		"total":  len(alerts),
	})
}

// handleAcknowledgeAlert acknowledges an alert
func (h *Handler) handleAcknowledgeAlert(w http.ResponseWriter, r *http.Request) {
	if h.alertMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	alertID := r.PathValue("alertID")
	if alertID == "" {
		writeError(w, http.StatusBadRequest, "alert ID required")
		return
	}

	var req struct {
		AcknowledgedBy string `json:"acknowledged_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.AcknowledgedBy == "" {
		writeError(w, http.StatusBadRequest, "acknowledged_by required")
		return
	}

	err := h.alertMgr.AcknowledgeAlert(r.Context(), alertID, req.AcknowledgedBy)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to acknowledge alert: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"alert_id": alertID,
		"status":   "acknowledged",
	})
}

// handleResolveAlert resolves an alert
func (h *Handler) handleResolveAlert(w http.ResponseWriter, r *http.Request) {
	if h.alertMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	alertID := r.PathValue("alertID")
	if alertID == "" {
		writeError(w, http.StatusBadRequest, "alert ID required")
		return
	}

	err := h.alertMgr.ResolveAlert(r.Context(), alertID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to resolve alert: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"alert_id": alertID,
		"status":   "resolved",
	})
}

// ─── NHI Discovery + ISPM ────────────────────────────────────────────────────

func (h *Handler) handleNHIList(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	entries, err := h.nhiInventory.List(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("list NHIs: %v", err))
		return
	}
	if entries == nil {
		entries = []*nhi.NHIEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nhis":  entries,
		"count": len(entries),
	})
}

func (h *Handler) handleNHIGet(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	id := r.PathValue("id")
	entry, err := h.nhiInventory.Get(r.Context(), id)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("NHI %q not found", id))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (h *Handler) handleNHITopRisks(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	limit := 10
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 100 {
			limit = v
		}
	}
	entries, err := h.nhiInventory.TopRisks(r.Context(), tenantID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("top risks: %v", err))
		return
	}
	if entries == nil {
		entries = []*nhi.NHIEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"top_risks": entries,
		"count":     len(entries),
	})
}

func (h *Handler) handleNHIScan(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	result, err := h.nhiInventory.Scan(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("scan: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) handleNHIStats(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	stats, err := h.nhiInventory.Stats(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("stats: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, stats)
}
