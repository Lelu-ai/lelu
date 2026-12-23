package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

// ─── Mint Token ───────────────────────────────────────────────────────────────

type mintTokenRequest struct {
	TenantID   string `json:"tenant_id"`
	Scope      string `json:"scope"`
	ActingFor  string `json:"acting_for"`
	TTLSeconds int64  `json:"ttl_seconds"`
}

type mintTokenResponse struct {
	Token     string `json:"token"`
	TokenID   string `json:"token_id"`
	ExpiresAt int64  `json:"expires_at"`
}

func (h *Handler) handleMintToken(w http.ResponseWriter, r *http.Request) {
	var req mintTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return

	}

	if key := rateLimitKey(r.Context(), req.TenantID); h.rateLimit != nil && !h.rateLimit.AllowMint(key) {
		h.writeRateLimitedAudited(w, r, key, "token_mint", h.rateLimit.MintRetryAfter(key))
		return
	}

	principal, hasPrincipal := principalFromContext(r.Context())
	if hasPrincipal && principal.EffectiveClass() == ClassAgent {
		if errMsg := validateAgentMintRequest(req); errMsg != "" {
			writeError(w, http.StatusForbidden, errMsg)
			return
		}
	}

	ttl := time.Duration(req.TTLSeconds) * time.Second
	result, err := h.tokenSvc.MintAgentToken(r.Context(), req.Scope, req.ActingFor, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if hasPrincipal && principal.EffectiveClass() == ClassAgent && principal.CredentialID != "" {
		h.recordTokenOwner(result.TokenID, principal.CredentialID)
	}
	h.auditSecurityEvent(r, audit.ActionTokenMint, "allowed", "capability token minted", map[string]string{
		"token_id":   result.TokenID,
		"scope":      req.Scope,
		"acting_for": req.ActingFor,
		"expires_at": result.ExpiresAt.UTC().Format(time.RFC3339),
	})

	writeJSON(w, http.StatusOK, mintTokenResponse{
		Token:     result.Token,
		TokenID:   result.TokenID,
		ExpiresAt: result.ExpiresAt.Unix(),
	})
}

// validateAgentMintRequest ensures an agent credential, or an account-bound
// lelu_sk_ key (EffectiveClass maps it to ClassAgent), can only mint
// short-lived, non-privileged scopes for itself.
func validateAgentMintRequest(req mintTokenRequest) string {
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		return "forbidden: agent token mint requires an explicit non-empty scope"
	}
	if req.TTLSeconds > 3600 {
		return "forbidden: agent token ttl_seconds cannot exceed 3600"
	}
	for _, tok := range strings.Fields(scope) {
		lower := strings.ToLower(tok)
		if lower == "*" ||
			lower == "admin" || strings.HasPrefix(lower, "admin:") ||
			lower == "reviewer" || strings.HasPrefix(lower, "reviewer:") ||
			lower == "policy" || strings.HasPrefix(lower, "policy:") ||
			lower == "vault" || strings.HasPrefix(lower, "vault:") {
			return fmt.Sprintf("forbidden: agent credentials cannot mint privileged scope %q", tok)
		}
	}
	return ""
}

const maxTrackedTokenOwners = 10_000

func (h *Handler) recordTokenOwner(tokenID, credentialID string) {
	h.tokenOwnersMu.Lock()
	defer h.tokenOwnersMu.Unlock()
	if h.tokenOwners == nil {
		h.tokenOwners = make(map[string]string)
	}
	// When full, forget the oldest token only, so one busy agent's mints
	// don't stop every other agent from revoking its own.
	for len(h.tokenOwners) >= maxTrackedTokenOwners && len(h.tokenOwnerOrder) > 0 {
		delete(h.tokenOwners, h.tokenOwnerOrder[0])
		h.tokenOwnerOrder = h.tokenOwnerOrder[1:]
	}
	// Revoked tokens leave stale IDs in the order; drop them now and then.
	if len(h.tokenOwnerOrder) >= 2*maxTrackedTokenOwners {
		live := make([]string, 0, len(h.tokenOwners)+1)
		for _, id := range h.tokenOwnerOrder {
			if _, ok := h.tokenOwners[id]; ok {
				live = append(live, id)
			}
		}
		h.tokenOwnerOrder = live
	}
	h.tokenOwners[tokenID] = credentialID
	h.tokenOwnerOrder = append(h.tokenOwnerOrder, tokenID)
}

func (h *Handler) checkAndDeleteTokenOwner(tokenID, credentialID string) bool {
	h.tokenOwnersMu.Lock()
	defer h.tokenOwnersMu.Unlock()
	owner, ok := h.tokenOwners[tokenID]
	if !ok || owner != credentialID {
		return false
	}
	delete(h.tokenOwners, tokenID)
	return true
}

// ─── Revoke Token ─────────────────────────────────────────────────────────────

func (h *Handler) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	tokenID := r.PathValue("tokenID")
	if tokenID == "" {
		writeError(w, http.StatusBadRequest, "missing token_id")
		return
	}
	if principal, ok := principalFromContext(r.Context()); ok && principal.EffectiveClass() == ClassAgent {
		if principal.CredentialID == "" || !h.checkAndDeleteTokenOwner(tokenID, principal.CredentialID) {
			writeError(w, http.StatusForbidden, "forbidden: agent credentials can only revoke tokens they minted")
			return
		}
	}
	if err := h.tokenSvc.RevokeToken(r.Context(), tokenID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.auditSecurityEvent(r, audit.ActionTokenRevoke, "allowed", "capability token revoked", map[string]string{
		"token_id": tokenID,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}
