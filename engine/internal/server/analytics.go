package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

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
