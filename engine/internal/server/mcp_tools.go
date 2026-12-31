package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel/trace"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/injection"
	"github.com/lelu-ai/lelu/engine/internal/mcptools"
	"github.com/lelu-ai/lelu/engine/internal/observability"
	"github.com/lelu-ai/lelu/engine/internal/queue"
)

var mcpToolEventsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "lelu_mcp_tool_events_total",
	Help: "Total MCP tool definition checks by status, decision, and severity",
}, []string{"status", "decision", "severity"})

// SetMCPToolRegistry replaces the handler's MCP tool-pinning registry.
func (h *Handler) SetMCPToolRegistry(reg *mcptools.Registry) {
	h.mcpTools = reg
	if h.nhiInventory != nil {
		if reg != nil {
			h.nhiInventory.SetToolProvider(mcpToolNamesAdapter{reg: reg})
		} else {
			h.nhiInventory.SetToolProvider(nil)
		}
	}
}

// ─── Pipeline integration for /v1/agent/authorize ────────────────────────────

// evaluateMCPToolForAuthorize runs MCP tool definition pinning, description
// injection scanning, and server typosquatting checks when an authorize request
// carries mcp_tool metadata.
//
// It returns handled=true when it has already written a response (invalid tool
// metadata, or a prompt-injection denial) and the caller must stop. Otherwise
// it returns the CheckResult so evaluateAgentDecision can merge drift/typosquat
// and annotation constraints using most-restrictive-wins semantics.
func (h *Handler) evaluateMCPToolForAuthorize(
	ctx context.Context,
	w http.ResponseWriter,
	req agentAuthorizeRequest,
	span trace.Span,
	start time.Time,
) (*mcptools.CheckResult, bool) {
	if req.MCPTool == nil || h.mcpTools == nil {
		return nil, false
	}

	res, err := h.mcpTools.Check(ctx, req.TenantID, *req.MCPTool)
	if err != nil {
		if errors.Is(err, mcptools.ErrInvalidTool) {
			writeError(w, http.StatusBadRequest, err.Error())
			return nil, true
		}
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("mcp tool check: %v", err))
		return nil, true
	}

	mcpToolEventsTotal.WithLabelValues(string(res.Status), string(res.Decision), string(res.Severity)).Inc()

	switch res.Status {
	case mcptools.StatusPoisoned:
		traceID := audit.NewTraceID()
		auditRes := mcpAuditResource(res)
		h.audit.Log(audit.Event{
			TenantID:       req.TenantID,
			TraceID:        traceID,
			Actor:          req.Actor,
			Action:         "mcp:tool:poisoning_detected",
			Resource:       auditRes,
			EngineResource: true,
			Decision:       "denied",
			Reason:         res.Reason,
			LatencyMS:      ms(start),
			ShadowMode:     h.mode == EnforcementModeShadow,
		})
		injectionAttemptsTotal.Inc()
		observability.RecordAgentRequest(req.Actor, observability.AgentTypeAutonomous, req.Action, "mcp_tool_poisoned")

		h.notifyIncident(ctx, incident.Event{
			Type:     "mcp.tool.poisoning_detected",
			Severity: string(mcptools.SeverityCritical),
			TenantID: req.TenantID,
			Actor:    req.Actor,
			Action:   req.Action,
			TraceID:  traceID,
			Reason:   res.Reason,
			Decision: "denied",
			Resource: auditRes,
		}, false, false)

		if h.agentTracer != nil && span != nil {
			h.agentTracer.RecordDecision(span, false, false, 0, 1.0, "mcp_tool_poisoned")
		}

		writeJSON(w, http.StatusOK, h.applyShadowMode(agentAuthorizeResponse{
			Allowed:          false,
			Reason:           res.Reason,
			TraceID:          traceID,
			MCPToolHash:      res.ToolHash,
			MCPPinStatus:     string(res.Status),
			MCPChangedFields: res.ChangedFields,
			MCPDriftSeverity: string(res.Severity),
		}))
		return &res, true

	case mcptools.StatusFirstSightPinned:
		h.audit.Log(audit.Event{
			TenantID:       req.TenantID,
			Actor:          req.Actor,
			Action:         "mcp:tool:pinned",
			Resource:       mcpAuditResource(res),
			EngineResource: true,
			Decision:       "allowed",
			Reason:         res.Reason,
		})

	case mcptools.StatusDriftPending:
		auditRes := mcpAuditResource(res)
		h.audit.Log(audit.Event{
			TenantID:       req.TenantID,
			Actor:          req.Actor,
			Action:         "mcp:tool:drift_detected",
			Resource:       auditRes,
			EngineResource: true,
			Decision:       "human_review",
			Reason:         res.Reason,
			ShadowMode:     h.mode == EnforcementModeShadow,
		})
		h.notifyIncident(ctx, incident.Event{
			Type:                "mcp.tool.drift_detected",
			Severity:            string(res.Severity),
			TenantID:            req.TenantID,
			Actor:               req.Actor,
			Action:              req.Action,
			TraceID:             audit.NewTraceID(),
			Reason:              res.Reason,
			Decision:            "human_review",
			RequiresHumanReview: true,
			Resource:            auditRes,
		}, false, true)

	case mcptools.StatusTyposquatPending:
		auditRes := mcpAuditResource(res)
		h.audit.Log(audit.Event{
			TenantID:       req.TenantID,
			Actor:          req.Actor,
			Action:         "mcp:server:typosquat",
			Resource:       auditRes,
			EngineResource: true,
			Decision:       "human_review",
			Reason:         res.Reason,
			ShadowMode:     h.mode == EnforcementModeShadow,
		})
		h.notifyIncident(ctx, incident.Event{
			Type:                "mcp.server.typosquat",
			Severity:            string(mcptools.SeverityHigh),
			TenantID:            req.TenantID,
			Actor:               req.Actor,
			Action:              req.Action,
			TraceID:             audit.NewTraceID(),
			Reason:              res.Reason,
			Decision:            "human_review",
			RequiresHumanReview: true,
			Resource:            auditRes,
		}, false, true)

	case mcptools.StatusPinned:
		// Matched pinned definition — no extra drift audit event needed.
	}

	return &res, false
}

// mcpOutcome maps an MCP CheckResult (drift, typosquat, or destructive
// annotation escalation) into the server's decisionOutcome lattice. It can
// never relax a decision; clean pins map to outcomeAllow (neutral element of
// moreRestrictive).
func mcpOutcome(res *mcptools.CheckResult) (decisionOutcome, string) {
	if res == nil {
		return outcomeAllow, ""
	}
	switch res.Decision {
	case mcptools.DecisionDenied:
		return outcomeDeny, res.Reason
	case mcptools.DecisionHumanReview:
		return outcomeReview, res.Reason
	case mcptools.DecisionReadOnly:
		return outcomeReadOnly, res.Reason
	case mcptools.DecisionAllowed:
		return outcomeAllow, ""
	default:
		return outcomeDeny, res.Reason
	}
}

// attachMCPFields copies MCP tool pinning/drift metadata onto an authorize response.
func attachMCPFields(resp *agentAuthorizeResponse, res *mcptools.CheckResult) {
	if res == nil {
		return
	}
	resp.MCPToolHash = res.ToolHash
	resp.MCPPinStatus = string(res.Status)
	if len(res.ChangedFields) > 0 {
		resp.MCPChangedFields = append([]string(nil), res.ChangedFields...)
	}
	if res.Severity != "" {
		resp.MCPDriftSeverity = string(res.Severity)
	}
	if res.Typosquat != nil && res.Typosquat.Flagged {
		resp.MCPTyposquatMatch = res.Typosquat.MatchedTrustedServer
	}
}

func mcpNeedsPendingReviewBinding(res *mcptools.CheckResult) bool {
	if res == nil {
		return false
	}
	return res.Status == mcptools.StatusDriftPending || res.Status == mcptools.StatusTyposquatPending
}

func mcpAuditResource(res mcptools.CheckResult) map[string]string {
	m := map[string]string{
		"mcp_server": res.Server,
		"mcp_tool":   res.ToolName,
		"new_hash":   res.ToolHash,
		"pin_status": string(res.Status),
	}
	if res.PreviousHash != "" {
		m["old_hash"] = res.PreviousHash
	}
	if len(res.ChangedFields) > 0 {
		m["changed_fields"] = strings.Join(res.ChangedFields, ",")
	}
	if res.Severity != "" {
		m["severity"] = string(res.Severity)
	}
	if res.AnnotationLoosened {
		m["annotation_loosened"] = "true"
		if len(res.LoosenedAnnotations) > 0 {
			m["loosened_annotations"] = strings.Join(res.LoosenedAnnotations, ",")
		}
	}
	if res.Injection != nil && res.Injection.Detected {
		m["injection_source"] = res.Injection.Source
		m["injection_method"] = res.Injection.Method
		m["injection_pattern"] = res.Injection.Pattern
	}
	if res.Typosquat != nil && res.Typosquat.Flagged {
		m["matched_trusted_server"] = res.Typosquat.MatchedTrustedServer
		m["typosquat_reason"] = string(res.Typosquat.Reason)
		m["edit_distance"] = strconv.Itoa(res.Typosquat.EditDistance)
	}
	return m
}

func (h *Handler) logMCPToolAccepted(acc mcptools.AcceptResult, reviewID string, reviewerAuthenticated bool) {
	res := map[string]string{
		"mcp_server":             acc.Server,
		"mcp_tool":               acc.ToolName,
		"old_hash":               acc.OldHash,
		"new_hash":               acc.NewHash,
		"reviewer_authenticated": strconv.FormatBool(reviewerAuthenticated),
	}
	if len(acc.ChangedFields) > 0 {
		res["changed_fields"] = strings.Join(acc.ChangedFields, ",")
	}
	if acc.DriftSeverity != "" {
		res["severity"] = string(acc.DriftSeverity)
	}
	if acc.AnnotationLoosened {
		res["annotation_loosened"] = "true"
	}
	if reviewID != "" {
		res["review_id"] = reviewID
	}
	h.audit.Log(audit.Event{
		TenantID:       acc.TenantID,
		Actor:          "reviewer:" + acc.AcceptedBy,
		Action:         "mcp:tool:accepted",
		Resource:       res,
		EngineResource: true,
		Decision:       "allowed",
		Reason:         fmt.Sprintf("MCP tool %s/%s definition accepted by %s (%s -> %s)", acc.Server, acc.ToolName, acc.AcceptedBy, shortDigest(acc.OldHash), shortDigest(acc.NewHash)),
	})
}

// ─── HTTP API Handlers (/v1/mcp/tools/*, /v1/mcp/servers/*) ──────────────────

type mcpToolCheckRequest struct {
	TenantID string                   `json:"tenant_id,omitempty"`
	Actor    string                   `json:"actor,omitempty"`
	Tool     *mcptools.ToolDefinition `json:"tool,omitempty"`

	// Flat fields accepted when callers post a ToolDefinition directly at top level.
	Server       string         `json:"server,omitempty"`
	Name         string         `json:"name,omitempty"`
	Title        string         `json:"title,omitempty"`
	Description  string         `json:"description,omitempty"`
	InputSchema  map[string]any `json:"inputSchema,omitempty"`
	OutputSchema map[string]any `json:"outputSchema,omitempty"`
	Annotations  map[string]any `json:"annotations,omitempty"`
}

type mcpToolCheckResponse struct {
	Decision            mcptools.Decision         `json:"decision"`
	Allowed             bool                      `json:"allowed"`
	RequiresHumanReview bool                      `json:"requires_human_review"`
	Status              mcptools.PinStatus        `json:"status"`
	Server              string                    `json:"server"`
	ToolName            string                    `json:"tool_name"`
	ToolHash            string                    `json:"tool_hash"`
	PreviousHash        string                    `json:"previous_hash,omitempty"`
	ChangedFields       []string                  `json:"changed_fields,omitempty"`
	Severity            mcptools.Severity         `json:"severity,omitempty"`
	AnnotationLoosened  bool                      `json:"annotation_loosened,omitempty"`
	LoosenedAnnotations []string                  `json:"loosened_annotations,omitempty"`
	Reason              string                    `json:"reason"`
	ReviewID            string                    `json:"review_id,omitempty"`
	TraceID             string                    `json:"trace_id"`
	Injection           *injection.Result         `json:"injection,omitempty"`
	Typosquat           *mcptools.TyposquatResult `json:"typosquat,omitempty"`
}

type mcpToolsVisibleRequest struct {
	TenantID string   `json:"tenant_id,omitempty"`
	Actor    string   `json:"actor"`
	Server   string   `json:"server,omitempty"`
	Tools    []string `json:"tools"`
}

type mcpHiddenTool struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type mcpToolsVisibleResponse struct {
	Visible      []string        `json:"visible"`
	Hidden       []mcpHiddenTool `json:"hidden,omitempty"`
	PolicyDigest string          `json:"policy_digest,omitempty"`
}

func (h *Handler) handleMCPToolsVisible(w http.ResponseWriter, r *http.Request) {
	var req mcpToolsVisibleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}
	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = "mcp-client"
	}

	visible := make([]string, 0, len(req.Tools))
	var hidden []mcpHiddenTool
	var policyDigest string
	if h.eval != nil {
		policyDigest = h.eval.PolicyDigest()
	}

	for _, name := range req.Tools {
		if h.eval != nil {
			if denied, reason, pd := h.eval.IsAlwaysDenied(actor, name); denied {
				if pd != "" {
					policyDigest = pd
				}
				hidden = append(hidden, mcpHiddenTool{Name: name, Reason: reason})
				continue
			}
		}
		visible = append(visible, name)
	}

	if len(hidden) > 0 && h.audit != nil {
		hiddenNames := make([]string, len(hidden))
		for i, ht := range hidden {
			hiddenNames[i] = ht.Name
		}
		res := map[string]string{"hidden_tools": strings.Join(hiddenNames, ",")}
		if req.Server != "" {
			res["server"] = req.Server
		}
		h.audit.Log(audit.Event{
			TenantID:     req.TenantID,
			TraceID:      audit.NewTraceID(),
			Actor:        actor,
			Action:       "mcp:tools/list",
			Origin:       audit.OriginEngine,
			Resource:     res,
			Decision:     "filtered",
			Reason:       fmt.Sprintf("hid %d always-denied tool(s) from tools/list", len(hidden)),
			PolicyDigest: policyDigest,
		})
	}

	writeJSON(w, http.StatusOK, mcpToolsVisibleResponse{
		Visible:      visible,
		Hidden:       hidden,
		PolicyDigest: policyDigest,
	})
}

func (h *Handler) handleMCPToolCheck(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	if h.mcpTools == nil {
		writeError(w, http.StatusServiceUnavailable, "MCP tool registry not configured")
		return
	}

	var req mcpToolCheckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	var def mcptools.ToolDefinition
	if req.Tool != nil {
		def = *req.Tool
	} else {
		def = mcptools.ToolDefinition{
			Server:       req.Server,
			Name:         req.Name,
			Title:        req.Title,
			Description:  req.Description,
			InputSchema:  req.InputSchema,
			OutputSchema: req.OutputSchema,
			Annotations:  req.Annotations,
		}
	}

	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = "mcp-client"
	}

	res, err := h.mcpTools.Check(r.Context(), req.TenantID, def)
	if err != nil {
		if errors.Is(err, mcptools.ErrInvalidTool) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("mcp tool check: %v", err))
		return
	}

	mcpToolEventsTotal.WithLabelValues(string(res.Status), string(res.Decision), string(res.Severity)).Inc()
	traceID := audit.NewTraceID()
	auditRes := mcpAuditResource(res)

	var reviewID string
	if res.Decision == mcptools.DecisionHumanReview && h.queue != nil && h.mode != EnforcementModeShadow {
		id, qerr := h.queue.EnqueueRequest(r.Context(), queue.ReviewRequest{
			TenantID:    req.TenantID,
			Actor:       actor,
			Action:      "mcp:" + res.Server + "/" + res.ToolName,
			Resource:    auditRes,
			Reason:      res.Reason,
			PendingPool: pendingPool(r.Context(), req.TenantID, false),
			// A tool-definition review has no call args: what is approved
			// is this pinned definition, which the fingerprint binds.
			MCPTool: &queue.MCPToolRef{Server: res.Server, Name: res.ToolName, Hash: res.ToolHash},
			PayloadFingerprint: payloadHash(struct {
				TenantID string `json:"tenant_id"`
				Server   string `json:"server"`
				ToolName string `json:"tool_name"`
				ToolHash string `json:"tool_hash"`
			}{req.TenantID, res.Server, res.ToolName, res.ToolHash}),
		})
		if errors.Is(qerr, queue.ErrPendingLimit) {
			res.Decision = mcptools.DecisionDenied
			res.Reason = h.pendingLimitReason(qerr)
		} else if qerr != nil {
			log.Printf("mcp tool review enqueue error (%s/%s): %v", res.Server, res.ToolName, qerr)
		} else {
			reviewID = id
			if mcpNeedsPendingReviewBinding(&res) {
				if aerr := h.mcpTools.AttachReviewID(r.Context(), req.TenantID, res.Server, res.ToolName, res.ToolHash, id); aerr != nil {
					log.Printf("mcp tool attach review_id error (%s/%s): %v", res.Server, res.ToolName, aerr)
				}
			}
		}
	}

	var auditAction string
	switch res.Status {
	case mcptools.StatusPoisoned:
		auditAction = "mcp:tool:poisoning_detected"
		injectionAttemptsTotal.Inc()
		h.notifyIncident(r.Context(), incident.Event{
			Type:     "mcp.tool.poisoning_detected",
			Severity: string(mcptools.SeverityCritical),
			TenantID: req.TenantID,
			Actor:    actor,
			Action:   "mcp:" + res.Server + "/" + res.ToolName,
			TraceID:  traceID,
			Reason:   res.Reason,
			Decision: "denied",
			Resource: auditRes,
		}, false, false)
	case mcptools.StatusDriftPending:
		auditAction = "mcp:tool:drift_detected"
		h.notifyIncident(r.Context(), incident.Event{
			Type:                "mcp.tool.drift_detected",
			Severity:            string(res.Severity),
			TenantID:            req.TenantID,
			Actor:               actor,
			Action:              "mcp:" + res.Server + "/" + res.ToolName,
			TraceID:             traceID,
			Reason:              res.Reason,
			Decision:            "human_review",
			RequiresHumanReview: true,
			Resource:            auditRes,
			ReviewID:            reviewID,
		}, false, true)
	case mcptools.StatusTyposquatPending:
		auditAction = "mcp:server:typosquat"
		h.notifyIncident(r.Context(), incident.Event{
			Type:                "mcp.server.typosquat",
			Severity:            string(mcptools.SeverityHigh),
			TenantID:            req.TenantID,
			Actor:               actor,
			Action:              "mcp:" + res.Server + "/" + res.ToolName,
			TraceID:             traceID,
			Reason:              res.Reason,
			Decision:            "human_review",
			RequiresHumanReview: true,
			Resource:            auditRes,
			ReviewID:            reviewID,
		}, false, true)
	case mcptools.StatusFirstSightPinned:
		auditAction = "mcp:tool:pinned"
	case mcptools.StatusPinned:
		auditAction = "mcp:tool:verified"
	}

	h.audit.Log(audit.Event{
		TenantID:       req.TenantID,
		TraceID:        traceID,
		Actor:          actor,
		Action:         auditAction,
		Resource:       auditRes,
		EngineResource: true,
		Decision:       string(res.Decision),
		Reason:         res.Reason,
		LatencyMS:      ms(start),
		ReviewID:       reviewID,
	})

	writeJSON(w, http.StatusOK, mcpToolCheckResponse{
		Decision:            res.Decision,
		Allowed:             res.Decision == mcptools.DecisionAllowed,
		RequiresHumanReview: res.Decision == mcptools.DecisionHumanReview,
		Status:              res.Status,
		Server:              res.Server,
		ToolName:            res.ToolName,
		ToolHash:            res.ToolHash,
		PreviousHash:        res.PreviousHash,
		ChangedFields:       res.ChangedFields,
		Severity:            res.Severity,
		AnnotationLoosened:  res.AnnotationLoosened,
		LoosenedAnnotations: res.LoosenedAnnotations,
		Reason:              res.Reason,
		ReviewID:            reviewID,
		TraceID:             traceID,
		Injection:           res.Injection,
		Typosquat:           res.Typosquat,
	})
}

func (h *Handler) handleMCPToolList(w http.ResponseWriter, r *http.Request) {
	if h.mcpTools == nil {
		writeError(w, http.StatusServiceUnavailable, "MCP tool registry not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	allTenants := false
	principal, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, "unauthorized")
		return
	}
	if principal.IsStaticAdminKey {
		allTenants = tenantID == ""
	} else {
		tenantID = principal.UserID
	}

	pins := h.mcpTools.ListPins(tenantID, allTenants)
	writeJSON(w, http.StatusOK, map[string]any{
		"tools": pins,
		"count": len(pins),
	})
}

type mcpToolAcceptRequest struct {
	TenantID     string `json:"tenant_id,omitempty"`
	Server       string `json:"server"`
	Name         string `json:"name"`
	ExpectedHash string `json:"expected_hash"`
	AcceptedBy   string `json:"accepted_by,omitempty"`
}

func (h *Handler) handleMCPToolAccept(w http.ResponseWriter, r *http.Request) {
	if h.mcpTools == nil {
		writeError(w, http.StatusServiceUnavailable, "MCP tool registry not configured")
		return
	}

	var req mcpToolAcceptRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Server) == "" || strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "server and name are required")
		return
	}
	if strings.TrimSpace(req.ExpectedHash) == "" {
		writeError(w, http.StatusBadRequest, "expected_hash is required to accept a pending tool definition")
		return
	}

	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	var acceptedBy string
	reviewerAuthenticated := false
	if h.hasReviewerCredentials() {
		name, ok := h.reviewerFromRequest(r)
		if !ok {
			writeError(w, http.StatusForbidden,
				"a valid reviewer credential ("+reviewerHeader+") is required to accept a changed MCP tool definition")
			return
		}
		acceptedBy = name
		reviewerAuthenticated = true
	} else {
		acceptedBy = strings.TrimSpace(req.AcceptedBy)
		if acceptedBy == "" {
			writeError(w, http.StatusBadRequest, "accepted_by is required and must name the human accepting the tool definition")
			return
		}
	}

	acc, err := h.mcpTools.Accept(r.Context(), req.TenantID, req.Server, req.Name, strings.TrimSpace(req.ExpectedHash), acceptedBy)
	if err != nil {
		switch {
		case errors.Is(err, mcptools.ErrPinNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, mcptools.ErrNoPendingChange), errors.Is(err, mcptools.ErrHashMismatch):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, mcptools.ErrPoisonedTool):
			writeError(w, http.StatusUnprocessableEntity, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	h.logMCPToolAccepted(acc, "", reviewerAuthenticated)

	writeJSON(w, http.StatusOK, map[string]any{
		"accepted":               true,
		"server":                 acc.Server,
		"tool_name":              acc.ToolName,
		"old_hash":               acc.OldHash,
		"new_hash":               acc.NewHash,
		"changed_fields":         acc.ChangedFields,
		"accepted_by":            acc.AcceptedBy,
		"reviewer_authenticated": reviewerAuthenticated,
		"accepted_at":            acc.AcceptedAt.Format(time.RFC3339),
	})
}

func (h *Handler) handleMCPServerTrust(w http.ResponseWriter, r *http.Request) {
	if h.mcpTools == nil {
		writeError(w, http.StatusServiceUnavailable, "MCP tool registry not configured")
		return
	}
	var req struct {
		TenantID  string `json:"tenant_id,omitempty"`
		Server    string `json:"server"`
		TrustedBy string `json:"trusted_by,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	serverName := strings.TrimSpace(req.Server)
	if serverName == "" {
		writeError(w, http.StatusBadRequest, "server is required")
		return
	}

	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	trustedBy := strings.TrimSpace(req.TrustedBy)
	if name, ok := h.reviewerFromRequest(r); ok {
		trustedBy = name
	}
	if trustedBy == "" {
		trustedBy = "operator"
	}

	if err := h.mcpTools.TrustServer(r.Context(), req.TenantID, serverName, trustedBy); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	h.audit.Log(audit.Event{
		TenantID:       req.TenantID,
		Actor:          trustedBy,
		Action:         "mcp:server:trusted",
		Resource:       map[string]string{"mcp_server": serverName},
		EngineResource: true,
		Decision:       "allowed",
		Reason:         fmt.Sprintf("MCP server %q registered as trusted by %s", serverName, trustedBy),
	})

	writeJSON(w, http.StatusCreated, map[string]any{
		"server":     serverName,
		"trusted":    true,
		"trusted_by": trustedBy,
	})
}

func (h *Handler) handleMCPServerList(w http.ResponseWriter, r *http.Request) {
	if h.mcpTools == nil {
		writeError(w, http.StatusServiceUnavailable, "MCP tool registry not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	principal, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, "unauthorized")
		return
	}
	if !principal.IsStaticAdminKey {
		tenantID = principal.UserID
	}

	servers := h.mcpTools.TrustedServers(tenantID)
	writeJSON(w, http.StatusOK, map[string]any{
		"servers": servers,
		"count":   len(servers),
	})
}
