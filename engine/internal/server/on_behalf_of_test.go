package server

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify/oidctest"
)

// On-behalf-of authorization (#231).

const oboServerPolicy = `
version: "1.0"
rules:
  - id: background-tag_tickets-need-review
    match: tag_ticket
    when: context.user_absent
    decision: human_review
    reason: "tag_ticket with no user present"
roles:
  support:
    allow: [tag_ticket, "read_*"]
agent_scopes:
  reader:
    inherits: support
user_permissions:
  roles_claim: groups
  roles:
    billing:
      allow: [tag_ticket, "read_*"]
    viewers:
      allow: ["read_*"]
`

// newOBOHarness trusts one issuer for agents and a second one for users.
func newOBOHarness(t *testing.T) (*oidcHarness, *oidctest.TestIssuer) {
	t.Helper()
	idp := oidctest.NewTestIssuer()
	t.Cleanup(idp.Close)
	o := newOIDCHarness(t, "", oboServerPolicy,
		oidcverify.IssuerConfig{Name: "ci", Actor: "{sub}", PolicyScope: "reader"},
		oidcverify.IssuerConfig{Name: "idp", Issuer: idp.URL(), Use: []string{"user"}, User: "{email}"},
	)
	return o, idp
}

func userToken(idp *oidctest.TestIssuer, email string, groups []string, extra map[string]any) string {
	c := map[string]any{"sub": "u-" + email, "email": email, "aud": oidcAud, "groups": groups}
	for k, v := range extra {
		c[k] = v
	}
	return idp.Sign(idp.Key(), c)
}

func TestOnBehalfOf_Intersection(t *testing.T) {
	o, idp := newOBOHarness(t)

	// Both allow.
	code, out := o.authorize(t, map[string]string{userTokenHeader: userToken(idp, "ann@acme.test", []string{"billing"}, nil)},
		map[string]any{"actor": "reader", "action": "tag_ticket"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["allowed"], out)
	require.Equal(t, true, out["user_verified"])

	// The agent may tag_ticket, the user may only read: denied.
	code, out = o.authorize(t, map[string]string{userTokenHeader: userToken(idp, "bob@acme.test", []string{"viewers"}, nil)},
		map[string]any{"actor": "reader", "action": "tag_ticket"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, false, out["allowed"])
	require.Equal(t, false, out["requires_human_review"])
	require.Contains(t, out["reason"], `user "bob@acme.test" may not "tag_ticket"`)

	// The user may tag_ticket, the agent may not delete: denied.
	code, out = o.authorize(t, map[string]string{userTokenHeader: userToken(idp, "ann@acme.test", []string{"billing"}, nil)},
		map[string]any{"actor": "reader", "action": "delete_account"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, false, out["allowed"])
}

func TestOnBehalfOf_AbsentUserAndDefaultUnchanged(t *testing.T) {
	o, _ := newOBOHarness(t)
	// No user token: the absent-user rule routes the tag_ticket to review.
	code, out := o.authorize(t, nil, map[string]any{"actor": "reader", "action": "tag_ticket"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["requires_human_review"], out)
	require.Nil(t, out["user_verified"])

	// A read with no user token is allowed as before (absent_user defaults
	// to allow), and a self-reported acting_for is still accepted.
	code, out = o.authorize(t, nil, map[string]any{"actor": "reader", "action": "read_invoice", "acting_for": "someone"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["allowed"], out)
}

func TestOnBehalfOf_TokenChecks(t *testing.T) {
	o, idp := newOBOHarness(t)
	good := userToken(idp, "ann@acme.test", []string{"billing"}, nil)

	// acting_for must name the token's user.
	code, out := o.authorize(t, map[string]string{userTokenHeader: good},
		map[string]any{"actor": "reader", "action": "read_x", "acting_for": "mallory@acme.test"})
	require.Equal(t, http.StatusForbidden, code, out)
	require.Contains(t, out["error"], "does not match the user token")
	code, out = o.authorize(t, map[string]string{userTokenHeader: good},
		map[string]any{"actor": "reader", "action": "read_x", "acting_for": "ann@acme.test"})
	require.Equal(t, http.StatusOK, code, out)

	bad := map[string]string{
		"expired": idp.Sign(idp.Key(), map[string]any{"sub": "u", "email": "a@b", "aud": oidcAud,
			"iat": time.Now().Add(-2 * time.Hour).Unix(), "exp": time.Now().Add(-time.Hour).Unix()}),
		"wrong audience": idp.Sign(idp.Key(), map[string]any{"sub": "u", "email": "a@b", "aud": "other"}),
		// The agent issuer is not trusted for users.
		"agent issuer": o.ti.Sign(o.ti.Key(), map[string]any{"sub": "u", "email": "a@b", "aud": oidcAud}),
		"garbage":      "x.y.z",
	}
	for name, tok := range bad {
		t.Run(name, func(t *testing.T) {
			code, out := o.authorize(t, map[string]string{userTokenHeader: tok}, map[string]any{"actor": "reader", "action": "read_x"})
			require.Equal(t, http.StatusUnauthorized, code, out)
			require.Contains(t, out["error"], "user token")
		})
	}
}

func TestOnBehalfOf_UserTokenWithoutTrustedIssuers(t *testing.T) {
	_, srv := newActorBindingServer(t, false)
	code, out := authorizeWith(t, srv, readerKey, "", map[string]any{"actor": "reader", "action": "read_invoice"})
	require.Equal(t, http.StatusOK, code, out)

	o := &oidcHarness{srv: srv}
	code, out = o.authorize(t, map[string]string{userTokenHeader: "a.b.c"}, map[string]any{"actor": "reader", "action": "read_invoice"})
	require.Equal(t, http.StatusUnauthorized, code, out)
	require.Contains(t, out["error"], "no issuer is trusted for user tokens")
}

func TestOnBehalfOf_DelegationChainInAudit(t *testing.T) {
	o, idp := newOBOHarness(t)
	agentTok := o.ti.Sign(o.ti.Key(), map[string]any{"sub": "billing-sub-agent", "aud": oidcAud})
	// A token-exchange style user token: ann, acted for by the planner,
	// which handed the work to the billing sub-agent (the caller).
	userTok := userToken(idp, "ann@acme.test", []string{"billing"}, map[string]any{
		"act": map[string]any{"sub": "billing-sub-agent", "act": map[string]any{"sub": "planner", "iss": "https://agents.acme.test"}},
	})
	code, out := o.authorize(t, map[string]string{"X-Lelu-Agent-Token": agentTok, userTokenHeader: userTok},
		map[string]any{"action": "read_invoice"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["allowed"], out)

	// And one with only a claimed acting_for.
	code, out = o.authorize(t, nil, map[string]any{"actor": "reader", "action": "read_invoice", "acting_for": "carol"})
	require.Equal(t, http.StatusOK, code, out)

	// And one with no user at all: no chain.
	code, out = o.authorize(t, nil, map[string]any{"actor": "reader", "action": "read_invoice"})
	require.Equal(t, http.StatusOK, code, out)

	evs := o.auditEvents(t)
	require.Len(t, evs, 3)
	require.Equal(t, []audit.DelegationLink{
		{Role: "user", ID: "ann@acme.test", Issuer: idp.URL(), Verified: true, Source: "token"},
		{Role: "agent", ID: "planner", Issuer: "https://agents.acme.test", Verified: true, Source: "act"},
		{Role: "sub_agent", ID: "billing-sub-agent", Issuer: o.ti.URL(), Verified: true, Source: "token"},
	}, evs[0].DelegationChain)
	require.Equal(t, []audit.DelegationLink{
		{Role: "user", ID: "carol", Source: "claimed"},
		{Role: "agent", ID: "reader", Verified: true, Source: "agent_key"},
	}, evs[1].DelegationChain)
	require.Nil(t, evs[2].DelegationChain)
}

func TestOnBehalfOf_MissingSignalPathIntersectsAndAudits(t *testing.T) {
	o, idp := newOBOHarness(t)
	o.h.confCfg.MissingSignalMode = MissingConfidenceReview
	// No confidence: the policy is consulted at full confidence first, and
	// the user's lack of permission makes it a deny, not a review.
	body := map[string]any{"actor": "reader", "action": "tag_ticket", "confidence": nil}
	code, out := o.authorize(t, map[string]string{userTokenHeader: userToken(idp, "bob@acme.test", []string{"viewers"}, nil)}, body)
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, false, out["allowed"], out)
	require.Equal(t, false, out["requires_human_review"], out)

	evs := o.auditEvents(t)
	require.Len(t, evs, 1)
	require.Equal(t, "bob@acme.test", evs[0].DelegationChain[0].ID)
}
