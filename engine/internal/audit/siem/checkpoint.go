package siem

// CheckpointWebhook delivers audit checkpoints (#252) to an HTTP endpoint
// outside the engine: a collector, a SIEM's generic HTTP input, or a small
// service that writes them to object storage with a retention lock.
//
// Each checkpoint is POSTed on its own as application/json, the same JSON
// object the checkpoint file holds. Checkpoints are rare (one per thousand
// events or per minute by default) and small, so there is no batching.
// Delivery happens on a goroutine of its own: a slow or failing endpoint never
// delays the audit writer. A checkpoint that still fails after the retries is
// counted and logged; the next one covers everything it did, so a lost
// checkpoint narrows what can be proven but never breaks it.

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

const (
	checkpointQueueDepth = 64
	checkpointAttempts   = 4
)

// CheckpointWebhook implements audit.CheckpointSink.
type CheckpointWebhook struct {
	url     string
	headers map[string]string
	client  *http.Client
	backoff time.Duration

	queue chan audit.Checkpoint
	done  chan struct{}
	once  sync.Once

	sent    atomic.Uint64
	dropped atomic.Uint64
	failed  atomic.Uint64
}

// CheckpointWebhookFromEnv builds the webhook named by
// LELU_AUDIT_CHECKPOINT_URL, or returns nil when it is unset. It shares the
// SIEM exporters' transport rules: https unless the host is loopback or
// LELU_SIEM_ALLOW_HTTP=true, LELU_SIEM_TIMEOUT, and
// LELU_SIEM_INSECURE_SKIP_VERIFY. LELU_AUDIT_CHECKPOINT_HEADERS adds headers
// ("k1=v1,k2=v2", values URL-decoded), for example an Authorization header.
func CheckpointWebhookFromEnv(getenv func(string) string) (*CheckpointWebhook, error) {
	raw := strings.TrimSpace(getenv(audit.EnvCheckpointURL))
	if raw == "" {
		return nil, nil
	}
	if err := checkURL(audit.EnvCheckpointURL, raw, isTrue(getenv("LELU_SIEM_ALLOW_HTTP"))); err != nil {
		return nil, err
	}
	headers, err := parseHeaders(getenv("LELU_AUDIT_CHECKPOINT_HEADERS"))
	if err != nil {
		return nil, fmt.Errorf("LELU_AUDIT_CHECKPOINT_HEADERS: %w", err)
	}
	tune, err := tuningFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: tune.Timeout}
	if isTrue(getenv("LELU_SIEM_INSECURE_SKIP_VERIFY")) {
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // explicit operator opt-in, documented as testing only
	}
	return NewCheckpointWebhook(raw, headers, client), nil
}

// NewCheckpointWebhook starts a webhook that POSTs checkpoints to url.
func NewCheckpointWebhook(url string, headers map[string]string, client *http.Client) *CheckpointWebhook {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	h := &CheckpointWebhook{
		url:     url,
		headers: headers,
		client:  client,
		backoff: time.Second,
		queue:   make(chan audit.Checkpoint, checkpointQueueDepth),
		done:    make(chan struct{}),
	}
	go h.loop()
	return h
}

// PublishCheckpoint queues c for delivery. It never blocks: when the queue is
// full the checkpoint is dropped, counted, and an error returned.
func (h *CheckpointWebhook) PublishCheckpoint(c audit.Checkpoint) (err error) {
	defer func() {
		if recover() != nil { // closed during shutdown
			h.dropped.Add(1)
			err = fmt.Errorf("checkpoint webhook is closed")
		}
	}()
	select {
	case h.queue <- c:
		return nil
	default:
		h.dropped.Add(1)
		return fmt.Errorf("checkpoint webhook queue is full")
	}
}

// Sent, Dropped and Failed count delivered, dropped (queue full) and failed
// (after retries) checkpoints.
func (h *CheckpointWebhook) Sent() uint64    { return h.sent.Load() }
func (h *CheckpointWebhook) Dropped() uint64 { return h.dropped.Load() }
func (h *CheckpointWebhook) Failed() uint64  { return h.failed.Load() }

// Close stops accepting checkpoints and waits up to timeout for the queued
// ones to be delivered. Call it after the audit writer's Close, so the final
// checkpoint is sent.
func (h *CheckpointWebhook) Close(timeout time.Duration) {
	h.once.Do(func() { close(h.queue) })
	select {
	case <-h.done:
	case <-time.After(timeout):
		log.Printf("audit checkpoints: webhook did not finish delivering within %s", timeout)
	}
}

func (h *CheckpointWebhook) loop() {
	defer close(h.done)
	for c := range h.queue {
		body, err := json.Marshal(c)
		if err != nil {
			h.failed.Add(1)
			continue
		}
		var lastErr error
		for attempt := 0; attempt < checkpointAttempts; attempt++ {
			if attempt > 0 {
				time.Sleep(h.backoff << (attempt - 1))
			}
			status, retry, err := h.post(body)
			if err == nil {
				lastErr = nil
				break
			}
			lastErr = fmt.Errorf("HTTP %d: %w", status, err)
			if !retry {
				break
			}
		}
		if lastErr != nil {
			h.failed.Add(1)
			log.Printf("audit checkpoints: checkpoint at seq %d (tree size %d) not delivered: %v", c.Seq, c.TreeSize, lastErr)
			continue
		}
		h.sent.Add(1)
	}
}

func (h *CheckpointWebhook) post(body []byte) (int, bool, error) {
	req, err := http.NewRequest(http.MethodPost, h.url, bytes.NewReader(body))
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "lelu-engine-checkpoint")
	for k, v := range h.headers {
		req.Header.Set(k, v)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return 0, true, fmt.Errorf("request failed: %w", redactURLError(err))
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, retryable(resp.StatusCode), fmt.Errorf("%s", snippet(respBody))
	}
	return resp.StatusCode, false, nil
}
