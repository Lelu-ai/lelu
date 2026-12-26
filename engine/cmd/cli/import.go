package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

// Exit codes for `lelu-cli import`.
const (
	importOK        = 0
	importViolation = 1
	importUsage     = 2
)

const importUsageText = `Usage:
  lelu-cli import --source <claude|chatgpt> --input <file.json|jsonl|-> [options]

Imports hosted-assistant compliance exports (Claude Enterprise Compliance API
or ChatGPT Enterprise Compliance API) into Lelu audit events.

Observation and replay only: importing compliance logs never blocks hosted
assistant calls. Every imported event is marked with source="<vendor>" and
enforced=false so it is never confused with inline-enforced Lelu decisions.

Respects LELU_AUDIT_PAYLOAD_MODE (full, redact, hash) and
LELU_AUDIT_REDACT_KEYS when writing audit events.

Options:
  --source string          vendor format: "claude" (claude_compliance) or
                           "chatgpt" (chatgpt_enterprise) (required)
  --input path             compliance export file (JSON or JSONL), or - for stdin (required)
  --out path               write imported audit events as JSONL to path (or - for stdout).
                           When omitted and --policy is not set, writes JSONL to stdout
  --policy path            evaluate imported events against a Lelu policy
                           (YAML, Cedar, or Rego) and report violations
  --replay                 enable policy replay (requires --policy; implied when --policy is set)
  --rego-query query       Rego query for Rego policies (default "data.lelu.authz")
  --tenant id              fallback tenant_id when not present in the export
  --fail-on-violation      exit 1 if policy replay finds any deny or human_review events
  --json                   print replay summary as JSON (when --policy/--replay is set)

Exit status: 0 succeeded, 1 violations found with --fail-on-violation, 2 usage or input error.
`

// importedRecord pairs the normalized audit event (pre-payload-policy) with
// the raw args/resource needed to evaluate Lelu policy rules during --replay.
type importedRecord struct {
	Event       audit.Event
	RawArgs     map[string]any
	RawResource map[string]string
	ActingFor   string
	Confidence  float64
}

// importReplayViolation records one imported event that a Lelu policy would
// have denied or held for human review.
type importReplayViolation struct {
	Seq      uint64 `json:"seq"`
	TraceID  string `json:"trace_id"`
	Source   string `json:"source"`
	Actor    string `json:"actor"`
	Action   string `json:"action"`
	Decision string `json:"decision"` // "denied" | "human_review"
	Reason   string `json:"reason"`
}

// importReplayReport is the structured result of replaying imported compliance
// events against a Lelu policy.
type importReplayReport struct {
	Source      string                  `json:"source"`
	Input       string                  `json:"input"`
	Policy      string                  `json:"policy"`
	Enforced    bool                    `json:"enforced"`
	Total       int                     `json:"total"`
	Allowed     int                     `json:"allowed"`
	Denied      int                     `json:"denied"`
	HumanReview int                     `json:"human_review"`
	Compute     int                     `json:"compute"`
	Errors      int                     `json:"errors,omitempty"`
	Violations  []importReplayViolation `json:"violations"`
}

func runImport(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(stderr, importUsageText)
		return importOK
	}

	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, importUsageText) }
	sourceFlag := fs.String("source", "", "")
	inputPath := fs.String("input", "", "")
	outPath := fs.String("out", "", "")
	policyPath := fs.String("policy", "", "")
	replayFlag := fs.Bool("replay", false, "")
	regoQuery := fs.String("rego-query", "data.lelu.authz", "")
	tenantFlag := fs.String("tenant", "", "")
	failOnViolation := fs.Bool("fail-on-violation", false, "")
	asJSON := fs.Bool("json", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return importOK
		}
		return importUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "import: unexpected argument %q\n\n%s", fs.Arg(0), importUsageText)
		return importUsage
	}

	vendorSource, err := normalizeImportSource(*sourceFlag)
	if err != nil {
		fmt.Fprintf(stderr, "import: %v\n\n%s", err, importUsageText)
		return importUsage
	}
	if strings.TrimSpace(*inputPath) == "" {
		fmt.Fprintf(stderr, "import: --input is required\n\n%s", importUsageText)
		return importUsage
	}
	if *replayFlag && strings.TrimSpace(*policyPath) == "" {
		fmt.Fprintf(stderr, "import: --replay requires --policy\n\n%s", importUsageText)
		return importUsage
	}

	payloadPolicy, err := audit.PayloadPolicyFromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintf(stderr, "import: %v\n", err)
		return importUsage
	}

	rawBytes, err := readImportInput(*inputPath)
	if err != nil {
		fmt.Fprintf(stderr, "import: read input: %v\n", err)
		return importUsage
	}

	rawRecords, err := splitImportRecords(rawBytes)
	if err != nil {
		fmt.Fprintf(stderr, "import: parse input: %v\n", err)
		return importUsage
	}

	records, err := parseComplianceRecords(vendorSource, rawRecords, strings.TrimSpace(*tenantFlag))
	if err != nil {
		fmt.Fprintf(stderr, "import: %v\n", err)
		return importUsage
	}

	// Apply payload privacy policy (LELU_AUDIT_PAYLOAD_MODE) to every audit
	// event before writing it out.
	events := make([]audit.Event, len(records))
	for i, rec := range records {
		events[i] = payloadPolicy.Apply(rec.Event)
	}

	doReplay := *replayFlag || strings.TrimSpace(*policyPath) != ""

	// Write imported JSONL when --out is given, or to stdout when not replaying.
	if *outPath != "" || !doReplay {
		if err := writeImportedEvents(*outPath, stdout, events); err != nil {
			fmt.Fprintf(stderr, "import: write output: %v\n", err)
			return importUsage
		}
	}

	if !doReplay {
		return importOK
	}

	eval, _, err := loadPolicyFile(*policyPath, *regoQuery)
	if err != nil {
		fmt.Fprintf(stderr, "import: load policy: %v\n", err)
		return importUsage
	}

	report := replayImportedRecords(context.Background(), eval, payloadPolicy, vendorSource, *inputPath, *policyPath, records)

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "import: write replay report: %v\n", err)
			return importUsage
		}
	} else {
		printImportReplay(stdout, report)
	}

	if *failOnViolation && len(report.Violations) > 0 {
		return importViolation
	}
	return importOK
}

func normalizeImportSource(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "claude", audit.SourceClaudeCompliance:
		return audit.SourceClaudeCompliance, nil
	case "chatgpt", "openai", audit.SourceChatGPTEnterprise:
		return audit.SourceChatGPTEnterprise, nil
	case "":
		return "", fmt.Errorf("--source is required (claude or chatgpt)")
	default:
		return "", fmt.Errorf("unknown --source %q (use claude or chatgpt)", s)
	}
}

func readImportInput(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

// splitImportRecords accepts a JSON array, a vendor list envelope
// ({"data": [...]}, {"events": [...]}, {"conversations": [...]}), a single
// JSON object, or newline-delimited JSON (JSONL).
func splitImportRecords(data []byte) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}

	// Try parsing as a single JSON value first (handles pretty-printed JSON,
	// JSON arrays, and vendor API list envelopes).
	if json.Valid(trimmed) {
		switch trimmed[0] {
		case '[':
			var arr []json.RawMessage
			if err := json.Unmarshal(trimmed, &arr); err != nil {
				return nil, fmt.Errorf("invalid JSON array: %w", err)
			}
			return arr, nil
		case '{':
			var env map[string]json.RawMessage
			if err := json.Unmarshal(trimmed, &env); err != nil {
				return nil, fmt.Errorf("invalid JSON object: %w", err)
			}
			for _, key := range []string{"data", "events", "conversations", "items"} {
				raw, ok := env[key]
				if !ok {
					continue
				}
				rt := bytes.TrimSpace(raw)
				if len(rt) > 0 && rt[0] == '[' {
					var arr []json.RawMessage
					if err := json.Unmarshal(rt, &arr); err != nil {
						return nil, fmt.Errorf("invalid %q array: %w", key, err)
					}
					return arr, nil
				}
			}
			return []json.RawMessage{trimmed}, nil
		}
	}

	// Fall back to JSONL (one JSON object per non-empty line).
	sc := bufio.NewScanner(bytes.NewReader(trimmed))
	sc.Buffer(make([]byte, 64*1024), maxLineBytes)
	var out []json.RawMessage
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if !json.Valid(line) {
			return nil, fmt.Errorf("line %d: invalid JSON", lineNo)
		}
		cp := make([]byte, len(line))
		copy(cp, line)
		out = append(out, json.RawMessage(cp))
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan jsonl: %w", err)
	}
	return out, nil
}

func parseComplianceRecords(source string, rawRecords []json.RawMessage, defaultTenant string) ([]importedRecord, error) {
	var all []importedRecord
	for i, raw := range rawRecords {
		var recs []importedRecord
		var err error
		switch source {
		case audit.SourceClaudeCompliance:
			recs, err = parseClaudeRecord(raw, defaultTenant)
		case audit.SourceChatGPTEnterprise:
			recs, err = parseChatGPTRecord(raw, defaultTenant)
		default:
			return nil, fmt.Errorf("unsupported source %q", source)
		}
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", i+1, err)
		}
		all = append(all, recs...)
	}
	for i := range all {
		all[i].Event.Seq = uint64(i + 1)
	}
	return all, nil
}

// ─── Claude Enterprise Compliance API parser ─────────────────────────────────

type claudeRecord struct {
	ID             string          `json:"id"`
	UUID           string          `json:"uuid"`
	Type           string          `json:"type"`
	EventType      string          `json:"event_type"`
	Timestamp      json.RawMessage `json:"timestamp"`
	CreatedAt      json.RawMessage `json:"created_at"`
	UpdatedAt      json.RawMessage `json:"updated_at"`
	OrganizationID string          `json:"organization_id"`
	OrgID          string          `json:"org_id"`
	ConversationID string          `json:"conversation_id"`
	MessageID      string          `json:"message_id"`
	Actor          string          `json:"actor"`
	ActorID        string          `json:"actor_id"`
	Agent          string          `json:"agent"`
	Model          string          `json:"model"`
	Connector      string          `json:"connector"`
	Integration    string          `json:"integration"`
	ToolName       string          `json:"tool_name"`
	Tool           string          `json:"tool"`
	Action         string          `json:"action"`
	Name           string          `json:"name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	Input          json.RawMessage `json:"input"`
	Arguments      json.RawMessage `json:"arguments"`
	FileID         string          `json:"file_id"`
	FileName       string          `json:"file_name"`
	Confidence     *float64        `json:"confidence"`
	User           *claudeUser     `json:"user"`
	Account        *claudeUser     `json:"account"`
	ChatMessages   []claudeMessage `json:"chat_messages"`
	Messages       []claudeMessage `json:"messages"`
}

type claudeUser struct {
	ID           string `json:"id"`
	UUID         string `json:"uuid"`
	Email        string `json:"email"`
	EmailAddress string `json:"email_address"`
	Role         string `json:"role"`
}

type claudeMessage struct {
	ID        string          `json:"id"`
	UUID      string          `json:"uuid"`
	Sender    string          `json:"sender"`
	Role      string          `json:"role"`
	CreatedAt json.RawMessage `json:"created_at"`
	Timestamp json.RawMessage `json:"timestamp"`
	Model     string          `json:"model"`
	Content   json.RawMessage `json:"content"`
}

type claudeContentBlock struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

func parseClaudeRecord(raw json.RawMessage, defaultTenant string) ([]importedRecord, error) {
	var r claudeRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("decode claude compliance record: %w", err)
	}

	tenant := firstNonEmpty(r.OrganizationID, r.OrgID, defaultTenant)
	userID, userEmail := "", ""
	if r.User != nil {
		userID = firstNonEmpty(r.User.ID, r.User.UUID)
		userEmail = firstNonEmpty(r.User.Email, r.User.EmailAddress)
	}
	if r.Account != nil {
		userID = firstNonEmpty(userID, r.Account.ID, r.Account.UUID)
		userEmail = firstNonEmpty(userEmail, r.Account.Email, r.Account.EmailAddress)
	}

	convID := firstNonEmpty(r.ConversationID, r.UUID, r.ID)
	actor := firstNonEmpty(r.Actor, r.ActorID, r.Agent, userID, "claude_assistant")
	actingFor := firstNonEmpty(userID, userEmail)
	baseTS := parseFlexibleTime(r.Timestamp, r.CreatedAt, r.UpdatedAt)
	conf := 1.0
	if r.Confidence != nil {
		conf = *r.Confidence
	}

	// Expand conversation messages containing tool_use blocks, if present.
	msgs := r.ChatMessages
	if len(msgs) == 0 {
		msgs = r.Messages
	}
	var out []importedRecord
	for _, m := range msgs {
		blocks := parseClaudeContentBlocks(m.Content)
		msgTS := parseFlexibleTime(m.Timestamp, m.CreatedAt)
		if msgTS.IsZero() {
			msgTS = baseTS
		}
		msgID := firstNonEmpty(m.ID, m.UUID)
		model := firstNonEmpty(m.Model, r.Model)
		for _, blk := range blocks {
			if blk.Type != "tool_use" && blk.Type != "mcp_tool_use" {
				continue
			}
			args := parseArgsObject(blk.Input)
			res := buildComplianceResource(map[string]string{
				"conversation_id": convID,
				"message_id":      msgID,
				"connector":       firstNonEmpty(r.Connector, r.Integration),
				"model":           model,
				"user_id":         userID,
				"user_email":      userEmail,
			}, args)
			traceID := firstNonEmpty(blk.ID, msgID, convID, uuid.NewString())
			action := firstNonEmpty(blk.Name, "claude:tool_use")
			out = append(out, buildImportedRecord(audit.SourceClaudeCompliance, tenant, traceID, msgTS, actor, actingFor, action, res, args, conf))
		}
	}
	if len(out) > 0 {
		return out, nil
	}

	// Single activity / tool-use / file event record.
	args := parseArgsObject(firstJSON(r.ToolInput, r.Input, r.Arguments))
	action := firstNonEmpty(r.ToolName, r.Tool, r.Action, r.Name, r.EventType, r.Type, "claude:activity")
	res := buildComplianceResource(map[string]string{
		"conversation_id": convID,
		"message_id":      r.MessageID,
		"connector":       firstNonEmpty(r.Connector, r.Integration),
		"model":           r.Model,
		"file_id":         r.FileID,
		"file_name":       r.FileName,
		"user_id":         userID,
		"user_email":      userEmail,
	}, args)
	traceID := firstNonEmpty(r.ID, r.UUID, r.MessageID, convID, uuid.NewString())
	return []importedRecord{
		buildImportedRecord(audit.SourceClaudeCompliance, tenant, traceID, baseTS, actor, actingFor, action, res, args, conf),
	}, nil
}

func parseClaudeContentBlocks(raw json.RawMessage) []claudeContentBlock {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil
	}
	var blocks []claudeContentBlock
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return nil
	}
	return blocks
}

// ─── ChatGPT Enterprise Compliance API parser ────────────────────────────────

type chatgptRecord struct {
	ID             string          `json:"id"`
	ConversationID string          `json:"conversation_id"`
	WorkspaceID    string          `json:"workspace_id"`
	OrganizationID string          `json:"organization_id"`
	UserID         string          `json:"user_id"`
	UserEmail      string          `json:"user_email"`
	Actor          string          `json:"actor"`
	GPTID          string          `json:"gpt_id"`
	GPTName        string          `json:"gpt_name"`
	AssistantID    string          `json:"assistant_id"`
	Model          string          `json:"model"`
	Type           string          `json:"type"`
	EventType      string          `json:"event_type"`
	ToolName       string          `json:"tool_name"`
	Action         string          `json:"action"`
	Connector      string          `json:"connector"`
	FileID         string          `json:"file_id"`
	FileName       string          `json:"file_name"`
	Arguments      json.RawMessage `json:"arguments"`
	ToolInput      json.RawMessage `json:"tool_input"`
	CreatedAt      json.RawMessage `json:"created_at"`
	Timestamp      json.RawMessage `json:"timestamp"`
	Confidence     *float64        `json:"confidence"`
	Messages       json.RawMessage `json:"messages"`
}

type chatgptMessage struct {
	ID        string            `json:"id"`
	Role      string            `json:"role"`
	Author    *chatgptAuthor    `json:"author"`
	CreatedAt json.RawMessage   `json:"created_at"`
	Timestamp json.RawMessage   `json:"timestamp"`
	Model     string            `json:"model"`
	Recipient string            `json:"recipient"`
	ToolCalls []chatgptToolCall `json:"tool_calls"`
}

type chatgptAuthor struct {
	Role string `json:"role"`
	Name string `json:"name"`
}

type chatgptToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Name     string           `json:"name"`
	Input    json.RawMessage  `json:"input"`
	Function *chatgptFunction `json:"function"`
}

type chatgptFunction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func parseChatGPTRecord(raw json.RawMessage, defaultTenant string) ([]importedRecord, error) {
	var r chatgptRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("decode chatgpt enterprise compliance record: %w", err)
	}

	tenant := firstNonEmpty(r.WorkspaceID, r.OrganizationID, defaultTenant)
	convID := firstNonEmpty(r.ConversationID, r.ID)
	actor := firstNonEmpty(r.Actor, r.GPTID, r.GPTName, r.AssistantID, r.UserID, "chatgpt_assistant")
	actingFor := firstNonEmpty(r.UserID, r.UserEmail)
	baseTS := parseFlexibleTime(r.Timestamp, r.CreatedAt)
	conf := 1.0
	if r.Confidence != nil {
		conf = *r.Confidence
	}

	// Expand nested messages (either {"data": [...]} or direct [...]).
	msgs := parseChatGPTMessages(r.Messages)
	var out []importedRecord
	for _, m := range msgs {
		msgTS := parseFlexibleTime(m.Timestamp, m.CreatedAt)
		if msgTS.IsZero() {
			msgTS = baseTS
		}
		model := firstNonEmpty(m.Model, r.Model)
		for _, tc := range m.ToolCalls {
			toolName := tc.Name
			rawArgs := tc.Input
			if tc.Function != nil {
				toolName = firstNonEmpty(tc.Function.Name, toolName)
				rawArgs = firstJSON(tc.Function.Arguments, rawArgs)
			}
			args := parseArgsObject(rawArgs)
			res := buildComplianceResource(map[string]string{
				"conversation_id": convID,
				"message_id":      m.ID,
				"gpt_id":          r.GPTID,
				"connector":       r.Connector,
				"model":           model,
				"user_id":         r.UserID,
				"user_email":      r.UserEmail,
			}, args)
			traceID := firstNonEmpty(tc.ID, m.ID, convID, uuid.NewString())
			action := firstNonEmpty(toolName, "chatgpt:tool_call")
			out = append(out, buildImportedRecord(audit.SourceChatGPTEnterprise, tenant, traceID, msgTS, actor, actingFor, action, res, args, conf))
		}
	}
	if len(out) > 0 {
		return out, nil
	}

	// Flat event / tool_call / file / conversation record.
	args := parseArgsObject(firstJSON(r.Arguments, r.ToolInput))
	action := firstNonEmpty(r.ToolName, r.Action, r.EventType, r.Type, "chatgpt:activity")
	res := buildComplianceResource(map[string]string{
		"conversation_id": convID,
		"gpt_id":          r.GPTID,
		"connector":       r.Connector,
		"model":           r.Model,
		"file_id":         r.FileID,
		"file_name":       r.FileName,
		"user_id":         r.UserID,
		"user_email":      r.UserEmail,
	}, args)
	traceID := firstNonEmpty(r.ID, convID, uuid.NewString())
	return []importedRecord{
		buildImportedRecord(audit.SourceChatGPTEnterprise, tenant, traceID, baseTS, actor, actingFor, action, res, args, conf),
	}, nil
}

func parseChatGPTMessages(raw json.RawMessage) []chatgptMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '[' {
		var msgs []chatgptMessage
		if err := json.Unmarshal(trimmed, &msgs); err == nil {
			return msgs
		}
		return nil
	}
	if trimmed[0] == '{' {
		var env struct {
			Data []chatgptMessage `json:"data"`
		}
		if err := json.Unmarshal(trimmed, &env); err == nil {
			return env.Data
		}
	}
	return nil
}

// ─── Record builder & helpers ────────────────────────────────────────────────

func buildImportedRecord(
	source, tenant, traceID string,
	ts time.Time,
	actor, actingFor, action string,
	resource map[string]string,
	args map[string]any,
	confidence float64,
) importedRecord {
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	ev := audit.Event{
		TenantID:  tenant,
		TraceID:   traceID,
		Timestamp: ts.UTC(),
		Actor:     actor,
		Action:    action,
		Resource:  cloneStringMap(resource),
		Decision:  "observed",
		Reason:    fmt.Sprintf("imported from %s (observation only, not enforced)", source),
		Origin:    audit.OriginCaller,
		Source:    source,
		Enforced:  audit.BoolPtr(false),
		Args:      args,
	}
	return importedRecord{
		Event:       ev,
		RawArgs:     args,
		RawResource: resource,
		ActingFor:   actingFor,
		Confidence:  confidence,
	}
}

func buildComplianceResource(meta map[string]string, args map[string]any) map[string]string {
	out := make(map[string]string)
	for k, v := range meta {
		if strings.TrimSpace(v) != "" {
			out[k] = v
		}
	}
	for k, v := range args {
		if _, exists := out[k]; exists {
			continue
		}
		if s, ok := scalarToString(v); ok {
			out[k] = s
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseArgsObject(raw json.RawMessage) map[string]any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	// OpenAI tool_calls often encode function.arguments as a JSON string.
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil
		}
		trimmed = bytes.TrimSpace([]byte(s))
		if len(trimmed) == 0 {
			return nil
		}
	}
	if trimmed[0] != '{' {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return nil
	}
	return m
}

func parseFlexibleTime(candidates ...json.RawMessage) time.Time {
	for _, raw := range candidates {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		if trimmed[0] == '"' {
			var s string
			if err := json.Unmarshal(trimmed, &s); err == nil {
				for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05Z07:00"} {
					if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
						return t.UTC()
					}
				}
			}
			continue
		}
		// Numeric Unix timestamp (seconds or milliseconds).
		var num float64
		if err := json.Unmarshal(trimmed, &num); err == nil && num > 0 {
			if num > 1e12 {
				return time.UnixMilli(int64(num)).UTC()
			}
			sec := int64(num)
			nsec := int64((num - float64(sec)) * float64(time.Second))
			return time.Unix(sec, nsec).UTC()
		}
	}
	return time.Time{}
}

func scalarToString(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case bool:
		return strconv.FormatBool(t), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	case int:
		return strconv.Itoa(t), true
	case int64:
		return strconv.FormatInt(t, 10), true
	default:
		return "", false
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstJSON(vals ...json.RawMessage) json.RawMessage {
	for _, v := range vals {
		t := bytes.TrimSpace(v)
		if len(t) > 0 && !bytes.Equal(t, []byte("null")) {
			return t
		}
	}
	return nil
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ─── Output & Replay ─────────────────────────────────────────────────────────

func writeImportedEvents(outPath string, stdout io.Writer, events []audit.Event) error {
	var w io.Writer = stdout
	if outPath != "" && outPath != "-" {
		if dir := filepath.Dir(outPath); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		f, err := os.Create(outPath)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, e := range events {
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	return nil
}

func replayImportedRecords(
	ctx context.Context,
	eval *evaluator.Evaluator,
	payloadPolicy audit.PayloadPolicy,
	source, inputPath, policyPath string,
	records []importedRecord,
) importReplayReport {
	rep := importReplayReport{
		Source:     source,
		Input:      inputPath,
		Policy:     policyPath,
		Enforced:   false,
		Total:      len(records),
		Violations: []importReplayViolation{},
	}

	for _, rec := range records {
		dec, err := eval.EvaluateAgent(ctx, evaluator.AgentAuthRequest{
			TenantID:   rec.Event.TenantID,
			Actor:      rec.Event.Actor,
			Action:     rec.Event.Action,
			Resource:   rec.RawResource,
			Confidence: rec.Confidence,
			ActingFor:  rec.ActingFor,
			Args:       rec.RawArgs,
		})
		if err != nil {
			rep.Errors++
			continue
		}

		// Scrub/omit any payload values that a policy reason might echo when
		// LELU_AUDIT_PAYLOAD_MODE is redact or hash.
		safeReason := payloadPolicy.Apply(audit.Event{
			Actor:    rec.Event.Actor,
			Action:   rec.Event.Action,
			Resource: cloneStringMap(rec.RawResource),
			Args:     rec.RawArgs,
			Reason:   dec.Reason,
		}).Reason

		switch {
		case dec.RequiresHumanReview:
			rep.HumanReview++
			rep.Violations = append(rep.Violations, importReplayViolation{
				Seq:      rec.Event.Seq,
				TraceID:  rec.Event.TraceID,
				Source:   rec.Event.Source,
				Actor:    rec.Event.Actor,
				Action:   rec.Event.Action,
				Decision: "human_review",
				Reason:   safeReason,
			})
		case dec.Compute && dec.Allowed:
			rep.Compute++
		case dec.Allowed:
			rep.Allowed++
		default:
			rep.Denied++
			rep.Violations = append(rep.Violations, importReplayViolation{
				Seq:      rec.Event.Seq,
				TraceID:  rec.Event.TraceID,
				Source:   rec.Event.Source,
				Actor:    rec.Event.Actor,
				Action:   rec.Event.Action,
				Decision: "denied",
				Reason:   safeReason,
			})
		}
	}
	return rep
}

func printImportReplay(w io.Writer, rep importReplayReport) {
	fmt.Fprintf(w, "Compliance import replay: %s (%s) against %s\n", rep.Input, rep.Source, rep.Policy)
	fmt.Fprintln(w, "Mode: observation and replay only (enforced=false)")
	fmt.Fprintf(w, "\nImported events: %d\n", rep.Total)
	fmt.Fprintf(w, "  allowed:       %d\n", rep.Allowed)
	fmt.Fprintf(w, "  denied:        %d\n", rep.Denied)
	fmt.Fprintf(w, "  human_review:  %d\n", rep.HumanReview)
	if rep.Compute > 0 {
		fmt.Fprintf(w, "  compute:       %d\n", rep.Compute)
	}
	if rep.Errors > 0 {
		fmt.Fprintf(w, "  errors:        %d\n", rep.Errors)
	}

	if len(rep.Violations) > 0 {
		fmt.Fprintln(w, "\nPolicy violations (calls the current policy would have denied or sent to human_review):")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  SEQ\tTRACE ID\tACTOR\tACTION\tDECISION\tREASON")
		for _, v := range rep.Violations {
			fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\t%s\n", v.Seq, v.TraceID, v.Actor, v.Action, v.Decision, v.Reason)
		}
		tw.Flush()
	} else {
		fmt.Fprintln(w, "\nNo policy violations found.")
	}
}
