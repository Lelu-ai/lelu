// Package evaluator implements OPA-style policy evaluation for YAML-defined
// RBAC + agent-scoped policies.
package evaluator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// ─── Domain types ────────────────────────────────────────────────────────────

// AuthRequest represents a human authorization check.
type AuthRequest struct {
	TenantID string            `json:"tenant_id"`
	UserID   string            `json:"user_id"`
	Action   string            `json:"action"`
	Resource map[string]string `json:"resource"`
}

// AgentAuthRequest represents an agent authorization check.
type AgentAuthRequest struct {
	TenantID   string            `json:"tenant_id"`
	Actor      string            `json:"actor"`
	Action     string            `json:"action"`
	Resource   map[string]string `json:"resource"`
	Confidence float64           `json:"confidence"`
	ActingFor  string            `json:"acting_for"`
	Scope      string            `json:"scope"`
	// Args are structured call arguments forwarded verbatim to Rego as input.args,
	// enabling policies like: deny { input.args.amount > 10000 }.
	Args map[string]interface{} `json:"args,omitempty"`
	// PolicyScope, when set, is the agent_scopes name the policy is evaluated
	// under instead of Actor. The engine sets it for a verified agent whose
	// registry entry names a scope (metadata.policy_scope), so Actor can stay
	// the agent's registry ID in audit, taint and reputation (#128).
	PolicyScope string `json:"policy_scope,omitempty"`
	// TrustTier is the agent's current graduated-autonomy tier
	// ("supervised" | "assisted" | "autonomous"), used by `min_trust`.
	TrustTier string `json:"trust_tier,omitempty"`
	// ProviderSignalPresent is true when Confidence came from a submitted
	// confidence_signal (provider log-probs) rather than a self-reported
	// number. Policies read it as context.provider_signal_present (when:) or
	// input.provider_signal_present (Rego) to require a provider signal for
	// high-risk actions (#253). It is a shape check, not proof the log-probs
	// came from a real provider response.
	ProviderSignalPresent bool `json:"provider_signal_present,omitempty"`
	// ConfidenceSource says where Confidence came from: "logprobs",
	// "consistency" (a lower-assurance signal, #378), "self_reported" or
	// "none". Policies read it as context.confidence_source (when:) or
	// input.confidence_source (Rego). Empty means "logprobs" when
	// ProviderSignalPresent is set and "self_reported" otherwise, so
	// callers that predate it see the same values as before.
	ConfidenceSource string `json:"confidence_source,omitempty"`
	// InjectionScore is the prompt-injection screen's 0–1 score for this
	// call, 0 when nothing was found. A score at or above the screen's
	// review band already sends the call to review; this lets a rule act on
	// a lower one, e.g. when: 'context.injection_score > 0.2' →
	// human_review. Policies read it as context.injection_score (when: and
	// Cedar, a decimal there) or input.injection_score (Rego). See #217.
	InjectionScore float64 `json:"injection_score,omitempty"`
	// ValueLabels says what the MCP proxy recognized in the call's
	// arguments: "secret" (a secret it saw a server return, or injected) or
	// "untrusted" (text from tool output). Policies read it as
	// context.value_labels (when: and Cedar, a set there) or
	// input.value_labels (Rego). It is a claim by the caller, and an empty
	// list doesn't prove the arguments are clean. See #219.
	ValueLabels []string `json:"value_labels,omitempty"`
	// CanaryTriggered is true when the arguments hold a canary token the MCP
	// proxy planted in tool output. The engine sends such a call to review
	// whatever the policy says; this lets a rule deny it instead (#219).
	CanaryTriggered bool `json:"canary_triggered,omitempty"`
	// Agent is the verified identity of the caller (#230), exposed to
	// policy as agent (when:), input.agent (Rego) and context.agent
	// (Cedar). See identity.go.
	Agent Identity `json:"-"`
	// User is the verified user the agent acts for (#231), exposed as user
	// (when:), input.user (Rego) and context.user (Cedar), and checked
	// against user_permissions. Verified is false when no user token came
	// with the call. See user_permissions.go.
	User Identity `json:"-"`
}

// confidenceSource returns ConfidenceSource, or the value implied by
// ProviderSignalPresent when it is empty.
func (r AgentAuthRequest) confidenceSource() string {
	if r.ConfidenceSource != "" {
		return r.ConfidenceSource
	}
	if r.ProviderSignalPresent {
		return "logprobs"
	}
	return "self_reported"
}

// policyActor is the name rules and agent_scopes are matched against.
func (r AgentAuthRequest) policyActor() string {
	if r.PolicyScope != "" {
		return r.PolicyScope
	}
	return r.Actor
}

// Decision is the output of the policy evaluation.
type Decision struct {
	Allowed             bool    `json:"allowed"`
	Reason              string  `json:"reason"`
	Guidance            string  `json:"guidance,omitempty"`
	DowngradedScope     string  `json:"downgraded_scope,omitempty"`
	RequiresHumanReview bool    `json:"requires_human_review"`
	ConfidenceUsed      float64 `json:"confidence_used,omitempty"`
	// Compute fields — set when a compute rule matches instead of allow/deny.
	Compute  bool                   `json:"compute,omitempty"`
	SafeTool string                 `json:"safe_tool,omitempty"`
	SafeArgs map[string]interface{} `json:"safe_args,omitempty"`
	// PolicyDigest is the SHA-256 of the policy bytes active at evaluation time.
	PolicyDigest string `json:"policy_digest,omitempty"`
	// ExplicitAllow is true when a top-level rule with decision: allow made
	// this decision, as opposed to a role's allow list. The engine uses it to
	// allow such actions when an agent omits confidence in development mode
	// (#273). Not part of the API.
	ExplicitAllow bool `json:"-"`
	// ApprovalsRequired is the number of distinct reviewers a human_review
	// decision needs, from the matched rule. 0 means one.
	ApprovalsRequired int `json:"approvals_required,omitempty"`
	// ReviewSLA is how long a human_review decision from the matched rule may
	// wait for a decision before it escalates (review_sla). 0 means the
	// engine default, LELU_REVIEW_ESCALATE_AFTER (#382).
	ReviewSLA time.Duration `json:"-"`
	// AutoApprove is the matched rule's auto_approve mode, set only on a
	// human_review decision from a top-level rule ("task_aligned" or empty).
	// The engine may then approve a low-risk call that matches the user's
	// original request without a reviewer (#380). Not part of the API.
	AutoApprove string `json:"-"`
	// RuleID is the ID of the top-level rule that made this decision, when
	// one did. Set with AutoApprove, for the audit record.
	RuleID string `json:"-"`
	// MatchedRule identifies the policy rule that decided this request:
	// the YAML rule id, Rego matched_rule/rule, Cedar policy @id, or
	// "default" when no named rule matched (#250).
	MatchedRule string `json:"matched_rule,omitempty"`
}

// AutoApproveTaskAligned is the auto_approve mode that lets the engine
// approve a held, low-risk call that matches the user's original request
// (#380). See docs/TASK_ALIGNED_AUTO_APPROVE.md.
const AutoApproveTaskAligned = "task_aligned"

// ─── Policy Schema ────────────────────────────────────────────────────────────

// PatternRule is a top-level ordered rule evaluated before role/scope checks.
// First match wins. Allows the dashboard and GitOps pipelines to express
// cross-cutting policy without patching per-agent scopes.
//
// Example YAML:
//
//	rules:
//	  - id: payments-review
//	    match: "payment:*"
//	    decision: human_review
//	    reason: "All payment actions require approval"
type PatternRule struct {
	ID    string `yaml:"id"`
	Match string `yaml:"match"` // glob on action
	// Except lists action patterns the rule does not apply to, even when
	// Match matches: "*delete*" with except ["undelete_*"] still denies
	// "delete_user" and "deleteall" but lets "undelete_backup" fall through
	// to the rules below. Each entry is normalized and matched like Match,
	// and exempts the whole name, so keep entries narrow.
	Except []string `yaml:"except,omitempty"`
	Actor  string   `yaml:"actor,omitempty"` // optional glob on actor
	// When is an optional CEL condition on the call's arguments and context.
	// The rule matches only when it holds too. See when.go.
	When     string `yaml:"when,omitempty"`
	Decision string `yaml:"decision"` // allow | deny | human_review | compute
	Reason   string `yaml:"reason,omitempty"`
	// Guidance is an optional actionable instruction returned to the agent when
	// a deny rule blocks a call (e.g. "Push to a new branch and open a pull
	// request instead."). Only valid on decision: deny.
	Guidance string                 `yaml:"guidance,omitempty"`
	SafeTool string                 `yaml:"safe_tool,omitempty"`
	SafeArgs map[string]interface{} `yaml:"safe_args,omitempty"`
	// ApprovalsRequired is how many distinct authenticated reviewers must
	// approve a human_review decision from this rule (default 1).
	ApprovalsRequired int `yaml:"approvals_required,omitempty"`
	// MinTrust optionally requires a minimum agent trust tier
	// (supervised | assisted | autonomous) before this rule permits an action.
	MinTrust string `yaml:"min_trust,omitempty"`
	// ReviewSLA is how long a human_review from this rule may wait for a
	// decision before it is escalated, as a duration such as "30m" (#382).
	ReviewSLA string `yaml:"review_sla,omitempty"`
	// AutoApprove opts a human_review rule into auto-approval. The only
	// mode is "task_aligned": a call this rule holds is approved without a
	// reviewer when it is low risk, no other check flagged it, and it is
	// grounded in the user's original request (#380). Off when unset.
	AutoApprove string `yaml:"auto_approve,omitempty"`

	when *whenCondition // compiled When, set when the policy loads
}

// maxApprovalsRequired caps approvals_required.
const maxApprovalsRequired = 10

// review_sla bounds. The escalation loop checks about every 15 seconds, so a
// shorter SLA could not be kept; reviews expire after 7 days anyway
// (queue.PendingMaxAge), so a longer one would never fire.
const (
	minReviewSLA = time.Minute
	maxReviewSLA = 7 * 24 * time.Hour
)

// ruleReviewSLA is a validated rule's review_sla, or 0 when unset.
func ruleReviewSLA(r PatternRule) time.Duration {
	if r.ReviewSLA == "" {
		return 0
	}
	d, err := time.ParseDuration(r.ReviewSLA)
	if err != nil {
		return 0
	}
	return d
}

// Policy is the top-level schema for auth.yaml.
type Policy struct {
	Version     string                `yaml:"version"`
	Rules       []PatternRule         `yaml:"rules,omitempty"` // evaluated first, before role/scope checks
	Roles       map[string]Role       `yaml:"roles"`
	AgentScopes map[string]AgentScope `yaml:"agent_scopes"`
	// SessionRules drives session taint; see session_rules.go.
	SessionRules SessionRules `yaml:"session_rules,omitempty"`
	// Criticality sets the risk model's criticality for matching actions,
	// before the keyword fallback; see criticality.go.
	Criticality []CriticalityRule `yaml:"criticality,omitempty"`
	// UserPermissions says what the users agents act for may do (#231); a
	// call is allowed only when the agent's policy and the user's
	// permissions both allow it. See user_permissions.go.
	UserPermissions *UserPermissions `yaml:"user_permissions,omitempty"`
	// ToolCapabilities overrides or extends capability tags for matching tool
	// patterns, used by NHI posture checks (COMBO-01). Valid keys are
	// "private_read", "untrusted_input", "egress", "destructive", and "none"
	// for tools the built-in patterns should not classify.
	ToolCapabilities map[string][]string `yaml:"tool_capabilities,omitempty"`

	// patterns caches every action pattern above in normalized form, built
	// once at load time (see normalize.go).
	patterns map[string]namePattern
}

// Role maps a role name to its allowed/denied actions.
type Role struct {
	Allow []string `yaml:"allow"`
	Deny  []string `yaml:"deny"`
}

// ComputeRule routes a matching action to a safe alternative instead of blocking.
type ComputeRule struct {
	Action   string                 `yaml:"action"`
	SafeTool string                 `yaml:"safe_tool"`
	SafeArgs map[string]interface{} `yaml:"safe_args"`
}

// AgentScope defines agent-specific rules, inheriting from a Role.
type AgentScope struct {
	Inherits    string           `yaml:"inherits"`
	Constraints []Constraint     `yaml:"constraints"`
	Deny        []string         `yaml:"deny"`
	Compute     []ComputeRule    `yaml:"compute"`      // safe-redirect rules
	CanDelegate []DelegationRule `yaml:"can_delegate"` // agent-to-agent delegation rules
	MinTrust    string           `yaml:"min_trust,omitempty"`
}

// DelegationRule defines what scope an agent can delegate to another agent.
type DelegationRule struct {
	// To is the delegatee agent scope name.
	To string `yaml:"to"`
	// ScopedTo is the list of actions the delegatee is allowed to perform.
	ScopedTo []string `yaml:"scoped_to"`
	// MaxTTLSeconds caps the lifetime of the delegated child token.
	MaxTTLSeconds int64 `yaml:"max_ttl_seconds"`
	// RequireConfidenceAbove mandates a minimum confidence score for delegation.
	RequireConfidenceAbove float64 `yaml:"require_confidence_above"`
}

// DelegationDecision is the result of a delegation authorization check.
type DelegationDecision struct {
	Allowed       bool     `json:"allowed"`
	Reason        string   `json:"reason"`
	GrantedScopes []string `json:"granted_scopes,omitempty"`
	MaxTTL        int64    `json:"max_ttl_seconds,omitempty"`
}

// Constraint is a single named constraint value pair.
type Constraint struct {
	MaxRefundAmount            *float64 `yaml:"max_refund_amount,omitempty"`
	RequireHumanApprovalIfConf *float64 `yaml:"require_human_approval_if_confidence_below,omitempty"`
	DowngradeToReadOnlyIfConf  *float64 `yaml:"downgrade_to_read_only_if_confidence_below,omitempty"`
	HardDenyIfConf             *float64 `yaml:"hard_deny_if_confidence_below,omitempty"`
}

// ─── Evaluator ───────────────────────────────────────────────────────────────

// Evaluator holds the active policy and evaluates auth requests.
type Evaluator struct {
	mu           sync.RWMutex
	policy       *Policy
	rego         *regoPolicy
	cedar        *cedarPolicy // set by LoadCedarPolicy; replaces YAML like rego
	policyDigest string       // SHA-256 hex of last loaded policy bytes
	warnings     []string
}

// PolicyWarnings returns lint warnings for the loaded policy: patterns that
// load fine but may not match what their author expects, such as patterns
// with uppercase letters (matching is case-insensitive).
func (e *Evaluator) PolicyWarnings() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return append([]string(nil), e.warnings...)
}

// PolicyDigest returns the SHA-256 hex digest of the currently loaded policy:
// the Cedar file's when a Cedar policy is loaded, otherwise the YAML's.
func (e *Evaluator) PolicyDigest() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.cedar != nil {
		return e.cedar.digest
	}
	return e.policyDigest
}

// PolicyFormat names the policy language that decides requests: "cedar",
// "rego" or "yaml".
func (e *Evaluator) PolicyFormat() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	switch {
	case e.cedar != nil:
		return "cedar"
	case e.rego != nil:
		return "rego"
	}
	return "yaml"
}

// New returns a default Evaluator with an empty policy.
func New() *Evaluator {
	return &Evaluator{policy: &Policy{
		Roles:       make(map[string]Role),
		AgentScopes: make(map[string]AgentScope),
	}}
}

// LoadPolicy reads and parses a YAML policy file, then hot-swaps it in.
func (e *Evaluator) LoadPolicy(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("evaluator: read policy: %w", err)
	}
	return e.LoadPolicyBytes(data)
}

// validDecisions are the values a top-level rule's `decision` may take.
var validDecisions = map[string]bool{"allow": true, "deny": true, "human_review": true, "compute": true}

var validTrustTiers = map[string]int{
	"supervised": 1,
	"assisted":   2,
	"autonomous": 3,
}

func trustTierMeets(actual, required string) bool {
	if required == "" {
		return true
	}
	reqRank, ok := validTrustTiers[required]
	if !ok {
		return false
	}
	actRank, ok := validTrustTiers[actual]
	if !ok {
		actRank = 1 // default supervised
	}
	return actRank >= reqRank
}

// validatePolicy rejects mistakes that would otherwise be silently ignored at
// evaluation time, such as a misspelt `decision: alow` that skipped the rule.
func validatePolicy(p *Policy) error {
	if err := validateCriticality(p.Criticality); err != nil {
		return err
	}
	if err := validateUserPermissions(p.UserPermissions); err != nil {
		return err
	}
	if err := validateToolCapabilities(p.ToolCapabilities); err != nil {
		return err
	}
	for i, r := range p.Rules {
		if !validDecisions[r.Decision] {
			return fmt.Errorf("rules[%d] (%q): decision %q is not one of allow, deny, human_review, compute", i, r.ID, r.Decision)
		}
		if r.MinTrust != "" {
			if _, ok := validTrustTiers[r.MinTrust]; !ok {
				return fmt.Errorf("rules[%d] (%q): min_trust %q is not one of supervised, assisted, autonomous", i, r.ID, r.MinTrust)
			}
		}
		if r.Match == "" {
			return fmt.Errorf("rules[%d] (%q): match is required", i, r.ID)
		}
		for j, ex := range r.Except {
			if strings.TrimSpace(ex) == "" {
				return fmt.Errorf("rules[%d] (%q): except[%d] is empty", i, r.ID, j)
			}
			if strings.Trim(ex, "*") == "" {
				return fmt.Errorf("rules[%d] (%q): except[%d] %q matches every action, so the rule would never apply", i, r.ID, j, ex)
			}
		}
		if r.Decision == "compute" && strings.TrimSpace(r.SafeTool) == "" {
			return fmt.Errorf("rules[%d] (%q): a compute rule needs safe_tool", i, r.ID)
		}
		if strings.TrimSpace(r.Guidance) != "" && r.Decision != "deny" {
			return fmt.Errorf("rules[%d] (%q): guidance only applies to decision deny", i, r.ID)
		}
		if r.ApprovalsRequired < 0 || r.ApprovalsRequired > maxApprovalsRequired {
			return fmt.Errorf("rules[%d] (%q): approvals_required must be between 1 and %d", i, r.ID, maxApprovalsRequired)
		}
		if r.ApprovalsRequired > 1 && r.Decision != "human_review" {
			return fmt.Errorf("rules[%d] (%q): approvals_required only applies to decision human_review", i, r.ID)
		}
		if r.AutoApprove != "" {
			if r.AutoApprove != AutoApproveTaskAligned {
				return fmt.Errorf("rules[%d] (%q): auto_approve %q is not %q", i, r.ID, r.AutoApprove, AutoApproveTaskAligned)
			}
			if r.Decision != "human_review" {
				return fmt.Errorf("rules[%d] (%q): auto_approve only applies to decision human_review", i, r.ID)
			}
			if r.ApprovalsRequired > 1 {
				return fmt.Errorf("rules[%d] (%q): auto_approve cannot be combined with approvals_required above 1: a quorum rule asks for people, not a check", i, r.ID)
			}
		}
		if r.ReviewSLA != "" {
			if r.Decision != "human_review" {
				return fmt.Errorf("rules[%d] (%q): review_sla only applies to decision human_review", i, r.ID)
			}
			d, err := time.ParseDuration(r.ReviewSLA)
			if err != nil || d < minReviewSLA || d >= maxReviewSLA {
				return fmt.Errorf("rules[%d] (%q): review_sla %q must be a duration from %s to under %s, such as 30m", i, r.ID, r.ReviewSLA, minReviewSLA, maxReviewSLA)
			}
		}
	}
	// Compute rules under an agent scope need a safe tool just as much as
	// top-level ones. Without one, a matching action got a compute decision
	// naming no tool to run instead. Scopes are checked in sorted order so the
	// error names the same scope on every load.
	names := make([]string, 0, len(p.AgentScopes))
	for name := range p.AgentScopes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		scope := p.AgentScopes[name]
		if scope.MinTrust != "" {
			if _, ok := validTrustTiers[scope.MinTrust]; !ok {
				return fmt.Errorf("agent_scopes.%s: min_trust %q is not one of supervised, assisted, autonomous", name, scope.MinTrust)
			}
		}
		for i, cr := range scope.Compute {
			if strings.TrimSpace(cr.SafeTool) == "" {
				return fmt.Errorf("agent_scopes.%s.compute[%d] (action %q): a compute rule needs safe_tool", name, i, cr.Action)
			}
		}
	}
	return nil
}

// guardCompute turns a compute decision that names no safe tool into a deny.
// Policy loading already rejects compute rules without safe_tool, so this
// should never fire; it keeps a caller from ever being told to run an
// unnamed tool if a decision like that is produced some other way.
func guardCompute(d *Decision) *Decision {
	if d == nil || !d.Compute || strings.TrimSpace(d.SafeTool) != "" {
		return d
	}
	return &Decision{
		Allowed:      false,
		Reason:       "compute decision names no safe_tool; denied",
		PolicyDigest: d.PolicyDigest,
		MatchedRule:  d.MatchedRule,
	}
}

// numericArg reads a numeric argument, accepting JSON numbers and numeric strings.
func numericArg(args map[string]interface{}, key string) (float64, bool) {
	switch v := args[key].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	}
	return 0, false
}

// isRefundAction reports whether an action name has "refund" as a whole token,
// after normalization, so "RefundOrder" counts.
func isRefundAction(action string) bool {
	for _, t := range strings.FieldsFunc(NormalizeName(action), func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	}) {
		if t == "refund" || t == "refunds" {
			return true
		}
	}
	return false
}

// LoadPolicyBytes parses and hot-swaps policy from raw YAML bytes.
func (e *Evaluator) LoadPolicyBytes(data []byte) error {
	var p Policy
	if err := yaml.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("evaluator: parse policy: %w", err)
	}
	if err := validatePolicy(&p); err != nil {
		return fmt.Errorf("evaluator: invalid policy: %w", err)
	}
	if err := compileRuleConditions(&p); err != nil {
		return fmt.Errorf("evaluator: invalid policy: %w", err)
	}
	compilePatterns(&p)
	warnings := policyWarnings(&p)
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	e.mu.Lock()
	e.policy = &p
	e.policyDigest = digest
	e.warnings = warnings
	e.mu.Unlock()
	return nil
}

// matchedRuleID returns the rule's ID when set, or "default".
func matchedRuleID(rule PatternRule) string {
	if rule.ID != "" {
		return rule.ID
	}
	return "default"
}

// ruleReason is the decision reason for a matched top-level rule. When the
// rule's `when` could not be evaluated it says so, so the caller and the audit
// log see why a deny or review rule applied.
func ruleReason(rule PatternRule, whenErr error) string {
	reason := rule.Reason
	if reason == "" {
		reason = fmt.Sprintf("matched top-level rule %q", rule.ID)
	}
	if whenErr != nil {
		reason = fmt.Sprintf("%s (rule %q: when could not be evaluated, so the stricter outcome applies: %v)", reason, rule.ID, whenErr)
	}
	return reason
}

// IsAlwaysDenied reports whether an action will always be denied for actor
// regardless of arguments, confidence, or human review. Rules with a `when:`
// condition, `human_review`/`compute`/`allow` rules, and Rego policies return
// false so tools whose outcome depends on runtime context stay listed.
func (e *Evaluator) IsAlwaysDenied(actor, action string) (denied bool, reason string, policyDigest string) {
	e.mu.RLock()
	p := e.policy
	rp := e.rego
	cp := e.cedar
	digest := e.policyDigest
	e.mu.RUnlock()

	if cp != nil {
		return false, "", cp.digest
	}
	if rp != nil || p == nil {
		return false, "", digest
	}

	act := newActionName(action)
	for _, rule := range p.Rules {
		if !p.ruleMatches(rule, act) {
			continue
		}
		if rule.Actor != "" && !matchGlob(rule.Actor, actor) {
			continue
		}
		if rule.When != "" {
			return false, "", digest
		}
		if rule.Decision == "deny" {
			return true, ruleReason(rule, nil), digest
		}
		return false, "", digest
	}

	scope, ok := p.AgentScopes[actor]
	if !ok {
		return true, fmt.Sprintf("unknown agent scope %q", actor), digest
	}
	for _, d := range scope.Deny {
		if p.match(d, act) {
			return true, fmt.Sprintf("action %q is hard-denied for agent %q by pattern %q", action, actor, d), digest
		}
	}
	for _, cr := range scope.Compute {
		if p.match(cr.Action, act) {
			return false, "", digest
		}
	}
	if scope.Inherits == "" {
		return true, fmt.Sprintf("agent scope %q has no `inherits` role, so no action is allowed", actor), digest
	}
	role, found := p.Roles[scope.Inherits]
	if !found {
		return true, fmt.Sprintf("inherited role %q not found", scope.Inherits), digest
	}
	for _, a := range role.Allow {
		if p.match(a, act) {
			return false, "", digest
		}
	}
	return true, fmt.Sprintf("action %q not in inherited role %q", action, scope.Inherits), digest
}

// Evaluate checks a human auth request against the loaded policy.
func (e *Evaluator) Evaluate(ctx context.Context, req AuthRequest) (*Decision, error) {
	e.mu.RLock()
	p := e.policy
	rp := e.rego
	cp := e.cedar
	e.mu.RUnlock()

	if cp != nil {
		return cp.EvaluateHuman(ctx, req)
	}
	if rp != nil {
		return rp.EvaluateHuman(ctx, req)
	}

	// The action is normalized once; patterns were normalized at load.
	act := newActionName(req.Action)

	// Top-level rules first (same as agent path).
	whenIn := humanWhenInput(req)
	for _, rule := range p.Rules {
		if !p.ruleMatches(rule, act) {
			continue
		}
		outcome, whenErr := checkWhen(ctx, rule, whenIn)
		if outcome == whenSkip {
			continue
		}
		reason := ruleReason(rule, whenErr)
		matched := matchedRuleID(rule)
		if outcome == whenDenyErr {
			return &Decision{Allowed: false, Reason: reason, MatchedRule: matched}, nil
		}
		switch rule.Decision {
		case "allow":
			return &Decision{Allowed: true, Reason: reason, MatchedRule: matched}, nil
		case "deny":
			return &Decision{Allowed: false, Reason: reason, Guidance: strings.TrimSpace(rule.Guidance), MatchedRule: matched}, nil
		case "human_review":
			return &Decision{Allowed: false, RequiresHumanReview: true, Reason: reason, MatchedRule: matched}, nil
		}
	}

	// Walk all roles — deny rules checked first, then allow (deny wins).
	for _, role := range p.Roles {
		for _, denied := range role.Deny {
			if p.match(denied, act) {
				return &Decision{Allowed: false, Reason: fmt.Sprintf("action %q is explicitly denied by pattern %q", req.Action, denied), MatchedRule: "default"}, nil
			}
		}
	}
	for _, role := range p.Roles {
		for _, allowed := range role.Allow {
			if p.match(allowed, act) {
				return &Decision{Allowed: true, Reason: fmt.Sprintf("action %q allowed by pattern %q", req.Action, allowed), MatchedRule: "default"}, nil
			}
		}
	}
	return &Decision{Allowed: false, Reason: fmt.Sprintf("no policy permits action %q", req.Action), MatchedRule: "default"}, nil
}

// EvaluateAgent checks an agent auth request with confidence-aware logic.
func (e *Evaluator) EvaluateAgent(ctx context.Context, req AgentAuthRequest) (*Decision, error) {
	d, err := e.evaluateAgent(ctx, req)
	if err != nil {
		return nil, err
	}
	d = guardCompute(d)
	// On-behalf-of (#231): a YAML policy's user_permissions narrow the
	// agent's decision to what the user may do too. Rego and Cedar
	// policies do this themselves with input.user / context.user.
	e.mu.RLock()
	p, yamlMode := e.policy, e.rego == nil && e.cedar == nil
	e.mu.RUnlock()
	if yamlMode && p != nil {
		o, reason := p.userDecision(req)
		d = intersectUser(d, o, reason)
	}
	return d, nil
}

func (e *Evaluator) evaluateAgent(ctx context.Context, req AgentAuthRequest) (*Decision, error) {
	e.mu.RLock()
	p := e.policy
	rp := e.rego
	cp := e.cedar
	e.mu.RUnlock()

	if cp != nil {
		return cp.EvaluateAgent(ctx, req)
	}
	if rp != nil {
		return rp.EvaluateAgent(ctx, req)
	}

	// Top-level rules — first match wins, evaluated before role/scope checks.
	// Note: confidence constraints (applied by the server layer) are NOT
	// bypassed by an allow rule; this only short-circuits role/scope logic.
	// The action is normalized once; patterns were normalized at load.
	act := newActionName(req.Action)
	whenIn := agentWhenInput(req)
	scopeName := req.policyActor()

	for _, rule := range p.Rules {
		if !p.ruleMatches(rule, act) {
			continue
		}
		// Actor is a scope name, looked up exactly in agent_scopes, so it is
		// matched literally rather than normalized.
		if rule.Actor != "" && !matchGlob(rule.Actor, scopeName) {
			continue
		}
		outcome, whenErr := checkWhen(ctx, rule, whenIn)
		if outcome == whenSkip {
			continue
		}
		reason := ruleReason(rule, whenErr)
		matched := matchedRuleID(rule)
		if outcome == whenDenyErr {
			return &Decision{Allowed: false, Reason: reason, PolicyDigest: e.policyDigest, MatchedRule: matched}, nil
		}
		if rule.MinTrust != "" && !trustTierMeets(req.TrustTier, rule.MinTrust) {
			tier := req.TrustTier
			if tier == "" {
				tier = "supervised"
			}
			return &Decision{Allowed: false, Reason: fmt.Sprintf("agent trust tier %q is below required min_trust %q", tier, rule.MinTrust), PolicyDigest: e.policyDigest, MatchedRule: matched}, nil
		}
		switch rule.Decision {
		case "allow":
			return &Decision{Allowed: true, Reason: reason, PolicyDigest: e.policyDigest, ExplicitAllow: true, MatchedRule: matched}, nil
		case "deny":
			return &Decision{Allowed: false, Reason: reason, Guidance: strings.TrimSpace(rule.Guidance), PolicyDigest: e.policyDigest, MatchedRule: matched}, nil
		case "human_review":
			return &Decision{Allowed: false, RequiresHumanReview: true, Reason: reason, PolicyDigest: e.policyDigest, ApprovalsRequired: rule.ApprovalsRequired, ReviewSLA: ruleReviewSLA(rule), AutoApprove: rule.AutoApprove, RuleID: rule.ID, MatchedRule: matched}, nil
		case "compute":
			return &Decision{Allowed: true, Compute: true, SafeTool: rule.SafeTool, SafeArgs: rule.SafeArgs, Reason: reason, PolicyDigest: e.policyDigest, MatchedRule: matched}, nil
		}
	}

	scope, ok := p.AgentScopes[scopeName]
	if !ok {
		return &Decision{Allowed: false, Reason: fmt.Sprintf("unknown agent scope %q", scopeName), PolicyDigest: e.policyDigest, MatchedRule: "default"}, nil
	}
	if scope.MinTrust != "" && !trustTierMeets(req.TrustTier, scope.MinTrust) {
		tier := req.TrustTier
		if tier == "" {
			tier = "supervised"
		}
		return &Decision{Allowed: false, Reason: fmt.Sprintf("agent trust tier %q is below required min_trust %q", tier, scope.MinTrust), PolicyDigest: e.policyDigest, MatchedRule: "default"}, nil
	}

	// Hard deny overrides — wildcard-aware.
	for _, denied := range scope.Deny {
		if p.match(denied, act) {
			return &Decision{Allowed: false, Reason: fmt.Sprintf("action %q is hard-denied for agent %q by pattern %q", req.Action, scopeName, denied), PolicyDigest: e.policyDigest, MatchedRule: "default"}, nil
		}
	}

	// Compute rules — safe redirect instead of block/allow.
	for _, cr := range scope.Compute {
		if p.match(cr.Action, act) {
			return &Decision{
				Allowed:      true,
				Compute:      true,
				SafeTool:     cr.SafeTool,
				SafeArgs:     cr.SafeArgs,
				Reason:       fmt.Sprintf("action %q redirected to safe alternative %q by compute rule", req.Action, cr.SafeTool),
				PolicyDigest: e.policyDigest,
				MatchedRule:  "default",
			}, nil
		}
	}

	// Confidence gates from constraints — checked strictest-first in three
	// separate passes, independent of the order constraints happen to be
	// listed in the policy file. A single combined pass that returns on the
	// first HardDeny/Downgrade match it sees would let a later, stricter
	// constraint never be reached just because a looser one was listed
	// earlier — e.g. downgrade_to_read_only_if_confidence_below: 0.70 listed
	// before hard_deny_if_confidence_below: 0.50 would catch confidence 0.40
	// first and return, so the hard-deny constraint would never fire.
	dec := &Decision{Allowed: true, ConfidenceUsed: req.Confidence, PolicyDigest: e.policyDigest, MatchedRule: "default"}
	for _, c := range scope.Constraints {
		if c.HardDenyIfConf != nil && req.Confidence < *c.HardDenyIfConf {
			dec.Allowed = false
			dec.Reason = fmt.Sprintf("confidence %.0f%% is below hard-deny threshold %.0f%%", req.Confidence*100, *c.HardDenyIfConf*100)
			return dec, nil
		}
	}
	for _, c := range scope.Constraints {
		if c.DowngradeToReadOnlyIfConf != nil && req.Confidence < *c.DowngradeToReadOnlyIfConf {
			dec.Allowed = false
			dec.DowngradedScope = "read_only"
			dec.Reason = fmt.Sprintf("confidence %.0f%% requires read-only downgrade (threshold %.0f%%)", req.Confidence*100, *c.DowngradeToReadOnlyIfConf*100)
			return dec, nil
		}
	}
	for _, c := range scope.Constraints {
		if c.RequireHumanApprovalIfConf != nil && req.Confidence < *c.RequireHumanApprovalIfConf {
			dec.RequiresHumanReview = true
			dec.Reason = fmt.Sprintf("confidence %.0f%% requires human approval (threshold %.0f%%)", req.Confidence*100, *c.RequireHumanApprovalIfConf*100)
			break
		}
	}

	// Check inherited role permissions. A scope with no `inherits` has no allow
	// list at all, so it permits nothing: only deny lists would otherwise
	// constrain it, which turned "list what is forbidden" into default-allow.
	if scope.Inherits == "" {
		return &Decision{Allowed: false, Reason: fmt.Sprintf("agent scope %q has no `inherits` role, so no action is allowed", scopeName), PolicyDigest: e.policyDigest, MatchedRule: "default"}, nil
	}
	role, found := p.Roles[scope.Inherits]
	if !found {
		return &Decision{Allowed: false, Reason: fmt.Sprintf("inherited role %q not found", scope.Inherits), PolicyDigest: e.policyDigest, MatchedRule: "default"}, nil
	}
	permitted := false
	for _, a := range role.Allow {
		if p.match(a, act) {
			permitted = true
			break
		}
	}
	if !permitted {
		return &Decision{Allowed: false, Reason: fmt.Sprintf("action %q not in inherited role %q", req.Action, scope.Inherits), PolicyDigest: e.policyDigest, MatchedRule: "default"}, nil
	}

	// max_refund_amount: an amount above the limit needs a human. Only applies
	// when the caller supplied a numeric args.amount for a refund-like action;
	// the engine cannot check a number it was never given.
	if !dec.RequiresHumanReview {
		if amount, ok := numericArg(req.Args, "amount"); ok && isRefundAction(req.Action) {
			for _, c := range scope.Constraints {
				if c.MaxRefundAmount != nil && amount > *c.MaxRefundAmount {
					dec.RequiresHumanReview = true
					dec.Reason = fmt.Sprintf("refund amount %.2f exceeds the limit of %.2f for agent %q; human approval required", amount, *c.MaxRefundAmount, scopeName)
					break
				}
			}
		}
	}

	if dec.Reason == "" {
		dec.Reason = "action authorized"
	}
	return dec, nil
}

// CheckDelegation validates whether delegator can delegate scopedTo actions
// to delegatee at the given confidence. Returns the matching DelegationRule
// details on success.
func (e *Evaluator) CheckDelegation(ctx context.Context, delegator, delegatee string, scopedTo []string, confidence float64) (*DelegationDecision, error) {
	e.mu.RLock()
	p := e.policy
	rp := e.rego
	e.mu.RUnlock()

	// Try Rego first; nil return means "no delegation rule defined" → fall through.
	if rp != nil {
		dec, err := rp.CheckDelegation(ctx, delegator, delegatee, scopedTo, confidence)
		if err != nil {
			return nil, err
		}
		if dec != nil {
			return dec, nil
		}
	}

	scope, ok := p.AgentScopes[delegator]
	if !ok {
		return &DelegationDecision{
			Allowed: false,
			Reason:  fmt.Sprintf("unknown delegator agent scope %q", delegator),
		}, nil
	}

	for _, rule := range scope.CanDelegate {
		if rule.To != delegatee {
			continue
		}

		// Confidence check.
		if rule.RequireConfidenceAbove > 0 && confidence < rule.RequireConfidenceAbove {
			return &DelegationDecision{
				Allowed: false,
				Reason: fmt.Sprintf(
					"delegation requires confidence ≥ %.0f%% (got %.0f%%)",
					rule.RequireConfidenceAbove*100, confidence*100,
				),
			}, nil
		}

		// Validate requested scopes are a subset of the rule's scoped_to.
		allowed := make(map[string]struct{}, len(rule.ScopedTo))
		for _, s := range rule.ScopedTo {
			allowed[s] = struct{}{}
		}
		for _, req := range scopedTo {
			if _, ok := allowed[req]; !ok {
				return &DelegationDecision{
					Allowed: false,
					Reason:  fmt.Sprintf("scope %q is not permitted in delegation rule from %q to %q", req, delegator, delegatee),
				}, nil
			}
		}

		grantedScopes := scopedTo
		if len(grantedScopes) == 0 {
			grantedScopes = rule.ScopedTo
		}

		return &DelegationDecision{
			Allowed:       true,
			Reason:        fmt.Sprintf("delegation from %q to %q authorized", delegator, delegatee),
			GrantedScopes: grantedScopes,
			MaxTTL:        rule.MaxTTLSeconds,
		}, nil
	}

	return &DelegationDecision{
		Allowed: false,
		Reason:  fmt.Sprintf("no delegation rule from %q to %q", delegator, delegatee),
	}, nil
}

// LoadRegoPolicy enables OPA/Rego evaluation mode.
// Query must point to a rule that returns either a boolean or an object:
//
//	{
//	  "allowed": bool,
//	  "reason": string,
//	  "downgraded_scope": string,
//	  "requires_human_review": bool
//	}
func (e *Evaluator) LoadRegoPolicy(path, query string) error {
	rp, err := loadRegoPolicy(path, query)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.rego = rp
	e.cedar = nil
	e.mu.Unlock()
	return nil
}

// LoadCedarPolicy enables Cedar evaluation mode (#376): the .cedar file at
// path decides every human and agent request, replacing YAML and any Rego
// policy loaded before. See cedar.go for how a request maps to Cedar and how
// permit and forbid map to Lelu decisions. Delegation is not expressed in
// Cedar; CheckDelegation keeps using the YAML policy's can_delegate rules.
func (e *Evaluator) LoadCedarPolicy(path string) error {
	cp, err := loadCedarPolicy(path)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.cedar = cp
	e.rego = nil
	e.mu.Unlock()
	return nil
}
