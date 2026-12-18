package incident

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// #387: review cards sent through the Teams bot.

type fakeTeamsBot struct {
	mu   sync.Mutex
	sent []map[string]any
}

func (b *fakeTeamsBot) SendTeamsMessage(_ context.Context, activity map[string]any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent = append(b.sent, activity)
	return nil
}

func cardActions(t *testing.T, activity map[string]any) []map[string]any {
	t.Helper()
	card := activity["attachments"].([]map[string]any)[0]["content"].(map[string]any)
	actions, _ := card["actions"].([]map[string]any)
	return actions
}

func TestTeamsCard_InteractiveButtons(t *testing.T) {
	ev := Event{Type: "authorization.review_required", RequiresHumanReview: true, ReviewID: "rev-1", Action: "send_email"}
	actions := TeamsCard(ev, Links{DashboardURL: "https://dash.example"}, true)["actions"].([]map[string]any)
	if len(actions) != 3 {
		t.Fatalf("actions = %v", actions)
	}
	for i, verb := range []string{TeamsApproveVerb, TeamsDenyVerb} {
		a := actions[i]
		if a["type"] != "Action.Execute" || a["verb"] != verb {
			t.Fatalf("action %d = %v", i, a)
		}
		if a["data"].(map[string]any)[TeamsReviewIDKey] != "rev-1" {
			t.Fatalf("action %d carries no review ID: %v", i, a)
		}
	}
	if actions[2]["type"] != "Action.OpenUrl" {
		t.Fatalf("the dashboard link stays: %v", actions[2])
	}

	// Not interactive (the webhook card), or no review ID: no Execute buttons.
	for _, card := range []map[string]any{
		TeamsCard(ev, Links{}, false),
		TeamsCard(Event{Type: "authorization.review_required", RequiresHumanReview: true}, Links{}, true),
	} {
		b, _ := json.Marshal(card)
		if strings.Contains(string(b), "Action.Execute") {
			t.Fatalf("unexpected Execute button: %s", b)
		}
	}
}

func TestNotifier_TeamsBotReplacesTeamsWebhook(t *testing.T) {
	var hits atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer hook.Close()

	n := New(Config{WebhookURL: hook.URL, TeamsMode: true})
	bot := &fakeTeamsBot{}
	n.SetTeamsBot(bot)
	ev := Event{Type: "authorization.review_required", RequiresHumanReview: true, ReviewID: "rev-1"}
	if err := n.Notify(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatal("the Teams webhook would post the card a second time, without buttons")
	}
	if len(bot.sent) != 1 || len(cardActions(t, bot.sent[0])) != 2 {
		t.Fatalf("bot sent %v", bot.sent)
	}
	// review.resolved is PagerDuty's; the bot doesn't post it.
	_ = n.Notify(context.Background(), Event{Type: EventReviewResolved, ReviewID: "rev-1"})
	if len(bot.sent) != 1 {
		t.Fatal("review.resolved sent to Teams")
	}
}

func TestNotifier_TeamsBotAlongsideAnotherWebhook(t *testing.T) {
	var hits atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer hook.Close()

	n := New(Config{WebhookURL: hook.URL, SlackMode: true, Events: []string{"authorization.review_required"}})
	bot := &fakeTeamsBot{}
	n.SetTeamsBot(bot)
	_ = n.Notify(context.Background(), Event{Type: "authorization.review_required", RequiresHumanReview: true, ReviewID: "rev-1"})
	_ = n.Notify(context.Background(), Event{Type: "authorization.denied"}) // filtered out for both
	if hits.Load() != 1 || len(bot.sent) != 1 {
		t.Fatalf("webhook hits %d, bot sends %d; want 1 and 1", hits.Load(), len(bot.sent))
	}
}

func TestNotifier_BotOnlyIsEnabled(t *testing.T) {
	n := New(Config{})
	if n.Enabled() {
		t.Fatal("enabled with nothing configured")
	}
	n.SetTeamsBot(&fakeTeamsBot{})
	if !n.Enabled() {
		t.Fatal("a Teams bot alone enables the notifier")
	}
}
