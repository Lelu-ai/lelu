package siem

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

// Encoder turns a batch of events into one HTTP request body.
type Encoder interface {
	ContentType() string
	Encode(events []audit.Event) ([]byte, error)
}

// ── OCSF NDJSON ───────────────────────────────────────────────────────────────

// OCSFEncoder writes one OCSF object per line (NDJSON).
type OCSFEncoder struct{ Product Product }

func (OCSFEncoder) ContentType() string { return "application/x-ndjson" }

func (enc OCSFEncoder) Encode(events []audit.Event) ([]byte, error) {
	var buf bytes.Buffer
	for _, e := range events {
		b, err := json.Marshal(ToOCSF(e, enc.Product))
		if err != nil {
			return nil, err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// ── Splunk HTTP Event Collector ───────────────────────────────────────────────

// SplunkHECEncoder wraps each OCSF object in a HEC event envelope. HEC's
// /services/collector/event endpoint accepts several envelopes concatenated
// in one body.
type SplunkHECEncoder struct {
	Product    Product
	Sourcetype string // default "lelu:audit:ocsf"
	Index      string // optional; HEC uses the token's default index when empty
	Source     string // default "lelu-engine"
}

func (SplunkHECEncoder) ContentType() string { return "application/json" }

func (enc SplunkHECEncoder) Encode(events []audit.Event) ([]byte, error) {
	st := enc.Sourcetype
	if st == "" {
		st = "lelu:audit:ocsf"
	}
	src := enc.Source
	if src == "" {
		src = "lelu-engine"
	}
	var buf bytes.Buffer
	for _, e := range events {
		env := map[string]any{
			// HEC time is epoch seconds, fractional allowed.
			"time":       float64(e.Timestamp.UnixMilli()) / 1000,
			"source":     src,
			"sourcetype": st,
			"event":      ToOCSF(e, enc.Product),
		}
		if enc.Index != "" {
			env["index"] = enc.Index
		}
		b, err := json.Marshal(env)
		if err != nil {
			return nil, err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// ── Elasticsearch _bulk ───────────────────────────────────────────────────────

// ElasticBulkEncoder writes a _bulk body: a create action line and an OCSF
// document (with @timestamp) per event. "create" works for both indices and
// data streams.
type ElasticBulkEncoder struct {
	Product Product
	Index   string // default "lelu-audit"
}

func (ElasticBulkEncoder) ContentType() string { return "application/x-ndjson" }

func (enc ElasticBulkEncoder) Encode(events []audit.Event) ([]byte, error) {
	idx := enc.Index
	if idx == "" {
		idx = "lelu-audit"
	}
	action, err := json.Marshal(map[string]any{"create": map[string]any{"_index": idx}})
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	for _, e := range events {
		doc := ToOCSF(e, enc.Product)
		doc["@timestamp"] = e.Timestamp.UTC().Format("2006-01-02T15:04:05.000Z07:00")
		b, err := json.Marshal(doc)
		if err != nil {
			return nil, err
		}
		buf.Write(action)
		buf.WriteByte('\n')
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// ── OTLP/HTTP JSON logs ───────────────────────────────────────────────────────

// OTLPLogsEncoder encodes events as an OTLP ExportLogsServiceRequest in the
// OTLP/HTTP JSON encoding (opentelemetry-proto logs/v1). Per the JSON
// mapping, 64-bit integers are strings and trace ids are hex.
type OTLPLogsEncoder struct{ Product Product }

func (OTLPLogsEncoder) ContentType() string { return "application/json" }

type otlpKV struct {
	Key   string    `json:"key"`
	Value otlpValue `json:"value"`
}

type otlpValue struct {
	StringValue *string  `json:"stringValue,omitempty"`
	IntValue    *string  `json:"intValue,omitempty"`
	DoubleValue *float64 `json:"doubleValue,omitempty"`
	BoolValue   *bool    `json:"boolValue,omitempty"`
}

func sv(s string) otlpValue  { return otlpValue{StringValue: &s} }
func iv(i uint64) otlpValue  { s := strconv.FormatUint(i, 10); return otlpValue{IntValue: &s} }
func dv(f float64) otlpValue { return otlpValue{DoubleValue: &f} }
func bv(b bool) otlpValue    { return otlpValue{BoolValue: &b} }

type otlpLogRecord struct {
	TimeUnixNano         string    `json:"timeUnixNano"`
	ObservedTimeUnixNano string    `json:"observedTimeUnixNano"`
	SeverityNumber       int       `json:"severityNumber"`
	SeverityText         string    `json:"severityText"`
	Body                 otlpValue `json:"body"`
	Attributes           []otlpKV  `json:"attributes"`
	TraceID              string    `json:"traceId,omitempty"`
}

// otlpSeverity maps a decision to an OTLP severity number and text.
func otlpSeverity(decision string) (int, string) {
	switch decision {
	case "denied", "human_review":
		return 13, "WARN"
	case "shadow_detected":
		return 17, "ERROR"
	default:
		return 9, "INFO"
	}
}

// otlpTraceID returns the 32-hex-digit form of a UUID trace id, or "" when
// the id is not a UUID (OTLP requires exactly 16 bytes).
func otlpTraceID(id string) string {
	h := strings.ReplaceAll(id, "-", "")
	if len(h) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(h); err != nil {
		return ""
	}
	return strings.ToLower(h)
}

func (enc OTLPLogsEncoder) Encode(events []audit.Event) ([]byte, error) {
	records := make([]otlpLogRecord, 0, len(events))
	for _, e := range events {
		sevNum, sevText := otlpSeverity(e.Decision)
		ts := strconv.FormatInt(e.Timestamp.UnixNano(), 10)
		attrs := []otlpKV{
			{"event.name", sv("lelu.authorization.decision")},
			{"lelu.decision", sv(e.Decision)},
			{"lelu.actor", sv(e.Actor)},
			{"lelu.action", sv(e.Action)},
			{"lelu.trace_id", sv(e.TraceID)},
			{"lelu.seq", iv(e.Seq)},
			{"lelu.latency_ms", dv(e.LatencyMS)},
		}
		add := func(k, v string) {
			if v != "" {
				attrs = append(attrs, otlpKV{k, sv(v)})
			}
		}
		add("lelu.tenant_id", e.TenantID)
		add("lelu.reason", e.Reason)
		add("lelu.guidance", e.Guidance)
		add("lelu.downgraded_scope", e.DowngradedScope)
		add("lelu.policy_digest", e.PolicyDigest)
		add("lelu.input_hash", e.InputHash)
		add("lelu.output_hash", e.OutputHash)
		add("lelu.origin", e.Origin)
		add("lelu.source", e.Source)
		if e.Enforced != nil {
			attrs = append(attrs, otlpKV{"lelu.enforced", bv(*e.Enforced)})
		}
		add("lelu.payload_mode", e.PayloadMode)
		add("lelu.payload_hash", e.PayloadHash)
		if len(e.PayloadKeys) > 0 {
			add("lelu.payload_keys", strings.Join(e.PayloadKeys, ","))
		}
		add("lelu.prev_hash", e.PrevHash)
		add("lelu.signature", e.Signature)
		add("lelu.kid", e.KeyID)
		if e.ConfidenceScore != 0 {
			attrs = append(attrs, otlpKV{"lelu.confidence_score", dv(e.ConfidenceScore)})
		}
		if e.ActorVerified {
			attrs = append(attrs, otlpKV{"lelu.actor_verified", bv(true)})
		}
		for _, r := range resources(e.Resource) {
			attrs = append(attrs, otlpKV{fmt.Sprintf("lelu.resource.%s", r["type"]), sv(fmt.Sprint(r["uid"]))})
		}
		body := e.Decision
		if e.Reason != "" {
			body = e.Decision + ": " + e.Reason
		}
		records = append(records, otlpLogRecord{
			TimeUnixNano:         ts,
			ObservedTimeUnixNano: ts,
			SeverityNumber:       sevNum,
			SeverityText:         sevText,
			Body:                 sv(body),
			Attributes:           attrs,
			TraceID:              otlpTraceID(e.TraceID),
		})
	}
	req := map[string]any{
		"resourceLogs": []any{map[string]any{
			"resource": map[string]any{"attributes": []otlpKV{
				{"service.name", sv("lelu-engine")},
				{"service.version", sv(enc.Product.Version)},
			}},
			"scopeLogs": []any{map[string]any{
				"scope":      map[string]any{"name": "lelu.audit", "version": enc.Product.Version},
				"logRecords": records,
			}},
		}},
	}
	return json.Marshal(req)
}
