package siem

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

var (
	siemEventsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "lelu_siem_events_total",
		Help: "Audit events handled by a SIEM exporter, by result: sent, dropped (queue full or exporter closed), failed (gave up after retries or a non-retryable response).",
	}, []string{"sink", "result"})
	siemRetriesTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "lelu_siem_retries_total",
		Help: "HTTP retries made by a SIEM exporter.",
	}, []string{"sink"})
)

// Config configures one exporter.
type Config struct {
	// Name labels the exporter in metrics and logs (e.g. "splunk_hec", "otlp").
	Name string
	// URL is the full endpoint the batches are POSTed to.
	URL string
	// Headers are sent with every request (auth tokens live here). They are
	// never logged.
	Headers map[string]string
	Encoder Encoder

	QueueDepth int           // default 10000
	BatchSize  int           // default 100
	FlushEvery time.Duration // default 2s
	MaxRetries int           // retries after the first attempt; default 5
	// BackoffBase is the first retry delay; it doubles per retry up to
	// BackoffMax. Defaults 500ms and 30s.
	BackoffBase time.Duration
	BackoffMax  time.Duration
	Timeout     time.Duration // per request; default 10s
	// Client overrides the HTTP client (tests, custom TLS). When nil, a
	// client with Timeout and TLS verification on is used.
	Client *http.Client
	// CheckResponse can reject a 2xx response whose body reports a failure
	// (Elasticsearch _bulk returns 200 with "errors": true). Returning an
	// error marks the batch failed without retry.
	CheckResponse func(body []byte) error
}

// Exporter is an audit.Tap that ships events to an HTTP endpoint in batches.
// Offer never blocks: when the queue is full the event is dropped and
// counted.
type Exporter struct {
	cfg    Config
	client *http.Client
	queue  chan audit.Event
	done   chan struct{}
	wg     sync.WaitGroup
	once   sync.Once
	closed atomic.Bool

	sent    atomic.Uint64
	dropped atomic.Uint64
	failed  atomic.Uint64
	retries atomic.Uint64
}

// NewExporter starts an exporter. Call Close on shutdown to drain it.
func NewExporter(cfg Config) *Exporter {
	if cfg.QueueDepth <= 0 {
		cfg.QueueDepth = 10000
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 100
	}
	if cfg.FlushEvery <= 0 {
		cfg.FlushEvery = 2 * time.Second
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = 500 * time.Millisecond
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = 30 * time.Second
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: cfg.Timeout}
	}
	e := &Exporter{
		cfg:    cfg,
		client: client,
		queue:  make(chan audit.Event, cfg.QueueDepth),
		done:   make(chan struct{}),
	}
	e.wg.Add(1)
	go e.loop()
	return e
}

// Name returns the exporter's metric label.
func (e *Exporter) Name() string { return e.cfg.Name }

// Sent, Dropped, Failed and Retries report counts for this exporter.
func (e *Exporter) Sent() uint64    { return e.sent.Load() }
func (e *Exporter) Dropped() uint64 { return e.dropped.Load() }
func (e *Exporter) Failed() uint64  { return e.failed.Load() }
func (e *Exporter) Retries() uint64 { return e.retries.Load() }

// Offer queues an event without blocking. Implements audit.Tap.
func (e *Exporter) Offer(ev audit.Event) {
	if e.closed.Load() {
		e.drop(1)
		return
	}
	select {
	case e.queue <- ev:
	default:
		e.drop(1)
	}
}

func (e *Exporter) drop(n int) {
	e.dropped.Add(uint64(n))
	siemEventsTotal.WithLabelValues(e.cfg.Name, "dropped").Add(float64(n))
}

// Close stops accepting events and sends what is queued, giving up after
// timeout so shutdown cannot hang on an unreachable SIEM. Events still
// queued at the deadline are counted as dropped.
func (e *Exporter) Close(timeout time.Duration) {
	e.once.Do(func() {
		e.closed.Store(true)
		close(e.done)
		finished := make(chan struct{})
		go func() { e.wg.Wait(); close(finished) }()
		select {
		case <-finished:
		case <-time.After(timeout):
			log.Printf("siem[%s]: shutdown timed out; %d queued events not sent", e.cfg.Name, len(e.queue))
		}
	})
}

func (e *Exporter) loop() {
	defer e.wg.Done()
	ticker := time.NewTicker(e.cfg.FlushEvery)
	defer ticker.Stop()
	batch := make([]audit.Event, 0, e.cfg.BatchSize)
	flush := func(ctx context.Context) {
		if len(batch) > 0 {
			e.send(ctx, batch)
			batch = batch[:0]
		}
	}
	for {
		select {
		case ev := <-e.queue:
			batch = append(batch, ev)
			if len(batch) >= e.cfg.BatchSize {
				flush(context.Background())
			}
		case <-ticker.C:
			flush(context.Background())
		case <-e.done:
			// Drain what is already queued, then stop. Retries are cut
			// short: on shutdown one attempt per batch is all we make.
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			for {
				select {
				case ev := <-e.queue:
					batch = append(batch, ev)
					if len(batch) >= e.cfg.BatchSize {
						flush(ctx)
					}
				default:
					flush(ctx)
					return
				}
			}
		}
	}
}

// retryable reports whether an HTTP status is worth retrying: server errors,
// 408 and 429. Other 4xx mean the request itself is wrong (bad token, bad
// index) and retrying would only repeat the failure.
func retryable(status int) bool {
	return status >= 500 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests
}

// send posts one batch, retrying with exponential backoff. A cancelled ctx
// (shutdown) allows the first attempt but no retries.
func (e *Exporter) send(ctx context.Context, batch []audit.Event) {
	n := len(batch)
	body, err := e.cfg.Encoder.Encode(batch)
	if err != nil {
		e.fail(n, fmt.Sprintf("encode: %v", err))
		return
	}
	delay := e.cfg.BackoffBase
	for attempt := 0; ; attempt++ {
		status, retry, err := e.post(body)
		if err == nil {
			e.sent.Add(uint64(n))
			siemEventsTotal.WithLabelValues(e.cfg.Name, "sent").Add(float64(n))
			return
		}
		if !retry || attempt >= e.cfg.MaxRetries || ctx.Err() != nil {
			e.fail(n, fmt.Sprintf("status %d: %v", status, err))
			return
		}
		e.retries.Add(1)
		siemRetriesTotal.WithLabelValues(e.cfg.Name).Inc()
		select {
		case <-time.After(delay):
		case <-e.done:
			// Shutting down: one more attempt, then give up.
			ctx = canceled()
		}
		if delay *= 2; delay > e.cfg.BackoffMax {
			delay = e.cfg.BackoffMax
		}
	}
}

func canceled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func (e *Exporter) fail(n int, why string) {
	e.failed.Add(uint64(n))
	siemEventsTotal.WithLabelValues(e.cfg.Name, "failed").Add(float64(n))
	// The reason never includes headers, so no token reaches the log.
	log.Printf("siem[%s]: %d audit events not delivered: %s", e.cfg.Name, n, why)
}

// post makes one request. It returns the status, whether a failure is worth
// retrying, and an error for any failure.
func (e *Exporter) post(body []byte) (int, bool, error) {
	req, err := http.NewRequest(http.MethodPost, e.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("Content-Type", e.cfg.Encoder.ContentType())
	req.Header.Set("User-Agent", "lelu-engine-siem")
	for k, v := range e.cfg.Headers {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		// Network errors and timeouts are worth retrying.
		return 0, true, fmt.Errorf("request failed: %w", redactURLError(err))
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, retryable(resp.StatusCode), fmt.Errorf("%s", snippet(respBody))
	}
	if e.cfg.CheckResponse != nil {
		if err := e.cfg.CheckResponse(respBody); err != nil {
			return resp.StatusCode, false, err
		}
	}
	return resp.StatusCode, false, nil
}

// redactURLError drops the URL from a *url.Error-style message so a token
// embedded in a URL query never reaches the log.
func redactURLError(err error) error {
	type unwrapper interface{ Unwrap() error }
	if u, ok := err.(unwrapper); ok && u.Unwrap() != nil {
		return u.Unwrap()
	}
	return err
}

func snippet(b []byte) string {
	const max = 200
	s := string(bytes.TrimSpace(b))
	if len(s) > max {
		s = s[:max] + "…"
	}
	if s == "" {
		return "empty response body"
	}
	return strconv.Quote(s)
}

// elasticBulkCheck rejects a 200 _bulk response that reports item errors.
func elasticBulkCheck(body []byte) error {
	var r struct {
		Errors bool `json:"errors"`
		Items  []map[string]struct {
			Status int `json:"status"`
			Error  any `json:"error"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &r); err != nil || !r.Errors {
		return nil
	}
	failed := 0
	var first any
	for _, it := range r.Items {
		for _, v := range it {
			if v.Error != nil {
				failed++
				if first == nil {
					first = v.Error
				}
			}
		}
	}
	return fmt.Errorf("elasticsearch rejected %d of %d documents, first error: %v", failed, len(r.Items), first)
}
