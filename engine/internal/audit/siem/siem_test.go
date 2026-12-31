package siem

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

var product = Product{Name: "Lelu", Vendor: "Lelu", Version: "test"}

func sampleEvent(seq uint64, decision string) audit.Event {
	return audit.Event{
		Seq:          seq,
		TenantID:     "acme",
		TraceID:      "6f1c2b9e-3a4d-4e5f-8a7b-0c1d2e3f4a5b",
		Timestamp:    time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC),
		Actor:        "billing_bot",
		Action:       "refund_payment",
		Resource:     map[string]string{"order": "o-42"},
		Decision:     decision,
		Reason:       "policy says so",
		LatencyMS:    1.5,
		PolicyDigest: "pd",
		PrevHash:     "ph",
		Signature:    "sig",
		KeyID:        "kid1",
	}
}

// recorder is an httptest server that records request bodies and answers
// with the next status in statuses (the last one repeats).
type recorder struct {
	mu       sync.Mutex
	bodies   [][]byte
	headers  []http.Header
	statuses []int
	calls    atomic.Int32
	srv      *httptest.Server
}

func newRecorder(t *testing.T, statuses ...int) *recorder {
	r := &recorder{statuses: statuses}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		n := int(r.calls.Add(1)) - 1
		r.mu.Lock()
		r.bodies = append(r.bodies, b)
		r.headers = append(r.headers, req.Header.Clone())
		st := http.StatusOK
		if len(r.statuses) > 0 {
			if n < len(r.statuses) {
				st = r.statuses[n]
			} else {
				st = r.statuses[len(r.statuses)-1]
			}
		}
		r.mu.Unlock()
		w.WriteHeader(st)
		_, _ = w.Write([]byte(`{"text":"ok"}`))
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *recorder) body(i int) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bodies[i]
}

func fastConfig(name, url string, enc Encoder) Config {
	return Config{
		Name: name, URL: url, Encoder: enc,
		BatchSize: 10, FlushEvery: 20 * time.Millisecond,
		BackoffBase: time.Millisecond, BackoffMax: 5 * time.Millisecond,
		MaxRetries: 3, Timeout: 2 * time.Second,
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestToOCSF_Mapping(t *testing.T) {
	cases := map[string][2]int{ // decision -> {action_id, disposition_id}
		"allowed":      {1, 1},
		"denied":       {2, 2},
		"human_review": {99, 14},
		"compute":      {2, 7},
		"mystery":      {99, 99},
	}
	for decision, want := range cases {
		o := ToOCSF(sampleEvent(7, decision), product)
		assert.Equal(t, 6003, o["class_uid"], decision)
		assert.Equal(t, 600399, o["type_uid"], decision)
		assert.Equal(t, want[0], o["action_id"], decision)
		assert.Equal(t, want[1], o["disposition_id"], decision)
	}

	o := ToOCSF(sampleEvent(7, "denied"), product)
	assert.Equal(t, int64(1796205600000), o["time"])
	assert.Equal(t, "refund_payment", o["api"].(map[string]any)["operation"])
	user := o["actor"].(map[string]any)["user"].(map[string]any)
	assert.Equal(t, "billing_bot", user["name"])
	assert.Equal(t, map[string]any{"uid": "acme"}, user["org"])
	md := o["metadata"].(map[string]any)
	assert.Equal(t, OCSFVersion, md["version"])
	assert.Equal(t, []string{"security_control"}, md["profiles"])
	lelu := o["unmapped"].(map[string]any)["lelu"].(map[string]any)
	assert.Equal(t, uint64(7), lelu["seq"])
	assert.Equal(t, "sig", lelu["signature"])
	assert.Equal(t, "pd", lelu["policy_digest"])
	assert.Equal(t, []map[string]any{{"type": "order", "uid": "o-42"}}, o["resources"])
}

func TestOCSFExporter_SendsNDJSONBatches(t *testing.T) {
	rec := newRecorder(t)
	cfg := fastConfig("ocsf", rec.srv.URL, OCSFEncoder{Product: product})
	cfg.Headers = map[string]string{"Authorization": "Bearer t0k"}
	ex := NewExporter(cfg)
	for i := 1; i <= 25; i++ {
		ex.Offer(sampleEvent(uint64(i), "allowed"))
	}
	waitFor(t, func() bool { return ex.Sent() == 25 })
	ex.Close(time.Second)

	// 25 events in batches of at most 10.
	total := 0
	for i := 0; i < int(rec.calls.Load()); i++ {
		lines := 0
		sc := bufio.NewScanner(bytes.NewReader(rec.body(i)))
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			var obj map[string]any
			require.NoError(t, json.Unmarshal(sc.Bytes(), &obj))
			assert.EqualValues(t, 6003, obj["class_uid"])
			lines++
		}
		assert.LessOrEqual(t, lines, 10)
		total += lines
	}
	assert.Equal(t, 25, total)
	assert.Equal(t, "Bearer t0k", rec.headers[0].Get("Authorization"))
	assert.Equal(t, "application/x-ndjson", rec.headers[0].Get("Content-Type"))
}

func TestSplunkHEC_Envelope(t *testing.T) {
	b, err := SplunkHECEncoder{Product: product, Index: "sec"}.Encode([]audit.Event{sampleEvent(1, "denied")})
	require.NoError(t, err)
	var env map[string]any
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(b), &env))
	assert.Equal(t, "lelu:audit:ocsf", env["sourcetype"])
	assert.Equal(t, "lelu-engine", env["source"])
	assert.Equal(t, "sec", env["index"])
	assert.InDelta(t, 1796205600.0, env["time"], 0.001)
	ev := env["event"].(map[string]any)
	assert.EqualValues(t, 2, ev["disposition_id"])
	assert.Equal(t, "Blocked", ev["disposition"])
}

func TestElasticBulk_Body(t *testing.T) {
	b, err := ElasticBulkEncoder{Product: product}.Encode([]audit.Event{sampleEvent(1, "allowed"), sampleEvent(2, "denied")})
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	require.Len(t, lines, 4)
	assert.JSONEq(t, `{"create":{"_index":"lelu-audit"}}`, lines[0])
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &doc))
	assert.Equal(t, "2026-12-02T10:00:00.000Z", doc["@timestamp"])

	assert.Error(t, elasticBulkCheck([]byte(`{"errors":true,"items":[{"create":{"status":400,"error":{"type":"mapper_parsing_exception"}}}]}`)))
	assert.NoError(t, elasticBulkCheck([]byte(`{"errors":false,"items":[]}`)))
}

func TestOTLPLogs_JSONShape(t *testing.T) {
	b, err := OTLPLogsEncoder{Product: product}.Encode([]audit.Event{sampleEvent(3, "human_review")})
	require.NoError(t, err)
	var req struct {
		ResourceLogs []struct {
			Resource struct {
				Attributes []otlpKV `json:"attributes"`
			} `json:"resource"`
			ScopeLogs []struct {
				Scope      map[string]any  `json:"scope"`
				LogRecords []otlpLogRecord `json:"logRecords"`
			} `json:"scopeLogs"`
		} `json:"resourceLogs"`
	}
	require.NoError(t, json.Unmarshal(b, &req))
	require.Len(t, req.ResourceLogs, 1)
	assert.Equal(t, "service.name", req.ResourceLogs[0].Resource.Attributes[0].Key)
	assert.Equal(t, "lelu-engine", *req.ResourceLogs[0].Resource.Attributes[0].Value.StringValue)
	rec := req.ResourceLogs[0].ScopeLogs[0].LogRecords[0]
	assert.Equal(t, "1796205600000000000", rec.TimeUnixNano, "64-bit ints are strings in OTLP JSON")
	assert.Equal(t, 13, rec.SeverityNumber)
	assert.Equal(t, "WARN", rec.SeverityText)
	assert.Equal(t, "6f1c2b9e3a4d4e5f8a7b0c1d2e3f4a5b", rec.TraceID)
	attrs := map[string]otlpValue{}
	for _, kv := range rec.Attributes {
		attrs[kv.Key] = kv.Value
	}
	assert.Equal(t, "human_review", *attrs["lelu.decision"].StringValue)
	assert.Equal(t, "3", *attrs["lelu.seq"].IntValue)
	assert.Equal(t, "sig", *attrs["lelu.signature"].StringValue)
}

func TestExporter_RetriesServerErrors(t *testing.T) {
	rec := newRecorder(t, 503, 500, 200)
	ex := NewExporter(fastConfig("ocsf", rec.srv.URL, OCSFEncoder{Product: product}))
	ex.Offer(sampleEvent(1, "allowed"))
	waitFor(t, func() bool { return ex.Sent() == 1 })
	ex.Close(time.Second)
	assert.EqualValues(t, 3, rec.calls.Load())
	assert.EqualValues(t, 2, ex.Retries())
	assert.EqualValues(t, 0, ex.Failed())
}

func TestExporter_DoesNotRetryClientErrors(t *testing.T) {
	rec := newRecorder(t, 401)
	ex := NewExporter(fastConfig("splunk_hec", rec.srv.URL, SplunkHECEncoder{Product: product}))
	ex.Offer(sampleEvent(1, "allowed"))
	ex.Offer(sampleEvent(2, "allowed"))
	waitFor(t, func() bool { return ex.Failed() == 2 })
	ex.Close(time.Second)
	assert.EqualValues(t, 1, rec.calls.Load(), "a 401 is not retried")
	assert.EqualValues(t, 0, ex.Retries())
}

func TestExporter_RetriesTooManyRequests(t *testing.T) {
	rec := newRecorder(t, 429, 200)
	ex := NewExporter(fastConfig("otlp", rec.srv.URL, OTLPLogsEncoder{Product: product}))
	ex.Offer(sampleEvent(1, "allowed"))
	waitFor(t, func() bool { return ex.Sent() == 1 })
	ex.Close(time.Second)
	assert.EqualValues(t, 1, ex.Retries())
}

func TestExporter_GivesUpAfterMaxRetries(t *testing.T) {
	rec := newRecorder(t, 502)
	cfg := fastConfig("ocsf", rec.srv.URL, OCSFEncoder{Product: product})
	cfg.MaxRetries = 2
	ex := NewExporter(cfg)
	ex.Offer(sampleEvent(1, "allowed"))
	waitFor(t, func() bool { return ex.Failed() == 1 })
	ex.Close(time.Second)
	assert.EqualValues(t, 3, rec.calls.Load(), "first attempt plus two retries")
}

// A SIEM that hangs must not hold up the audit writer or its callers: the
// exporter's queue fills and further events are dropped and counted, and
// Writer.Log keeps returning immediately.
func TestExporter_FullQueueDropsWithoutBlockingTheWriter(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)

	cfg := fastConfig("ocsf", srv.URL, OCSFEncoder{Product: product})
	cfg.QueueDepth = 5
	cfg.BatchSize = 1
	ex := NewExporter(cfg)

	var out bytes.Buffer
	w := audit.New(audit.Config{Sink: &out, BlockOnFull: true, FlushEvery: 5 * time.Millisecond})
	w.AddTap(ex)

	start := time.Now()
	for i := 0; i < 200; i++ {
		w.Log(audit.Event{Actor: "a", Action: "read", Decision: "allowed"})
	}
	w.Close()
	assert.Less(t, time.Since(start), 2*time.Second, "a hung SIEM must not slow the audit writer")
	assert.Equal(t, 200, strings.Count(out.String(), "\n"), "the primary log has every event")
	assert.Greater(t, ex.Dropped(), uint64(0))
	assert.LessOrEqual(t, ex.Dropped(), uint64(200))
}

func TestWriterTap_ReceivesSignedEventsAfterSink(t *testing.T) {
	var got []audit.Event
	var mu sync.Mutex
	tap := tapFunc(func(e audit.Event) { mu.Lock(); got = append(got, e); mu.Unlock() })
	var out bytes.Buffer
	w := audit.New(audit.Config{Sink: &out, FlushEvery: 5 * time.Millisecond})
	w.AddTap(tap)
	w.Log(audit.Event{Actor: "a", Action: "read", Decision: "allowed"})
	w.Log(audit.Event{Actor: "a", Action: "delete", Decision: "denied"})
	w.Close()
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, got, 2)
	assert.Equal(t, uint64(1), got[0].Seq)
	assert.Equal(t, "denied", got[1].Decision)
	assert.Contains(t, out.String(), `"seq":2`)
}

type tapFunc func(audit.Event)

func (f tapFunc) Offer(e audit.Event) { f(e) }

func TestFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	ex, err := FromEnv(env(map[string]string{}), "v")
	require.NoError(t, err)
	assert.Empty(t, ex)

	ex, err = FromEnv(env(map[string]string{
		"LELU_SIEM_URL":              "https://splunk.example:8088/services/collector/event",
		"LELU_SIEM_FORMAT":           "splunk_hec",
		"LELU_SIEM_TOKEN":            "abc",
		"LELU_OTLP_LOGS_ENDPOINT":    "http://localhost:4318",
		"OTEL_EXPORTER_OTLP_HEADERS": "x-api-key=k%3D1,dd-site=us5",
	}), "v")
	require.NoError(t, err)
	require.Len(t, ex, 2)
	defer closeAll(ex)
	assert.Equal(t, "splunk_hec", ex[0].Name())
	assert.Equal(t, "Splunk abc", ex[0].cfg.Headers["Authorization"])
	assert.Equal(t, "otlp", ex[1].Name())
	assert.Equal(t, "http://localhost:4318/v1/logs", ex[1].cfg.URL)
	assert.Equal(t, "k=1", ex[1].cfg.Headers["x-api-key"])

	_, err = FromEnv(env(map[string]string{"LELU_SIEM_URL": "http://siem.internal/ingest"}), "v")
	assert.ErrorContains(t, err, "unencrypted")
	ex, err = FromEnv(env(map[string]string{"LELU_SIEM_URL": "http://siem.internal/ingest", "LELU_SIEM_ALLOW_HTTP": "true"}), "v")
	require.NoError(t, err)
	closeAll(ex)

	_, err = FromEnv(env(map[string]string{"LELU_SIEM_URL": "https://x", "LELU_SIEM_FORMAT": "xml"}), "v")
	assert.ErrorContains(t, err, "unknown format")

	_, err = FromEnv(env(map[string]string{"LELU_SIEM_URL": "https://x", "LELU_SIEM_HEADERS": "nokeyvalue-secret"}), "v")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret", "header errors must not echo values")

	_, err = FromEnv(env(map[string]string{"LELU_SIEM_URL": "https://x", "LELU_SIEM_BATCH_SIZE": "0"}), "v")
	assert.Error(t, err)
}

// #378: confidence_source reaches the OCSF export when recorded.
func TestToOCSF_ConfidenceSource(t *testing.T) {
	e := sampleEvent(1, "human_review")
	e.ConfidenceSource = "consistency"
	lelu := ToOCSF(e, product)["unmapped"].(map[string]any)["lelu"].(map[string]any)
	assert.Equal(t, "consistency", lelu["confidence_source"])

	lelu = ToOCSF(sampleEvent(2, "allowed"), product)["unmapped"].(map[string]any)["lelu"].(map[string]any)
	assert.NotContains(t, lelu, "confidence_source")
}

// #478: imported compliance events (enforced: false) are clearly distinguished
// from enforced decisions in OCSF and OTLP exports, while existing enforced
// events remain backward compatible.
func TestSIEM_ImportedComplianceEvents(t *testing.T) {
	enforced := sampleEvent(1, "allowed")
	enforcedOCSF := ToOCSF(enforced, product)
	assert.Equal(t, 1, enforcedOCSF["action_id"])
	assert.Equal(t, 1, enforcedOCSF["disposition_id"])
	enforcedLelu := enforcedOCSF["unmapped"].(map[string]any)["lelu"].(map[string]any)
	assert.NotContains(t, enforcedLelu, "source")
	assert.NotContains(t, enforcedLelu, "enforced")

	imported := sampleEvent(2, "observed")
	imported.Source = audit.SourceClaudeCompliance
	imported.Enforced = audit.BoolPtr(false)

	importedOCSF := ToOCSF(imported, product)
	assert.Equal(t, 99, importedOCSF["action_id"])
	assert.Equal(t, 17, importedOCSF["disposition_id"])
	assert.Equal(t, "Logged", importedOCSF["disposition"])
	importedLelu := importedOCSF["unmapped"].(map[string]any)["lelu"].(map[string]any)
	assert.Equal(t, audit.SourceClaudeCompliance, importedLelu["source"])
	assert.Equal(t, false, importedLelu["enforced"])

	// Even if an imported event carries decision="allowed", enforced=false
	// must prevent it from being exported as an enforced Allow.
	importedAllowed := sampleEvent(3, "allowed")
	importedAllowed.Source = audit.SourceClaudeCompliance
	importedAllowed.Enforced = audit.BoolPtr(false)
	ocsfImportedAllowed := ToOCSF(importedAllowed, product)
	assert.Equal(t, 99, ocsfImportedAllowed["action_id"])
	assert.Equal(t, 17, ocsfImportedAllowed["disposition_id"])

	// OTLP logs export carries lelu.source and lelu.enforced for imported events
	// and omits them for existing enforced events.
	body, err := (OTLPLogsEncoder{Product: product}).Encode([]audit.Event{enforced, imported})
	require.NoError(t, err)
	var req struct {
		ResourceLogs []struct {
			ScopeLogs []struct {
				LogRecords []otlpLogRecord `json:"logRecords"`
			} `json:"scopeLogs"`
		} `json:"resourceLogs"`
	}
	require.NoError(t, json.Unmarshal(body, &req))
	recs := req.ResourceLogs[0].ScopeLogs[0].LogRecords
	require.Len(t, recs, 2)

	attrMap := func(attrs []otlpKV) map[string]otlpValue {
		m := make(map[string]otlpValue, len(attrs))
		for _, kv := range attrs {
			m[kv.Key] = kv.Value
		}
		return m
	}

	m0 := attrMap(recs[0].Attributes)
	assert.NotContains(t, m0, "lelu.source")
	assert.NotContains(t, m0, "lelu.enforced")

	m1 := attrMap(recs[1].Attributes)
	require.Contains(t, m1, "lelu.source")
	require.NotNil(t, m1["lelu.source"].StringValue)
	assert.Equal(t, audit.SourceClaudeCompliance, *m1["lelu.source"].StringValue)
	require.Contains(t, m1, "lelu.enforced")
	require.NotNil(t, m1["lelu.enforced"].BoolValue)
	assert.Equal(t, false, *m1["lelu.enforced"].BoolValue)
}

// #418: shadow mode lets a denied or held call through, so a SIEM must not see
// it as blocked or delayed. The decision and the marker stay in unmapped.lelu.
func TestToOCSF_ShadowMode(t *testing.T) {
	for _, decision := range []string{"denied", "human_review", "compute"} {
		e := sampleEvent(1, decision)
		e.ShadowMode = true
		out := ToOCSF(e, product)
		assert.Equal(t, "Logged", out["disposition"], decision)
		assert.Equal(t, 99, out["action_id"], decision)
		lelu := out["unmapped"].(map[string]any)["lelu"].(map[string]any)
		assert.Equal(t, decision, lelu["decision"])
		assert.Equal(t, true, lelu["shadow_mode"])
	}

	allowed := sampleEvent(1, "allowed")
	allowed.ShadowMode = true
	assert.Equal(t, "Allowed", ToOCSF(allowed, product)["disposition"])

	held := sampleEvent(1, "human_review")
	held.ReviewID = "rev-1"
	out := ToOCSF(held, product)
	assert.Equal(t, "Delayed", out["disposition"])
	lelu := out["unmapped"].(map[string]any)["lelu"].(map[string]any)
	assert.Equal(t, "rev-1", lelu["review_id"])
	assert.NotContains(t, lelu, "shadow_mode")
}
