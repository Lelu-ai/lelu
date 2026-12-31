package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/exactjson"
	"github.com/lelu-ai/lelu/engine/internal/simulate"
)

// Exit codes for `lelu-cli import`.
const (
	importOK        = 0
	importViolation = 1
	importUsage     = 2
)

const importUsageText = `Usage:
  lelu-cli import --source claude --input <export.json|jsonl|-> [options]

Imports a hosted assistant's compliance export into Lelu audit events, and
optionally replays its tool calls against a Lelu policy. This is observation
and replay only: it never blocks a hosted assistant's calls. Every imported
event has source "<vendor>_compliance" and enforced false.

LELU_AUDIT_PAYLOAD_MODE (full, redact, hash) and LELU_AUDIT_REDACT_KEYS apply
to the events written and to the reasons reported.

Options:
  --source string          export format: "claude" (Claude Compliance API) (required)
  --input path             the export, or - for standard input (required): chat
                           messages responses, Activity Feed pages or single
                           activities, as JSON or JSONL
  --out path               write the events to a new file, one JSON event per
                           line, or - for standard output. An existing file is
                           never overwritten. Without --policy the default is -
  --policy path            replay the tool calls against this policy (YAML,
                           Rego or Cedar) and report what it would have denied
                           or sent to human review
  --rego-query query       query for Rego policies (default "data.lelu.authz")
  --actor name             evaluate every tool call as this agent instead of as
                           the user ID in the export (needs --policy)
  --tenant id              tenant_id for records that name no organization
  --fail-on-violation      exit 1 if a tool call would have been denied or sent
                           to review, or could not be evaluated (needs --policy)
  --json                   print the replay report as JSON (needs --policy)

Exit status: 0 success; 1 --fail-on-violation found something; 2 a usage or
input error, in which case nothing is imported.
`

// importedRecord is one imported event with what replay needs to evaluate it.
type importedRecord struct {
	event audit.Event // before the payload policy; Args is set for a tool call
	// toolCall is false for an activity, which is not a call to authorize.
	toolCall bool
	// unevaluable says why a tool call's arguments are not known.
	unevaluable string
	actingFor   string
}

// importBatch is a parsed export.
type importBatch struct {
	records          []importedRecord
	toolCalls        int
	activities       int
	chatsWithoutCall int
}

// importFinding is one tool call the replay reports.
type importFinding struct {
	Seq     uint64 `json:"seq"`
	TraceID string `json:"trace_id"`
	Actor   string `json:"actor"`
	Action  string `json:"action"`
	Outcome string `json:"outcome,omitempty"` // deny or review; empty when not evaluated
	Reason  string `json:"reason"`
}

// importReport is the result of replaying an import against a policy.
type importReport struct {
	Source   string `json:"source"`
	Input    string `json:"input"`
	Policy   string `json:"policy"`
	Actor    string `json:"actor,omitempty"` // --actor
	Enforced bool   `json:"enforced"`        // always false
	Events   int    `json:"events"`
	// Skipped counts imported events that are not tool calls.
	Skipped   int `json:"skipped"`
	ToolCalls int `json:"tool_calls"`
	Allow     int `json:"allow"`
	ReadOnly  int `json:"read_only"`
	Compute   int `json:"compute"`
	Review    int `json:"review"`
	Deny      int `json:"deny"`
	// NotEvaluable counts tool calls whose arguments the export does not
	// hold in full. What the policy would have done with them is unknown.
	NotEvaluable int             `json:"not_evaluable"`
	Errors       int             `json:"errors"`
	Violations   []importFinding `json:"violations"`
	NotEvaluated []importFinding `json:"not_evaluated"`
}

func runImport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, importUsageText) }
	source := fs.String("source", "", "")
	inputPath := fs.String("input", "", "")
	outPath := fs.String("out", "", "")
	policyPath := fs.String("policy", "", "")
	regoQuery := fs.String("rego-query", "data.lelu.authz", "")
	actor := fs.String("actor", "", "")
	tenant := fs.String("tenant", "", "")
	failOnViolation := fs.Bool("fail-on-violation", false, "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return importOK
		}
		return importUsage
	}
	usageErr := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "import: "+format+"\n\n%s", append(a, importUsageText)...)
		return importUsage
	}
	switch {
	case fs.NArg() > 0:
		return usageErr("unexpected argument %q", fs.Arg(0))
	case *source == "" || *inputPath == "":
		return usageErr("--source and --input are required")
	case *source == "chatgpt":
		fmt.Fprintln(stderr, "import: ChatGPT Enterprise exports are not supported yet; see docs/HOSTED_ASSISTANT_COMPLIANCE.md")
		return importUsage
	case *source != "claude":
		return usageErr("unknown --source %q (use claude)", *source)
	case *policyPath == "" && (*failOnViolation || *asJSON || *actor != ""):
		return usageErr("--fail-on-violation, --json and --actor need --policy")
	case *policyPath != "" && *outPath == "-":
		return usageErr("--out - would mix the events with the replay report; give --out a file")
	}

	fail := func(err error) int {
		fmt.Fprintf(stderr, "import: %v\n", err)
		return importUsage
	}
	payload, err := audit.PayloadPolicyFromEnv(os.Getenv)
	if err != nil {
		return fail(err)
	}
	// Load the policy before writing anything, so a bad path does not leave
	// an --out file behind that the next run then refuses to overwrite.
	var eval *evaluator.Evaluator
	if *policyPath != "" {
		if eval, _, err = loadPolicyFile(*policyPath, *regoQuery); err != nil {
			return fail(fmt.Errorf("--policy: %w", err))
		}
	}

	batch, err := readClaudeExport(*inputPath, *tenant)
	if err != nil {
		return fail(err)
	}
	if *outPath != "" || eval == nil {
		if err := writeImportedEvents(*outPath, stdout, payload, batch.records); err != nil {
			return fail(fmt.Errorf("write events: %w", err))
		}
	}
	fmt.Fprintf(stderr, "import: %d event(s): %d tool call(s), %d other activity record(s). %d chat response(s) held no tool call.\n",
		len(batch.records), batch.toolCalls, batch.activities, batch.chatsWithoutCall)
	if eval == nil {
		return importOK
	}

	rep := replayImport(context.Background(), eval, payload, *actor, batch)
	rep.Input, rep.Policy = *inputPath, *policyPath
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return fail(fmt.Errorf("write report: %w", err))
		}
	} else {
		printImportReport(stdout, rep)
	}
	if *failOnViolation && (len(rep.Violations) > 0 || len(rep.NotEvaluated) > 0) {
		return importViolation
	}
	return importOK
}

// ─── Claude Compliance API ───────────────────────────────────────────────────
//
// Field names follow the published reference:
// https://platform.claude.com/docs/en/api/compliance/apps/chats/messages/list
// https://platform.claude.com/docs/en/manage-claude/compliance-activity-feed

type claudeChat struct {
	ID               string  `json:"id"`
	OrganizationUUID string  `json:"organization_uuid"`
	OrganizationID   string  `json:"organization_id"` // deprecated by the vendor
	ProjectID        *string `json:"project_id"`
	Model            *string `json:"model"`
	User             *struct {
		ID           string `json:"id"`
		EmailAddress string `json:"email_address"`
	} `json:"user"` // null when the creator left the organization
	Messages []struct {
		ID        string `json:"id"`
		CreatedAt string `json:"created_at"`
		Content   []struct {
			Type            string          `json:"type"`
			ID              *string         `json:"id"`
			Name            string          `json:"name"`
			Input           json.RawMessage `json:"input"` // a JSON-encoded string
			Truncated       bool            `json:"truncated"`
			IntegrationName *string         `json:"integration_name"`
			MCPServerURL    *string         `json:"mcp_server_url"`
		} `json:"content"`
	} `json:"chat_messages"`
}

type claudeActivity struct {
	ID               string         `json:"id"`
	Type             string         `json:"type"`
	CreatedAt        string         `json:"created_at"`
	OrganizationUUID string         `json:"organization_uuid"`
	OrganizationID   string         `json:"organization_id"`
	Actor            map[string]any `json:"actor"`
}

// readClaudeExport reads an export from path (- is standard input). Any
// record it does not understand is an error: an audit import that quietly
// leaves records out would look complete.
func readClaudeExport(path, defaultTenant string) (importBatch, error) {
	var in io.Reader = os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return importBatch{}, err
		}
		defer f.Close()
		in = f
	}
	var b importBatch
	n := 0
	// Decoding one value at a time reads a single document, JSONL, and API
	// responses saved one after another.
	for dec := json.NewDecoder(in); ; {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err == io.EOF {
			break
		} else if err != nil {
			return importBatch{}, fmt.Errorf("read export: after %d record(s): %w", n, err)
		}
		records, err := unwrapPage(raw)
		if err != nil {
			return importBatch{}, fmt.Errorf("read export: after %d record(s): %w", n, err)
		}
		for _, r := range records {
			n++
			if err := b.addClaude(r, defaultTenant); err != nil {
				return importBatch{}, fmt.Errorf("record %d: %w", n, err)
			}
		}
	}
	for i := range b.records {
		b.records[i].event.Seq = uint64(i + 1)
	}
	return b, nil
}

// unwrapPage returns the records in one JSON value: the elements of an array
// or of an API page ({"data": [...]}), or the value itself.
func unwrapPage(raw json.RawMessage) ([]json.RawMessage, error) {
	if bytes.HasPrefix(raw, []byte("[")) {
		var list []json.RawMessage
		err := json.Unmarshal(raw, &list)
		return list, err
	}
	var page struct {
		Data *[]json.RawMessage `json:"data"`
		Type string             `json:"type"`
	}
	if err := json.Unmarshal(raw, &page); err == nil && page.Data != nil && page.Type == "" {
		return *page.Data, nil
	}
	return []json.RawMessage{raw}, nil
}

func (b *importBatch) addClaude(raw json.RawMessage, defaultTenant string) error {
	var fields map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&fields); err != nil {
		return fmt.Errorf("not a JSON object: %w", err)
	}
	_, isChat := fields["chat_messages"]
	_, hasActor := fields["actor"]
	switch {
	case isChat:
		return b.addClaudeChat(raw, defaultTenant)
	case hasActor && fields["type"] != nil:
		return b.addClaudeActivity(raw, fields, defaultTenant)
	}
	return errors.New("neither a chat messages response (chat_messages) nor an activity (type and actor)")
}

func (b *importBatch) addClaudeChat(raw json.RawMessage, defaultTenant string) error {
	var c claudeChat
	if err := json.Unmarshal(raw, &c); err != nil {
		return fmt.Errorf("claude chat: %w", err)
	}
	actor, email := "unknown_user", ""
	if c.User != nil {
		actor, email = firstNonEmpty(c.User.ID, actor), c.User.EmailAddress
	}
	calls := 0
	for _, m := range c.Messages {
		for i, blk := range m.Content {
			if blk.Type != "tool_use" {
				continue
			}
			where := fmt.Sprintf("chat %s, message %s", c.ID, m.ID)
			if blk.Name == "" {
				return fmt.Errorf("%s: tool_use block without a name", where)
			}
			at, err := parseVendorTime(m.CreatedAt)
			if err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
			args, unevaluable := parseToolInput(blk.Input, blk.Truncated)
			rec := importedRecord{toolCall: true, unevaluable: unevaluable}
			if c.User != nil {
				rec.actingFor = c.User.ID
			}
			rec.event = importedEvent(at)
			rec.event.TenantID = firstNonEmpty(c.OrganizationUUID, c.OrganizationID, defaultTenant)
			rec.event.TraceID = firstNonEmpty(deref(blk.ID), m.ID+"#"+strconv.Itoa(i))
			rec.event.Actor = actor
			rec.event.Action = blk.Name
			rec.event.Args = args
			if unevaluable != "" {
				rec.event.Reason += "; " + unevaluable
			}
			rec.event.Resource = nonEmptyFields(map[string]string{
				"chat_id":        c.ID,
				"message_id":     m.ID,
				"project_id":     deref(c.ProjectID),
				"model":          deref(c.Model),
				"user_email":     email,
				"connector":      deref(blk.IntegrationName),
				"mcp_server_url": deref(blk.MCPServerURL),
			})
			b.records = append(b.records, rec)
			calls++
		}
	}
	b.toolCalls += calls
	if calls == 0 {
		b.chatsWithoutCall++
	}
	return nil
}

func (b *importBatch) addClaudeActivity(raw json.RawMessage, fields map[string]any, defaultTenant string) error {
	var a claudeActivity
	if err := json.Unmarshal(raw, &a); err != nil {
		return fmt.Errorf("claude activity: %w", err)
	}
	at, err := parseVendorTime(a.CreatedAt)
	if err != nil {
		return fmt.Errorf("activity %s: %w", a.ID, err)
	}
	// The fields besides the common ones depend on the activity type, so keep
	// every scalar rather than a list that goes out of date.
	resource := map[string]string{}
	for k, v := range fields {
		switch k {
		case "id", "type", "created_at", "organization_id", "organization_uuid":
		default:
			resource[k] = scalarString(v)
		}
	}
	for k, v := range a.Actor {
		resource["actor_"+k] = scalarString(v)
	}
	ev := importedEvent(at)
	ev.TenantID = firstNonEmpty(a.OrganizationUUID, a.OrganizationID, defaultTenant)
	ev.TraceID = a.ID
	ev.Actor = claudeActor(a.Actor)
	ev.Action = a.Type
	ev.Resource = nonEmptyFields(resource)
	b.records = append(b.records, importedRecord{event: ev})
	b.activities++
	return nil
}

// claudeActor names an activity's actor by the ID its type carries, or by the
// type when it carries none. It never uses an email address: the audit log
// keeps actor in every payload mode.
func claudeActor(actor map[string]any) string {
	for _, k := range []string{"user_id", "api_key_id", "admin_api_key_id", "directory_id", "service", "type"} {
		if s, _ := actor[k].(string); s != "" {
			return s
		}
	}
	return "unknown_actor"
}

// parseToolInput decodes tool_use.input. When the arguments are not known in
// full it returns why instead: evaluating the call without them could report
// an allow for a call the policy denies.
func parseToolInput(raw json.RawMessage, truncated bool) (map[string]any, string) {
	if truncated {
		return nil, "the export truncated the tool input"
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, "the export has no tool input"
	}
	text := []byte(raw)
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, "the tool input is not a JSON object"
		}
		text = []byte(s)
	}
	var args exactjson.Args
	if err := json.Unmarshal(text, &args); err != nil || args == nil {
		return nil, "the tool input is not a JSON object"
	}
	return args, ""
}

func parseVendorTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("created_at %q is not an RFC 3339 time", s)
	}
	return t.UTC(), nil
}

// importedEvent returns the fields every imported event has. Origin is caller
// because the action and resource come from outside the engine.
func importedEvent(at time.Time) audit.Event {
	return audit.Event{
		Timestamp: at,
		Decision:  "observed",
		Reason:    "imported from " + audit.SourceClaudeCompliance + "; not enforced by Lelu",
		Origin:    audit.OriginCaller,
		Source:    audit.SourceClaudeCompliance,
		Enforced:  audit.BoolPtr(false),
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func nonEmptyFields(m map[string]string) map[string]string {
	for k, v := range m {
		if v == "" {
			delete(m, k)
		}
	}
	return m
}

// scalarString formats a string, number or boolean; anything else is "".
func scalarString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		return strconv.FormatBool(t)
	}
	return ""
}

// ─── Output and replay ───────────────────────────────────────────────────────

// writeImportedEvents writes the events under the payload policy to path, or
// to stdout when path is empty or "-". It only ever creates a new file: the
// path could be an engine's audit log. The mode matches audit.OpenFileSink,
// since the events can hold personal data.
func writeImportedEvents(path string, stdout io.Writer, payload audit.PayloadPolicy, records []importedRecord) error {
	if path == "" || path == "-" {
		return encodeImportedEvents(stdout, payload, records)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s already exists; --out does not overwrite files", path)
	}
	if err != nil {
		return err
	}
	err = encodeImportedEvents(f, payload, records)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path) // created above, so incomplete and ours
	}
	return err
}

func encodeImportedEvents(w io.Writer, payload audit.PayloadPolicy, records []importedRecord) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, r := range records {
		if err := enc.Encode(payload.Apply(r.event)); err != nil {
			return err
		}
	}
	return nil
}

// replayImport evaluates the imported tool calls against eval. Only the
// policy runs. The export has no confidence signal, so the call is evaluated
// with full confidence and the policy's other rules decide.
func replayImport(ctx context.Context, eval *evaluator.Evaluator, payload audit.PayloadPolicy, actor string, batch importBatch) importReport {
	rep := importReport{
		Source: audit.SourceClaudeCompliance, Actor: actor,
		Events: len(batch.records), Skipped: batch.activities, ToolCalls: batch.toolCalls,
		Violations: []importFinding{}, NotEvaluated: []importFinding{},
	}
	for _, r := range batch.records {
		if !r.toolCall {
			continue
		}
		finding := func(outcome, reason string) importFinding {
			// A policy's reason can quote the call, so it is reported under
			// the same payload mode as the event.
			safe := r.event
			safe.Actor, safe.Reason = firstNonEmpty(actor, r.event.Actor), reason
			safe = payload.Apply(safe)
			return importFinding{Seq: safe.Seq, TraceID: safe.TraceID, Actor: safe.Actor,
				Action: safe.Action, Outcome: outcome, Reason: safe.Reason}
		}
		if r.unevaluable != "" {
			rep.NotEvaluable++
			rep.NotEvaluated = append(rep.NotEvaluated, finding("", r.unevaluable))
			continue
		}
		d, err := eval.EvaluateAgent(ctx, evaluator.AgentAuthRequest{
			TenantID:   r.event.TenantID,
			Actor:      firstNonEmpty(actor, r.event.Actor),
			Action:     r.event.Action,
			Resource:   r.event.Resource,
			Confidence: 1,
			ActingFor:  r.actingFor,
			Args:       r.event.Args,
		})
		if err != nil {
			rep.Errors++
			rep.NotEvaluated = append(rep.NotEvaluated, finding("", "evaluation failed: "+err.Error()))
			continue
		}
		outcome := simulate.SimulatedOutcome(simulate.Decision{
			Allowed: d.Allowed, RequiresHumanReview: d.RequiresHumanReview,
			DowngradedScope: d.DowngradedScope, Compute: d.Compute && d.Allowed,
		})
		switch outcome {
		case simulate.OutcomeAllow:
			rep.Allow++
		case simulate.OutcomeReadOnly:
			rep.ReadOnly++
		case simulate.OutcomeCompute:
			rep.Compute++
		case simulate.OutcomeReview:
			rep.Review++
			rep.Violations = append(rep.Violations, finding(outcome, d.Reason))
		default:
			rep.Deny++
			rep.Violations = append(rep.Violations, finding(outcome, d.Reason))
		}
	}
	return rep
}

func printImportReport(w io.Writer, rep importReport) {
	fmt.Fprintf(w, "Import replay: %s (%s) against %s\n", rep.Input, rep.Source, rep.Policy)
	fmt.Fprintln(w, "Observation only: Lelu did not enforce any of these calls.")
	if rep.Actor != "" {
		fmt.Fprintf(w, "Evaluated as agent %q.\n", rep.Actor)
	}
	fmt.Fprintf(w, "\nTool calls:      %d\n", rep.ToolCalls)
	fmt.Fprintf(w, "  allow:         %d\n", rep.Allow)
	fmt.Fprintf(w, "  read_only:     %d\n", rep.ReadOnly)
	fmt.Fprintf(w, "  compute:       %d\n", rep.Compute)
	fmt.Fprintf(w, "  review:        %d\n", rep.Review)
	fmt.Fprintf(w, "  deny:          %d\n", rep.Deny)
	fmt.Fprintf(w, "  not evaluable: %d\n", rep.NotEvaluable)
	fmt.Fprintf(w, "  errors:        %d\n", rep.Errors)
	fmt.Fprintf(w, "Skipped (not tool calls): %d\n", rep.Skipped)

	if len(rep.Violations) > 0 {
		fmt.Fprintln(w, "\nThe policy would have stopped or held:")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  SEQ\tACTION\tOUTCOME\tACTOR\tTRACE ID\tREASON")
		for _, f := range rep.Violations {
			fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\t%s\n", f.Seq, f.Action, f.Outcome, f.Actor, f.TraceID, f.Reason)
		}
		_ = tw.Flush()
	}
	if len(rep.NotEvaluated) > 0 {
		fmt.Fprintln(w, "\nNot evaluated, so the policy's answer is unknown:")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  SEQ\tACTION\tACTOR\tTRACE ID\tREASON")
		for _, f := range rep.NotEvaluated {
			fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\n", f.Seq, f.Action, f.Actor, f.TraceID, f.Reason)
		}
		_ = tw.Flush()
	}
	if len(rep.Violations) == 0 && len(rep.NotEvaluated) == 0 {
		fmt.Fprintln(w, "\nNo policy violations found.")
	}
}
