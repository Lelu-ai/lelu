package server

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/observability"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

// Delegated calls.
//
// POST /v1/agent/delegate gives one agent a token that names the actions
// another agent delegated to it. The sub-agent sends that token in
// X-Lelu-Delegation-Token, and its call is then allowed only when all of
// these allow it:
//
//   - its own policy, as without the token
//   - the granted actions of every delegation in the chain
//   - the policy of every delegator in the chain, evaluated for this call
//
// So a delegation only ever narrows. The delegators' policies are evaluated
// on each call rather than when the token is issued, because a rule can
// depend on the call's arguments, and because a policy can change while the
// token is live.
//
// The engine can't tell that a call without the header was delegated. What
// limits an agent that leaves it out is its own policy.

// delegationTokenHeader carries a token from POST /v1/agent/delegate.
const delegationTokenHeader = "X-Lelu-Delegation-Token"

// resolveDelegation verifies X-Lelu-Delegation-Token, if any, and sets
// req.delegation. Same return convention as resolveAgentActor, which calls it
// once the actor and the user are known. On /v1/agent/delegate the actor is
// the delegator, so there it verifies the token a nested delegation is made
// from.
func (h *Handler) resolveDelegation(ctx context.Context, r *http.Request, req *agentAuthorizeRequest) (int, string) {
	tok := strings.TrimSpace(r.Header.Get(delegationTokenHeader))
	if tok == "" {
		return 0, ""
	}
	if h.tokenSvc == nil {
		return http.StatusUnauthorized, "delegation token: this engine does not issue tokens"
	}
	claims, err := h.tokenSvc.ValidateDelegationToken(ctx, tok)
	if err != nil {
		return http.StatusUnauthorized, fmt.Sprintf("delegation token: %v", err)
	}
	d := claims.Delegation
	if !sameTenant(d.TenantID, req.TenantID) {
		return http.StatusForbidden, fmt.Sprintf("delegation token: issued for tenant %q, not the request's tenant %q", d.TenantID, req.TenantID)
	}
	// can_delegate names agents by their agent_scopes name, so a verified
	// agent may match on that instead of its ID.
	if d.Delegatee != req.Actor && (req.policyScope == "" || d.Delegatee != req.policyScope) {
		return http.StatusForbidden, fmt.Sprintf("delegation token: issued to agent %q, not %q", d.Delegatee, req.Actor)
	}
	if claims.ActingFor != "" && claims.ActingFor != req.ActingFor {
		return http.StatusForbidden, fmt.Sprintf("delegation token: issued for calls with acting_for %q, not %q", claims.ActingFor, req.ActingFor)
	}
	req.delegation = claims
	return 0, ""
}

// delegationVerdict is what the delegation chain says about one call.
type delegationVerdict struct {
	outcome           decisionOutcome
	reason            string
	approvalsRequired int
	reviewSLA         time.Duration
}

// checkDelegation decides a delegated call against the chain in
// req.delegation. call is the evaluator request the agent's own policy
// decided, and own that decision. A call without a delegation is allowed.
func (h *Handler) checkDelegation(ctx context.Context, req agentAuthorizeRequest, call evaluator.AgentAuthRequest, own *evaluator.Decision) delegationVerdict {
	v := delegationVerdict{outcome: outcomeAllow}
	if req.delegation == nil {
		return v
	}
	links := req.delegation.Delegation.Links
	// Scope first: it is the clearest reason to give for a denial.
	for _, l := range links {
		if !evaluator.MatchAnyPattern(l.Actions, req.Action) {
			return delegationVerdict{outcome: outcomeDeny, reason: fmt.Sprintf("action %q is outside what %q delegated (%s)", req.Action, l.Delegator, strings.Join(l.Actions, ", "))}
		}
	}
	for _, l := range links {
		o, reason, dec := h.delegatorVerdict(ctx, l, call)
		if o == outcomeAllow || sameRuleDecision(own, dec) {
			continue
		}
		if dec != nil && dec.RequiresHumanReview {
			v.approvalsRequired = max(v.approvalsRequired, dec.ApprovalsRequired)
			if dec.ReviewSLA > 0 && (v.reviewSLA == 0 || dec.ReviewSLA < v.reviewSLA) {
				v.reviewSLA = dec.ReviewSLA
			}
		}
		if moreRestrictive(v.outcome, o) != v.outcome {
			v.outcome = o
			v.reason = fmt.Sprintf("delegated by %q, whose own policy says: %s", l.Delegator, reason)
		}
	}
	return v
}

// delegatorVerdict evaluates the call as if the delegator had made it. dec is
// nil when the policy was not reached.
func (h *Handler) delegatorVerdict(ctx context.Context, l tokens.DelegationLink, call evaluator.AgentAuthRequest) (decisionOutcome, string, *evaluator.Decision) {
	// An agent suspended or revoked after delegating has nothing to lend.
	if l.Method == "registry" && h.identityReg != nil {
		a, err := h.identityReg.Get(ctx, l.Delegator)
		if err != nil {
			return outcomeDeny, fmt.Sprintf("the delegator could not be looked up: %v", err), nil
		}
		if a.Status != identity.AgentStatusActive {
			return outcomeDeny, fmt.Sprintf("the delegator is %s", a.Status), nil
		}
	}
	call.Actor, call.PolicyScope = l.Delegator, l.PolicyScope
	// The token carries how the delegator was proven but not its token's
	// claims. A condition on a missing claim fails strict: a deny or review
	// rule applies, an allow rule does not.
	call.Agent = evaluator.Identity{}
	call.TrustTier = observability.TrustTierSupervised
	if l.Verified {
		call.Agent = evaluator.Identity{
			Verified: true, Method: l.Method, ID: l.Delegator,
			Issuer: l.Issuer, IssuerName: l.IssuerName, Subject: l.Subject, Tenant: call.TenantID,
		}
		if h.reputationMgr != nil {
			call.TrustTier = h.reputationMgr.GetTrustTier(ctx, l.Delegator)
		}
	}
	dec, err := h.eval.EvaluateAgent(ctx, call)
	if err != nil {
		return outcomeDeny, fmt.Sprintf("the delegator's policy could not be evaluated: %v", err), nil
	}
	if dec.Compute {
		return outcomeDeny, fmt.Sprintf("the delegator may only run %q instead: %s", dec.SafeTool, dec.Reason), dec
	}
	return evaluatorOutcome(dec.Allowed, dec.RequiresHumanReview, dec.DowngradedScope), dec.Reason, dec
}

// sameRuleDecision reports whether the delegator's decision asks for nothing
// the agent's own decision doesn't: the same redirect, or a review by the
// same named rule. Policy-wide rules apply to both agents, and counting them
// twice would block the redirect and keep a standing grant from covering the
// review.
func sameRuleDecision(own, delegator *evaluator.Decision) bool {
	if own == nil || delegator == nil {
		return false
	}
	if own.Compute && delegator.Compute {
		return own.SafeTool == delegator.SafeTool && reflect.DeepEqual(own.SafeArgs, delegator.SafeArgs)
	}
	return own.RequiresHumanReview && delegator.RequiresHumanReview &&
		own.DowngradedScope == "" && delegator.DowngradedScope == "" &&
		own.MatchedRule != "" && own.MatchedRule != "default" && own.MatchedRule == delegator.MatchedRule
}

// nextDelegation builds the delegation claim for a token that ident, the
// delegator, gives to delegatee. When ident itself acts under a delegation,
// the new one is made from it and may not go beyond it. The message is set
// when the delegation is refused.
func nextDelegation(ident agentAuthorizeRequest, delegatee string, actions []string) (tokens.Delegation, string) {
	d := tokens.Delegation{TenantID: ident.TenantID, Delegatee: delegatee}
	if len(actions) == 0 {
		return d, "the delegation grants no actions: list them in the can_delegate rule's scoped_to"
	}
	if parent := ident.delegation; parent != nil {
		d.Links = append(d.Links, parent.Delegation.Links...)
		last := &d.Links[len(d.Links)-1]
		last.TokenID = parent.ID
		if len(d.Links) >= tokens.MaxDelegationDepth {
			return d, fmt.Sprintf("a delegation chain may hold at most %d delegations", tokens.MaxDelegationDepth)
		}
		// Every link is checked again on each call; refusing here gives the
		// caller the reason early.
		for _, a := range actions {
			if !delegationCovers(last.Actions, a) {
				return d, fmt.Sprintf("%q is outside what %q delegated to %q (%s)", a, last.Delegator, ident.Actor, strings.Join(last.Actions, ", "))
			}
		}
	}
	d.Links = append(d.Links, tokens.DelegationLink{
		Delegator:   ident.Actor,
		PolicyScope: ident.policyScope,
		Verified:    ident.actorVerified,
		Method:      ident.agentIdentity.Method,
		Issuer:      ident.agentIdentity.Issuer,
		IssuerName:  ident.agentIdentity.IssuerName,
		Subject:     ident.agentIdentity.Subject,
		Actions:     actions,
	})
	return d, ""
}

// delegationCovers reports whether granted covers action. A wildcard is
// covered only by the same wildcard or "*".
func delegationCovers(granted []string, action string) bool {
	for _, g := range granted {
		if g == action || g == "*" {
			return true
		}
	}
	return !strings.Contains(action, "*") && evaluator.MatchAnyPattern(granted, action)
}
