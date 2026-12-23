package server

// Teams approve and deny buttons through a Bot Framework bot (#387).
//
// A card posted through a Teams incoming webhook can't call back into the
// engine, so clickable approvals need a bot. With LELU_TEAMS_APP_ID set (an
// Azure Bot registration), the engine:
//
//  1. serves the bot's messaging endpoint, POST /integrations/teams/messages,
//     and refuses any call whose Bot Framework JWT doesn't validate
//     (teamsbot.Validator: Microsoft's signing keys, issuer, audience = the
//     app ID, expiry, the serviceurl claim, key endorsements);
//  2. with LELU_TEAMS_APP_PASSWORD and LELU_TEAMS_CONVERSATION_ID also set,
//     posts review cards to that conversation through the Bot Connector API
//     instead of the Teams webhook, with Action.Execute Approve and Deny
//     buttons carrying the review ID;
//  3. maps the clicking Teams user (their Microsoft Entra object ID) to a
//     reviewer credential through LELU_TEAMS_REVIEWERS, and refuses anyone
//     unmapped, or from another tenant when LELU_TEAMS_TENANT_ID is set;
//  4. resolves the review as that reviewer through resolveReview, exactly as
//     POST /v1/queue/{id}/approve or deny with that reviewer's key would; and
//  5. answers the click with the refreshed card, which says who decided.
//
// The route needs no Lelu credential: the Bot Framework JWT is the
// authentication. Without LELU_TEAMS_APP_ID it doesn't exist (404).

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/teamsbot"
)

const (
	teamsMessagesPath = "/integrations/teams/messages"
	teamsMaxBody      = 256 << 10
	// teamsDefaultServiceURL is Teams' global Bot Connector endpoint, used to
	// send cards until a verified activity from the review conversation
	// names the regional one.
	teamsDefaultServiceURL = "https://smba.trafficmanager.net/teams/"
	teamsInvokeAction      = "adaptiveCard/action"
)

// teamsBot is the configuration and state of the Teams bot; nil when
// LELU_TEAMS_APP_ID is unset.
type teamsBot struct {
	appID    string
	tenantID string
	// reviewers maps a Microsoft Entra object ID to a reviewer credential.
	reviewers map[string]string
	auth      *teamsbot.Validator
	conn      *teamsbot.Connector
	// conversationID is the conversation review cards go to; "" when the
	// bot only takes clicks.
	conversationID string
	now            func() time.Time

	mu         sync.Mutex
	serviceURL string
	// seen holds conversations already logged, so the log names each once.
	seen map[string]bool
}

// teamsBotFromEnv reads LELU_TEAMS_APP_ID, LELU_TEAMS_APP_PASSWORD,
// LELU_TEAMS_TENANT_ID, LELU_TEAMS_REVIEWERS ("<entra object id>=alice,..."),
// LELU_TEAMS_CONVERSATION_ID and LELU_TEAMS_SERVICE_URL. A mapping to a name
// that isn't a configured reviewer credential is dropped with a warning.
func teamsBotFromEnv(reviewerNames []string) *teamsBot {
	appID := strings.TrimSpace(os.Getenv("LELU_TEAMS_APP_ID"))
	if appID == "" {
		return nil
	}
	known := map[string]bool{}
	for _, n := range reviewerNames {
		known[n] = true
	}
	reviewers := map[string]string{}
	for _, pair := range strings.Split(os.Getenv("LELU_TEAMS_REVIEWERS"), ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		user, name, ok := strings.Cut(pair, "=")
		user, name = strings.ToLower(strings.TrimSpace(user)), strings.TrimSpace(name)
		if !ok || user == "" || name == "" {
			log.Printf("warning: LELU_TEAMS_REVIEWERS: ignoring %q (want ENTRA_OBJECT_ID=reviewer_name)", pair)
			continue
		}
		if !known[name] {
			log.Printf("warning: LELU_TEAMS_REVIEWERS: %q is not a reviewer in LELU_REVIEWER_KEYS or LELU_REVIEWER_KEY_HASHES; Teams user %s can't decide reviews", name, user)
			continue
		}
		reviewers[user] = name
	}
	tenant := strings.TrimSpace(os.Getenv("LELU_TEAMS_TENANT_ID"))
	serviceURL := strings.TrimSpace(os.Getenv("LELU_TEAMS_SERVICE_URL"))
	if serviceURL == "" {
		serviceURL = teamsDefaultServiceURL
	}
	client := &http.Client{Timeout: 10 * time.Second}
	t := &teamsBot{
		appID:     appID,
		tenantID:  tenant,
		reviewers: reviewers,
		auth:      teamsbot.NewValidator(appID),
		conn: &teamsbot.Connector{
			AppID:       appID,
			AppPassword: strings.TrimSpace(os.Getenv("LELU_TEAMS_APP_PASSWORD")),
			TokenURL:    teamsbot.TokenURL(tenant),
			Client:      client,
		},
		conversationID: strings.TrimSpace(os.Getenv("LELU_TEAMS_CONVERSATION_ID")),
		now:            time.Now,
		serviceURL:     serviceURL,
		seen:           map[string]bool{},
	}
	users := make([]string, 0, len(reviewers))
	for u, n := range reviewers {
		users = append(users, u+"="+n)
	}
	sort.Strings(users)
	log.Printf("teams approvals: bot endpoint on, at %s; reviewers: %s", teamsMessagesPath, strings.Join(users, ", "))
	if len(reviewers) == 0 {
		log.Printf("warning: teams approvals: LELU_TEAMS_REVIEWERS maps no Teams user to a reviewer, so every click will be refused")
	}
	switch {
	case t.canSend():
		log.Printf("teams approvals: review cards go to conversation %s through the bot", t.conversationID)
	case t.conn.AppPassword == "":
		log.Printf("warning: teams approvals: LELU_TEAMS_APP_PASSWORD is not set, so the bot can't send review cards")
	default:
		log.Printf("teams approvals: LELU_TEAMS_CONVERSATION_ID is not set, so the bot sends no review cards; add the bot to the review channel and mention it to log the channel's conversation ID")
	}
	if tenant == "" {
		log.Printf("warning: teams approvals: LELU_TEAMS_TENANT_ID is not set, so a mapped user is accepted from any tenant")
	}
	return t
}

// canSend reports whether the bot can post review cards.
func (t *teamsBot) canSend() bool {
	return t != nil && t.conn.AppPassword != "" && t.conversationID != ""
}

// SendTeamsMessage posts activity to the review conversation
// (incident.TeamsBot).
func (t *teamsBot) SendTeamsMessage(ctx context.Context, activity map[string]any) error {
	_, err := t.conn.Send(ctx, t.currentServiceURL(), t.conversationID, activity)
	return err
}

// currentServiceURL is where review cards are sent.
func (t *teamsBot) currentServiceURL() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.serviceURL
}

// teamsActivity is the part of a Bot Framework activity used here.
type teamsActivity struct {
	Type       string `json:"type"`
	Name       string `json:"name"`
	ChannelID  string `json:"channelId"`
	ServiceURL string `json:"serviceUrl"`
	From       struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		AADObjectID string `json:"aadObjectId"`
	} `json:"from"`
	Conversation struct {
		ID       string `json:"id"`
		TenantID string `json:"tenantId"`
	} `json:"conversation"`
	ChannelData struct {
		Tenant struct {
			ID string `json:"id"`
		} `json:"tenant"`
	} `json:"channelData"`
	Value struct {
		Action struct {
			Type string         `json:"type"`
			Verb string         `json:"verb"`
			Data map[string]any `json:"data"`
		} `json:"action"`
	} `json:"value"`
}

func (a *teamsActivity) tenant() string {
	if a.ChannelData.Tenant.ID != "" {
		return a.ChannelData.Tenant.ID
	}
	return a.Conversation.TenantID
}

func (h *Handler) handleTeamsMessages(w http.ResponseWriter, r *http.Request) {
	t := h.teams
	if t == nil {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, teamsMaxBody+1))
	if err != nil || len(body) > teamsMaxBody {
		writeError(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	}
	var a teamsActivity
	// The activity is parsed before the token is checked only to learn the
	// serviceUrl and channelId the token must vouch for; nothing in it is
	// acted on until the token validates.
	if err := json.Unmarshal(body, &a); err != nil {
		writeError(w, http.StatusUnauthorized, "invalid Bot Framework token")
		return
	}
	if err := t.auth.Validate(r.Context(), r.Header.Get("Authorization"), a.ServiceURL, a.ChannelID); err != nil {
		// Nothing about the reason goes back: it would help a forger.
		log.Printf("teams approvals: rejected request: %v", err)
		writeError(w, http.StatusUnauthorized, "invalid Bot Framework token")
		return
	}
	if a.ChannelID != teamsbot.ChannelTeams {
		writeError(w, http.StatusForbidden, "only Microsoft Teams is supported")
		return
	}
	t.observe(&a)

	if a.Type != "invoke" || a.Name != teamsInvokeAction {
		// Messages, installs and the like need no answer.
		w.WriteHeader(http.StatusOK)
		return
	}
	resp := h.decideTeamsAction(r.Context(), &a)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// observe remembers the service URL of the review conversation, which Teams
// may move between regions, and logs each conversation the bot hears from
// once, so an admin can find the ID for LELU_TEAMS_CONVERSATION_ID. Only
// called for activities whose token validated.
func (t *teamsBot) observe(a *teamsActivity) {
	if t.tenantID != "" && a.tenant() != t.tenantID {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if a.Conversation.ID != "" && a.Conversation.ID == t.conversationID && strings.HasPrefix(a.ServiceURL, "https://") {
		t.serviceURL = a.ServiceURL
	}
	if id := a.Conversation.ID; id != "" && !t.seen[id] && len(t.seen) < 1000 {
		t.seen[id] = true
		log.Printf("teams approvals: activity from conversation %q (tenant %q)", id, a.tenant())
	}
}

// teamsMessageResponse is an invoke response that shows text to the clicking
// user and leaves the card as it is.
func teamsMessageResponse(text string) map[string]any {
	return map[string]any{"statusCode": http.StatusOK, "type": "application/vnd.microsoft.activity.message", "value": text}
}

// decideTeamsAction applies one verified Action.Execute click and returns the
// invoke response.
func (h *Handler) decideTeamsAction(ctx context.Context, a *teamsActivity) map[string]any {
	t := h.teams
	var approve bool
	switch a.Value.Action.Verb {
	case incident.TeamsApproveVerb:
		approve = true
	case incident.TeamsDenyVerb:
	default:
		return teamsMessageResponse("Lelu doesn't know that action.")
	}
	if t.tenantID != "" && a.tenant() != t.tenantID {
		return teamsMessageResponse("This Microsoft Teams organization can't decide Lelu reviews.")
	}
	user := strings.ToLower(a.From.AADObjectID)
	reviewer, ok := t.reviewers[user]
	if user == "" || !ok {
		return teamsMessageResponse(fmt.Sprintf("You aren't a Lelu reviewer, so you can't decide this. An admin can map your Microsoft Entra object ID (%s) to a reviewer in LELU_TEAMS_REVIEWERS.", a.From.AADObjectID))
	}
	id, _ := a.Value.Action.Data[incident.TeamsReviewIDKey].(string)
	if id == "" {
		return teamsMessageResponse("This card names no review.")
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	item, err := h.queue.Get(ctx, id)
	if err != nil || item == nil {
		return teamsMessageResponse("That review no longer exists.")
	}
	note := fmt.Sprintf("via Teams by %s (%s)", reviewer, user)
	status, out := h.resolveReview(ctx, item, id, approve, resolveRequest{Note: note}, reviewer, true)
	if status != http.StatusOK {
		msg, _ := out["error"].(string)
		if msg == "" {
			msg = fmt.Sprintf("The decision was not applied (%d).", status)
		}
		return teamsMessageResponse(msg)
	}

	if approve {
		if pending, _ := out["status"].(string); pending == "pending" {
			return h.teamsCardResponse(ctx, id, false, fmt.Sprintf("Approval %v of %v by %s. Waiting for more reviewers.", out["approvals"], out["approvals_required"], reviewer))
		}
	}
	verdict := "Denied"
	if approve {
		verdict = "Approved"
	}
	line := fmt.Sprintf("%s by %s in Teams, %s", verdict, reviewer, t.now().UTC().Format("2006-01-02 15:04 UTC"))
	if msg, _ := out["mcp_tool_error"].(string); msg != "" {
		line += " (the MCP tool's pinned definition was not updated: " + msg + ")"
	}
	return h.teamsCardResponse(ctx, id, true, line)
}

// teamsCardResponse is an invoke response carrying the review's card rebuilt
// from the queue item with line added. A decided card has no buttons; a
// quorum vote keeps them for the next reviewer. The card is built the way
// the original was, under the same payload mode.
func (h *Handler) teamsCardResponse(ctx context.Context, id string, decided bool, line string) map[string]any {
	evt := incident.Event{
		Type:                "authorization.review_required",
		Severity:            "medium",
		Decision:            "human_review",
		RequiresHumanReview: true,
		ReviewID:            id,
	}
	if item, err := h.queue.Get(ctx, id); err == nil && item != nil {
		evt.TenantID, evt.Actor, evt.ActingFor, evt.Action = item.TenantID, item.Actor, item.ActingFor, item.Action
		evt.Reason, evt.ConfidenceUsed, evt.Scope = item.Reason, item.ConfidenceScore, item.Scope
		evt.Args, evt.ArgsTruncated = item.Args, item.ArgsTruncated
		if item.Status != queue.StatusPending && evt.Args == nil {
			evt.ArgsNote = "Arguments are no longer kept for this resolved review."
		}
		h.scrubIncident(incidentPayload{Engine: true, Text: []string{item.Reason}}, &evt)
	}
	card := incident.TeamsCard(evt, h.incident.Links(), !decided)
	body, _ := card["body"].([]any)
	card["body"] = append(body, incident.TeamsStatusBlock(line))
	return map[string]any{"statusCode": http.StatusOK, "type": "application/vnd.microsoft.card.adaptive", "value": card}
}
