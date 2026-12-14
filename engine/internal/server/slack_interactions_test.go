package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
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

// #383: Slack approve and deny buttons.

const slackTestSecret = "slack-signing-secret-for-tests"

// slackCapture records what the engine posts to response_url.
type slackCapture struct {
	mu   sync.Mutex
	msgs []map[string]any
}

func (c *slackCapture) last() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.msgs) == 0 {
		return nil
	}
	return c.msgs[len(c.msgs)-1]
}

func (c *slackCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.msgs)
}

type slackFixture struct {
	h       *Handler
	q       *queue.Queue
	srv     *httptest.Server // the engine
	hooks   *httptest.Server // stands in for hooks.slack.com
	capture *slackCapture
}

func newSlackFixture(t *testing.T, reviewers string) *slackFixture {
	t.Helper()
	clearRiskEnv(t)
	t.Setenv("LELU_REVIEWER_KEYS", "alice:alice-reviewer-secret-123,bob:bob-reviewer-secret-4567")
	t.Setenv("LELU_SLACK_SIGNING_SECRET", slackTestSecret)
	t.Setenv("LELU_SLACK_REVIEWERS", reviewers)
	t.Setenv("LELU_SLACK_TEAM_ID", "T1")
	t.Setenv("LELU_REVIEW_ESCALATE_AFTER", "")

	q := queue.NewInMemory()
	h, err := New(evaluator.New(), tokens.New(tokens.Config{SigningKey: "k"}), confidence.New(),
		audit.New(audit.Config{Sink: &lockedBuffer{}}), q, "engine-api-key-123456", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, h.slack)

	capture := &slackCapture{}
	hooks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		capture.mu.Lock()
		capture.msgs = append(capture.msgs, m)
		capture.mu.Unlock()
	}))
	t.Cleanup(hooks.Close)
	h.slack.responseURLBase = hooks.URL + "/"
	h.slack.client = hooks.Client()

	srv := httptest.NewServer(NewHTTPServer(":0", h).Handler)
	t.Cleanup(srv.Close)
	return &slackFixture{h: h, q: q, srv: srv, hooks: hooks, capture: capture}
}

func (f *slackFixture) enqueue(t *testing.T, approvals int) string {
	t.Helper()
	id, err := f.q.EnqueueRequest(context.Background(), queue.ReviewRequest{
		Actor: "mailer", Action: "send_email", PayloadFingerprint: "fp-" + strconv.Itoa(int(time.Now().UnixNano())),
		ApprovalsRequired: approvals,
	})
	require.NoError(t, err)
	return id
}

type click struct {
	user, team, action, reviewID, responseURL string
	ts                                        time.Time
	secret                                    string
}

func (f *slackFixture) click(t *testing.T, c click) int {
	t.Helper()
	if c.team == "" {
		c.team = "T1"
	}
	if c.responseURL == "" {
		c.responseURL = f.hooks.URL + "/actions/T1/123/abc"
	}
	if c.ts.IsZero() {
		c.ts = time.Now()
	}
	if c.secret == "" {
		c.secret = slackTestSecret
	}
	payload, _ := json.Marshal(map[string]any{
		"type":         "block_actions",
		"user":         map[string]any{"id": c.user, "username": "someone"},
		"team":         map[string]any{"id": c.team},
		"actions":      []map[string]any{{"action_id": c.action, "value": c.reviewID}},
		"response_url": c.responseURL,
		"message": map[string]any{"blocks": []map[string]any{
			{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": "call details"}},
			{"type": "actions", "block_id": incident.SlackActionsBlockID},
		}},
	})
	body := "payload=" + url.QueryEscape(string(payload))
	ts := strconv.FormatInt(c.ts.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(c.secret))
	mac.Write([]byte("v0:" + ts + ":" + body))
	req, _ := http.NewRequest(http.MethodPost, f.srv.URL+slackInteractionsPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Slack-Request-Timestamp", ts)
	req.Header.Set("X-Slack-Signature", "v0="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

func (f *slackFixture) status(t *testing.T, id string) *queue.ReviewRequest {
	t.Helper()
	item, err := f.q.Get(context.Background(), id)
	require.NoError(t, err)
	return item
}

func waitReply(t *testing.T, c *slackCapture, n int) map[string]any {
	t.Helper()
	require.Eventually(t, func() bool { return c.count() >= n }, 3*time.Second, 10*time.Millisecond)
	return c.last()
}

func TestSlack_ApproveAsMappedReviewer(t *testing.T) {
	f := newSlackFixture(t, "U1=alice,U2=bob")
	id := f.enqueue(t, 0)

	// No Lelu credential: the signature is the authentication.
	require.Equal(t, http.StatusOK, f.click(t, click{user: "U1", action: incident.SlackApproveActionID, reviewID: id}))
	reply := waitReply(t, f.capture, 1)

	item := f.status(t, id)
	assert.Equal(t, queue.StatusApproved, item.Status)
	assert.Equal(t, "alice", item.ResolvedBy)
	assert.Contains(t, item.ResolutionNote, "via Slack by alice (U1)")

	assert.Equal(t, true, reply["replace_original"])
	assert.Contains(t, reply["text"], "Approved by alice")
	blocks, _ := reply["blocks"].([]any)
	for _, b := range blocks {
		assert.NotEqual(t, incident.SlackActionsBlockID, b.(map[string]any)["block_id"], "buttons are removed once decided")
	}
}

func TestSlack_Deny(t *testing.T) {
	f := newSlackFixture(t, "U1=alice")
	id := f.enqueue(t, 0)
	require.Equal(t, http.StatusOK, f.click(t, click{user: "U1", action: incident.SlackDenyActionID, reviewID: id}))
	reply := waitReply(t, f.capture, 1)
	assert.Equal(t, queue.StatusDenied, f.status(t, id).Status)
	assert.Contains(t, reply["text"], "Denied by alice")

	// A second click on a decided review changes nothing and says so.
	require.Equal(t, http.StatusOK, f.click(t, click{user: "U1", action: incident.SlackApproveActionID, reviewID: id}))
	reply = waitReply(t, f.capture, 2)
	assert.Equal(t, "ephemeral", reply["response_type"])
	assert.Equal(t, queue.StatusDenied, f.status(t, id).Status)
}

func TestSlack_RejectsForgedOrStaleRequests(t *testing.T) {
	f := newSlackFixture(t, "U1=alice")
	id := f.enqueue(t, 0)

	assert.Equal(t, http.StatusUnauthorized, f.click(t, click{user: "U1", action: incident.SlackApproveActionID, reviewID: id, secret: "wrong-secret"}))
	assert.Equal(t, http.StatusUnauthorized, f.click(t, click{user: "U1", action: incident.SlackApproveActionID, reviewID: id, ts: time.Now().Add(-6 * time.Minute)}))
	assert.Equal(t, http.StatusUnauthorized, f.click(t, click{user: "U1", action: incident.SlackApproveActionID, reviewID: id, ts: time.Now().Add(6 * time.Minute)}))

	// Unsigned.
	req, _ := http.NewRequest(http.MethodPost, f.srv.URL+slackInteractionsPath, strings.NewReader("payload={}"))
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, queue.StatusPending, f.status(t, id).Status)
	assert.Equal(t, 0, f.capture.count())
}

func TestSlack_UnmappedUserOrOtherWorkspaceCantDecide(t *testing.T) {
	// "ghost" isn't a reviewer credential, so U3's mapping is dropped.
	f := newSlackFixture(t, "U1=alice,U3=ghost")
	id := f.enqueue(t, 0)

	require.Equal(t, http.StatusOK, f.click(t, click{user: "U9", action: incident.SlackApproveActionID, reviewID: id}))
	reply := waitReply(t, f.capture, 1)
	assert.Equal(t, "ephemeral", reply["response_type"])
	assert.Contains(t, reply["text"], "aren't a Lelu reviewer")

	require.Equal(t, http.StatusOK, f.click(t, click{user: "U3", action: incident.SlackApproveActionID, reviewID: id}))
	waitReply(t, f.capture, 2)

	require.Equal(t, http.StatusOK, f.click(t, click{user: "U1", team: "T2", action: incident.SlackApproveActionID, reviewID: id}))
	reply = waitReply(t, f.capture, 3)
	assert.Contains(t, reply["text"], "workspace")

	assert.Equal(t, queue.StatusPending, f.status(t, id).Status)
}

func TestSlack_ResponseURLMustBeSlack(t *testing.T) {
	f := newSlackFixture(t, "U1=alice")
	id := f.enqueue(t, 0)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the engine called a response_url outside Slack: %s", r.URL)
	}))
	defer other.Close()

	require.Equal(t, http.StatusOK, f.click(t, click{user: "U1", action: incident.SlackApproveActionID, reviewID: id, responseURL: other.URL + "/steal"}))
	// The click is still a valid, signed decision by alice.
	require.Eventually(t, func() bool { return f.status(t, id).Status == queue.StatusApproved }, 3*time.Second, 10*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
}

func TestSlack_QuorumVoteKeepsButtons(t *testing.T) {
	f := newSlackFixture(t, "U1=alice,U2=bob")
	id := f.enqueue(t, 2)

	require.Equal(t, http.StatusOK, f.click(t, click{user: "U1", action: incident.SlackApproveActionID, reviewID: id}))
	reply := waitReply(t, f.capture, 1)
	assert.Contains(t, reply["text"], "Approval 1 of 2 by alice")
	assert.Equal(t, queue.StatusPending, f.status(t, id).Status)
	blocks, _ := reply["blocks"].([]any)
	var kept bool
	for _, b := range blocks {
		if b.(map[string]any)["block_id"] == incident.SlackActionsBlockID {
			kept = true
		}
	}
	assert.True(t, kept, "buttons stay for the next reviewer")

	require.Equal(t, http.StatusOK, f.click(t, click{user: "U2", action: incident.SlackApproveActionID, reviewID: id}))
	waitReply(t, f.capture, 2)
	assert.Equal(t, queue.StatusApproved, f.status(t, id).Status)
}

func TestSlack_OffWithoutSigningSecret(t *testing.T) {
	clearRiskEnv(t)
	t.Setenv("LELU_SLACK_SIGNING_SECRET", "")
	h, err := New(evaluator.New(), tokens.New(tokens.Config{SigningKey: "k"}), confidence.New(),
		audit.New(audit.Config{Sink: &lockedBuffer{}}), queue.NewInMemory(), "", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	assert.Nil(t, h.slack)
	rec := httptest.NewRecorder()
	h.handleSlackInteraction(rec, httptest.NewRequest(http.MethodPost, slackInteractionsPath, bytes.NewReader(nil)))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}
