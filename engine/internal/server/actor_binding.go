package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify"
)

// Binding the actor to the credential (#128, #230).
//
// The actor in an authorize request is a name the caller chose, so a policy
// keyed on it protects nothing against a caller that lies. An actor counts as
// verified when one of these proves it:
//
//   - a token in X-Lelu-Agent-Token from a trusted OIDC issuer
//     (LELU_OIDC_ISSUERS_FILE / LELU_OIDC_ISSUERS, #230): a GitHub Actions
//     ID token, a Kubernetes projected service account token, a SPIFFE
//     JWT-SVID, a cloud workload identity token, or an agent identity
//     provider's token. The issuer's mapping rules turn the token's claims
//     into the actor, and its tenant must match the request's.
//   - a signed agent token from the identity registry in the same header.
//     The token's agent ID becomes the actor. The token's tenant must match
//     the request's tenant, and a registry entry with metadata.policy_scope
//     is evaluated under that agent_scopes name.
//   - a named agent key (LELU_AGENT_KEYS="name:secret") when the request's
//     actor equals the key's name.
//
// LELU_REQUIRE_VERIFIED_ACTOR decides what happens to an actor none of these
// proves: unset (or false) accepts it with actor_verified=false, as before;
// deny (or true) rejects the request with 403; review sends the call to
// human review whatever the policy says.

// verifiedActorMode is the LELU_REQUIRE_VERIFIED_ACTOR setting.
type verifiedActorMode string

const (
	verifiedActorOff    verifiedActorMode = ""
	verifiedActorReview verifiedActorMode = "review"
	verifiedActorDeny   verifiedActorMode = "deny"
)

// ParseVerifiedActorMode parses LELU_REQUIRE_VERIFIED_ACTOR. "true" is the
// original spelling of deny.
func ParseVerifiedActorMode(v string) (verifiedActorMode, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "false", "off", "0":
		return verifiedActorOff, nil
	case "true", "deny", "1":
		return verifiedActorDeny, nil
	case "review":
		return verifiedActorReview, nil
	}
	return verifiedActorDeny, fmt.Errorf("LELU_REQUIRE_VERIFIED_ACTOR=%q: use review, deny (or true), or leave it unset", v)
}

// verifiedActorModeFromEnv reads LELU_REQUIRE_VERIFIED_ACTOR. An unknown
// value fails closed (deny); the engine's main refuses to start on one.
func verifiedActorModeFromEnv() verifiedActorMode {
	m, err := ParseVerifiedActorMode(os.Getenv("LELU_REQUIRE_VERIFIED_ACTOR"))
	if err != nil {
		log.Printf("warning: %v; treating it as deny", err)
	}
	return m
}

// SetTokenVerifier installs the trusted OIDC issuers (#230).
func (h *Handler) SetTokenVerifier(v *oidcverify.Verifier) {
	h.tokenVerifier = v
}

// unverifiedActorReviewReason is the reason a call goes to review in
// LELU_REQUIRE_VERIFIED_ACTOR=review mode.
const unverifiedActorReviewReason = "actor is not verified (LELU_REQUIRE_VERIFIED_ACTOR=review): send an X-Lelu-Agent-Token from a trusted issuer, or use an agent key named after the actor"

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
// from a verified agent token, its policy scope, req.actorVerified and the
// identity policy sees as agent.*. On a failure it returns the HTTP status
// and message to send; status 0 means the request may go on. It runs once
// per request; later calls are no-ops.
func (h *Handler) resolveAgentActor(ctx context.Context, r *http.Request, req *agentAuthorizeRequest) (int, string) {
	if req.identityResolved {
		return 0, ""
	}
	req.identityResolved = true
	if status, msg := h.resolveAgentIdentity(ctx, r, req); status != 0 {
		return status, msg
	}
	// The user the agent acts for, from X-Lelu-User-Token (#231).
	if status, msg := h.resolveUser(ctx, r, req); status != 0 {
		return status, msg
	}
	// The delegation the agent acts under, from X-Lelu-Delegation-Token.
	return h.resolveDelegation(ctx, r, req)
}

// resolveAgentIdentity is resolveAgentActor's agent half: it looks for proof
// of the actor, then applies LELU_REQUIRE_VERIFIED_ACTOR if there is none.
func (h *Handler) resolveAgentIdentity(ctx context.Context, r *http.Request, req *agentAuthorizeRequest) (int, string) {
	if status, msg := h.proveAgentActor(ctx, r, req); status != 0 || req.actorVerified {
		return status, msg
	}
	switch h.verifiedActorMode {
	case verifiedActorDeny:
		if p, ok := principalFromContext(r.Context()); ok && p.Class == ClassAgent && p.CredentialName != "" {
			return http.StatusForbidden, fmt.Sprintf("actor %q does not match the agent key %q: with LELU_REQUIRE_VERIFIED_ACTOR=deny an agent key may only act as the actor it is named after", req.Actor, p.CredentialName)
		}
		return http.StatusForbidden, "actor is not verified: LELU_REQUIRE_VERIFIED_ACTOR=deny needs an X-Lelu-Agent-Token from a trusted issuer or the identity registry, or an agent key from LELU_AGENT_KEYS named after the actor"
	case verifiedActorReview:
		req.unverifiedReview = true
	}
	return 0, ""
}

// proveAgentActor sets req.Actor and req.actorVerified from an agent token or
// a named agent key. It returns an error status for a bad token, and leaves
// req.actorVerified false when nothing proves the actor. Every endpoint that
// keys state on the actor must use it, so that they all agree on the key:
// authorize and the session taint endpoint do.
func (h *Handler) proveAgentActor(ctx context.Context, r *http.Request, req *agentAuthorizeRequest) (int, string) {
	// A token that's present but invalid fails closed rather than silently
	// falling back to the unverified claim — falling back would let an
	// attacker probe for a working token for free, with a wrong guess
	// costing nothing.
	tok := r.Header.Get("X-Lelu-Agent-Token")
	if tok != "" && h.tokenVerifier != nil && (h.identityReg == nil || h.tokenVerifier.Handles(tok)) {
		id, err := h.tokenVerifier.Verify(ctx, tok, oidcverify.UseAgent)
		if err != nil {
			return http.StatusUnauthorized, fmt.Sprintf("agent token: %v", err)
		}
		if !sameTenant(id.Tenant, req.TenantID) {
			return http.StatusForbidden, fmt.Sprintf("agent token: identity %q from issuer %s belongs to tenant %q, not the request's tenant %q", id.ID, id.IssuerName, id.Tenant, req.TenantID)
		}
		req.Actor = id.ID
		req.policyScope = id.PolicyScope
		req.actorVerified = true
		req.agentIdentity = evaluator.Identity{
			Verified: true, Method: "oidc", ID: id.ID,
			Issuer: id.Issuer, IssuerName: id.IssuerName, Subject: id.Subject,
			Tenant: id.Tenant, Claims: id.Claims,
		}
		return 0, ""
	}
	if tok != "" && h.identityReg != nil {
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
		req.agentIdentity = evaluator.Identity{
			Verified: true, Method: "registry", ID: va.AgentID,
			Issuer: h.identityReg.Issuer(), Subject: va.AgentID, Tenant: va.TenantID,
		}
		return 0, ""
	}

	if p, ok := principalFromContext(r.Context()); ok && p.Class == ClassAgent && p.CredentialName != "" && req.Actor == p.CredentialName {
		req.actorVerified = true
		req.agentIdentity = evaluator.Identity{Verified: true, Method: "agent_key", ID: req.Actor, Tenant: req.TenantID}
	}
	return 0, ""
}
