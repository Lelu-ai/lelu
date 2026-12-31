package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/nhi"
	"github.com/lelu-ai/lelu/engine/internal/shadow"
)

func TestNHI_COMBO01_HTTP(t *testing.T) {
	db := openReputationDB(t)
	reg, err := identity.New(identity.Config{DB: db})
	require.NoError(t, err)
	_, err = shadow.NewWithDB(db)
	require.NoError(t, err)
	inv, err := nhi.New(db)
	require.NoError(t, err)

	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes([]byte(`
version: "1.0"
roles:
  inbox_role:
    allow: ["gmail_read", "web_fetch", "slack_post"]
agent_scopes:
  inbox-assistant:
    inherits: inbox_role
`)))

	h := &Handler{eval: eval}
	h.SetNHIInventory(inv)

	ctx := context.Background()
	_, err = reg.Register(ctx, identity.RegisterRequest{
		TenantID:   "default",
		Name:       "inbox-assistant",
		OwnerEmail: "owner@acme.test",
		Scopes:     []string{"gmail_read", "web_fetch", "slack_post"},
		Metadata:   map[string]any{"policy_scope": "inbox-assistant"},
	})
	require.NoError(t, err)

	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	getNHI := func(path string) []nhi.NHIEntry {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(withPrincipal(ctx, Principal{
			Class:            ClassAdmin,
			IsStaticAdminKey: true,
		}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var body struct {
			NHIs  []nhi.NHIEntry `json:"nhis"`
			Count int            `json:"count"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, len(body.NHIs), body.Count)
		return body.NHIs
	}

	comboFinding := func(entries []nhi.NHIEntry, name string) *nhi.OWASPFinding {
		for _, e := range entries {
			if e.Name != name {
				continue
			}
			for i := range e.Findings {
				if e.Findings[i].CheckID == "COMBO-01" {
					return &e.Findings[i]
				}
			}
		}
		return nil
	}

	// 1. Ungated egress: GET /v1/nhi and GET /v1/nhi/inventory both report COMBO-01 naming all 3 tools.
	for _, path := range []string{"/v1/nhi", "/v1/nhi/inventory"} {
		entries := getNHI(path)
		f := comboFinding(entries, "inbox-assistant")
		require.NotNil(t, f, "expected COMBO-01 on %s", path)
		assert.Equal(t, "high", f.Severity)
		assert.Contains(t, f.Description, "gmail_read")
		assert.Contains(t, f.Description, "web_fetch")
		assert.Contains(t, f.Description, "slack_post")
		assert.Contains(t, f.Remediation, "human_review")
		assert.Contains(t, f.Remediation, "session_rules")
	}

	// 2. Sending slack_post to human_review clears COMBO-01.
	require.NoError(t, eval.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - id: review-slack-egress
    match: "slack_post"
    decision: human_review
    reason: "Human review required before posting to Slack"
roles:
  inbox_role:
    allow: ["gmail_read", "web_fetch", "slack_post"]
agent_scopes:
  inbox-assistant:
    inherits: inbox_role
`)))
	assert.Nil(t, comboFinding(getNHI("/v1/nhi"), "inbox-assistant"),
		"COMBO-01 should clear once slack_post is routed to human_review")

	// 3. Sending slack_post to deny also clears COMBO-01.
	require.NoError(t, eval.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - id: deny-slack-egress
    match: "slack_post"
    decision: deny
roles:
  inbox_role:
    allow: ["gmail_read", "web_fetch", "slack_post"]
agent_scopes:
  inbox-assistant:
    inherits: inbox_role
`)))
	assert.Nil(t, comboFinding(getNHI("/v1/nhi"), "inbox-assistant"),
		"COMBO-01 should clear once slack_post is denied")

	// 4. Guarding with session_rules also clears COMBO-01.
	require.NoError(t, eval.LoadPolicyBytes([]byte(`
version: "1.0"
session_rules:
  sensitive_read: ["gmail_*"]
  egress: ["slack_*"]
roles:
  inbox_role:
    allow: ["gmail_read", "web_fetch", "slack_post"]
agent_scopes:
  inbox-assistant:
    inherits: inbox_role
`)))
	assert.Nil(t, comboFinding(getNHI("/v1/nhi"), "inbox-assistant"),
		"COMBO-01 should clear once session_rules guards sensitive_read -> egress")
}
