package evaluator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cedar-policy/cedar-go"
	"github.com/cedar-policy/cedar-go/types"
)

// Cedar support (#376). A .cedar policy replaces YAML evaluation the way a
// Rego policy does. The request is mapped to Cedar like this:
//
//	principal  Agent::"<policy scope, or actor>"  (agent requests)
//	           User::"<user_id>"                  (human requests)
//	action     Action::"<action, normalized>"     lowercase snake_case with
//	                                              lookalikes folded, the form
//	                                              YAML patterns match (see
//	                                              normalize.go)
//	resource   Resource::"<resource.id, or "">"   its attributes are the
//	                                              request's resource map
//	context    kind, tenant_id, action (as sent), action_normalized,
//	           resource, and for agents: actor, policy_scope, acting_for,
//	           scope, trust_tier, confidence (decimal), provider_signal_present,
//	           confidence_source ("logprobs", "consistency", "self_reported";
//	           "none" for humans), injection_score (decimal, the
//	           prompt-injection screen's 0–1 score; 0.0 for humans),
//	           value_labels (set of "secret" and "untrusted") and
//	           canary_triggered (see AgentAuthRequest; empty and false for
//	           humans),
//	           args, code_tool, code_args, code_args_size, and agent (the
//	           caller's verified identity and claims, a record; see
//	           identity.go), user (the verified user it acts for, the same
//	           record plus present) and user_absent
//
// Cedar only has permit and forbid. Lelu reads annotations on the policies
// that decided the request:
//
//	@id("...")                   names the policy in reasons
//	@reason("...")               the decision reason
//	@decision("human_review")    on a permit: the call needs a human
//	@decision("compute")         on a permit: redirect to @safe_tool, with
//	                             @safe_args (a JSON object) as its arguments
//	@approvals_required("2")     reviewers a human_review needs
//	@review_sla("30m")           how long a human_review may wait
//	@auto_approve("task_aligned") on a human_review permit: the engine may
//	                             approve a low-risk call that matches the
//	                             user's original request (#380). Applies only
//	                             when every matching human_review permit has it
//
// A forbid that matches always wins. Among matching permits human_review wins
// over compute, which wins over a plain allow. No matching permit is a deny.
// Any evaluation error (a missing attribute, a type mismatch) denies the
// request, so a forbid that fails to evaluate never lets a call through.

// cedarRule is one policy statement and what Lelu reads from its annotations.
type cedarRule struct {
	id                string
	index             int
	forbid            bool
	decision          string // allow | human_review | compute (permits only)
	reason            string
	safeTool          string
	safeArgs          map[string]interface{}
	approvalsRequired int
	reviewSLA         time.Duration
	autoApprove       string
}

type cedarPolicy struct {
	set    *cedar.PolicySet
	rules  map[cedar.PolicyID]*cedarRule
	digest string
}

// IsCedarPath reports whether a policy file is Cedar, by its extension.
func IsCedarPath(p string) bool {
	return strings.EqualFold(filepath.Ext(p), ".cedar")
}

func loadCedarPolicy(path string) (*cedarPolicy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("evaluator: read cedar policy: %w", err)
	}
	return parseCedarPolicy(path, data)
}

func parseCedarPolicy(name string, data []byte) (*cedarPolicy, error) {
	list, err := cedar.NewPolicyListFromBytes(name, data)
	if err != nil {
		return nil, fmt.Errorf("evaluator: parse cedar policy: %w", err)
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("evaluator: cedar policy %s has no policy statements", name)
	}
	set := cedar.NewPolicySet()
	rules := make(map[cedar.PolicyID]*cedarRule, len(list))
	for i, p := range list {
		r, err := cedarRuleFrom(i, p)
		if err != nil {
			return nil, err
		}
		pid := cedar.PolicyID(r.id)
		if !set.Add(pid, p) {
			return nil, fmt.Errorf("evaluator: cedar policy: two policies have @id(%q)", r.id)
		}
		rules[pid] = r
	}
	sum := sha256.Sum256(data)
	return &cedarPolicy{set: set, rules: rules, digest: hex.EncodeToString(sum[:])}, nil
}

// cedarRuleFrom reads and checks a policy's annotations, so a typo such as
// @decision("human-review") fails at load instead of silently allowing.
func cedarRuleFrom(i int, p *cedar.Policy) (*cedarRule, error) {
	ann := p.Annotations()
	r := &cedarRule{index: i, forbid: p.Effect() == cedar.Forbid, id: fmt.Sprintf("policy%d", i)}
	if v, ok := ann["id"]; ok && strings.TrimSpace(string(v)) != "" {
		r.id = string(v)
	}
	where := fmt.Sprintf("cedar policy %q (line %d)", r.id, p.Position().Line)
	r.reason = string(ann["reason"])

	decision := strings.TrimSpace(string(ann["decision"]))
	switch {
	case r.forbid:
		if decision != "" && decision != "deny" {
			return nil, fmt.Errorf("evaluator: %s: a forbid policy can only have @decision(\"deny\"), got %q", where, decision)
		}
		decision = "deny"
	case decision == "":
		decision = "allow"
	case decision == "allow", decision == "human_review", decision == "compute":
	default:
		return nil, fmt.Errorf("evaluator: %s: @decision must be allow, human_review or compute on a permit, got %q", where, decision)
	}
	r.decision = decision

	r.safeTool = strings.TrimSpace(string(ann["safe_tool"]))
	if raw := strings.TrimSpace(string(ann["safe_args"])); raw != "" {
		if err := json.Unmarshal([]byte(raw), &r.safeArgs); err != nil || r.safeArgs == nil {
			return nil, fmt.Errorf("evaluator: %s: @safe_args must be a JSON object", where)
		}
	}
	if decision == "compute" && r.safeTool == "" {
		return nil, fmt.Errorf("evaluator: %s: @decision(\"compute\") needs @safe_tool", where)
	}
	if decision != "compute" && (r.safeTool != "" || r.safeArgs != nil) {
		return nil, fmt.Errorf("evaluator: %s: @safe_tool and @safe_args only apply to @decision(\"compute\")", where)
	}

	if raw := strings.TrimSpace(string(ann["approvals_required"])); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxApprovalsRequired {
			return nil, fmt.Errorf("evaluator: %s: @approvals_required must be a whole number from 1 to %d", where, maxApprovalsRequired)
		}
		r.approvalsRequired = n
	}
	if raw := strings.TrimSpace(string(ann["review_sla"])); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("evaluator: %s: @review_sla must be a positive duration such as 30m", where)
		}
		r.reviewSLA = d
	}
	if decision != "human_review" && (r.approvalsRequired != 0 || r.reviewSLA != 0) {
		return nil, fmt.Errorf("evaluator: %s: @approvals_required and @review_sla only apply to @decision(\"human_review\")", where)
	}
	if raw, ok := ann["auto_approve"]; ok {
		switch {
		case strings.TrimSpace(string(raw)) != AutoApproveTaskAligned:
			return nil, fmt.Errorf("evaluator: %s: @auto_approve must be %q, got %q", where, AutoApproveTaskAligned, string(raw))
		case decision != "human_review":
			return nil, fmt.Errorf("evaluator: %s: @auto_approve only applies to @decision(\"human_review\")", where)
		case r.approvalsRequired > 1:
			return nil, fmt.Errorf("evaluator: %s: @auto_approve cannot be combined with @approvals_required above 1: a quorum asks for people, not a check", where)
		}
		r.autoApprove = AutoApproveTaskAligned
	}
	return r, nil
}

func (c *cedarPolicy) EvaluateHuman(_ context.Context, req AuthRequest) (*Decision, error) {
	ctx := types.RecordMap{
		"kind":                    types.String("human"),
		"tenant_id":               types.String(req.TenantID),
		"user_id":                 types.String(req.UserID),
		"action":                  types.String(req.Action),
		"action_normalized":       types.String(NormalizeName(req.Action)),
		"resource":                cedarStringRecord(req.Resource),
		"provider_signal_present": types.False,
		"confidence_source":       types.String("none"),
		"injection_score":         cedarConfidence(0),
		"value_labels":            types.NewSet(),
		"canary_triggered":        types.False,
	}
	return c.authorize(types.NewEntityUID("User", types.String(req.UserID)), req.Action, req.Resource, ctx), nil
}

func (c *cedarPolicy) EvaluateAgent(_ context.Context, req AgentAuthRequest) (*Decision, error) {
	codeTool := isCodeTool(req.Action)
	code, size := codeArgs(codeTool, req.Args, req.Resource)
	codeSet := make([]types.Value, 0, len(code))
	for _, s := range code {
		codeSet = append(codeSet, types.String(s))
	}
	labels := make([]types.Value, 0, len(req.ValueLabels))
	for _, l := range req.ValueLabels {
		labels = append(labels, types.String(l))
	}
	tier := req.TrustTier
	if tier == "" {
		tier = "supervised"
	}
	ctx := types.RecordMap{
		"kind":                    types.String("agent"),
		"tenant_id":               types.String(req.TenantID),
		"actor":                   types.String(req.Actor),
		"policy_scope":            types.String(req.PolicyScope),
		"action":                  types.String(req.Action),
		"action_normalized":       types.String(NormalizeName(req.Action)),
		"resource":                cedarStringRecord(req.Resource),
		"acting_for":              types.String(req.ActingFor),
		"scope":                   types.String(req.Scope),
		"trust_tier":              types.String(tier),
		"confidence":              cedarConfidence(req.Confidence),
		"provider_signal_present": types.Boolean(req.ProviderSignalPresent),
		"confidence_source":       types.String(req.confidenceSource()),
		"injection_score":         cedarConfidence(req.InjectionScore),
		"value_labels":            types.NewSet(labels...),
		"canary_triggered":        types.Boolean(req.CanaryTriggered),
		"args":                    cedarRecord(req.Args),
		"code_tool":               types.Boolean(codeTool),
		"code_args":               types.NewSet(codeSet...),
		"code_args_size":          types.Long(size),
		"agent":                   cedarRecord(req.agentPolicyMap()),
		"user":                    cedarRecord(req.userPolicyMap()),
		"user_absent":             types.Boolean(!req.User.Verified),
	}
	d := c.authorize(types.NewEntityUID("Agent", types.String(req.policyActor())), req.Action, req.Resource, ctx)
	if d.Allowed && !d.Compute {
		d.ConfidenceUsed = req.Confidence
	}
	return d, nil
}

func (c *cedarPolicy) authorize(principal types.EntityUID, action string, resource map[string]string, ctx types.RecordMap) *Decision {
	resUID := types.NewEntityUID("Resource", types.String(resource["id"]))
	entities := types.EntityMap{
		resUID: {UID: resUID, Attributes: cedarStringRecord(resource)},
	}
	req := cedar.Request{
		Principal: principal,
		Action:    types.NewEntityUID("Action", types.String(NormalizeName(action))),
		Resource:  resUID,
		Context:   types.NewRecord(ctx),
	}
	_, diag := cedar.Authorize(c.set, entities, req)

	if len(diag.Errors) > 0 {
		errs := append([]cedar.DiagnosticError(nil), diag.Errors...)
		sort.Slice(errs, func(i, j int) bool { return c.rules[errs[i].PolicyID].index < c.rules[errs[j].PolicyID].index })
		e := errs[0]
		return &Decision{
			Allowed:      false,
			Reason:       fmt.Sprintf("cedar policy %q could not be evaluated, so the request is denied: %s", e.PolicyID, e.Message),
			PolicyDigest: c.digest,
			MatchedRule:  string(e.PolicyID),
		}
	}

	// cedar.Authorize lists the forbids that matched when any did, otherwise
	// the permits that matched. Order them as written so the reason is stable.
	matched := make([]*cedarRule, 0, len(diag.Reasons))
	for _, r := range diag.Reasons {
		if rule, ok := c.rules[r.PolicyID]; ok {
			matched = append(matched, rule)
		}
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].index < matched[j].index })
	if len(matched) == 0 {
		return &Decision{Allowed: false, Reason: fmt.Sprintf("no cedar policy permits action %q", action), PolicyDigest: c.digest, MatchedRule: "default"}
	}
	if matched[0].forbid {
		return &Decision{Allowed: false, Reason: cedarReason(matched[0], "denied"), PolicyDigest: c.digest, MatchedRule: matched[0].id}
	}
	pick := func(decision string) *cedarRule {
		for _, r := range matched {
			if r.decision == decision {
				return r
			}
		}
		return nil
	}
	if r := pick("human_review"); r != nil {
		d := &Decision{
			Allowed:             false,
			RequiresHumanReview: true,
			Reason:              cedarReason(r, "needs human review"),
			ApprovalsRequired:   r.approvalsRequired,
			ReviewSLA:           r.reviewSLA,
			PolicyDigest:        c.digest,
			RuleID:              r.id,
			MatchedRule:         r.id,
		}
		// Auto-approve only when every human_review permit that matched
		// opted in: one that did not asks for a person.
		d.AutoApprove = AutoApproveTaskAligned
		for _, m := range matched {
			if m.decision == "human_review" && m.autoApprove == "" {
				d.AutoApprove = ""
			}
		}
		return d
	}
	if r := pick("compute"); r != nil {
		return &Decision{
			Allowed:      true,
			Compute:      true,
			SafeTool:     r.safeTool,
			SafeArgs:     r.safeArgs,
			Reason:       cedarReason(r, "redirected to "+strconv.Quote(r.safeTool)),
			PolicyDigest: c.digest,
			MatchedRule:  r.id,
		}
	}
	return &Decision{Allowed: true, Reason: cedarReason(matched[0], "allowed"), PolicyDigest: c.digest, ExplicitAllow: true, MatchedRule: matched[0].id}
}

func cedarReason(r *cedarRule, verb string) string {
	if r.reason != "" {
		return r.reason
	}
	return fmt.Sprintf("%s by cedar policy %q", verb, r.id)
}

func cedarStringRecord(m map[string]string) types.Record {
	rm := make(types.RecordMap, len(m))
	for k, v := range m {
		rm[types.String(k)] = types.String(v)
	}
	return types.NewRecord(rm)
}

// cedarConfidence is the confidence as a Cedar decimal, which keeps four
// fraction digits. Further digits are cut off, never rounded up, so a
// confidence of 0.89999 never reaches a 0.9 threshold.
func cedarConfidence(f float64) types.Value {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return types.String(strconv.FormatFloat(f, 'g', -1, 64))
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if dot := strings.IndexByte(s, '.'); dot >= 0 && len(s)-dot-1 > 4 {
		s = s[:dot+5]
	} else if dot < 0 {
		// A whole number (0 when no confidence was sent, 1 for a perfect
		// signal) is still a decimal, so rules comparing it never hit a type
		// error.
		s += ".0"
	}
	if d, ok := cedarDecimal(s); ok {
		return d
	}
	return types.String(s)
}

func cedarRecord(m map[string]interface{}) types.Record {
	rm := make(types.RecordMap, len(m))
	for k, v := range m {
		if cv, ok := cedarValue(v); ok {
			rm[types.String(k)] = cv
		}
	}
	return types.NewRecord(rm)
}

// cedarValue converts one call argument. Cedar has no null (null values are
// left out of their record), no floating point (an integer becomes a Long, a
// number with at most four fraction digits a decimal, and any other number a
// string), and no ordered list (a list becomes a set).
func cedarValue(v interface{}) (types.Value, bool) {
	switch t := v.(type) {
	case nil:
		return nil, false
	case bool:
		return types.Boolean(t), true
	case string:
		return types.String(t), true
	case json.Number:
		return cedarNumber(t.String()), true
	case float64:
		return cedarNumber(strconv.FormatFloat(t, 'f', -1, 64)), true
	case float32:
		return cedarNumber(strconv.FormatFloat(float64(t), 'f', -1, 32)), true
	case int:
		return types.Long(t), true
	case int64:
		return types.Long(t), true
	case int32:
		return types.Long(t), true
	case map[string]interface{}:
		return cedarRecord(t), true
	case []interface{}:
		vals := make([]types.Value, 0, len(t))
		for _, e := range t {
			if cv, ok := cedarValue(e); ok {
				vals = append(vals, cv)
			}
		}
		return types.NewSet(vals...), true
	default:
		return types.String(fmt.Sprint(t)), true
	}
}

// cedarNumber converts a number literal exactly or not at all: a Long, a
// decimal, or else the literal as a string, which fails any comparison so the
// policy errors and the request is denied rather than compared on a rounded
// value.
func cedarNumber(s string) types.Value {
	if strings.ContainsAny(s, "eE") {
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsInf(f, 0) {
			s = strconv.FormatFloat(f, 'f', -1, 64)
		}
	}
	if strings.Contains(s, ".") {
		// 2.50 and 2.5 are the same number, and 3.0 is the integer 3.
		s = strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return types.Long(i)
	}
	if d, ok := cedarDecimal(s); ok {
		return d
	}
	return types.String(s)
}

func cedarDecimal(s string) (types.Value, bool) {
	if !strings.Contains(s, ".") {
		return nil, false
	}
	d, err := types.ParseDecimal(s)
	if err != nil {
		return nil, false
	}
	return d, true
}
