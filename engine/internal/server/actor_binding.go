package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
)

// Binding the actor to the credential (#128).
//
// The actor in an authorize request is a name the caller chose, so a policy
// keyed on it protects nothing against a caller that lies. An actor counts as
// verified when one of these proves it:
//
//   - a signed agent token (X-Lelu-Agent-Token) from the identity registry.
//     The token's agent ID becomes the actor. The token's tenant must match
//     the request's tenant, and a registry entry with metadata.policy_scope
//     is evaluated under that agent_scopes name.
//   - a named agent key (LELU_AGENT_KEYS="name:secret") when the request's
//     actor equals the key's name.
//
// LELU_REQUIRE_VERIFIED_ACTOR=true rejects every agent request whose actor
// is not verified, so one agent key can't act as another agent and per-agent
// policy, taint and reputation can't be sidestepped. Without it, unverified
// actors are still accepted, as before, with actor_verified=false.

// requireVerifiedActorFromEnv reads LELU_REQUIRE_VERIFIED_ACTOR.
func requireVerifiedActorFromEnv() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_REQUIRE_VERIFIED_ACTOR")), "true")
}

// sameTenant treats "" and "default" as the same tenant: agents registered
// without a tenant are stored under "default", and self-hosted callers
// usually send no tenant_id.
func sameTenant(a, b string) bool {
	norm := func(t string) string {
		t = strings.TrimSpace(t)
		if t == "" {
			return "default"
		}
		return t
	}
	return norm(a) == norm(b)
}

// resolveAgentActor verifies who the actor is and updates req: the actor
// from a verified agent token, its policy scope, and req.actorVerified. On a
// failure it returns the HTTP status and message to send; status 0 means
// the request may go on. It runs once per request; later calls are no-ops.
func (h *Handler) resolveAgentActor(ctx context.Context, r *http.Request, req *agentAuthorizeRequest) (int, string) {
	if req.identityResolved {
		return 0, ""
	}
	req.identityResolved = true

	// A token that's present but invalid fails closed rather than silently
	// falling back to the unverified claim — falling back would let an
	// attacker probe for a working token for free, with a wrong guess
	// costing nothing.
	if tok := r.Header.Get("X-Lelu-Agent-Token"); tok != "" && h.identityReg != nil {
		va, err := h.identityReg.VerifyToken(ctx, tok)
		if err != nil {
			return http.StatusUnauthorized, fmt.Sprintf("agent token: %v", err)
		}
		if !sameTenant(va.TenantID, req.TenantID) {
			return http.StatusForbidden, fmt.Sprintf("agent token: agent %q belongs to tenant %q, not the request's tenant %q", va.AgentID, va.TenantID, req.TenantID)
		}
		req.Actor = va.AgentID
		req.policyScope = va.PolicyScope
		req.actorVerified = true
		return 0, ""
	}

	if p, ok := principalFromContext(r.Context()); ok && p.Class == ClassAgent && p.CredentialName != "" {
		if req.Actor == p.CredentialName {
			req.actorVerified = true
			return 0, ""
		}
		if h.requireVerifiedActor {
			return http.StatusForbidden, fmt.Sprintf("actor %q does not match the agent key %q: with LELU_REQUIRE_VERIFIED_ACTOR=true an agent key may only act as the actor it is named after", req.Actor, p.CredentialName)
		}
		return 0, ""
	}

	if h.requireVerifiedActor {
		return http.StatusForbidden, "actor is not verified: LELU_REQUIRE_VERIFIED_ACTOR=true needs an X-Lelu-Agent-Token, or an agent key from LELU_AGENT_KEYS named after the actor"
	}
	return 0, ""
}
