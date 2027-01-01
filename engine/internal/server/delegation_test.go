package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

// worker's own policy allows everything in these tests, so whatever is
// refused under a delegation is refused because of the delegation.
const delegationPolicy = `
version: "1.0"
rules:
  - id: shared-review
    match: read_ledger
    decision: human_review
    reason: ledger reads need a person
  - id: shared-redirect
    match: read_raw
    decision: compute
    safe_tool: read_summary
  - id: lead-large-reports
    match: read_report
    actor: lead
    when: args.rows > 500
    decision: deny
    reason: lead may not read large reports
  - id: lead-contracts
    match: read_contract
    actor: lead
    decision: human_review
    approvals_required: 2
    reason: lead needs two people for contracts
  - id: lead-redirect
    match: read_salary
    actor: lead
    decision: compute
    safe_tool: read_salary_bands
  - id: worker-contracts
    match: read_contract
    actor: worker
    decision: allow
roles:
  limited:
    allow: [read_invoice, read_report]
  everything:
    allow: ["*"]
agent_scopes:
  lead:
    inherits: limited
    can_delegate:
      - to: worker
        scoped_to: ["read_invoice", "read_report", "read_ledger", "read_raw", "read_contract", "read_salary", "read_secret_plan"]
        max_ttl_seconds: 300
      - to: reader
        scoped_to: ["read_invoice"]
      - to: nobody
  wild:
    inherits: everything
    can_delegate:
      - to: worker
        scoped_to: ["read_*"]
  worker:
    inherits: everything
    can_delegate:
      - to: helper
        scoped_to: ["read_invoice", "read_report", "send_report"]
        max_ttl_seconds: 300
  helper:
    inherits: everything
    can_delegate:
      - to: helper
        scoped_to: ["read_invoice"]
  reader:
    inherits: everything
`

func under(tok string) map[string]string { return map[string]string{delegationTokenHeader: tok} }

// grant delegates actions from delegator to delegatee and returns the response.
func (o *oidcHarness) grant(t *testing.T, headers map[string]string, delegator, delegatee string, actions ...string) map[string]any {
	t.Helper()
	code, out := o.delegate(t, headers, map[string]any{"delegator": delegator, "delegatee": delegatee, "scoped_to": actions, "ttl_seconds": 120})
	require.Equal(t, http.StatusOK, code, out)
	return out
}

func (o *oidcHarness) do(t *testing.T, method, path, key string, body any) (int, map[string]any) {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	o.srv.ServeHTTP(rec, r)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestDelegation_LimitsCallsToTheGrantedActions(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	tok := o.grant(t, nil, "lead", "worker", "read_invoice")["token"].(string)

	code, out := o.authorize(t, under(tok), map[string]any{"actor": "worker", "action": "read_invoice"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["allowed"], out)

	// lead and worker may both do this; lead did not delegate it.
	code, out = o.authorize(t, under(tok), map[string]any{"actor": "worker", "action": "read_report", "args": map[string]any{"rows": 1}})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, false, out["allowed"], out)
	require.Equal(t, false, out["requires_human_review"], out)
	require.Contains(t, out["reason"], `outside what "lead" delegated`)

	// Without the token the agent's own policy decides, as before.
	_, out = o.authorize(t, nil, map[string]any{"actor": "worker", "action": "read_report", "args": map[string]any{"rows": 1}})
	require.Equal(t, true, out["allowed"], out)
}

func TestDelegation_WildcardGrant(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	tok := o.grant(t, nil, "wild", "worker", "read_*")["token"].(string)
	_, out := o.authorize(t, under(tok), map[string]any{"actor": "worker", "action": "ReadInvoice"})
	require.Equal(t, true, out["allowed"], out)
	_, out = o.authorize(t, under(tok), map[string]any{"actor": "worker", "action": "list_invoices"})
	require.Equal(t, false, out["allowed"], out)
}

func TestDelegation_NeverAddsToTheAgentsOwnPolicy(t *testing.T) {
	policy := strings.Replace(delegationPolicy, "  reader:\n    inherits: everything", "  reader:\n    inherits: nothing", 1)
	policy = strings.Replace(policy, "roles:\n", "roles:\n  nothing:\n    allow: [list_menus]\n", 1)
	o := newOIDCHarness(t, "", policy)
	tok := o.grant(t, nil, "lead", "reader", "read_invoice")["token"].(string)
	_, out := o.authorize(t, under(tok), map[string]any{"actor": "reader", "action": "read_invoice"})
	require.Equal(t, false, out["allowed"], out)
	require.Contains(t, out["reason"], "not in inherited role")
}

// An agent can't lend what it doesn't have. Checked on the call, because the
// delegator's rules can depend on the arguments.
func TestDelegation_DelegatorsPolicyAppliesToTheCall(t *testing.T) {
	for _, tc := range []struct {
		name, action    string
		args            map[string]any
		allowed, review bool
		reason          string
	}{
		{"delegator may", "read_report", map[string]any{"rows": 10}, true, false, ""},
		{"argument rule denies the delegator", "read_report", map[string]any{"rows": 501}, false, false, "lead may not read large reports"},
		{"not in the delegator's role", "read_secret_plan", nil, false, false, `delegated by "lead"`},
		{"delegator needs review", "read_contract", nil, false, true, "lead needs two people for contracts"},
		{"delegator may only run a redirect", "read_salary", nil, false, false, "read_salary_bands"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, confidence := range []any{0.99, nil} { // nil: no signal, allowed only to get stricter
				o := newOIDCHarness(t, "", delegationPolicy)
				tok := o.grant(t, nil, "lead", "worker", tc.action)["token"].(string)
				body := map[string]any{"actor": "worker", "action": tc.action, "args": tc.args, "confidence": confidence}
				code, out := o.authorize(t, under(tok), body)
				require.Equal(t, http.StatusOK, code, out)
				if confidence == nil {
					require.Equal(t, false, out["allowed"], out)
					if !tc.allowed && !tc.review {
						require.Contains(t, out["reason"], tc.reason)
					}
					continue
				}
				require.Equal(t, tc.allowed, out["allowed"], out)
				require.Equal(t, tc.review, out["requires_human_review"], out)
				require.Contains(t, out["reason"], tc.reason)

				// The same call without the delegation is the worker's own.
				_, out = o.authorize(t, nil, body)
				require.Equal(t, true, out["allowed"], out)
			}
		})
	}
}

// With CONFIDENCE_MISSING_MODE=review an explicit allow rule lets a call
// through without a signal. The delegator's policy still applies there.
func TestDelegation_MissingSignalReviewMode(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	o.h.confCfg.MissingSignalMode = MissingConfidenceReview
	call := func(h map[string]string) map[string]any {
		_, out := o.authorize(t, h, map[string]any{"actor": "worker", "action": "read_contract", "confidence": nil})
		return out
	}
	require.Equal(t, true, call(nil)["allowed"])

	tok := o.grant(t, nil, "lead", "worker", "read_contract")["token"].(string)
	out := call(under(tok))
	require.Equal(t, false, out["allowed"], out)
	require.Equal(t, true, out["requires_human_review"], out)
	require.Contains(t, out["reason"], "lead needs two people")
	item, err := o.h.queue.Get(context.Background(), out["review_id"].(string))
	require.NoError(t, err)
	require.Equal(t, 2, item.ApprovalsRequired)
	require.False(t, item.GrantEligible)

	other := o.grant(t, nil, "lead", "worker", "read_invoice")["token"].(string)
	out = call(under(other))
	require.Equal(t, false, out["allowed"], out)
	require.Equal(t, false, out["requires_human_review"], out)
}

func TestDelegation_DelegatorsReviewKeepsItsQuorumAndRefusesGrants(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	tok := o.grant(t, nil, "lead", "worker", "read_contract")["token"].(string)
	_, out := o.authorize(t, under(tok), map[string]any{"actor": "worker", "action": "read_contract"})
	item, err := o.h.queue.Get(context.Background(), out["review_id"].(string))
	require.NoError(t, err)
	require.Equal(t, 2, item.ApprovalsRequired)
	require.False(t, item.GrantEligible)
	require.Empty(t, item.ReputationActor)
	var checks []string
	for _, c := range item.Why.Checks {
		checks = append(checks, c.Check)
	}
	require.Contains(t, checks, "delegation")
}

// A policy-wide rule decides the same for both agents. It counts once, so a
// standing grant still covers the review and a redirect still works.
func TestDelegation_SharedRulesCountOnce(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	tok := o.grant(t, nil, "lead", "worker", "read_ledger", "read_raw")["token"].(string)
	ledger := map[string]any{"actor": "worker", "action": "read_ledger"}

	_, out := o.authorize(t, under(tok), ledger)
	require.Equal(t, true, out["requires_human_review"], out)
	code, res := o.do(t, http.MethodPost, "/v1/queue/"+out["review_id"].(string)+"/approve", "reviewer-alice-secret-1", map[string]any{"scope": "action", "ttl_seconds": 60})
	require.Equal(t, http.StatusOK, code, res)
	_, out = o.authorize(t, under(tok), ledger)
	require.Equal(t, true, out["allowed"], out)
	require.Contains(t, out["reason"], "standing grant")

	_, out = o.authorize(t, under(tok), map[string]any{"actor": "worker", "action": "read_raw"})
	require.Equal(t, "read_summary", out["redirect"].(map[string]any)["tool"], out)

	// A grant never covers an action outside the delegation.
	narrow := o.grant(t, nil, "lead", "worker", "read_invoice")["token"].(string)
	_, out = o.authorize(t, under(narrow), ledger)
	require.Equal(t, false, out["allowed"], out)
	require.Equal(t, false, out["requires_human_review"], out)
}

func TestDelegation_RefusesTokensThatDontFitTheCall(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	good := o.grant(t, nil, "lead", "worker", "read_invoice")
	// A capability token, signed with the same key, is not a delegation.
	code, minted := o.do(t, http.MethodPost, "/v1/tokens/mint", readerKey, map[string]any{"scope": "read_invoice", "ttl_seconds": 60})
	require.Equal(t, http.StatusOK, code, minted)
	_, forUser := o.delegate(t, nil, map[string]any{"delegator": "lead", "scoped_to": []string{"read_invoice"}, "acting_for": "ann"})
	forged, err := tokens.New(tokens.Config{SigningKey: "another-key-of-at-least-32-characters"}).MintDelegationToken(context.Background(),
		tokens.Delegation{Delegatee: "worker", Links: []tokens.DelegationLink{{Delegator: "wild", Actions: []string{"*"}}}}, "", time.Minute)
	require.NoError(t, err)

	for _, tc := range []struct {
		name, token string
		body        map[string]any
		code        int
		err         string
	}{
		{"garbage", "x.y.z", nil, http.StatusUnauthorized, "delegation token"},
		{"another key", forged.Token, nil, http.StatusUnauthorized, "delegation token"},
		{"capability token", minted["token"].(string), nil, http.StatusUnauthorized, "not a delegation token"},
		{"another agent", good["token"].(string), map[string]any{"actor": "helper"}, http.StatusForbidden, `issued to agent "worker"`},
		{"another tenant", good["token"].(string), map[string]any{"tenant_id": "t2"}, http.StatusForbidden, "tenant"},
		{"no user", forUser["token"].(string), nil, http.StatusForbidden, `acting_for "ann"`},
		{"another user", forUser["token"].(string), map[string]any{"acting_for": "bob"}, http.StatusForbidden, `acting_for "ann"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{"actor": "worker", "action": "read_invoice"}
			for k, v := range tc.body {
				body[k] = v
			}
			code, out := o.authorize(t, under(tc.token), body)
			require.Equal(t, tc.code, code, out)
			require.Contains(t, out["error"], tc.err)
		})
	}

	code, out := o.authorize(t, under(forUser["token"].(string)), map[string]any{"actor": "worker", "action": "read_invoice", "acting_for": "ann"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["allowed"], out)
}

func TestDelegation_TheDelegatingAgentCanRevoke(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	g := o.grant(t, nil, "lead", "worker", "read_invoice")
	call := map[string]any{"actor": "worker", "action": "read_invoice"}
	code, out := o.authorize(t, under(g["token"].(string)), call)
	require.Equal(t, http.StatusOK, code, out)

	code, out = o.do(t, http.MethodDelete, "/v1/tokens/"+g["token_id"].(string), readerKey, nil)
	require.Equal(t, http.StatusOK, code, out)
	code, out = o.authorize(t, under(g["token"].(string)), call)
	require.Equal(t, http.StatusUnauthorized, code, out)
}

func TestDelegation_Nested(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	first := o.grant(t, nil, "lead", "worker", "read_invoice", "read_report")
	parent := under(first["token"].(string))

	// worker's own rule allows send_report, but lead never delegated it.
	code, out := o.delegate(t, parent, map[string]any{"delegator": "worker", "delegatee": "helper", "scoped_to": []string{"send_report"}})
	require.Equal(t, http.StatusForbidden, code, out)
	require.Contains(t, out["reason"], `outside what "lead" delegated`)
	// Only the agent the token was issued to can delegate from it.
	code, out = o.delegate(t, parent, map[string]any{"delegator": "helper", "delegatee": "helper", "scoped_to": []string{"read_invoice"}})
	require.Equal(t, http.StatusForbidden, code, out)

	// The child asks for longer than the parent has left.
	code, second := o.delegate(t, parent, map[string]any{"delegator": "worker", "delegatee": "helper", "scoped_to": []string{"read_report"}, "ttl_seconds": 300})
	require.Equal(t, http.StatusOK, code, second)
	require.LessOrEqual(t, second["expires_at"], first["expires_at"])
	child := under(second["token"].(string))

	_, out = o.authorize(t, child, map[string]any{"actor": "helper", "action": "read_report", "args": map[string]any{"rows": 10}})
	require.Equal(t, true, out["allowed"], out)
	// The first delegator's policy holds two steps down.
	_, out = o.authorize(t, child, map[string]any{"actor": "helper", "action": "read_report", "args": map[string]any{"rows": 501}})
	require.Equal(t, false, out["allowed"], out)
	require.Contains(t, out["reason"], "lead may not read large reports")

	// Revoking the first delegation ends the second.
	code, out = o.do(t, http.MethodDelete, "/v1/tokens/"+first["token_id"].(string), readerKey, nil)
	require.Equal(t, http.StatusOK, code, out)
	code, out = o.authorize(t, child, map[string]any{"actor": "helper", "action": "read_report", "args": map[string]any{"rows": 10}})
	require.Equal(t, http.StatusUnauthorized, code, out)
	require.Contains(t, out["error"], `delegation by "lead"`)

	evs := o.auditEvents(t)
	var chain []audit.DelegationLink
	for _, e := range evs {
		if e.Actor == "helper" && e.Decision == "allowed" {
			chain = e.DelegationChain
		}
	}
	require.Equal(t, []audit.DelegationLink{
		{Role: "agent", ID: "lead", Source: "delegation", TokenID: first["token_id"].(string)},
		{Role: "sub_agent", ID: "worker", Source: "delegation", TokenID: second["token_id"].(string)},
		{Role: "sub_agent", ID: "helper", Source: "claimed"},
	}, chain)
}

func TestDelegation_DepthIsCapped(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	h := map[string]string{}
	for i := 0; i < tokens.MaxDelegationDepth; i++ {
		h = under(o.grant(t, h, "helper", "helper", "read_invoice")["token"].(string))
	}
	_, out := o.authorize(t, h, map[string]any{"actor": "helper", "action": "read_invoice"})
	require.Equal(t, true, out["allowed"], out)
	code, out := o.delegate(t, h, map[string]any{"delegator": "helper", "delegatee": "helper", "scoped_to": []string{"read_invoice"}})
	require.Equal(t, http.StatusForbidden, code, out)
	require.Contains(t, out["reason"], "at most")
}

func TestDelegation_RefusesAnEmptyGrant(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	code, out := o.delegate(t, nil, map[string]any{"delegator": "lead", "delegatee": "nobody"})
	require.Equal(t, http.StatusForbidden, code, out)
	require.Contains(t, out["reason"], "scoped_to")
	require.Nil(t, out["token"])
}

// Suspending an agent ends what it delegated, not only its own calls.
func TestDelegation_SuspendedDelegator(t *testing.T) {
	o := newOIDCHarness(t, "", delegationPolicy)
	reg, err := identity.New(identity.Config{DB: openReputationDB(t)})
	require.NoError(t, err)
	o.h.SetIdentityRegistry(reg)
	ctx := context.Background()
	a, err := reg.Register(ctx, identity.RegisterRequest{TenantID: "default", Name: "lead", AgentType: identity.AgentTypeAutonomous, Metadata: map[string]any{"policy_scope": "lead"}})
	require.NoError(t, err)
	at, err := reg.IssueToken(ctx, a.ID)
	require.NoError(t, err)
	g := o.grant(t, map[string]string{"X-Lelu-Agent-Token": at.Token}, a.ID, "worker", "read_invoice")
	require.Equal(t, true, g["delegator_verified"])

	call := map[string]any{"actor": "worker", "action": "read_invoice"}
	_, out := o.authorize(t, under(g["token"].(string)), call)
	require.Equal(t, true, out["allowed"], out)
	require.NoError(t, reg.SetStatus(ctx, a.ID, identity.AgentStatusSuspended))
	_, out = o.authorize(t, under(g["token"].(string)), call)
	require.Equal(t, false, out["allowed"], out)
	require.Contains(t, out["reason"], "suspended")
}

func TestDelegationCovers(t *testing.T) {
	for _, tc := range []struct {
		granted []string
		action  string
		want    bool
	}{
		{[]string{"read_*"}, "read_invoice", true},
		{[]string{"read_*"}, "read_*", true},
		{[]string{"*"}, "send_*", true},
		{[]string{"read_invoice"}, "read_*", false},
		{[]string{"read_*"}, "*", false},
		{[]string{"read_*"}, "send_report", false},
	} {
		require.Equal(t, tc.want, delegationCovers(tc.granted, tc.action), "%v %s", tc.granted, tc.action)
	}
}
