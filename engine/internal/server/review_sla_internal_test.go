package server

import (
	"context"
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

// #382: escalation follows each item's deadline.

func newSLAHandler(t *testing.T, q *queue.Queue) *Handler {
	t.Helper()
	clearRiskEnv(t)
	t.Setenv("LELU_REVIEW_ESCALATE_AFTER", "")
	h, err := New(evaluator.New(), tokens.New(tokens.Config{SigningKey: "k"}), confidence.New(),
		audit.New(audit.Config{Sink: &lockedBuffer{}}), q, "", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	return h
}

func TestEscalate_FollowsItemDeadline(t *testing.T) {
	q := queue.NewInMemory()
	h := newSLAHandler(t, q)
	ctx := context.Background()
	past := time.Now().Add(-time.Second)
	future := time.Now().Add(time.Hour)

	late, err := q.EnqueueRequest(ctx, queue.ReviewRequest{Actor: "bot", Action: "pay", PayloadFingerprint: "a", DueAt: &past})
	require.NoError(t, err)
	_, err = q.EnqueueRequest(ctx, queue.ReviewRequest{Actor: "bot", Action: "pay2", PayloadFingerprint: "b", DueAt: &future})
	require.NoError(t, err)
	_, err = q.EnqueueRequest(ctx, queue.ReviewRequest{Actor: "bot", Action: "pay3", PayloadFingerprint: "c"})
	require.NoError(t, err)

	// No default: only the item past its own deadline escalates.
	assert.Equal(t, []string{late}, h.escalateOverdueReviews(ctx, 0))
	assert.Empty(t, h.escalateOverdueReviews(ctx, 0), "each item escalates once")

	// The default applies to an item without a deadline, never overriding a
	// later one an item has.
	got := h.escalateOverdueReviews(ctx, time.Nanosecond)
	assert.Len(t, got, 1, "only the item with no deadline of its own")
}

func TestReviewDueAt(t *testing.T) {
	h := &Handler{}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	assert.Nil(t, h.reviewDueAt(0, now), "no rule SLA and no default")
	assert.Equal(t, now.Add(30*time.Minute), *h.reviewDueAt(30*time.Minute, now))
	h.escalateAfter = time.Hour
	assert.Equal(t, now.Add(time.Hour), *h.reviewDueAt(0, now), "default when the rule sets none")
	assert.Equal(t, now.Add(10*time.Minute), *h.reviewDueAt(10*time.Minute, now), "the rule wins")
}
