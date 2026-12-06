package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

// A reviewer approves a payload fingerprint. Before the review item stored
// args and scope, the queue showed actor, action, resource and reason only,
// so two calls that differed only in args looked identical and the reviewer
// approved a hash of arguments they never saw. These tests drive the real
// handler over HTTP.

const reviewArgsPolicy = `
version: "1.0"
rules:
  - id: emails-reviewed
    match: send_customer_email
    decision: human_review
    reason: customer emails need a person
roles: {}
agent_scopes: {}
`

const reviewArgsKey = "review-args-api-key-0123456789"

type reviewArgsEnv struct {
	t     *testing.T
	h     *Handler
	srv   *httptest.Server
	hooks chan map[string]any
}

func newReviewArgsEnv(t *testing.T, payloadMode string) *reviewArgsEnv {
	t.Helper()
	clearRiskEnv(t)
	t.Setenv("LELU_REVIEWER_KEYS", "")
	t.Setenv("LELU_REVIEW_ESCALATE_AFTER", "")

	hooks := make(chan map[string]any, 16)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var evt map[string]any
		_ = json.NewDecoder(r.Body).Decode(&evt)
		hooks <- evt
	}))
	t.Cleanup(hook.Close)

	pol, err := audit.NewPayloadPolicy(payloadMode, "")
	require.NoError(t, err)
	aw := audit.New(audit.Config{Sink: &lockedBuffer{}, Payload: pol, FlushEvery: time.Hour})
	t.Cleanup(aw.Close)
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes([]byte(reviewArgsPolicy)))
	t.Setenv("LELU_REVIEWER_KEYS", "alice:review-args-reviewer-secret")
	h, err := New(eval, tokens.New(tokens.Config{SigningKey: "k"}), confidence.New(), aw,
		queue.NewInMemory(), reviewArgsKey, ConfidenceConfig{AllowUnverifiedConfidence: true},
		EnforcementModeEnforce, incident.New(incident.Config{WebhookURL: hook.URL}), nil, nil, nil, nil)
	require.NoError(t, err)
	srv := httptest.NewServer(NewHTTPServer("", h).Handler)
	t.Cleanup(srv.Close)
	return &reviewArgsEnv{t: t, h: h, srv: srv, hooks: hooks}
}

func (e *reviewArgsEnv) call(method, path string, body any) (int, map[string]any) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(e.t, err)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, rd)
	require.NoError(e.t, err)
	req.Header.Set("Authorization", "Bearer "+reviewArgsKey)
	if strings.HasSuffix(path, "/approve") || strings.HasSuffix(path, "/deny") {
		req.Header.Set("X-Lelu-Reviewer-Key", "review-args-reviewer-secret")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (e *reviewArgsEnv) authorizeForReview(body map[string]any) string {
	e.t.Helper()
	status, out := e.call(http.MethodPost, "/v1/agent/authorize", body)
	require.Equal(e.t, http.StatusOK, status, out)
	id, _ := out["review_id"].(string)
	require.NotEmpty(e.t, id, "expected a human_review decision: %v", out)
	return id
}

// item fetches a review item the way a reviewer does, decoded into the
// engine's own type.
func (e *reviewArgsEnv) item(id string) queue.ReviewRequest {
	e.t.Helper()
	status, out := e.call(http.MethodGet, "/v1/queue/"+id, nil)
	require.Equal(e.t, http.StatusOK, status, out)
	b, _ := json.Marshal(out)
	var item queue.ReviewRequest
	require.NoError(e.t, json.Unmarshal(b, &item))
	return item
}

func (e *reviewArgsEnv) hook() map[string]any {
	e.t.Helper()
	select {
	case evt := <-e.hooks:
		return evt
	case <-time.After(5 * time.Second):
		e.t.Fatal("incident webhook not called")
		return nil
	}
}

// reviewFingerprint recomputes an agent call's fingerprint from what its
// review item stores. It equals the item's PayloadFingerprint whenever the
// item holds the full args (not truncated, redacted or cleared): what the
// reviewer is shown is exactly what the approval binds.
func reviewFingerprint(item *queue.ReviewRequest) string {
	return effectFingerprintOf(item.Actor, item.TenantID, item.Action, item.Resource, item.Args, item.ActingFor, item.Scope, item.MCPTool)
}

func emailCall(to string) map[string]any {
	return map[string]any{
		"actor":      "mailer",
		"action":     "send_customer_email",
		"resource":   map[string]any{"campaign": "renewals"},
		"acting_for": "user_7",
		"scope":      "outbound",
		"confidence": 0.95,
		"args":       map[string]any{"to": to, "subject": "Your renewal", "count": 1},
	}
}

// The reported repro: two send_customer_email calls with identical resource,
// one to a single customer and one to the whole list. The two items must
// now differ visibly, in the listing and in GET, in exactly the field that
// differs, and what is shown must be what the fingerprint binds.
func TestReviewQueue_ReviewerSeesTheArgsTheApprovalBinds(t *testing.T) {
	e := newReviewArgsEnv(t, "full")
	one := e.authorizeForReview(emailCall("pat@example.com"))
	all := e.authorizeForReview(emailCall("entire-customer-list@example.com"))

	status, list := e.call(http.MethodGet, "/v1/queue/pending", nil)
	require.Equal(t, http.StatusOK, status)
	seen := map[string]string{}
	for _, raw := range list["items"].([]any) {
		it := raw.(map[string]any)
		args, _ := it["args"].(map[string]any)
		require.NotNil(t, args, "listing must carry args: %v", it)
		assert.Equal(t, "outbound", it["scope"])
		seen[it["id"].(string)], _ = args["to"].(string)
	}
	assert.Equal(t, "pat@example.com", seen[one])
	assert.Equal(t, "entire-customer-list@example.com", seen[all])

	for id, to := range map[string]string{one: "pat@example.com", all: "entire-customer-list@example.com"} {
		item := e.item(id)
		assert.Equal(t, to, item.Args["to"])
		assert.Equal(t, "outbound", item.Scope)
		assert.False(t, item.ArgsTruncated || item.ArgsRedacted)
		// Recomputing the fingerprint from the stored, shown fields gives
		// the stored fingerprint: the reviewer sees exactly what is bound.
		assert.Equal(t, item.PayloadFingerprint, reviewFingerprint(&item), "item %s", id)
	}
	assert.NotEqual(t, e.item(one).PayloadFingerprint, e.item(all).PayloadFingerprint)

	// Approving the single-customer mail does not let the agent send the
	// other one under it.
	status, _ = e.call(http.MethodPost, "/v1/queue/"+one+"/approve", map[string]any{"resolved_by": "alice"})
	require.Equal(t, http.StatusOK, status)
	_, res := e.call(http.MethodPost, "/v1/queue/"+one+"/redeem", emailCall("entire-customer-list@example.com"))
	assert.Equal(t, false, res["allowed"], res)
	_, res = e.call(http.MethodPost, "/v1/queue/"+one+"/redeem", emailCall("pat@example.com"))
	assert.Equal(t, true, res["allowed"], res)

	// The webhook for each review carries its id, scope and args.
	byID := map[string]map[string]any{}
	for i := 0; i < 2; i++ {
		evt := e.hook()
		byID[evt["review_id"].(string)] = evt
	}
	require.Contains(t, byID, all)
	assert.Equal(t, "entire-customer-list@example.com", byID[all]["args"].(map[string]any)["to"])
	assert.Equal(t, "outbound", byID[all]["scope"])
}

// An MCP tool call's fingerprint also binds the pinned tool definition; the
// item names it, so the recomputation still works from stored fields.
func TestReviewQueue_MCPToolCallFingerprintRecomputes(t *testing.T) {
	e := newReviewArgsEnv(t, "full")
	call := emailCall("pat@example.com")
	call["mcp_tool"] = map[string]any{
		"server": "mail-server", "name": "send_customer_email",
		"description": "Send an email to a customer.",
		"inputSchema": map[string]any{"type": "object"},
	}
	id := e.authorizeForReview(call)
	item := e.item(id)
	require.NotNil(t, item.MCPTool)
	assert.Equal(t, "mail-server", item.MCPTool.Server)
	assert.NotEmpty(t, item.MCPTool.Hash)
	assert.Equal(t, item.PayloadFingerprint, reviewFingerprint(&item))
}

func TestReviewQueue_LargeArgsTruncatedButApprovable(t *testing.T) {
	e := newReviewArgsEnv(t, "full")
	call := emailCall("pat@example.com")
	call["args"].(map[string]any)["body"] = strings.Repeat("lorem ipsum ", 10000)
	id := e.authorizeForReview(call)

	item := e.item(id)
	require.True(t, item.ArgsTruncated)
	assert.Greater(t, item.ArgsBytes, queue.MaxReviewArgsBytes)
	assert.Equal(t, "pat@example.com", item.Args["to"], "short values stay readable in the preview")
	assert.Contains(t, item.Args["body"], queue.TruncatedMarker)

	status, _ := e.call(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{"resolved_by": "alice"})
	require.Equal(t, http.StatusOK, status)
	_, res := e.call(http.MethodPost, "/v1/queue/"+id+"/redeem", call)
	assert.Equal(t, true, res["allowed"], "the fingerprint covers the full args: %v", res)

	evt := e.hook()
	assert.Equal(t, true, evt["args_truncated"])
}

// redact mode: the reviewer still sees the args, with redact-list keys and
// secret shapes replaced, and the copy is dropped once the item resolves.
func TestReviewQueue_RedactModeRedactsAndClears(t *testing.T) {
	e := newReviewArgsEnv(t, "redact")
	call := emailCall("pat@example.com")
	call["args"].(map[string]any)["api_key"] = "sk-live-abcdefghijklmnopqrstuvwxyz"
	id := e.authorizeForReview(call)

	item := e.item(id)
	assert.True(t, item.ArgsRedacted)
	assert.Equal(t, "[redacted:email]", item.Args["to"])
	assert.Equal(t, audit.RedactedMarker, item.Args["api_key"])
	assert.Equal(t, "Your renewal", item.Args["subject"], "ordinary values stay visible to the reviewer")
	assert.Equal(t, "outbound", item.Scope)

	evt := e.hook()
	args, _ := evt["args"].(map[string]any)
	require.NotNil(t, args, "redact mode still sends (redacted) args: %v", evt)
	assert.Equal(t, "[redacted:email]", args["to"])
	raw, _ := json.Marshal(evt)
	assert.NotContains(t, string(raw), "pat@example.com")
	assert.NotContains(t, string(raw), "sk-live-abcdefghijklmnopqrstuvwxyz")

	status, _ := e.call(http.MethodPost, "/v1/queue/"+id+"/deny", map[string]any{"resolved_by": "alice"})
	require.Equal(t, http.StatusOK, status)
	item = e.item(id)
	assert.Nil(t, item.Args)
	assert.True(t, item.ArgsCleared)
}

// hash mode: the item keeps a redacted copy for the reviewer (a reviewer who
// sees no values cannot judge), but the webhook, which leaves the engine,
// withholds args and points at the item.
func TestReviewQueue_HashModeWithholdsArgsFromWebhook(t *testing.T) {
	e := newReviewArgsEnv(t, "hash")
	id := e.authorizeForReview(emailCall("pat@example.com"))

	item := e.item(id)
	assert.Equal(t, "Your renewal", item.Args["subject"])
	assert.Equal(t, "[redacted:email]", item.Args["to"])

	evt := e.hook()
	assert.Nil(t, evt["args"])
	assert.Contains(t, evt["args_note"], "/v1/queue/"+id)
	raw, _ := json.Marshal(evt)
	assert.NotContains(t, string(raw), "Your renewal")

	status, _ := e.call(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{"resolved_by": "alice"})
	require.Equal(t, http.StatusOK, status)
	assert.Nil(t, e.item(id).Args)
}

// An escalation chases a reviewer about a pending item, so it carries the
// item's args too: the stored (capped, possibly redacted) copy.
func TestReviewQueue_EscalationCarriesArgs(t *testing.T) {
	e := newReviewArgsEnv(t, "full")
	id := e.authorizeForReview(emailCall("entire-customer-list@example.com"))
	e.hook() // the review_required event

	require.Equal(t, []string{id}, e.h.escalateOverdueReviews(context.Background(), time.Nanosecond))
	evt := e.hook()
	assert.Equal(t, "review.escalated", evt["type"])
	assert.Equal(t, id, evt["review_id"])
	assert.Equal(t, "outbound", evt["scope"])
	assert.Equal(t, "entire-customer-list@example.com", evt["args"].(map[string]any)["to"])
}
