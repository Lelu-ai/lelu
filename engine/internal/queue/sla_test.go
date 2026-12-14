package queue

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #382: sla_breached is computed on read from DueAt.

func TestSLABreached_ComputedOnRead(t *testing.T) {
	q := NewInMemory()
	ctx := context.Background()
	past := time.Now().Add(-time.Minute)
	future := time.Now().Add(time.Hour)

	late, err := q.EnqueueRequest(ctx, ReviewRequest{Actor: "bot", Action: "pay", PayloadFingerprint: "a", DueAt: &past})
	require.NoError(t, err)
	onTime, err := q.EnqueueRequest(ctx, ReviewRequest{Actor: "bot", Action: "pay2", PayloadFingerprint: "b", DueAt: &future})
	require.NoError(t, err)
	noSLA, err := q.EnqueueRequest(ctx, ReviewRequest{Actor: "bot", Action: "pay3", PayloadFingerprint: "c"})
	require.NoError(t, err)

	get := func(id string) *ReviewRequest {
		r, err := q.Get(ctx, id)
		require.NoError(t, err)
		return r
	}
	assert.True(t, get(late).SLABreached)
	assert.False(t, get(onTime).SLABreached)
	assert.False(t, get(noSLA).SLABreached)

	page, err := q.ListPendingPage(ctx, 10, 0)
	require.NoError(t, err)
	breached := map[string]bool{}
	for _, it := range page.Items {
		breached[it.ID] = it.SLABreached
	}
	assert.Equal(t, map[string]bool{late: true, onTime: false, noSLA: false}, breached)

	// A decided item is no longer in breach.
	require.NoError(t, q.Deny(ctx, late, "alice", "no"))
	assert.False(t, get(late).SLABreached)
}
