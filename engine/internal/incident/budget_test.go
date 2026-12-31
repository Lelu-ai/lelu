package incident

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// #411: INCIDENT_WEBHOOK_TIMEOUT_MS is per attempt, and the whole send's
// deadline follows from it.
func TestNotifier_Budget(t *testing.T) {
	const waits = 750 * time.Millisecond // 250 ms, then 500 ms
	if got, want := New(Config{}).Budget(), 6*time.Second+waits; got != want {
		t.Errorf("default budget = %v, want %v", got, want)
	}
	n := New(Config{Timeout: 10 * time.Second})
	if got, want := n.Budget(), 30*time.Second+waits; got != want {
		t.Errorf("budget at 10 s = %v, want %v", got, want)
	}
	n.SetTeamsBot(&fakeTeamsBot{})
	if got, want := n.Budget(), 33*time.Second+waits; got != want {
		t.Errorf("budget with a Teams bot = %v, want %v", got, want)
	}
	if got := (*Notifier)(nil).Budget(); got != 0 {
		t.Errorf("nil budget = %v", got)
	}
}

func TestNotifier_SlowSinkFailsPerAttemptWithinTheBudget(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hits.Add(1)
		<-release
	}))
	defer hook.Close()
	defer close(release)

	n := New(Config{WebhookURL: hook.URL, Timeout: 200 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), n.Budget())
	defer cancel()
	start := time.Now()
	if err := n.Notify(ctx, Event{Type: "authorization.denied"}); err == nil {
		t.Fatal("a sink that never answers should fail")
	}
	if took := time.Since(start); took < 3*200*time.Millisecond || took > n.Budget()+time.Second {
		t.Errorf("took %v, want three 200 ms attempts within %v", took, n.Budget())
	}
	if hits.Load() != 3 {
		t.Errorf("attempts = %d, want 3", hits.Load())
	}
}

type stuckTeamsBot struct{ left time.Duration }

func (b *stuckTeamsBot) SendTeamsMessage(ctx context.Context, _ map[string]any) error {
	d, _ := ctx.Deadline()
	b.left = time.Until(d)
	return context.DeadlineExceeded
}

func TestNotifier_TeamsBotHasItsOwnLimit(t *testing.T) {
	n := New(Config{Timeout: 10 * time.Second})
	bot := &stuckTeamsBot{}
	n.SetTeamsBot(bot)
	ctx, cancel := context.WithTimeout(context.Background(), n.Budget())
	defer cancel()
	_ = n.Notify(ctx, Event{Type: "authorization.denied"})
	if bot.left <= 0 || bot.left > teamsBotTimeout {
		t.Errorf("bot had %v, want at most %v", bot.left, teamsBotTimeout)
	}
}
