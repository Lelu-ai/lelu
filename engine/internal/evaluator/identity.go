package evaluator

// Verified identity in policy (#230).
//
// The engine tells the policy who proved the call, so a rule can depend on
// the agent's verified claims rather than on a name the caller chose:
//
//	CEL (when:)   agent.verified, agent.claims.repository == "acme/deploy"
//	Rego          input.agent.verified, input.agent.claims.repository
//	Cedar         context.agent.verified, context.agent.claims.repository
//
// agent has these fields, all always present:
//
//	verified     bool    the actor was proven by a token or a named agent key
//	method       string  "oidc" (a token from a trusted issuer), "registry"
//	                     (a Lelu agent token), "agent_key", or "" (unverified)
//	id           string  the actor name the decision is made for
//	issuer       string  the token's iss ("" without a token)
//	issuer_name  string  the issuer's configured name
//	subject      string  the token's sub
//	tenant       string  the tenant the identity belongs to
//	claims       map     the verified token's claims ({} without one)
//
// Without a token claims is empty, so agent.claims.x is a missing key: a
// deny or review rule that reads it applies, an allow rule does not (see
// when.go). Use has(agent.claims.x) to test for a claim on purpose.

// Identity is a verified (or unverified) principal as policy sees it.
type Identity struct {
	Verified   bool
	Method     string
	ID         string
	Issuer     string
	IssuerName string
	Subject    string
	Tenant     string
	Claims     map[string]interface{}
}

// policyMap is the identity as the policy input map.
func (i Identity) policyMap() map[string]interface{} {
	claims := i.Claims
	if claims == nil {
		claims = map[string]interface{}{}
	}
	return map[string]interface{}{
		"verified":    i.Verified,
		"method":      i.Method,
		"id":          i.ID,
		"issuer":      i.Issuer,
		"issuer_name": i.IssuerName,
		"subject":     i.Subject,
		"tenant":      i.Tenant,
		"claims":      claims,
	}
}

// userPolicyMap is req.User for policy (#231): the identity fields plus
// present, true when a verified user token came with the call.
func (r AgentAuthRequest) userPolicyMap() map[string]interface{} {
	m := r.User.policyMap()
	m["present"] = r.User.Verified
	return m
}

// agentPolicyMap is req.Agent for policy. When the engine set nothing (a
// direct caller of the evaluator), id is still the actor.
func (r AgentAuthRequest) agentPolicyMap() map[string]interface{} {
	a := r.Agent
	if a.ID == "" {
		a.ID = r.Actor
	}
	return a.policyMap()
}
