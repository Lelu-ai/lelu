package server

// Slack approve and deny buttons (#383).
//
// With LELU_SLACK_SIGNING_SECRET set, review messages sent to Slack
// (INCIDENT_WEBHOOK_SLACK_MODE) carry real Approve and Deny buttons instead of
// links. Slack posts each click to POST /integrations/slack/interactions,
// which:
//
//  1. verifies Slack's signature (HMAC-SHA256 over the timestamp and the raw
//     body, with the app's signing secret) and rejects requests more than
//     five minutes old, so a click can't be forged or replayed;
//  2. maps the clicking Slack user to a reviewer credential through
//     LELU_SLACK_REVIEWERS (Slack user ID → reviewer name from
//     LELU_REVIEWER_KEYS). An unmapped user, or one from another workspace
//     when LELU_SLACK_TEAM_ID is set, can't decide anything;
//  3. resolves the review as that reviewer through resolveReview, exactly as
//     POST /v1/queue/{id}/approve or deny with that reviewer's key would; and
//  4. updates the message through Slack's response_url, accepted only on
//     hooks.slack.com.
//
// The route needs no Lelu credential: the signature is the authentication.
// Without a signing secret it doesn't exist (404).

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/incident"
)

const (
	slackInteractionsPath = "/integrations/slack/interactions"
	slackMaxBody          = 64 << 10
	slackMaxSkew          = 5 * time.Minute
	slackResponseURLBase  = "https://hooks.slack.com/"
)

// slackInteractions is the configuration for the Slack buttons; nil when
// LELU_SLACK_SIGNING_SECRET is unset.
type slackInteractions struct {
	signingSecret []byte
	teamID        string
	// reviewers maps a Slack user ID to a reviewer credential name.
	reviewers map[string]string
	client    *http.Client
	// responseURLBase is the prefix a response_url must have. Tests point it
	// at a local server; in production it is always hooks.slack.com.
	responseURLBase string
	now             func() time.Time
}

// slackInteractionsFromEnv reads LELU_SLACK_SIGNING_SECRET,
// LELU_SLACK_REVIEWERS ("U012ABC=alice,U034DEF=bob") and LELU_SLACK_TEAM_ID.
// A mapping to a name that isn't a configured reviewer credential is dropped
// with a warning: it could never authenticate anyone.
func slackInteractionsFromEnv(reviewerNames []string) *slackInteractions {
	secret := strings.TrimSpace(os.Getenv("LELU_SLACK_SIGNING_SECRET"))
	if secret == "" {
		return nil
	}
	known := map[string]bool{}
	for _, n := range reviewerNames {
		known[n] = true
	}
	reviewers := map[string]string{}
	for _, pair := range strings.Split(os.Getenv("LELU_SLACK_REVIEWERS"), ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		user, name, ok := strings.Cut(pair, "=")
		user, name = strings.TrimSpace(user), strings.TrimSpace(name)
		if !ok || user == "" || name == "" {
			log.Printf("warning: LELU_SLACK_REVIEWERS: ignoring %q (want SLACK_USER_ID=reviewer_name)", pair)
			continue
		}
		if !known[name] {
			log.Printf("warning: LELU_SLACK_REVIEWERS: %q is not a reviewer in LELU_REVIEWER_KEYS or LELU_REVIEWER_KEY_HASHES; Slack user %s can't decide reviews", name, user)
			continue
		}
		reviewers[user] = name
	}
	s := &slackInteractions{
		signingSecret:   []byte(secret),
		teamID:          strings.TrimSpace(os.Getenv("LELU_SLACK_TEAM_ID")),
		reviewers:       reviewers,
		client:          &http.Client{Timeout: 5 * time.Second},
		responseURLBase: slackResponseURLBase,
		now:             time.Now,
	}
	users := make([]string, 0, len(reviewers))
	for u, n := range reviewers {
		users = append(users, u+"="+n)
	}
	sort.Strings(users)
	log.Printf("slack approvals: buttons on, at %s; reviewers: %s", slackInteractionsPath, strings.Join(users, ", "))
	if len(reviewers) == 0 {
		log.Printf("warning: slack approvals: LELU_SLACK_REVIEWERS maps no Slack user to a reviewer, so every click will be refused")
	}
	return s
}

// verify checks Slack's request signature and age.
// https://api.slack.com/authentication/verifying-requests-from-slack
func (s *slackInteractions) verify(header http.Header, body []byte) error {
	ts := header.Get("X-Slack-Request-Timestamp")
	sig := header.Get("X-Slack-Signature")
	if ts == "" || sig == "" {
		return fmt.Errorf("missing Slack signature headers")
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return fmt.Errorf("bad timestamp")
	}
	if age := s.now().Sub(time.Unix(sec, 0)); age > slackMaxSkew || age < -slackMaxSkew {
		return fmt.Errorf("request timestamp outside the %s window", slackMaxSkew)
	}
	mac := hmac.New(sha256.New, s.signingSecret)
	mac.Write([]byte("v0:" + ts + ":"))
	mac.Write(body)
	want := "v0=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return fmt.Errorf("signature mismatch")
	}
	return nil
}

// slackBlockAction is the part of Slack's block_actions payload used here.
type slackBlockAction struct {
	Type string `json:"type"`
	User struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	} `json:"user"`
	Team struct {
		ID string `json:"id"`
	} `json:"team"`
	Actions []struct {
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
	} `json:"actions"`
	ResponseURL string `json:"response_url"`
	Message     struct {
		Blocks []map[string]any `json:"blocks"`
	} `json:"message"`
}

func (h *Handler) handleSlackInteraction(w http.ResponseWriter, r *http.Request) {
	s := h.slack
	if s == nil {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, slackMaxBody+1))
	if err != nil || len(body) > slackMaxBody {
		writeError(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	}
	if err := s.verify(r.Header, body); err != nil {
		// Nothing about the reason goes back: it would help a forger.
		log.Printf("slack approvals: rejected request: %v", err)
		writeError(w, http.StatusUnauthorized, "invalid Slack signature")
		return
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad form body")
		return
	}
	var p slackBlockAction
	if err := json.Unmarshal([]byte(form.Get("payload")), &p); err != nil {
		writeError(w, http.StatusBadRequest, "bad payload")
		return
	}
	// Slack wants an answer within three seconds, and the response only goes
	// out when this handler returns. Acknowledge now and decide in the
	// background; the outcome is reported by updating the message through
	// response_url.
	w.WriteHeader(http.StatusOK)
	go h.decideSlackAction(p)
}

// decideSlackAction applies one verified button click.
func (h *Handler) decideSlackAction(p slackBlockAction) {
	s := h.slack
	if p.Type != "block_actions" || len(p.Actions) != 1 {
		return
	}
	action := p.Actions[0]
	var approve bool
	switch action.ActionID {
	case incident.SlackApproveActionID:
		approve = true
	case incident.SlackDenyActionID:
	default:
		return
	}
	reply := func(msg map[string]any) { s.respond(p.ResponseURL, msg) }

	if s.teamID != "" && p.Team.ID != s.teamID {
		reply(slackEphemeral("This Slack workspace can't decide Lelu reviews."))
		return
	}
	reviewer, ok := s.reviewers[p.User.ID]
	if !ok {
		reply(slackEphemeral(fmt.Sprintf("You aren't a Lelu reviewer, so you can't decide this. An admin can map your Slack user ID (%s) to a reviewer in LELU_SLACK_REVIEWERS.", p.User.ID)))
		return
	}

	// The request has been answered, so its context is done: use our own.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id := action.Value
	item, err := h.queue.Get(ctx, id)
	if err != nil || item == nil {
		reply(slackEphemeral("That review no longer exists."))
		return
	}
	note := fmt.Sprintf("via Slack by %s (%s)", reviewer, p.User.ID)
	status, out := h.resolveReview(ctx, item, id, approve, resolveRequest{Note: note}, reviewer, true)
	if status != http.StatusOK {
		msg, _ := out["error"].(string)
		if msg == "" {
			msg = fmt.Sprintf("The decision was not applied (%d).", status)
		}
		reply(slackEphemeral(msg))
		return
	}

	verdict := "Denied"
	if approve {
		verdict = "Approved"
		if pending, _ := out["status"].(string); pending == "pending" {
			reply(slackUpdate(p.Message.Blocks, false, fmt.Sprintf(":ballot_box_with_check: Approval %v of %v by %s. Waiting for more reviewers.", out["approvals"], out["approvals_required"], reviewer)))
			return
		}
	}
	icon := ":white_check_mark:"
	if !approve {
		icon = ":x:"
	}
	line := fmt.Sprintf("%s %s by %s in Slack, %s", icon, verdict, reviewer, s.now().UTC().Format("2006-01-02 15:04 UTC"))
	if msg, _ := out["mcp_tool_error"].(string); msg != "" {
		line += " (the MCP tool's pinned definition was not updated: " + msg + ")"
	}
	reply(slackUpdate(p.Message.Blocks, true, line))
}

// respond posts msg to the interaction's response_url. Only a hooks.slack.com
// URL is used: the payload is signed, but a URL taken from a request must
// never become a way to make the engine call somewhere else.
func (s *slackInteractions) respond(responseURL string, msg map[string]any) {
	if !strings.HasPrefix(responseURL, s.responseURLBase) {
		log.Printf("slack approvals: ignoring response_url outside %s", s.responseURLBase)
		return
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	resp, err := s.client.Post(responseURL, "application/json", bytes.NewReader(b))
	if err != nil {
		log.Printf("slack approvals: updating the message failed: %v", err)
		return
	}
	_ = resp.Body.Close()
}

func slackEphemeral(text string) map[string]any {
	return map[string]any{"response_type": "ephemeral", "replace_original": false, "text": text}
}

// slackUpdate replaces the original message with its own blocks plus a line
// saying what happened. When the review is decided the buttons are removed;
// a quorum vote leaves them for the next reviewer. The blocks come from the
// signed payload, i.e. the message the engine sent.
func slackUpdate(blocks []map[string]any, decided bool, line string) map[string]any {
	out := make([]map[string]any, 0, len(blocks)+1)
	for _, b := range blocks {
		if decided && b["block_id"] == incident.SlackActionsBlockID {
			continue
		}
		out = append(out, b)
	}
	out = append(out, map[string]any{
		"type":     "context",
		"elements": []map[string]any{{"type": "mrkdwn", "text": line}},
	})
	return map[string]any{"replace_original": true, "blocks": out, "text": line}
}

// slackReviewerNames is every configured reviewer credential name.
func (h *Handler) slackReviewerNames() []string {
	if h.credStore != nil {
		if names := h.credStore.ReviewerNames(); len(names) > 0 {
			return names
		}
	}
	return h.reviewers.names()
}
