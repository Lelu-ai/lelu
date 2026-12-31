package server

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"
)

// ─── Fallback Status ─────────────────────────────────────────────────────────

func (h *Handler) handleFallbackStatus(w http.ResponseWriter, _ *http.Request) {
	if h.fallback == nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": "fallback not configured"})
		return
	}
	writeJSON(w, http.StatusOK, h.fallback.Status())
}

// ─── Health ───────────────────────────────────────────────────────────────────

// handleHealth reports liveness to everyone and detail only to callers that
// authenticated. The status code is the same either way, so probes need no
// credential. The detailed body names the version, the auth mode, whether
// reviewer keys and rate limiting are on, and dependency errors: a map of
// what to attack, which an anonymous caller does not get (#82).
func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	status := http.StatusOK
	deps := map[string]any{}

	if h.tokenSvc != nil {
		if err := h.tokenSvc.HealthCheck(ctx); err != nil {
			deps["redis"] = map[string]any{"status": "unhealthy", "error": err.Error()}
			status = http.StatusServiceUnavailable
		} else {
			deps["redis"] = map[string]any{"status": "ok"}
		}
	}

	if h.queue != nil {
		if err := h.queue.HealthCheck(ctx); err != nil {
			deps["queue"] = map[string]any{"status": "unhealthy", "error": err.Error()}
			status = http.StatusServiceUnavailable
		} else {
			deps["queue"] = map[string]any{"status": "ok"}
		}
	}

	if h.fallback != nil {
		deps["fallback"] = h.fallback.Status()
	}

	// The audit pipeline is a dependency like any other, and an engine that
	// is answering authorization requests while losing the record of them is
	// degraded — not "ok". A container that reports healthy in that state is
	// the reason nobody noticed.
	if h.audit != nil {
		dropped, werrs := h.audit.Dropped(), h.audit.WriteErrors()
		auditDep := map[string]any{
			"status":         "ok",
			"events_dropped": dropped,
			"write_errors":   werrs,
		}
		if dropped > 0 || werrs > 0 {
			auditDep["status"] = "degraded"
			auditDep["detail"] = "decisions were returned to callers with no durable audit record; sequence gaps in the log identify them"
			status = http.StatusServiceUnavailable
		}
		deps["audit"] = auditDep
	}

	// Subsystems that are configured-but-absent were previously visible only
	// as warning lines at boot, which scroll away. An operator asking the
	// health endpoint what is running should get an answer.
	deps["identity_registry"] = map[string]any{"configured": h.identityReg != nil}
	deps["mcp_oauth"] = map[string]any{"configured": h.mcpAuth != nil, "advertised": h.advertiseAS}
	deps["mcp_tool_pinning"] = map[string]any{"configured": h.mcpTools != nil}
	deps["human_review"] = map[string]any{
		"configured":             h.queue != nil,
		"reviewer_credentials":   h.hasReviewerCredentials(),
		"authenticated_reviewer": h.hasReviewerCredentials(),
	}
	deps["auth_mode"] = h.authModeDetail()
	deps["rate_limiting"] = map[string]any{"enabled": h.rateLimit.Enabled()}

	overall := "ok"
	if status != http.StatusOK {
		overall = "degraded"
	}
	if _, ok := principalFromContext(r.Context()); !ok {
		writeJSON(w, status, map[string]string{"status": overall})
		return
	}

	payload := map[string]any{
		"status":  overall,
		"service": "lelu-engine",
		"version": Version,
		"mode":    h.mode,
	}
	if len(deps) > 0 {
		payload["dependencies"] = deps
	}

	writeJSON(w, status, payload)
}

// authModeDetail says which kinds of credential the engine accepts, by the
// same rules as the auth middleware.
func (h *Handler) authModeDetail() map[string]any {
	var agentOrAdmin, reviewers bool
	if h.credStore != nil {
		agentOrAdmin = len(h.credStore.AgentNames()) > 0 || h.credStore.HasAdmin()
		reviewers = len(h.credStore.ReviewerNames()) > 0
	}
	staticAdmin := !h.strictAuth && h.apiKey != ""
	return map[string]any{
		"platform_keys": h.keyVerify != nil,
		// The single API_KEY, which has full admin authority.
		"static_admin": staticAdmin,
		"role_keys":    agentOrAdmin || reviewers,
		"strict":       h.strictAuth,
		// LELU_DEV_INSECURE with no other credential: every caller is admin.
		"dev_insecure": !agentOrAdmin && !staticAdmin && h.keyVerify == nil && !h.strictAuth &&
			strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_DEV_INSECURE")), "true"),
	}
}

// Version is the engine release, injected at build time with
// -ldflags "-X github.com/lelu-ai/lelu/engine/internal/server.Version=0.2.1".
// Reported by /healthz (to authenticated callers) and `lelu-engine --version`.
var Version = "dev"
