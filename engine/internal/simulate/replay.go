package simulate

import (
	"context"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

// Replay outcomes. Finer than Outcome: a read_only downgrade and a compute
// redirect are reported on their own.
const (
	OutcomeAllow    = "allow"
	OutcomeReadOnly = "read_only" // scope downgraded: reads run, writes are denied
	OutcomeReview   = "review"
	OutcomeCompute  = "compute"
	OutcomeDeny     = "deny"
)

// RecordedOutcome maps an audit event's decision to a replay outcome.
func RecordedOutcome(e audit.Event) string {
	switch e.Decision {
	case "human_review":
		return OutcomeReview
	case "compute":
		return OutcomeCompute
	}
	if e.DowngradedScope != "" {
		return OutcomeReadOnly
	}
	if e.Decision == "allowed" {
		return OutcomeAllow
	}
	return OutcomeDeny
}

// SimulatedOutcome maps a simulated decision to a replay outcome.
func SimulatedOutcome(d Decision) string {
	switch {
	case d.RequiresHumanReview:
		return OutcomeReview
	case d.Compute:
		return OutcomeCompute
	case d.DowngradedScope != "":
		return OutcomeReadOnly
	case d.Allowed:
		return OutcomeAllow
	}
	return OutcomeDeny
}

// eventKind sorts audit events into authorization decisions that can be
// replayed, decisions that cannot, and records that are not decisions.
type eventKind int

const (
	kindReplayable eventKind = iota
	kindUnreplayable
	kindNotADecision
)

func classify(e audit.Event) (eventKind, string) {
	if !e.IsEnforced() {
		return kindNotADecision, "" // imported from another system (#478)
	}
	switch e.Decision {
	case "allowed", "denied", "human_review", "compute":
	default:
		return kindNotADecision, "" // shadow_detected and anything newer
	}
	switch {
	case strings.HasPrefix(e.Reason, "redeem review "), e.Origin == audit.OriginEngine:
		return kindNotADecision, ""
	case e.Origin == audit.OriginCaller:
		// The caller chose the action and actor, so their names say nothing
		// about what kind of record this is.
	case strings.HasPrefix(e.Action, "review:"),
		strings.HasPrefix(e.Action, "policy:"),
		e.Action == "agent:delegate",
		audit.IsSecurityAction(e.Action),
		strings.HasPrefix(e.Actor, "reviewer:"):
		return kindNotADecision, ""
	}
	// Only the full agent pipeline records input_hash. Every other path
	// (prompt-injection screen, missing confidence signal, human
	// /v1/authorize) logs through LogDecision without it, and the record does
	// not say which one it was.
	if e.InputHash == "" {
		return kindUnreplayable, "decided outside the policy pipeline (prompt-injection screen, missing confidence signal) or a human /v1/authorize call; the audit record does not say which"
	}
	return kindReplayable, ""
}

// ArgsDependence describes which actions a policy decides on call arguments.
// The audit log does not record arguments, so those decisions can't be
// replayed faithfully.
type ArgsDependence struct {
	// All is set when any action may depend on arguments (a Rego policy that
	// reads input.args).
	All    bool
	Reason string
	// Rules lists action globs whose YAML rule has a when: condition on
	// args or context.
	Rules []ArgsRule
	// Refunds is set when an agent scope has max_refund_amount, which reads
	// args.amount for refund actions.
	Refunds bool
	// ResourceAll and ResourceRules describe decisions that read resource
	// values. Those replay from a full-mode log, but not from one written
	// with LELU_AUDIT_PAYLOAD_MODE=redact or hash, where the values are
	// replaced or absent.
	ResourceAll   bool
	ResourceRules []ArgsRule
	// ResourceReason explains ResourceAll. Empty means the Rego wording.
	ResourceReason string
}

// ExplainResource returns why action can't be replayed from an event whose
// resource values were not stored, or "".
func (d ArgsDependence) ExplainResource(action, mode string) string {
	if d.ResourceAll {
		what := d.ResourceReason
		if what == "" {
			what = "the Rego policy reads input.resource"
		}
		return what + ", and this event was written with payload_mode=" + mode + ", which does not keep resource values"
	}
	for _, r := range d.ResourceRules {
		if globMatch(r.Match, action) {
			return "rule " + quote(r.ID) + " has a when: condition on resource, and this event was written with payload_mode=" + mode + ", which does not keep resource values"
		}
	}
	return ""
}

// resourceWithheld reports whether the audit log left out some of the
// event's resource values (LELU_AUDIT_PAYLOAD_MODE=redact or hash).
func resourceWithheld(e audit.Event) bool {
	switch e.PayloadMode {
	case string(audit.PayloadModeHash):
		for _, k := range e.PayloadKeys {
			if strings.HasPrefix(k, "resource.") {
				return true
			}
		}
	case string(audit.PayloadModeRedact):
		for _, v := range e.Resource {
			if strings.Contains(v, "[redacted") {
				return true
			}
		}
	}
	return false
}

// ArgsRule is one YAML rule that reads call arguments.
type ArgsRule struct {
	ID    string
	Match string
}

var (
	regoArgsRef     = regexp.MustCompile(`input\s*(\.\s*args\b|\[\s*"args"\s*\])`)
	regoResourceRef = regexp.MustCompile(`input\s*(\.\s*resource\b|\[\s*"resource"\s*\])`)
)

var (
	// A Cedar policy reads arguments through context.args, or through
	// context.code_args / code_args_size, which are built from them.
	cedarArgsRef = regexp.MustCompile(`context\s*(\.\s*(args|code_args|code_args_size)\b|\[\s*"(args|code_args|code_args_size)"\s*\])`)
	// The resource map is the resource entity (its id and attributes) and
	// context.resource.
	cedarResourceRef = regexp.MustCompile(`\bresource\s*(\.|\[|has\b|==|!=|in\b|is\b)|context\s*(\.\s*resource\b|\[\s*"resource"\s*\])`)
)

// AnalyzeCedarPolicy reports how a Cedar policy depends on call arguments and
// resource values. Like the Rego analysis it is a text search, so a mention
// in a comment counts too, which only errs toward "not replayable".
func AnalyzeCedarPolicy(data []byte) ArgsDependence {
	dep := ArgsDependence{}
	if cedarResourceRef.Match(data) {
		dep.ResourceAll = true
		dep.ResourceReason = "the Cedar policy reads the resource"
	}
	if cedarArgsRef.Match(data) {
		dep.All, dep.Reason = true, "the Cedar policy reads context.args, which the audit log does not record"
	}
	return dep
}

// AnalyzePolicy reports how a policy file depends on call arguments. isRego
// selects the format; YAML is parsed loosely so a field this package does not
// know about yet cannot make the analysis fail.
func AnalyzePolicy(data []byte, isRego bool) ArgsDependence {
	if isRego {
		dep := ArgsDependence{ResourceAll: regoResourceRef.Match(data)}
		if regoArgsRef.Match(data) {
			dep.All, dep.Reason = true, "the Rego policy reads input.args, which the audit log does not record"
		}
		return dep
	}
	var doc struct {
		Rules []struct {
			ID    string `yaml:"id"`
			Match string `yaml:"match"`
			When  string `yaml:"when"`
		} `yaml:"rules"`
		AgentScopes map[string]struct {
			Constraints []map[string]any `yaml:"constraints"`
		} `yaml:"agent_scopes"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		// LoadPolicyBytes reports the real error; treat as fully dependent.
		return ArgsDependence{All: true, Reason: "the policy could not be analyzed"}
	}
	var dep ArgsDependence
	for _, r := range doc.Rules {
		if r.When != "" && (strings.Contains(r.When, "args") || strings.Contains(r.When, "context")) {
			dep.Rules = append(dep.Rules, ArgsRule{ID: r.ID, Match: r.Match})
		}
		if r.When != "" && strings.Contains(r.When, "resource") {
			dep.ResourceRules = append(dep.ResourceRules, ArgsRule{ID: r.ID, Match: r.Match})
		}
	}
	for _, sc := range doc.AgentScopes {
		for _, c := range sc.Constraints {
			if _, ok := c["max_refund_amount"]; ok {
				dep.Refunds = true
			}
		}
	}
	return dep
}

// Explain returns why action can't be replayed under dep, or "".
func (d ArgsDependence) Explain(action string) string {
	if d.All {
		return d.Reason
	}
	for _, r := range d.Rules {
		if globMatch(r.Match, action) {
			return "rule " + quote(r.ID) + " has a when: condition on call arguments, which the audit log does not record"
		}
	}
	if d.Refunds && isRefundAction(action) {
		return "max_refund_amount reads args.amount, which the audit log does not record"
	}
	return ""
}

func quote(s string) string { return `"` + s + `"` }

// isRefundAction mirrors the evaluator's check: "refund" or "refunds" as a
// whole token of the action name.
func isRefundAction(action string) bool {
	for _, t := range strings.FieldsFunc(strings.ToLower(action), func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	}) {
		if t == "refund" || t == "refunds" {
			return true
		}
	}
	return false
}

// globMatch matches a policy-style glob, where * matches any run of
// characters including none.
func globMatch(pattern, s string) bool {
	if pattern == "" {
		return false
	}
	re := "^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$"
	ok, _ := regexp.MatchString(re, s)
	return ok
}

// ReplayOptions selects and evaluates events.
type ReplayOptions struct {
	// Since drops events before this time when non-zero.
	Since time.Time
	// Actor keeps only events with this actor when non-empty.
	Actor string
	// Action keeps only events whose action matches this glob when non-empty.
	Action string
	// Current, when set, evaluates "before" with this policy instead of
	// taking the recorded decision.
	Current *evaluator.Evaluator
	// Proposed is the policy evaluated for "after". Required.
	Proposed *evaluator.Evaluator
	// Deps lists the argument dependencies of every policy in play.
	Deps []ArgsDependence
	Sim  Evaluator
}

// ReplayItem is the result for one audit event.
type ReplayItem struct {
	TraceID     string    `json:"trace_id"`
	Seq         uint64    `json:"seq,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
	Actor       string    `json:"actor"`
	Action      string    `json:"action"`
	Confidence  float64   `json:"confidence"`
	Recorded    string    `json:"recorded"`
	Before      string    `json:"before,omitempty"`
	After       string    `json:"after,omitempty"`
	AfterReason string    `json:"after_reason,omitempty"`
	Changed     bool      `json:"changed"`
	Replayable  bool      `json:"replayable"`
	NotReplayed string    `json:"not_replayed_reason,omitempty"`
	EvaluateErr string    `json:"error,omitempty"`
}

// ReplaySummary counts the results.
type ReplaySummary struct {
	// Decisions is the number of authorization decisions selected.
	Decisions     int `json:"decisions"`
	Replayed      int `json:"replayed"`
	Unchanged     int `json:"unchanged"`
	Changed       int `json:"changed"`
	NewlyDenied   int `json:"newly_denied"`
	NewlyAllowed  int `json:"newly_allowed"`
	NewlyReview   int `json:"newly_review"`
	OtherChanges  int `json:"other_changes"`
	NotReplayable int `json:"not_replayable"`
	Errors        int `json:"errors"`
	// NotDecisions counts records that are not authorization decisions
	// (review resolutions, redemptions, policy updates, delegation checks).
	NotDecisions int `json:"not_decisions"`
	// Recorded counts the decisions as the engine made them. For a log
	// written in shadow mode these are what enforcement would have done: the
	// engine records its real decision before shadow mode overrides the
	// response.
	Recorded map[string]int `json:"recorded"`
	// Proposed counts the proposed policy's outcomes over replayed events,
	// plus the recorded outcome of events that could not be replayed.
	Proposed map[string]int `json:"proposed"`
}

// ChangeGroup aggregates changes per action and transition.
type ChangeGroup struct {
	Action   string   `json:"action"`
	Before   string   `json:"before"`
	After    string   `json:"after"`
	Count    int      `json:"count"`
	Examples []string `json:"example_trace_ids"`
}

// ReplayResult is the full replay output.
type ReplayResult struct {
	Summary ReplaySummary `json:"summary"`
	Changes []ChangeGroup `json:"changes"`
	Items   []ReplayItem  `json:"items"`
}

const maxExamples = 3

// Replay evaluates the selected audit events against the proposed policy.
func Replay(ctx context.Context, events []audit.Event, opts ReplayOptions) ReplayResult {
	res := ReplayResult{Summary: ReplaySummary{Recorded: map[string]int{}, Proposed: map[string]int{}}}
	groups := map[[3]string]*ChangeGroup{}
	s := &res.Summary

	for _, e := range events {
		if !opts.Since.IsZero() && e.Timestamp.Before(opts.Since) {
			continue
		}
		if opts.Actor != "" && e.Actor != opts.Actor {
			continue
		}
		if opts.Action != "" && !globMatch(opts.Action, e.Action) {
			continue
		}
		kind, why := classify(e)
		if kind == kindNotADecision {
			s.NotDecisions++
			continue
		}
		s.Decisions++
		recorded := RecordedOutcome(e)
		s.Recorded[recorded]++
		item := ReplayItem{
			TraceID: e.TraceID, Seq: e.Seq, Timestamp: e.Timestamp, Actor: e.Actor,
			Action: e.Action, Confidence: e.ConfidenceScore, Recorded: recorded,
		}
		if kind == kindReplayable {
			for _, d := range opts.Deps {
				if why = d.Explain(e.Action); why != "" {
					kind = kindUnreplayable
					break
				}
			}
		}
		if kind == kindReplayable && resourceWithheld(e) {
			for _, d := range opts.Deps {
				if why = d.ExplainResource(e.Action, e.PayloadMode); why != "" {
					kind = kindUnreplayable
					break
				}
			}
		}
		if kind == kindUnreplayable {
			item.NotReplayed = why
			s.NotReplayable++
			s.Proposed[recorded]++
			res.Items = append(res.Items, item)
			continue
		}

		conf := e.ConfidenceScore
		tr := Trace{Kind: "agent", TenantID: e.TenantID, Actor: e.Actor, Action: e.Action, Resource: e.Resource, Confidence: &conf, ProviderSignalPresent: e.ProviderSignalPresent, ConfidenceSource: e.ConfidenceSource}
		before := recorded
		if opts.Current != nil {
			d, err := opts.Sim.Evaluate(ctx, opts.Current, tr)
			if err != nil {
				item.EvaluateErr = "current policy: " + err.Error()
				s.Errors++
				res.Items = append(res.Items, item)
				continue
			}
			before = SimulatedOutcome(d)
		}
		d, err := opts.Sim.Evaluate(ctx, opts.Proposed, tr)
		if err != nil {
			item.EvaluateErr = "proposed policy: " + err.Error()
			s.Errors++
			res.Items = append(res.Items, item)
			continue
		}
		after := SimulatedOutcome(d)

		item.Replayable = true
		item.Before, item.After, item.AfterReason = before, after, d.Reason
		item.Changed = before != after
		s.Replayed++
		s.Proposed[after]++
		if !item.Changed {
			s.Unchanged++
		} else {
			s.Changed++
			switch after {
			case OutcomeDeny:
				s.NewlyDenied++
			case OutcomeAllow:
				s.NewlyAllowed++
			case OutcomeReview:
				s.NewlyReview++
			default:
				s.OtherChanges++
			}
			k := [3]string{e.Action, before, after}
			g := groups[k]
			if g == nil {
				g = &ChangeGroup{Action: e.Action, Before: before, After: after}
				groups[k] = g
			}
			g.Count++
			if len(g.Examples) < maxExamples && e.TraceID != "" {
				g.Examples = append(g.Examples, e.TraceID)
			}
		}
		res.Items = append(res.Items, item)
	}

	for _, g := range groups {
		res.Changes = append(res.Changes, *g)
	}
	sort.Slice(res.Changes, func(i, j int) bool {
		a, b := res.Changes[i], res.Changes[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.Action != b.Action {
			return a.Action < b.Action
		}
		return a.Before+a.After < b.Before+b.After
	})
	return res
}

// isRegoPath reports whether a policy file is Rego by its extension.
func IsRegoPath(p string) bool {
	return strings.EqualFold(path.Ext(p), ".rego")
}
