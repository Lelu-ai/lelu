package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/vault"
)

// ─── OAuth Token Vault ────────────────────────────────────────────────────────

func (h *Handler) handleVaultStore(w http.ResponseWriter, r *http.Request) {
	if h.vaultSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "vault not configured")
		return
	}
	var req struct {
		AgentID      string   `json:"agent_id"`
		UserID       string   `json:"user_id"`
		Provider     string   `json:"provider"`
		AccessToken  string   `json:"access_token"`
		RefreshToken string   `json:"refresh_token,omitempty"`
		Scopes       []string `json:"scopes,omitempty"`
		ExpiresIn    int      `json:"expires_in,omitempty"` // seconds; 0 = non-expiring
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	// user_id is caller-supplied, and Store replaces an existing credential:
	// without this check one account could overwrite another's provider token.
	if principal, ok := principalFromContext(r.Context()); !ok || !principalMayActAs(principal, req.UserID) {
		h.auditSecurityEvent(r, audit.ActionVaultStore, "denied", "vault store for a different user_id", map[string]string{
			"agent_id": req.AgentID, "user_id": req.UserID, "provider": req.Provider,
		})
		writeError(w, http.StatusForbidden, "cannot store vault credentials for a different user_id")
		return
	}

	storeReq := vault.StoreRequest{
		AgentID:      req.AgentID,
		UserID:       req.UserID,
		Provider:     req.Provider,
		AccessToken:  req.AccessToken,
		RefreshToken: req.RefreshToken,
		Scopes:       req.Scopes,
	}
	if req.ExpiresIn > 0 {
		storeReq.ExpiresAt = time.Now().UTC().Add(time.Duration(req.ExpiresIn) * time.Second)
	}

	entry, err := h.vaultSvc.Store(r.Context(), storeReq)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Identifiers only: the access and refresh tokens never reach the log.
	h.auditSecurityEvent(r, audit.ActionVaultStore, "allowed", "vault credential stored", map[string]string{
		"credential_id": entry.ID,
		"agent_id":      entry.AgentID,
		"user_id":       entry.UserID,
		"provider":      entry.Provider,
		"scopes":        strings.Join(entry.Scopes, " "),
	})
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"id":         entry.ID,
		"agent_id":   entry.AgentID,
		"user_id":    entry.UserID,
		"provider":   entry.Provider,
		"scopes":     entry.Scopes,
		"expires_at": nullTime(entry.ExpiresAt),
		"created_at": entry.CreatedAt,
	})
}

func (h *Handler) handleVaultGetToken(w http.ResponseWriter, r *http.Request) {
	if h.vaultSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "vault not configured")
		return
	}
	agentID := r.URL.Query().Get("agent_id")
	userID := r.URL.Query().Get("user_id")
	provider := r.URL.Query().Get("provider")
	if agentID == "" || userID == "" || provider == "" {
		writeError(w, http.StatusBadRequest, "agent_id, user_id, and provider are required")
		return
	}
	// user_id is caller-supplied — without this check, any valid account-bound
	// key could read any other account's decrypted provider access token by
	// naming their user_id. Only the static admin credential (self-hosted,
	// single operator) may act outside its own identity. See Nate Howard's
	// review.
	vaultRes := map[string]string{"agent_id": agentID, "user_id": userID, "provider": provider}
	if principal, ok := principalFromContext(r.Context()); !ok || !principalMayActAs(principal, userID) {
		h.auditSecurityEvent(r, audit.ActionVaultRead, "denied", "vault read for a different user_id", vaultRes)
		writeError(w, http.StatusForbidden, "cannot access vault credentials for a different user_id")
		return
	}

	entry, err := h.vaultSvc.Get(r.Context(), agentID, userID, provider)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if r.URL.Query().Get("format") == "handle" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"agent_id":          entry.AgentID,
			"user_id":           entry.UserID,
			"provider":          entry.Provider,
			"credential_handle": fmt.Sprintf("vault_handle:%s:%s:%s", entry.Provider, entry.AgentID, entry.UserID),
			"scopes":            entry.Scopes,
			"expires_at":        nullTime(entry.ExpiresAt),
		})
		return
	}
	// The decrypted token goes to the caller, never to the log.
	h.auditSecurityEvent(r, audit.ActionVaultRead, "allowed", "vault credential read", vaultRes)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"agent_id":     entry.AgentID,
		"user_id":      entry.UserID,
		"provider":     entry.Provider,
		"access_token": entry.AccessToken,
		"scopes":       entry.Scopes,
		"expires_at":   nullTime(entry.ExpiresAt),
		"refreshed":    entry.Refreshed,
	})
}

type vaultInjectRequest struct {
	AgentID  string `json:"agent_id"`
	UserID   string `json:"user_id"`
	Provider string `json:"provider"`
	Server   string `json:"server,omitempty"`
	TraceID  string `json:"trace_id,omitempty"`
}

type injectGrant struct {
	userID        string
	actor         string
	server        string
	expiresAt     time.Time
	usedProviders map[string]bool
}

const (
	injectGrantTTL        = 2 * time.Minute
	injectGrantMaxEntries = 10_000
)

func (h *Handler) recordInjectGrant(traceID, userID, actor, serverName string) {
	if traceID == "" || actor == "" {
		return
	}
	now := time.Now()
	h.injectGrantsMu.Lock()
	defer h.injectGrantsMu.Unlock()
	if h.injectGrants == nil {
		h.injectGrants = make(map[string]injectGrant)
	}
	// Evict expired grants from the front of the insertion/expiry-ordered queue (O(1) amortized).
	head := 0
	for head < len(h.injectGrantOrder) {
		oldestID := h.injectGrantOrder[head]
		g, ok := h.injectGrants[oldestID]
		if !ok {
			head++
			continue
		}
		if now.After(g.expiresAt) {
			delete(h.injectGrants, oldestID)
			head++
			continue
		}
		break
	}
	for len(h.injectGrants) >= injectGrantMaxEntries && head < len(h.injectGrantOrder) {
		oldestID := h.injectGrantOrder[head]
		head++
		delete(h.injectGrants, oldestID)
	}
	if head > 0 {
		remaining := len(h.injectGrantOrder) - head
		if head >= 256 || remaining == 0 {
			compacted := make([]string, remaining)
			copy(compacted, h.injectGrantOrder[head:])
			h.injectGrantOrder = compacted
		} else {
			h.injectGrantOrder = h.injectGrantOrder[head:]
		}
	}
	if _, exists := h.injectGrants[traceID]; !exists {
		h.injectGrantOrder = append(h.injectGrantOrder, traceID)
	}
	h.injectGrants[traceID] = injectGrant{
		userID:        userID,
		actor:         actor,
		server:        serverName,
		expiresAt:     now.Add(injectGrantTTL),
		usedProviders: make(map[string]bool),
	}
}

func (h *Handler) consumeInjectGrant(traceID, userID, actor, serverName, provider string) bool {
	if traceID == "" || userID == "" || actor == "" || provider == "" {
		return false
	}
	h.injectGrantsMu.Lock()
	defer h.injectGrantsMu.Unlock()
	if h.injectGrants == nil {
		return false
	}
	g, ok := h.injectGrants[traceID]
	if !ok {
		return false
	}
	if time.Now().After(g.expiresAt) {
		delete(h.injectGrants, traceID)
		return false
	}
	if g.actor != actor || g.userID != userID {
		return false
	}
	if g.server != "" && serverName != g.server {
		return false
	}
	if g.usedProviders[provider] {
		return false
	}
	g.usedProviders[provider] = true
	return true
}

// handleVaultInject resolves a stored credential for execution-time injection
// by the MCP proxy (ClassProxy or ClassAdmin only), bound to a single-use
// approved decision (trace_id, agent_id, user_id, server, provider), and writes
// an audit record naming which credential was used without its secret value.
func (h *Handler) handleVaultInject(w http.ResponseWriter, r *http.Request) {
	if h.vaultSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "vault not configured")
		return
	}
	var req vaultInjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.AgentID == "" || req.UserID == "" || req.Provider == "" || req.TraceID == "" {
		writeError(w, http.StatusBadRequest, "agent_id, user_id, provider, and trace_id are required")
		return
	}
	principal, ok := principalFromContext(r.Context())
	if !ok || (principal.Class != ClassProxy && !principalMayActAs(principal, req.UserID)) {
		writeError(w, http.StatusForbidden, "cannot inject vault credentials for a different user_id")
		return
	}
	if !h.consumeInjectGrant(req.TraceID, req.UserID, req.AgentID, req.Server, req.Provider) {
		writeError(w, http.StatusForbidden, "no valid approved decision for this trace_id, agent_id, server, and provider")
		return
	}
	entry, err := h.vaultSvc.Get(r.Context(), req.AgentID, req.UserID, req.Provider)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if h.audit != nil {
		res := map[string]string{
			"provider": req.Provider,
			"user_id":  req.UserID,
		}
		if req.Server != "" {
			res["server"] = req.Server
		}
		h.audit.Log(audit.Event{
			TenantID: req.UserID,
			TraceID:  req.TraceID,
			Actor:    req.AgentID,
			Action:   "vault:inject",
			Origin:   audit.OriginEngine,
			Resource: res,
			Decision: "allowed",
			Reason:   fmt.Sprintf("injected %s credential for upstream execution", req.Provider),
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider":     entry.Provider,
		"access_token": entry.AccessToken,
		"expires_at":   nullTime(entry.ExpiresAt),
	})
}

func (h *Handler) handleVaultRevoke(w http.ResponseWriter, r *http.Request) {
	if h.vaultSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "vault not configured")
		return
	}
	agentID := r.URL.Query().Get("agent_id")
	userID := r.URL.Query().Get("user_id")
	provider := r.URL.Query().Get("provider")
	if agentID == "" || userID == "" || provider == "" {
		writeError(w, http.StatusBadRequest, "agent_id, user_id, and provider are required")
		return
	}
	vaultRes := map[string]string{"agent_id": agentID, "user_id": userID, "provider": provider}
	if principal, ok := principalFromContext(r.Context()); !ok || !principalMayActAs(principal, userID) {
		h.auditSecurityEvent(r, audit.ActionVaultRevoke, "denied", "vault revoke for a different user_id", vaultRes)
		writeError(w, http.StatusForbidden, "cannot revoke vault credentials for a different user_id")
		return
	}
	if err := h.vaultSvc.Revoke(r.Context(), agentID, userID, provider); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	h.auditSecurityEvent(r, audit.ActionVaultRevoke, "allowed", "vault credential revoked", vaultRes)
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

func (h *Handler) handleVaultList(w http.ResponseWriter, r *http.Request) {
	if h.vaultSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "vault not configured")
		return
	}
	agentID := r.URL.Query().Get("agent_id")
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent_id is required")
		return
	}
	principal, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, "unauthorized")
		return
	}
	all, err := h.vaultSvc.ListByAgent(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Agent IDs are not unique to an account, so an account-bound key sees
	// only the credentials stored for its own user_id.
	summaries := make([]*vault.CredentialSummary, 0, len(all))
	for _, s := range all {
		if principalMayActAs(principal, s.UserID) {
			summaries = append(summaries, s)
		}
	}
	h.auditSecurityEvent(r, audit.ActionVaultList, "allowed", "vault credentials listed", map[string]string{
		"agent_id": agentID,
		"count":    strconv.Itoa(len(summaries)),
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{"credentials": summaries})
}

func (h *Handler) handleVaultProviders(w http.ResponseWriter, _ *http.Request) {
	if h.vaultSvc == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{"providers": []string{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"providers": h.vaultSvc.Providers()})
}
