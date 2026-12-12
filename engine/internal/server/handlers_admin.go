package server

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/simulate"
	"github.com/lelu-ai/lelu/engine/internal/vault"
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
	sim := simulate.Evaluator{Gate: h.confGate, Calibrator: h.confCalibrator}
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
	summaries, err := h.vaultSvc.ListByAgent(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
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

// ─── Policy Management ────────────────────────────────────────────────────────

func (h *Handler) handlePolicyGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"digest":      h.eval.PolicyDigest(),
		"policy_path": h.policyPath,
		"source":      "engine",
	})
}

func (h *Handler) handlePolicyValidate(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	probe := evaluator.New()
	if err := probe.LoadPolicyBytes(body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out := map[string]any{
		"valid":  true,
		"digest": probe.PolicyDigest(),
	}
	if warnings := probe.PolicyWarnings(); len(warnings) > 0 {
		out["warnings"] = warnings
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) handlePolicyPut(w http.ResponseWriter, r *http.Request) {
	// Policy is one shared Rego file for the whole engine process — there is
	// no per-tenant policy to scope this to, so only the operator's static
	// admin credential may touch it, in every auth mode. The previous check
	// only ran `if h.apiKey != ""`, which meant it silently did nothing in
	// PLATFORM_URL mode: any account-bound lelu_sk_ key, from any customer,
	// could overwrite the global policy for every tenant on the engine. See
	// Nate Howard's review.
	principal, ok := principalFromContext(r.Context())
	if !ok || principal.EffectiveClass() != ClassAdmin {
		writeError(w, http.StatusForbidden, "policy mutation requires the admin API key")
		return
	}

	// Optimistic concurrency — If-Match must equal active digest when provided.
	if im := r.Header.Get("If-Match"); im != "" && im != h.eval.PolicyDigest() {
		writeError(w, http.StatusPreconditionFailed, "policy changed since last read; GET /v1/policy for the current digest and retry")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}

	h.policyMu.Lock()
	defer h.policyMu.Unlock()

	// Validate into a throwaway evaluator — never touch the live one on error.
	probe := evaluator.New()
	if err := probe.LoadPolicyBytes(body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Persist first (atomic rename). If the write fails, the live policy is
	// untouched and the new policy won't survive a restart if we were to swap it.
	if h.policyPath != "" {
		if !h.policyWritable {
			// Reported up front rather than as a filesystem error after the
			// fact. The stock compose mounts the policy directory read-only,
			// so this endpoint could never succeed there — an operator
			// deserves to be told that's a deployment choice, not a
			// transient failure.
			writeError(w, http.StatusNotImplemented,
				"policy updates are disabled in this deployment: the policy directory is mounted read-only. Mount it writable, or manage policy through your deployment pipeline.")
			return
		}
		if err := atomicWritePolicy(h.policyPath, body); err != nil {
			// Deliberately does not echo err: it names the internal temp path.
			log.Printf("policy persist failed for %s: %v", h.policyPath, err)
			writeError(w, http.StatusInsufficientStorage, "persist failed; policy unchanged")
			return
		}
	}

	// Swap — cannot fail: identical bytes were just parsed successfully.
	prev := h.eval.PolicyDigest()
	_ = h.eval.LoadPolicyBytes(body)
	for _, warning := range h.eval.PolicyWarnings() {
		log.Printf("policy warning: %s", warning)
	}

	h.audit.Log(audit.Event{
		Actor:     principal.AuditActor(),
		Action:    "policy:update",
		Decision:  "allowed",
		Reason:    fmt.Sprintf("replaced %s → %s", shortDigest(prev), shortDigest(h.eval.PolicyDigest())),
		TraceID:   audit.NewTraceID(),
		Timestamp: time.Now().UTC(),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"digest":          h.eval.PolicyDigest(),
		"previous_digest": prev,
		"loaded_at":       time.Now().UTC().Format(time.RFC3339),
	})
}

// atomicWritePolicy writes data to path using a temp-file + rename to avoid
// partial writes. Creates parent directories if needed.
func atomicWritePolicy(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".policy-*.yaml.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	tmp.Close()
	return os.Rename(name, path)
}

func shortDigest(d string) string {
	if len(d) > 8 {
		return d[:8]
	}
	return d
}

// ─── Fallback Status ─────────────────────────────────────────────────────────

func (h *Handler) handleFallbackStatus(w http.ResponseWriter, _ *http.Request) {
	if h.fallback == nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": "fallback not configured"})
		return
	}
	writeJSON(w, http.StatusOK, h.fallback.Status())
}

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

// ─── OIDC / MCP OAuth Metadata ────────────────────────────────────────────────

func (h *Handler) handleOIDCDiscovery(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "identity registry not configured")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(h.identityReg.OIDCDiscovery())
}

// handleJWKS publishes the public half of the receipt signing key.
//
// Deliberately not gated on the identity registry. The registry needs a
// database; receipt signing does not — so tying JWKS to the registry meant a
// deployment whose database failed to open would happily sign every audit
// receipt with a key whose public half it then served as HTTP 503. Receipts
// nobody can ever verify are not receipts, and the failure announced itself
// only as a warning line at boot.
//
// The registry's key and the receipt key are the same key, so when the
// registry is up its response is used verbatim; when it is not, the key is
// published directly. Either way, if the engine is signing, the verifier is
// reachable.
func (h *Handler) handleJWKS(w http.ResponseWriter, r *http.Request) {
	var body any
	switch {
	case h.identityReg != nil:
		body = h.identityReg.JWKSResponse()
	case h.receiptKey != nil:
		body = jwksFromPublicKey(h.receiptKey, h.receiptKeyID)
	default:
		writeError(w, http.StatusServiceUnavailable, "no signing key is configured; this engine signs nothing")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(body)
}

// jwksFromPublicKey renders a single RSA public key as a JWKS document, in
// the same shape identity.Registry produces.
func jwksFromPublicKey(pub *rsa.PublicKey, keyID string) map[string]any {
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	return map[string]any{
		"keys": []map[string]any{{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": keyID,
			"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(eBytes),
		}},
	}
}

// SetReceiptKey records the public half of the audit receipt signing key so
// JWKS can be served without a database. Call it alongside
// audit.Writer.SetSigner.
func (h *Handler) handleMCPAuthServerMeta(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "identity registry not configured")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(h.identityReg.MCPAuthServerMetadata())
}

func (h *Handler) handleMCPProtectedResourceMeta(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "identity registry not configured")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(h.identityReg.MCPProtectedResourceMetadata())
}
