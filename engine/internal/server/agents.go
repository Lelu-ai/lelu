package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/identity"
)

// ─── Agent Identity Registry ──────────────────────────────────────────────────

func (h *Handler) handleRegisterAgent(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	var req struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		AgentType   string         `json:"agent_type"`
		OwnerEmail  string         `json:"owner_email"`
		Scopes      []string       `json:"scopes"`
		Metadata    map[string]any `json:"metadata"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	// TenantID was never set here before — every agent registered through
	// this handler got the zero value, so tenant scoping on list/get/
	// suspend/revoke had nothing real to check against. Scope it to the
	// registering principal's UserID (empty for the static admin credential,
	// which bypasses ownership checks anyway — see principalMayActAs).
	principal, _ := principalFromContext(r.Context())
	agent, err := h.identityReg.Register(r.Context(), identity.RegisterRequest{
		TenantID:    principal.UserID,
		Name:        req.Name,
		Description: req.Description,
		AgentType:   identity.AgentType(req.AgentType),
		OwnerEmail:  req.OwnerEmail,
		Scopes:      req.Scopes,
		Metadata:    req.Metadata,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("register agent: %v", err))
		return
	}
	h.auditSecurityEvent(r, audit.ActionAgentRegister, "allowed", "agent registered", map[string]string{
		"agent_id":   agent.ID,
		"agent_name": agent.Name,
		"agent_type": string(agent.AgentType),
		"scopes":     strings.Join(agent.Scopes, " "),
	})
	writeJSON(w, http.StatusCreated, agent)
}

func (h *Handler) handleListAgents(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	// tenant_id was previously taken straight from the query string — an
	// empty value lists every tenant's agents (see Registry.List), so any
	// authenticated caller could enumerate every account's agent inventory
	// just by omitting it. A non-admin principal's own UserID always wins
	// over whatever the query param claims; only the static admin credential
	// may pass an arbitrary (or empty, meaning "all") value. See Nate
	// Howard's review.
	tenantID := r.URL.Query().Get("tenant_id")
	if principal, ok := principalFromContext(r.Context()); !ok {
		writeError(w, http.StatusForbidden, "unauthorized")
		return
	} else if !principal.IsStaticAdminKey {
		tenantID = principal.UserID
	}
	agents, err := h.identityReg.List(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("list agents: %v", err))
		return
	}
	if agents == nil {
		agents = []*identity.RegisteredAgent{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": agents, "count": len(agents)})
}

func (h *Handler) handleGetAgent(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	agent, ok := h.agentForCaller(w, r, r.PathValue("agentID"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, agent)
}

// agentForCaller fetches a registered agent and checks that the caller may
// act for the account that owns it. When it returns false it has already
// written the response.
//
// Fetch before checking, not the other way round: the agent's own TenantID
// is what ownership is checked against, and there's no way to know it
// without reading the record first. An agent owned by another account is
// reported exactly like a missing one (404, not 403), so a caller with no
// right to it can't confirm the ID exists. See Nate Howard's review.
//
// Every handler that reads or acts on one agent by ID must go through this:
// registry methods such as SetStatus and IssueToken take an ID alone and
// check no ownership themselves.
func (h *Handler) agentForCaller(w http.ResponseWriter, r *http.Request, agentID string) (*identity.RegisteredAgent, bool) {
	agent, err := h.identityReg.Get(r.Context(), agentID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("agent %q not found", agentID))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return nil, false
	}
	if principal, ok := principalFromContext(r.Context()); !ok || !principalMayActAs(principal, agent.TenantID) {
		writeError(w, http.StatusNotFound, fmt.Sprintf("agent %q not found", agentID))
		return nil, false
	}
	return agent, true
}

func (h *Handler) handleRevokeAgent(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	agentID := r.PathValue("agentID")
	// Fetch first — SetStatus mutates by ID alone with no ownership check,
	// so without reading the record first any authenticated caller could
	// revoke any tenant's agent. See Nate Howard's review.
	if _, ok := h.agentForCaller(w, r, agentID); !ok {
		return
	}
	if err := h.identityReg.SetStatus(r.Context(), agentID, identity.AgentStatusRevoked); err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("agent %q not found", agentID))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	h.auditSecurityEvent(r, audit.ActionAgentRevoke, "allowed", "agent revoked", map[string]string{"agent_id": agentID})
	writeJSON(w, http.StatusOK, map[string]string{"agent_id": agentID, "status": "revoked"})
}

func (h *Handler) handleSuspendAgent(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	agentID := r.PathValue("agentID")
	if _, ok := h.agentForCaller(w, r, agentID); !ok {
		return
	}
	if err := h.identityReg.SetStatus(r.Context(), agentID, identity.AgentStatusSuspended); err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("agent %q not found", agentID))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	h.auditSecurityEvent(r, audit.ActionAgentSuspend, "allowed", "agent suspended", map[string]string{"agent_id": agentID})
	writeJSON(w, http.StatusOK, map[string]string{"agent_id": agentID, "status": "suspended"})
}

func (h *Handler) handleIssueAgentToken(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	agentID := r.PathValue("agentID")
	// IssueToken looks the agent up by ID alone. Without this check any
	// authenticated caller could get a workload token for another account's
	// agent, while reading or revoking that agent answered 404.
	if _, ok := h.agentForCaller(w, r, agentID); !ok {
		return
	}
	tok, err := h.identityReg.IssueToken(r.Context(), agentID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("agent %q not found", agentID))
		} else if strings.Contains(err.Error(), "is suspended") || strings.Contains(err.Error(), "is revoked") {
			writeError(w, http.StatusForbidden, err.Error())
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	h.auditSecurityEvent(r, audit.ActionAgentTokenIssue, "allowed", "workload token issued", map[string]string{
		"agent_id":   agentID,
		"scopes":     strings.Join(tok.Scopes, " "),
		"expires_at": tok.ExpiresAt.UTC().Format(time.RFC3339),
	})
	writeJSON(w, http.StatusOK, tok)
}
