package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify"
)

// On-behalf-of authorization (#231).
//
// acting_for in an authorize request is a label the caller sets. To make it
// a fact, the caller sends the user's token in X-Lelu-User-Token: an ID token
// or JWT access token from an issuer trusted for users (use: [user] in
// LELU_OIDC_ISSUERS_FILE), for example one obtained by RFC 8693 token
// exchange. The engine verifies it like an agent token, and then:
//
//   - acting_for becomes the user's mapped ID. A request whose acting_for
//     names someone else is refused with 403.
//   - policy sees the user as user.* (CEL), input.user (Rego) and
//     context.user (Cedar), and a YAML policy's user_permissions limit the
//     call to what the user may do too (evaluator/user_permissions.go).
//   - the audit event records the delegation chain: user, the agents named
//     in the token's act claim, then the calling agent.
//
// A user token that is present but invalid fails the request with 401, as an
// agent token does. Without one nothing changes: acting_for stays the
// caller's label and policy sees user.present == false.

// userTokenHeader carries the user's token.
const userTokenHeader = "X-Lelu-User-Token"

// resolveUser verifies X-Lelu-User-Token, if any, and updates req. Same
// return convention as resolveAgentActor.
func (h *Handler) resolveUser(ctx context.Context, r *http.Request, req *agentAuthorizeRequest) (int, string) {
	tok := strings.TrimSpace(r.Header.Get(userTokenHeader))
	if tok == "" {
		return 0, ""
	}
	if h.tokenVerifier == nil {
		return http.StatusUnauthorized, "user token: no issuer is trusted for user tokens; configure one with use: [user] in LELU_OIDC_ISSUERS_FILE or LELU_OIDC_ISSUERS"
	}
	id, err := h.tokenVerifier.Verify(ctx, tok, oidcverify.UseUser)
	if err != nil {
		return http.StatusUnauthorized, fmt.Sprintf("user token: %v", err)
	}
	if !sameTenant(id.Tenant, req.TenantID) {
		return http.StatusForbidden, fmt.Sprintf("user token: user %q from issuer %s belongs to tenant %q, not the request's tenant %q", id.ID, id.IssuerName, id.Tenant, req.TenantID)
	}
	if req.ActingFor != "" && req.ActingFor != id.ID {
		return http.StatusForbidden, fmt.Sprintf("acting_for %q does not match the user token's user %q", req.ActingFor, id.ID)
	}
	req.ActingFor = id.ID
	req.userIdentity = evaluator.Identity{
		Verified: true, Method: "oidc", ID: id.ID,
		Issuer: id.Issuer, IssuerName: id.IssuerName, Subject: id.Subject,
		Tenant: id.Tenant, Claims: id.Claims,
	}
	req.userAct = id.Act
	return 0, ""
}

// delegationChain builds the audit chain for req: the user, the agents the
// user token's act claim names (first delegate first), the agents whose
// delegation the call is made under, then the calling agent. The first agent
// is "agent", every later one "sub_agent". An act entry naming the calling
// agent itself is merged into the caller's link.
// Nil when the call names no user and no delegates.
func delegationChain(req agentAuthorizeRequest) []audit.DelegationLink {
	var chain []audit.DelegationLink
	switch {
	case req.userIdentity.Verified:
		chain = append(chain, audit.DelegationLink{Role: "user", ID: req.userIdentity.ID, Issuer: req.userIdentity.Issuer, Verified: true, Source: "token"})
	case req.ActingFor != "":
		chain = append(chain, audit.DelegationLink{Role: "user", ID: req.ActingFor, Source: "claimed"})
	}
	acts := req.userAct
	if n := len(acts); n > 0 && (acts[n-1].Subject == req.Actor || (req.agentIdentity.Subject != "" && acts[n-1].Subject == req.agentIdentity.Subject)) {
		acts = acts[:n-1]
	}
	for _, a := range acts {
		chain = append(chain, audit.DelegationLink{ID: a.Subject, Issuer: a.Issuer, Verified: true, Source: "act"})
	}
	if req.delegation != nil {
		links := req.delegation.Delegation.Links
		for i, l := range links {
			id := l.TokenID
			if i == len(links)-1 {
				id = req.delegation.ID
			}
			chain = append(chain, audit.DelegationLink{ID: l.Delegator, Issuer: l.Issuer, Verified: l.Verified, Source: "delegation", TokenID: id})
		}
	}
	if len(chain) == 0 {
		return nil
	}
	caller := audit.DelegationLink{ID: req.Actor, Issuer: req.agentIdentity.Issuer, Verified: req.actorVerified, Source: "claimed"}
	switch req.agentIdentity.Method {
	case "oidc":
		caller.Source = "token"
	case "registry", "agent_key":
		caller.Source = req.agentIdentity.Method
	}
	chain = append(chain, caller)
	agents := 0
	for i := range chain {
		if chain[i].Role == "user" {
			continue
		}
		if agents == 0 {
			chain[i].Role = "agent"
		} else {
			chain[i].Role = "sub_agent"
		}
		agents++
	}
	return chain
}
