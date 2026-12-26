package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

func decodeJSONLEvents(t *testing.T, data []byte) []audit.Event {
	t.Helper()
	var events []audit.Event
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e audit.Event
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatalf("decode event %q: %v", line, err)
		}
		events = append(events, e)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan jsonl: %v", err)
	}
	return events
}

func TestImport_ClaudeComplianceJSONAndJSONL(t *testing.T) {
	t.Setenv(audit.EnvPayloadMode, "")
	dir := t.TempDir()

	// 1. Claude Compliance API JSON envelope with conversation tool_use blocks.
	claudeJSON := `{
  "data": [
    {
      "id": "conv_100",
      "organization_id": "org_acme",
      "created_at": "2026-12-01T14:20:00Z",
      "account": {"uuid": "usr_alice", "email_address": "alice@acme.com"},
      "chat_messages": [
        {
          "uuid": "msg_1",
          "sender": "assistant",
          "created_at": "2026-12-01T14:22:00Z",
          "model": "claude-opus-4-6",
          "content": [
            {"type": "text", "text": "Issuing refund now."},
            {
              "type": "tool_use",
              "id": "toolu_01",
              "name": "stripe_refund",
              "input": {"amount": 2500, "order_id": "ord_99"}
            }
          ]
        }
      ]
    }
  ],
  "has_more": false
}`
	inPath := filepath.Join(dir, "claude.json")
	outPath := filepath.Join(dir, "claude_audit.jsonl")
	if err := os.WriteFile(inPath, []byte(claudeJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runImport([]string{"--source", "claude", "--input", inPath, "--out", outPath}, &stdout, &stderr)
	if code != importOK {
		t.Fatalf("expected exit 0, got %d; stderr=%s", code, stderr.String())
	}

	rawOut, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	events := decodeJSONLEvents(t, rawOut)
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	ev := events[0]
	if ev.Source != audit.SourceClaudeCompliance {
		t.Fatalf("Source = %q, want %q", ev.Source, audit.SourceClaudeCompliance)
	}
	if ev.Enforced == nil || *ev.Enforced {
		t.Fatalf("Enforced = %v, want false", ev.Enforced)
	}
	if ev.IsEnforced() {
		t.Fatal("IsEnforced() must be false for imported event")
	}
	if ev.Decision != "observed" {
		t.Fatalf("Decision = %q, want observed", ev.Decision)
	}
	if ev.TenantID != "org_acme" || ev.Actor != "usr_alice" || ev.Action != "stripe_refund" || ev.TraceID != "toolu_01" {
		t.Fatalf("unexpected event fields: %+v", ev)
	}
	if ev.Resource["order_id"] != "ord_99" || ev.Resource["amount"] != "2500" {
		t.Fatalf("unexpected resource: %+v", ev.Resource)
	}

	// 2. Claude JSONL activity records.
	claudeJSONL := strings.Join([]string{
		`{"id":"evt_1","organization_id":"org_acme","timestamp":"2026-12-01T15:00:00Z","actor":"sales_assistant","tool_name":"crm_read","tool_input":{"account":"a1"}}`,
		`{"id":"evt_2","organization_id":"org_acme","timestamp":"2026-12-01T15:01:00Z","actor":"sales_assistant","tool_name":"crm_delete","tool_input":{"account":"a2"}}`,
	}, "\n")
	jsonlPath := filepath.Join(dir, "claude.jsonl")
	if err := os.WriteFile(jsonlPath, []byte(claudeJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	code = runImport([]string{"--source", "claude", "--input", jsonlPath}, &stdout, &stderr)
	if code != importOK {
		t.Fatalf("expected exit 0, got %d; stderr=%s", code, stderr.String())
	}
	events = decodeJSONLEvents(t, stdout.Bytes())
	if len(events) != 2 {
		t.Fatalf("expected 2 events from JSONL, got %d", len(events))
	}
	for i, e := range events {
		if e.Source != audit.SourceClaudeCompliance || e.Enforced == nil || *e.Enforced {
			t.Fatalf("event %d missing claude_compliance/enforced=false: %+v", i, e)
		}
	}
}

func TestImport_ChatGPTEnterpriseJSONAndJSONL(t *testing.T) {
	t.Setenv(audit.EnvPayloadMode, "")
	dir := t.TempDir()

	// 1. ChatGPT Enterprise Compliance API list envelope with stringified function.arguments.
	chatgptJSON := `{
  "object": "list",
  "data": [
    {
      "id": "conv_987",
      "workspace_id": "ws_acme",
      "user_id": "user-bob",
      "user_email": "bob@acme.com",
      "gpt_id": "g-finance-bot",
      "created_at": 1733062920,
      "messages": {
        "data": [
          {
            "id": "msg_1",
            "created_at": 1733062925,
            "role": "assistant",
            "model": "gpt-4o",
            "tool_calls": [
              {
                "id": "call_abc",
                "type": "function",
                "function": {
                  "name": "delete_database",
                  "arguments": "{\"table\":\"customers\",\"region\":\"us-east\"}"
                }
              }
            ]
          }
        ]
      }
    }
  ],
  "has_more": false,
  "last_id": "conv_987"
}`
	inPath := filepath.Join(dir, "chatgpt.json")
	if err := os.WriteFile(inPath, []byte(chatgptJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runImport([]string{"--source", "chatgpt", "--input", inPath}, &stdout, &stderr)
	if code != importOK {
		t.Fatalf("expected exit 0, got %d; stderr=%s", code, stderr.String())
	}
	events := decodeJSONLEvents(t, stdout.Bytes())
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	ev := events[0]
	if ev.Source != audit.SourceChatGPTEnterprise {
		t.Fatalf("Source = %q, want %q", ev.Source, audit.SourceChatGPTEnterprise)
	}
	if ev.Enforced == nil || *ev.Enforced {
		t.Fatalf("Enforced = %v, want false", ev.Enforced)
	}
	if ev.TenantID != "ws_acme" || ev.Actor != "g-finance-bot" || ev.Action != "delete_database" || ev.TraceID != "call_abc" {
		t.Fatalf("unexpected event: %+v", ev)
	}
	if ev.Resource["table"] != "customers" || ev.Resource["gpt_id"] != "g-finance-bot" {
		t.Fatalf("unexpected resource: %+v", ev.Resource)
	}
	if ev.Timestamp.Unix() != 1733062925 {
		t.Fatalf("Timestamp = %v, want unix 1733062925", ev.Timestamp)
	}

	// 2. ChatGPT Enterprise JSONL flat records.
	chatgptJSONL := `{"id":"evt_456","workspace_id":"ws_acme","user_id":"user-bob","created_at":1733062930,"type":"tool_call","tool_name":"export_customer_pii","arguments":{"region":"eu"}}` + "\n"
	jsonlPath := filepath.Join(dir, "chatgpt.jsonl")
	if err := os.WriteFile(jsonlPath, []byte(chatgptJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	code = runImport([]string{"--source", "chatgpt", "--input", jsonlPath}, &stdout, &stderr)
	if code != importOK {
		t.Fatalf("expected exit 0, got %d; stderr=%s", code, stderr.String())
	}
	events = decodeJSONLEvents(t, stdout.Bytes())
	if len(events) != 1 || events[0].Source != audit.SourceChatGPTEnterprise || events[0].Action != "export_customer_pii" {
		t.Fatalf("unexpected JSONL events: %+v", events)
	}
}

func TestImport_PayloadPrivacyModes(t *testing.T) {
	dir := t.TempDir()
	secretAPIKey := "sk-live-supersecret9876543210"
	secretPassword := "hunter2-super-secret"
	secretEmail := "vip.customer@example.com"

	input := `{
  "data": [
    {
      "id": "evt_priv_1",
      "organization_id": "org_acme",
      "timestamp": "2026-12-01T16:00:00Z",
      "user": {"id": "usr_alice", "email": "` + secretEmail + `"},
      "tool_name": "sync_records",
      "tool_input": {
        "api_key": "` + secretAPIKey + `",
        "password": "` + secretPassword + `",
        "note": "contact ` + secretEmail + ` with token ` + secretAPIKey + `",
        "table": "invoices"
      }
    }
  ]
}`
	inPath := filepath.Join(dir, "sensitive.json")
	if err := os.WriteFile(inPath, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}

	// Mode 1: LELU_AUDIT_PAYLOAD_MODE=redact
	t.Run("redact", func(t *testing.T) {
		t.Setenv(audit.EnvPayloadMode, "redact")
		var stdout, stderr bytes.Buffer
		code := runImport([]string{"--source", "claude", "--input", inPath}, &stdout, &stderr)
		if code != importOK {
			t.Fatalf("exit %d, stderr=%s", code, stderr.String())
		}
		raw := stdout.String()
		for _, leak := range []string{secretAPIKey, secretPassword, secretEmail} {
			if strings.Contains(raw, leak) {
				t.Fatalf("redact mode leaked sensitive value %q in output:\n%s", leak, raw)
			}
		}
		events := decodeJSONLEvents(t, stdout.Bytes())
		if len(events) != 1 {
			t.Fatalf("expected 1 event, got %d", len(events))
		}
		if events[0].PayloadMode != "redact" {
			t.Fatalf("PayloadMode = %q, want redact", events[0].PayloadMode)
		}
		if events[0].Resource["api_key"] != audit.RedactedMarker || events[0].Resource["password"] != audit.RedactedMarker {
			t.Fatalf("expected sensitive keys redacted, got %+v", events[0].Resource)
		}
		if events[0].Resource["table"] != "invoices" {
			t.Fatalf("expected non-sensitive key preserved, got %+v", events[0].Resource)
		}
	})

	// Mode 2: LELU_AUDIT_PAYLOAD_MODE=hash
	t.Run("hash", func(t *testing.T) {
		t.Setenv(audit.EnvPayloadMode, "hash")
		var stdout, stderr bytes.Buffer
		code := runImport([]string{"--source", "claude", "--input", inPath}, &stdout, &stderr)
		if code != importOK {
			t.Fatalf("exit %d, stderr=%s", code, stderr.String())
		}
		raw := stdout.String()
		for _, leak := range []string{secretAPIKey, secretPassword, secretEmail, "invoices"} {
			if strings.Contains(raw, leak) {
				t.Fatalf("hash mode leaked payload value %q in output:\n%s", leak, raw)
			}
		}
		events := decodeJSONLEvents(t, stdout.Bytes())
		if len(events) != 1 {
			t.Fatalf("expected 1 event, got %d", len(events))
		}
		if events[0].PayloadMode != "hash" {
			t.Fatalf("PayloadMode = %q, want hash", events[0].PayloadMode)
		}
		if events[0].PayloadHash == "" || len(events[0].PayloadKeys) == 0 {
			t.Fatalf("hash mode must populate payload_hash and payload_keys, got %+v", events[0])
		}
		if len(events[0].Resource) != 0 {
			t.Fatalf("hash mode must clear resource, got %+v", events[0].Resource)
		}
	})
}

func TestImport_PolicyReplayReportsViolations(t *testing.T) {
	t.Setenv(audit.EnvPayloadMode, "redact")
	dir := t.TempDir()

	policyYAML := `version: "1.0"
rules:
  - id: deny_delete_db
    match: "delete_*"
    decision: deny
    reason: "database deletions are forbidden from hosted assistants"
  - id: review_large_refund
    match: "stripe_refund"
    when: "args.amount > 1000"
    decision: human_review
    reason: "refunds over 1000 require human approval"
  - id: allow_read
    match: "read_*"
    decision: allow
roles:
  default:
    allow: ["read_*"]
`
	policyPath := filepath.Join(dir, "policy.yaml")
	if err := os.WriteFile(policyPath, []byte(policyYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	exportJSONL := strings.Join([]string{
		`{"id":"evt_1","workspace_id":"ws_acme","user_id":"user-1","created_at":1733062900,"tool_name":"read_orders","arguments":{"limit":10}}`,
		`{"id":"evt_2","workspace_id":"ws_acme","user_id":"user-1","created_at":1733062910,"tool_name":"stripe_refund","arguments":{"amount":2500,"api_key":"sk-secret1234567890abcd"}}`,
		`{"id":"evt_3","workspace_id":"ws_acme","user_id":"user-1","created_at":1733062920,"tool_name":"delete_customers","arguments":{"table":"users"}}`,
	}, "\n")
	inPath := filepath.Join(dir, "chatgpt.jsonl")
	outPath := filepath.Join(dir, "out.jsonl")
	if err := os.WriteFile(inPath, []byte(exportJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runImport([]string{
		"--source", "chatgpt",
		"--input", inPath,
		"--out", outPath,
		"--policy", policyPath,
		"--replay",
		"--json",
		"--fail-on-violation",
	}, &stdout, &stderr)
	if code != importViolation {
		t.Fatalf("expected exit %d with --fail-on-violation, got %d; stderr=%s", importViolation, code, stderr.String())
	}

	var rep importReplayReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode replay report: %v\nstdout=%s", err, stdout.String())
	}
	if rep.Enforced {
		t.Fatal("replay report must report enforced=false")
	}
	if rep.Source != audit.SourceChatGPTEnterprise {
		t.Fatalf("Source = %q, want %q", rep.Source, audit.SourceChatGPTEnterprise)
	}
	if rep.Total != 3 || rep.Allowed != 1 || rep.HumanReview != 1 || rep.Denied != 1 {
		t.Fatalf("unexpected counts: %+v", rep)
	}
	if len(rep.Violations) != 2 {
		t.Fatalf("expected 2 violations, got %d: %+v", len(rep.Violations), rep.Violations)
	}
	if rep.Violations[0].Action != "stripe_refund" || rep.Violations[0].Decision != "human_review" {
		t.Fatalf("violation[0] = %+v, want stripe_refund/human_review", rep.Violations[0])
	}
	if rep.Violations[1].Action != "delete_customers" || rep.Violations[1].Decision != "denied" {
		t.Fatalf("violation[1] = %+v, want delete_customers/denied", rep.Violations[1])
	}

	// Verify the written audit file also respected redact mode and enforced=false.
	writtenRaw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(writtenRaw), "sk-secret1234567890abcd") {
		t.Fatalf("written audit log leaked secret api_key")
	}
	writtenEvents := decodeJSONLEvents(t, writtenRaw)
	if len(writtenEvents) != 3 {
		t.Fatalf("expected 3 written events, got %d", len(writtenEvents))
	}
	for i, e := range writtenEvents {
		if e.Enforced == nil || *e.Enforced {
			t.Fatalf("written event %d must have enforced=false", i)
		}
	}
}

func TestImport_UsageErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer

	if code := runImport([]string{"--input", "x.json"}, &stdout, &stderr); code != importUsage {
		t.Fatalf("missing --source: got %d, want %d", code, importUsage)
	}
	if code := runImport([]string{"--source", "unknown", "--input", "x.json"}, &stdout, &stderr); code != importUsage {
		t.Fatalf("unknown --source: got %d, want %d", code, importUsage)
	}
	if code := runImport([]string{"--source", "claude"}, &stdout, &stderr); code != importUsage {
		t.Fatalf("missing --input: got %d, want %d", code, importUsage)
	}
	if code := runImport([]string{"--source", "claude", "--input", "x.json", "--replay"}, &stdout, &stderr); code != importUsage {
		t.Fatalf("--replay without --policy: got %d, want %d", code, importUsage)
	}
	t.Setenv(audit.EnvPayloadMode, "bogus")
	if code := runImport([]string{"--source", "claude", "--input", "x.json"}, &stdout, &stderr); code != importUsage {
		t.Fatalf("invalid LELU_AUDIT_PAYLOAD_MODE: got %d, want %d", code, importUsage)
	}
}
