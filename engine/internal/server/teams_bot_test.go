package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/teamsbot"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

// #387: Teams approve and deny buttons through a Bot Framework bot. The Bot
// Framework is mocked: a fake OpenID metadata/JWKS server whose key signs the
// tokens, a fake Entra ID token endpoint and a fake Bot Connector.

const (
	teamsTestAppID   = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	teamsTestTenant  = "tenant-1"
	teamsTestConv    = "19:review@thread.tacv2"
	teamsAliceObject = "0f0f0f0f-0000-0000-0000-00000000a11c"
	teamsBobObject   = "0f0f0f0f-0000-0000-0000-000000000b0b"
)

type teamsFixture struct {
	h          *Handler
	q          *queue.Queue
	srv        *httptest.Server // the engine
	key        *rsa.PrivateKey  // the Bot Framework's signing key
	serviceURL string           // the fake Bot Connector

	mu   sync.Mutex
	sent []map[string]any // activities posted to the connector
}

func newTeamsFixture(t *testing.T, reviewers string) *teamsFixture {
	t.Helper()
	clearRiskEnv(t)
	t.Setenv("LELU_REVIEWER_KEYS", "alice:alice-reviewer-secret-123,bob:bob-reviewer-secret-4567")
	t.Setenv("LELU_SLACK_SIGNING_SECRET", "")
	t.Setenv("LELU_TEAMS_APP_ID", teamsTestAppID)
	t.Setenv("LELU_TEAMS_APP_PASSWORD", "bot-secret")
	t.Setenv("LELU_TEAMS_TENANT_ID", teamsTestTenant)
	t.Setenv("LELU_TEAMS_REVIEWERS", reviewers)
	t.Setenv("LELU_TEAMS_CONVERSATION_ID", teamsTestConv)
	t.Setenv("LELU_TEAMS_SERVICE_URL", "")
	t.Setenv("LELU_REVIEW_ESCALATE_AFTER", "")

	f := &teamsFixture{}
	var err error
	f.key, err = rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	var meta *httptest.Server
	meta = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openid":
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": teamsbot.Issuer, "jwks_uri": meta.URL + "/keys"})
		case "/keys":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
				"kty": "RSA", "kid": "bf-key", "use": "sig",
				"n":            base64.RawURLEncoding.EncodeToString(f.key.N.Bytes()),
				"e":            base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.key.E)).Bytes()),
				"endorsements": []string{"msteams"},
			}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(meta.Close)
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "connector-token", "expires_in": 3600})
	}))
	t.Cleanup(login.Close)
	connector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer connector-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		f.mu.Lock()
		f.sent = append(f.sent, m)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "activity-1"})
	}))
	t.Cleanup(connector.Close)
	f.serviceURL = connector.URL + "/emea/"

	f.q = queue.NewInMemory()
	f.h, err = New(evaluator.New(), tokens.New(tokens.Config{SigningKey: "k"}), confidence.New(),
		audit.New(audit.Config{Sink: &lockedBuffer{}}), f.q, "engine-api-key-123456", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, f.h.teams)
	tb := f.h.teams
	tb.auth.MetadataURL = meta.URL + "/openid"
	tb.auth.Client = meta.Client()
	tb.conn.TokenURL = login.URL
	tb.conn.Client = connector.Client()
	tb.serviceURL = f.serviceURL

	f.srv = httptest.NewServer(NewHTTPServer(":0", f.h).Handler)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *teamsFixture) enqueue(t *testing.T, approvals int) string {
	t.Helper()
	id, err := f.q.EnqueueRequest(context.Background(), queue.ReviewRequest{
		Actor: "mailer", Action: "send_email", PayloadFingerprint: "fp-" + strconv.Itoa(int(time.Now().UnixNano())),
		ApprovalsRequired: approvals,
		Args:              map[string]any{"to": "pat@example.com"},
	})
	require.NoError(t, err)
	return id
}

func (f *teamsFixture) token(t *testing.T, key *rsa.PrivateKey, mutate func(jwt.MapClaims)) string {
	t.Helper()
	claims := jwt.MapClaims{
		"iss":        teamsbot.Issuer,
		"aud":        teamsTestAppID,
		"exp":        time.Now().Add(time.Hour).Unix(),
		"nbf":        time.Now().Add(-time.Minute).Unix(),
		"serviceurl": f.serviceURL,
	}
	if mutate != nil {
		mutate(claims)
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "bf-key"
	s, err := tok.SignedString(key)
	require.NoError(t, err)
	return "Bearer " + s
}

type teamsClick struct {
	user, tenant, verb, reviewID string
	auth                         string // default: a valid token
}

func (f *teamsFixture) post(t *testing.T, auth string, activity map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(activity)
	req, _ := http.NewRequest(http.MethodPost, f.srv.URL+teamsMessagesPath, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (f *teamsFixture) click(t *testing.T, c teamsClick) (int, map[string]any) {
	t.Helper()
	if c.tenant == "" {
		c.tenant = teamsTestTenant
	}
	if c.auth == "" {
		c.auth = f.token(t, f.key, nil)
	}
	return f.post(t, c.auth, map[string]any{
		"type":         "invoke",
		"name":         "adaptiveCard/action",
		"channelId":    "msteams",
		"serviceUrl":   f.serviceURL,
		"from":         map[string]any{"id": "29:x", "name": "Someone", "aadObjectId": c.user},
		"conversation": map[string]any{"id": teamsTestConv, "tenantId": c.tenant},
		"channelData":  map[string]any{"tenant": map[string]any{"id": c.tenant}},
		"value": map[string]any{"action": map[string]any{
			"type": "Action.Execute", "verb": c.verb, "data": map[string]any{"review_id": c.reviewID},
		}},
	})
}

func (f *teamsFixture) item(t *testing.T, id string) *queue.ReviewRequest {
	t.Helper()
	item, err := f.q.Get(context.Background(), id)
	require.NoError(t, err)
	return item
}

// cardText flattens a response card to JSON for substring checks.
func cardText(out map[string]any) string {
	b, _ := json.Marshal(out["value"])
	return string(b)
}

func TestTeams_ApproveAsMappedReviewer(t *testing.T) {
	f := newTeamsFixture(t, teamsAliceObject+"=alice,"+teamsBobObject+"=bob")
	id := f.enqueue(t, 0)

	status, out := f.click(t, teamsClick{user: teamsAliceObject, verb: incident.TeamsApproveVerb, reviewID: id})
	require.Equal(t, http.StatusOK, status)

	item := f.item(t, id)
	assert.Equal(t, queue.StatusApproved, item.Status)
	assert.Equal(t, "alice", item.ResolvedBy, "recorded under the reviewer credential")
	assert.Contains(t, item.ResolutionNote, "via Teams by alice ("+teamsAliceObject+")")

	assert.Equal(t, "application/vnd.microsoft.card.adaptive", out["type"])
	text := cardText(out)
	assert.Contains(t, text, "Approved by alice in Teams")
	assert.NotContains(t, text, "Action.Execute", "buttons are removed once decided")
	assert.Contains(t, text, "send_email")
}

func TestTeams_DenyAndSecondClick(t *testing.T) {
	f := newTeamsFixture(t, teamsAliceObject+"=alice")
	id := f.enqueue(t, 0)
	status, out := f.click(t, teamsClick{user: teamsAliceObject, verb: incident.TeamsDenyVerb, reviewID: id})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, queue.StatusDenied, f.item(t, id).Status)
	assert.Contains(t, cardText(out), "Denied by alice")

	// A click on a decided review changes nothing and says so.
	_, out = f.click(t, teamsClick{user: teamsAliceObject, verb: incident.TeamsApproveVerb, reviewID: id})
	assert.Equal(t, "application/vnd.microsoft.activity.message", out["type"])
	assert.Equal(t, queue.StatusDenied, f.item(t, id).Status)
}

func TestTeams_UnmappedUserOrOtherTenantCantDecide(t *testing.T) {
	// "ghost" isn't a reviewer credential, so that mapping is dropped.
	f := newTeamsFixture(t, teamsAliceObject+"=alice,"+teamsBobObject+"=ghost")
	id := f.enqueue(t, 0)

	_, out := f.click(t, teamsClick{user: "99999999-0000-0000-0000-000000000000", verb: incident.TeamsApproveVerb, reviewID: id})
	assert.Equal(t, "application/vnd.microsoft.activity.message", out["type"])
	assert.Contains(t, out["value"], "aren't a Lelu reviewer")

	_, out = f.click(t, teamsClick{user: teamsBobObject, verb: incident.TeamsApproveVerb, reviewID: id})
	assert.Contains(t, out["value"], "aren't a Lelu reviewer")

	_, out = f.click(t, teamsClick{user: "", verb: incident.TeamsApproveVerb, reviewID: id})
	assert.Contains(t, out["value"], "aren't a Lelu reviewer")

	_, out = f.click(t, teamsClick{user: teamsAliceObject, tenant: "other-tenant", verb: incident.TeamsApproveVerb, reviewID: id})
	assert.Contains(t, out["value"], "organization")

	assert.Equal(t, queue.StatusPending, f.item(t, id).Status)
}

func TestTeams_RejectsForgedExpiredOrMisaddressedTokens(t *testing.T) {
	f := newTeamsFixture(t, teamsAliceObject+"=alice")
	id := f.enqueue(t, 0)
	forger, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	cases := map[string]string{
		"no token":            "-",
		"forged signature":    f.token(t, forger, nil),
		"expired":             f.token(t, f.key, func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-10 * time.Minute).Unix() }),
		"wrong audience":      f.token(t, f.key, func(c jwt.MapClaims) { c["aud"] = "someone-elses-bot" }),
		"wrong issuer":        f.token(t, f.key, func(c jwt.MapClaims) { c["iss"] = "https://login.example" }),
		"serviceurl mismatch": f.token(t, f.key, func(c jwt.MapClaims) { c["serviceurl"] = "https://attacker.example/" }),
	}
	for name, auth := range cases {
		t.Run(name, func(t *testing.T) {
			if auth == "-" {
				auth = ""
			}
			c := teamsClick{user: teamsAliceObject, verb: incident.TeamsApproveVerb, reviewID: id, auth: auth}
			if c.auth == "" {
				status, _ := f.post(t, "", map[string]any{"type": "invoke", "name": "adaptiveCard/action", "channelId": "msteams", "serviceUrl": f.serviceURL})
				assert.Equal(t, http.StatusUnauthorized, status)
				return
			}
			status, _ := f.click(t, c)
			assert.Equal(t, http.StatusUnauthorized, status)
		})
	}
	assert.Equal(t, queue.StatusPending, f.item(t, id).Status)
}

func TestTeams_QuorumVoteKeepsButtons(t *testing.T) {
	f := newTeamsFixture(t, teamsAliceObject+"=alice,"+teamsBobObject+"=bob")
	id := f.enqueue(t, 2)

	_, out := f.click(t, teamsClick{user: teamsAliceObject, verb: incident.TeamsApproveVerb, reviewID: id})
	text := cardText(out)
	assert.Contains(t, text, "Approval 1 of 2 by alice")
	assert.Contains(t, text, "Action.Execute", "buttons stay for the next reviewer")
	assert.Equal(t, queue.StatusPending, f.item(t, id).Status)

	_, out = f.click(t, teamsClick{user: teamsBobObject, verb: incident.TeamsApproveVerb, reviewID: id})
	assert.Contains(t, cardText(out), "Approved by bob")
	assert.Equal(t, queue.StatusApproved, f.item(t, id).Status)
}

func TestTeams_ReviewCardsGoThroughTheBot(t *testing.T) {
	f := newTeamsFixture(t, teamsAliceObject+"=alice")
	require.True(t, f.h.incident.Enabled())
	err := f.h.incident.Notify(context.Background(), incident.Event{
		Type: "authorization.review_required", RequiresHumanReview: true, ReviewID: "rev-9", Action: "send_email",
	})
	require.NoError(t, err)
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.sent, 1)
	b, _ := json.Marshal(f.sent[0])
	assert.Contains(t, string(b), `"verb":"lelu_approve"`)
	assert.Contains(t, string(b), `"review_id":"rev-9"`)
}

func TestTeams_LearnsServiceURLOnlyFromVerifiedActivities(t *testing.T) {
	f := newTeamsFixture(t, teamsAliceObject+"=alice")
	f.h.teams.serviceURL = "https://smba.trafficmanager.net/teams/"
	activity := map[string]any{
		"type": "message", "channelId": "msteams", "serviceUrl": f.serviceURL,
		"conversation": map[string]any{"id": teamsTestConv, "tenantId": teamsTestTenant},
		"channelData":  map[string]any{"tenant": map[string]any{"id": teamsTestTenant}},
	}
	forger, _ := rsa.GenerateKey(rand.Reader, 2048)
	status, _ := f.post(t, f.token(t, forger, nil), activity)
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "https://smba.trafficmanager.net/teams/", f.h.teams.currentServiceURL())

	status, _ = f.post(t, f.token(t, f.key, nil), activity)
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, f.serviceURL, f.h.teams.currentServiceURL())
}

func TestTeams_OffWithoutAppID(t *testing.T) {
	clearRiskEnv(t)
	t.Setenv("LELU_TEAMS_APP_ID", "")
	h, err := New(evaluator.New(), tokens.New(tokens.Config{SigningKey: "k"}), confidence.New(),
		audit.New(audit.Config{Sink: &lockedBuffer{}}), queue.NewInMemory(), "", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	assert.Nil(t, h.teams)
	assert.Nil(t, h.incident, "no notifier is made up when the bot is off")
	rec := httptest.NewRecorder()
	h.handleTeamsMessages(rec, httptest.NewRequest(http.MethodPost, teamsMessagesPath, bytes.NewReader(nil)))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}
