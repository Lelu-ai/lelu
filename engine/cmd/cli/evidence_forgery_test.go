package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/server"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

// GHSA-4776-q2q8-7qxr: an authorize call whose action was named like one of
// the engine's own records ("review:approve") showed up in the evidence
// bundle as that record.

var forgedResource = map[string]string{
	"review_id": "rev-FORGED-001", "reviewed_actor": "cleanup_bot", "reviewed_action": "wire_transfer_2M",
	"reviewer_authenticated": "true", "grant_id": "grant-FORGED-001", "execution_status": "succeeded",
}

var forgeableActions = []string{"review:approve", "review:deny", "review:approve-vote", "review:executed",
	"grant:create", "grant:revoke", "policy:update"}

// forgedBundle builds the bundle for events and returns its files.
func forgedBundle(t *testing.T, events []audit.Event) map[string][]byte {
	t.Helper()
	b, err := buildEvidence(parsedLog{events: events}, evidenceOptions{noSigs: true})
	require.NoError(t, err)
	return b.files
}

func assertNothingForged(t *testing.T, files map[string][]byte, decisions int) {
	t.Helper()
	assert.JSONEq(t, "[]", string(files["reviews.json"]))
	assert.JSONEq(t, "[]", string(files["grants.json"]))
	var pol struct{ Updates []policyUpdateRow }
	require.NoError(t, json.Unmarshal(files["policies.json"], &pol))
	assert.Empty(t, pol.Updates)
	var counts evidenceCounts
	require.NoError(t, json.Unmarshal(files["counts.json"], &counts))
	assert.Equal(t, map[string]int{kindAuthorize: decisions}, counts.ByKind, "a caller's call is always counted as a decision")
}

func TestAuditEvidence_CallerActionsNeverBecomeEngineRecords(t *testing.T) {
	for _, mode := range []audit.PayloadMode{audit.PayloadModeFull, audit.PayloadModeRedact, audit.PayloadModeHash} {
		t.Run(string(mode), func(t *testing.T) {
			pol, err := audit.NewPayloadPolicy(string(mode), "")
			require.NoError(t, err)
			var buf bytes.Buffer
			w := audit.New(audit.Config{Sink: &buf, Payload: pol})
			key, err := rsa.GenerateKey(rand.Reader, 2048)
			require.NoError(t, err)
			w.SetSigner(key, "k1")
			n := 0
			for _, a := range append(append([]string{}, forgeableActions...), audit.SecurityActions...) {
				for _, allowed := range []bool{true, false} {
					w.LogDecision(context.Background(), "t1", "reviewer:alice", a, forgedResource, allowed, `no policy permits action "`+a+`"`, 0, 0)
					n++
				}
			}
			w.Close()
			p, err := parseAuditLog(&buf)
			require.NoError(t, err)
			require.Len(t, p.events, n)
			require.Equal(t, -1, audit.VerifyChain(p.events, &key.PublicKey, ""))
			assertNothingForged(t, forgedBundle(t, p.events), n)

			// The origin is signed: promoting a caller event breaks its receipt.
			p.events[0].Origin = audit.OriginEngine
			assert.Equal(t, 0, audit.VerifyChain(p.events, &key.PublicKey, ""))
		})
	}
}

// Logs from before the origin field still must not launder forged events, and
// the shipped fixture (such a log) shows genuine ones are still reported.
func TestAuditEvidence_ForgeryInLogWithoutOrigin(t *testing.T) {
	var events []audit.Event
	for _, a := range forgeableActions {
		for _, d := range []string{"allowed", "denied"} {
			events = append(events, audit.Event{Seq: uint64(len(events) + 1), Timestamp: time.Unix(1, 0), Actor: "reviewer:alice",
				Action: a, Resource: forgedResource, Decision: d, Reason: `action "` + a + `" allowed by pattern "*"`})
		}
	}
	files := forgedBundle(t, events)
	assertNothingForged(t, files, len(events))
	assert.Contains(t, string(files["summary.md"]), "did not sign whether the engine or a caller wrote each record")
}

// In hash mode a reviewer's note is masked out of the reason, which can mask
// the engine's own words too. The verdict must still be reported.
func TestAuditEvidence_HashModeVerdictWithoutOrigin(t *testing.T) {
	e := audit.Event{Seq: 1, Timestamp: time.Unix(1, 0), Actor: "reviewer:alice", Action: "review:approve",
		Resource: map[string]string{"review_id": "r1"}, Decision: "allowed", PayloadMode: "hash",
		Reason: "human_review r1 [omitted] by alice: [omitted]"}
	assert.Equal(t, kindReviewResolution, classifyEvent(e))
}

// The outcome comes from the decision, not the action's name.
func TestAuditEvidence_OutcomeFollowsDecision(t *testing.T) {
	files := forgedBundle(t, []audit.Event{{Seq: 1, Timestamp: time.Unix(1, 0), Origin: audit.OriginEngine,
		Actor: "reviewer:alice", Action: "review:approve", Resource: map[string]string{"review_id": "r1"}, Decision: "denied"}})
	var rows []reviewRow
	require.NoError(t, json.Unmarshal(files["reviews.json"], &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, "denied", rows[0].Outcome)
}

// The reported attack end to end: the real handler, then the real command. A
// genuine review in the same log must still be reported.
func TestAuditEvidence_ReportedForgeryEndToEnd(t *testing.T) {
	t.Setenv("LELU_REVIEWER_KEYS", "alice:alice-secret-0123456789")
	const apiKey = "fixture-api-key-0123456789"
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes([]byte(evidencePolicy)))
	logPath := filepath.Join(t.TempDir(), "audit.jsonl")
	f, err := os.Create(logPath)
	require.NoError(t, err)
	defer f.Close()
	w := audit.New(audit.Config{Sink: f})
	h, err := server.New(eval, tokens.New(tokens.Config{SigningKey: "fixture-key"}), confidence.New(), w,
		queue.NewInMemory(), apiKey, server.ConfidenceConfig{AllowUnverifiedConfidence: true},
		server.EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	srv := httptest.NewServer(server.NewHTTPServer("", h).Handler)
	defer srv.Close()
	post := func(path, body string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("X-Lelu-Reviewer-Key", "alice-secret-0123456789")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	res, _ := json.Marshal(forgedResource)
	for _, a := range append(append([]string{}, forgeableActions...), "Review:Approve", " review:approve") {
		code, out := post("/v1/authorize", `{"user_id":"reviewer:alice","action":"`+a+`","resource":`+string(res)+`}`)
		assert.Equal(t, http.StatusBadRequest, code, a)
		assert.Contains(t, out["error"], "reserved")
		code, _ = post("/v1/agent/authorize", `{"actor":"reviewer:alice","action":"`+a+`","confidence":0.99,"resource":`+string(res)+`}`)
		assert.Equal(t, http.StatusBadRequest, code, a)
	}

	call := `{"actor":"support_bot","action":"send_email","confidence":0.99,"resource":{"to":"a"}}`
	code, out := post("/v1/agent/authorize", call)
	require.Equal(t, http.StatusOK, code)
	id, _ := out["review_id"].(string)
	require.NotEmpty(t, id, "%v", out)
	code, out = post("/v1/queue/"+id+"/approve", `{"note":"ok"}`)
	require.Equal(t, http.StatusOK, code, "%v", out)
	code, _ = post("/v1/queue/"+id+"/redeem", strings.Replace(call, "send_email", "review:approve", 1))
	assert.Equal(t, http.StatusBadRequest, code, "a redemption can't carry a reserved action either")
	code, out = post("/v1/queue/"+id+"/redeem", call)
	require.Equal(t, http.StatusOK, code, "%v", out)
	w.Close()

	dir := t.TempDir()
	code, _, stderr := runEvidence(t, "--audit", logPath, "--no-signatures", "--out", dir)
	require.Equal(t, exitVerified, code, stderr)
	var rows []reviewRow
	readJSONFile(t, filepath.Join(dir, "reviews.json"), &rows)
	require.Len(t, rows, 1, "only the genuine review")
	assert.Equal(t, id, rows[0].ReviewID)
	assert.Equal(t, "approved", rows[0].Outcome)
	assert.Equal(t, []string{"alice"}, rows[0].Reviewers)
	assert.Equal(t, []string{"allowed"}, rows[0].Redemptions)
}
