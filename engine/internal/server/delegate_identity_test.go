package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify/oidctest"
)

// orchestrator and reader may each delegate something different, so a caller
// that gets orchestrator's scopes with reader's credential shows up.
const delegateIdentityPolicy = `
version: "1.0"
roles:
  reading:
    allow: [read_invoice]
agent_scopes:
  orchestrator:
    inherits: reading
    can_delegate:
      - to: worker
        scoped_to: [pay_invoice]
        max_ttl_seconds: 300
  reader:
    inherits: reading
    can_delegate:
      - to: worker
        scoped_to: [read_invoice]
        max_ttl_seconds: 300
`

// newDelegateHarness has one agent key, named reader. The agent issuer's
// tokens map to the orchestrator scope; a second issuer vouches for users.
func newDelegateHarness(t *testing.T, mode string) (*oidcHarness, *oidctest.TestIssuer) {
	t.Helper()
	idp := oidctest.NewTestIssuer()
	t.Cleanup(idp.Close)
	return newOIDCHarness(t, mode, delegateIdentityPolicy,
		oidcverify.IssuerConfig{Name: "ci", Actor: "ci:{sub}", PolicyScope: "orchestrator"},
		oidcverify.IssuerConfig{Name: "idp", Issuer: idp.URL(), Use: []string{"user"}, User: "{email}"},
	), idp
}

func (o *oidcHarness) delegate(t *testing.T, headers map[string]string, body map[string]any) (int, map[string]any) {
	t.Helper()
	req := map[string]any{"delegatee": "worker", "confidence": 0.99}
	for k, v := range body {
		req[k] = v
	}
	b, err := json.Marshal(req)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, "/v1/agent/delegate", bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+readerKey)
	r.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	o.srv.ServeHTTP(rec, r)
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return rec.Code, out
}

func TestDelegateIdentity_CannotUseAnotherAgentsRights(t *testing.T) {
	// review has no reviewer to hold a delegation for, so it refuses too.
	for _, mode := range []string{"deny", "true", "review"} {
		t.Run(mode, func(t *testing.T) {
			o, _ := newDelegateHarness(t, mode)

			// reader's key claiming orchestrator's right to delegate pay_invoice.
			code, out := o.delegate(t, nil, map[string]any{"delegator": "orchestrator", "scoped_to": []string{"pay_invoice"}})
			require.Equal(t, http.StatusForbidden, code, out)
			require.Nil(t, out["token"])

			// The same key still delegates what its own name may.
			code, out = o.delegate(t, nil, map[string]any{"delegator": "reader", "scoped_to": []string{"read_invoice"}})
			require.Equal(t, http.StatusOK, code, out)
			require.Equal(t, true, out["delegator_verified"])
			require.NotEmpty(t, out["token"])

			evs := o.auditEvents(t)
			require.Len(t, evs, 2)
			// The refusal is recorded under the credential, not the claimed name.
			require.Equal(t, "agent:reader", evs[0].Actor)
			require.Equal(t, "denied", evs[0].Decision)
			require.Equal(t, "orchestrator", evs[0].Resource["delegator"])
			require.Equal(t, "reader", evs[1].Actor)
			require.True(t, evs[1].ActorVerified)
			require.Equal(t, "agent_key", evs[1].ActorMethod)
			require.Equal(t, out["trace_id"], evs[1].TraceID)
		})
	}
}

func TestDelegateIdentity_OptionalModeMarksUnverified(t *testing.T) {
	o, _ := newDelegateHarness(t, "")

	// Without LELU_REQUIRE_VERIFIED_ACTOR a claimed name is still accepted,
	// as for authorize, but the response and the audit log say so.
	code, out := o.delegate(t, nil, map[string]any{"delegator": "orchestrator", "scoped_to": []string{"pay_invoice"}})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, false, out["delegator_verified"])

	evs := o.auditEvents(t)
	require.Len(t, evs, 1)
	require.Equal(t, "orchestrator", evs[0].Actor)
	require.False(t, evs[0].ActorVerified)
}

func TestDelegateIdentity_AgentToken(t *testing.T) {
	// A token that names someone else is refused in every mode.
	for _, mode := range []string{"", "deny"} {
		t.Run("mode="+mode, func(t *testing.T) {
			o, _ := newDelegateHarness(t, mode)
			tok := map[string]string{"X-Lelu-Agent-Token": o.ti.Sign(o.ti.Key(), map[string]any{"sub": "deploy", "aud": oidcAud})}

			// The delegator may be the token's agent or its policy scope;
			// the rules are the scope's either way.
			for _, name := range []string{"ci:deploy", "orchestrator"} {
				code, out := o.delegate(t, tok, map[string]any{"delegator": name, "scoped_to": []string{"pay_invoice"}})
				require.Equal(t, http.StatusOK, code, out)
				require.Equal(t, true, out["delegator_verified"])
				require.Equal(t, name, out["delegator"])
			}

			// "reader" is the API key's name, but the token says otherwise.
			code, out := o.delegate(t, tok, map[string]any{"delegator": "reader", "scoped_to": []string{"read_invoice"}})
			require.Equal(t, http.StatusForbidden, code, out)
			require.Contains(t, out["error"], `does not match the agent token's agent "ci:deploy"`)

			// A bad token fails closed rather than falling back to the key.
			code, out = o.delegate(t, map[string]string{"X-Lelu-Agent-Token": "x.y.z"}, map[string]any{"delegator": "reader", "scoped_to": []string{"read_invoice"}})
			require.Equal(t, http.StatusUnauthorized, code, out)

			evs := o.auditEvents(t)
			require.Len(t, evs, 4)
			require.Equal(t, "ci:deploy", evs[1].Actor)
			require.Equal(t, "oidc", evs[1].ActorMethod)
			require.Equal(t, "orchestrator", evs[1].Resource["policy_scope"])
		})
	}
}

func TestDelegateIdentity_RegistryToken(t *testing.T) {
	o, _ := newDelegateHarness(t, "deny")
	reg, err := identity.New(identity.Config{DB: openReputationDB(t)})
	require.NoError(t, err)
	o.h.SetIdentityRegistry(reg)
	ctx := context.Background()
	issue := func(tenant string) (string, map[string]string) {
		a, err := reg.Register(ctx, identity.RegisterRequest{TenantID: tenant, Name: "orch", AgentType: identity.AgentTypeAutonomous, Metadata: map[string]any{"policy_scope": "orchestrator"}})
		require.NoError(t, err)
		tok, err := reg.IssueToken(ctx, a.ID)
		require.NoError(t, err)
		return a.ID, map[string]string{"X-Lelu-Agent-Token": tok.Token}
	}

	id, tok := issue("default")
	code, out := o.delegate(t, tok, map[string]any{"delegator": id, "scoped_to": []string{"pay_invoice"}})
	require.Equal(t, http.StatusOK, code, out)

	// Another tenant's agent, and a revoked one, can't delegate here.
	otherID, otherTok := issue("tenant-b")
	code, out = o.delegate(t, otherTok, map[string]any{"delegator": otherID, "scoped_to": []string{"pay_invoice"}})
	require.Equal(t, http.StatusForbidden, code, out)
	require.NoError(t, reg.SetStatus(ctx, id, identity.AgentStatusRevoked))
	code, out = o.delegate(t, tok, map[string]any{"delegator": id, "scoped_to": []string{"pay_invoice"}})
	require.Equal(t, http.StatusUnauthorized, code, out)
}

func TestDelegateIdentity_ActingForComesFromUserToken(t *testing.T) {
	o, idp := newDelegateHarness(t, "deny")
	user := map[string]string{userTokenHeader: userToken(idp, "ann@acme.test", nil, nil)}

	code, out := o.delegate(t, user, map[string]any{"delegator": "reader", "acting_for": "mallory@acme.test"})
	require.Equal(t, http.StatusForbidden, code, out)

	code, out = o.delegate(t, user, map[string]any{"delegator": "reader"})
	require.Equal(t, http.StatusOK, code, out)
	claims := jwt.MapClaims{}
	_, _, err := jwt.NewParser().ParseUnverified(out["token"].(string), claims)
	require.NoError(t, err)
	require.Contains(t, claims, "acting_for")
	require.Equal(t, "ann@acme.test", claims["acting_for"])

	evs := o.auditEvents(t)
	require.Len(t, evs, 2)
	require.Equal(t, []audit.DelegationLink{
		{Role: "user", ID: "ann@acme.test", Issuer: idp.URL(), Verified: true, Source: "token"},
		{Role: "agent", ID: "reader", Verified: true, Source: "agent_key"},
	}, evs[1].DelegationChain)
}
