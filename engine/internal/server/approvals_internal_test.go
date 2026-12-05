package server

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

func TestGrantableReview(t *testing.T) {
	tests := []struct {
		name      string
		mcp       bool
		anomalies int
		approvals int
		want      bool
	}{
		{"policy, confidence or risk review", false, 0, 0, true},
		{"one approval required", false, 0, 1, true},
		{"MCP check flagged the call", true, 0, 0, false},
		{"actor in a denial spike", false, 1, 0, false},
		{"rule needs two approvals", false, 0, 2, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, grantableReview(tt.mcp, tt.anomalies, tt.approvals))
		})
	}
}

func TestEscalateOverdueReviews_OncePerItem(t *testing.T) {
	clearRiskEnv(t)
	q := queue.NewInMemory()
	auditBuf := &lockedBuffer{}
	h, err := New(evaluator.New(), tokens.New(tokens.Config{SigningKey: "k"}), confidence.New(),
		audit.New(audit.Config{BatchSize: 1, FlushEvery: 5 * time.Millisecond, Sink: auditBuf}),
		q, "", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)

	ctx := context.Background()
	old, err := q.Enqueue(ctx, "", "bot", "send_email", nil, 0.5, "needs a person", "", "fp")
	require.NoError(t, err)

	assert.Empty(t, h.escalateOverdueReviews(ctx, time.Hour), "nothing is an hour old")
	assert.Equal(t, []string{old}, h.escalateOverdueReviews(ctx, time.Nanosecond))
	assert.Empty(t, h.escalateOverdueReviews(ctx, time.Nanosecond), "each item escalates once")

	// A resolved item is no longer pending and never escalates.
	resolved, err := q.Enqueue(ctx, "", "bot", "send_sms", nil, 0.5, "needs a person", "", "fp2")
	require.NoError(t, err)
	require.NoError(t, q.Deny(ctx, resolved, "alice", "no"))
	assert.Empty(t, h.escalateOverdueReviews(ctx, time.Nanosecond))

	require.Eventually(t, func() bool {
		return strings.Contains(auditBuf.String(), "review:escalated")
	}, 2*time.Second, 20*time.Millisecond)
}

func TestReviewEscalateAfterParsing(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 0, "30m": 30 * time.Minute, "bad": 0, "-5m": 0} {
		t.Setenv("LELU_REVIEW_ESCALATE_AFTER", v)
		assert.Equal(t, want, reviewEscalateAfter(), v)
	}
	for v, want := range map[string]time.Duration{"": defaultMaxGrantTTL, "2h": 2 * time.Hour, "x": defaultMaxGrantTTL} {
		t.Setenv("LELU_MAX_GRANT_TTL", v)
		assert.Equal(t, want, maxGrantTTL(), v)
	}
}

// lockedBuffer is an audit sink that tests can read while the audit writer's
// goroutine is still writing to it. A bare bytes.Buffer races under -race.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
