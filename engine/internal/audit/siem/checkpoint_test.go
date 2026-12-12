package siem

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

func TestCheckpointWebhook_DeliversAndRetries(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var got []audit.Checkpoint
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Equal(t, "Bearer t0k", r.Header.Get("Authorization"))
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable) // first attempt fails, retried
			return
		}
		var c audit.Checkpoint
		require.NoError(t, json.NewDecoder(r.Body).Decode(&c))
		mu.Lock()
		got = append(got, c)
		mu.Unlock()
	}))
	defer srv.Close()

	h := NewCheckpointWebhook(srv.URL, map[string]string{"Authorization": "Bearer t0k"}, srv.Client())
	h.backoff = time.Millisecond
	require.NoError(t, h.PublishCheckpoint(audit.Checkpoint{Type: audit.CheckpointType, Seq: 7, TreeSize: 7, MerkleRoot: "r"}))
	h.Close(5 * time.Second)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, got, 1)
	assert.Equal(t, uint64(7), got[0].Seq)
	assert.Equal(t, uint64(1), h.Sent())
	assert.Equal(t, uint64(0), h.Failed())
}

func TestCheckpointWebhook_GivesUpOnClientError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	h := NewCheckpointWebhook(srv.URL, nil, srv.Client())
	h.backoff = time.Millisecond
	require.NoError(t, h.PublishCheckpoint(audit.Checkpoint{Seq: 1}))
	h.Close(5 * time.Second)
	assert.Equal(t, int32(1), calls.Load())
	assert.Equal(t, uint64(1), h.Failed())
	assert.Error(t, h.PublishCheckpoint(audit.Checkpoint{Seq: 2}), "publishing after Close must fail, not panic")
}

func TestCheckpointWebhookFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	h, err := CheckpointWebhookFromEnv(env(nil))
	require.NoError(t, err)
	assert.Nil(t, h)

	_, err = CheckpointWebhookFromEnv(env(map[string]string{audit.EnvCheckpointURL: "http://collector.example.com/cp"}))
	assert.Error(t, err, "plain http to a remote host")

	h, err = CheckpointWebhookFromEnv(env(map[string]string{
		audit.EnvCheckpointURL:          "http://127.0.0.1:9/cp",
		"LELU_AUDIT_CHECKPOINT_HEADERS": "Authorization=Bearer%20x",
	}))
	require.NoError(t, err)
	assert.Equal(t, "Bearer x", h.headers["Authorization"])
	h.Close(time.Second)
}
