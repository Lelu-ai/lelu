package evaluator

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
)

// A top-level rule may carry a `when:` condition written in CEL
// (https://cel.dev). The rule matches only when both its `match` pattern and
// its `when` condition hold, so a rule can depend on the call's arguments, not
// just its name:
//
//	rules:
//	  - id: large-external-refund
//	    match: "refund*"
//	    when: args.amount > 500 && !args.recipient.endsWith("@corp.com")
//	    decision: human_review
//
// The expression sees four variables:
//
//	action   string                the requested action
//	actor    string                the agent name (the user ID on the human path)
//	args     map(string, dyn)      the call's structured arguments, {} when none
//	context  map(string, dyn)      tenant_id, acting_for, scope (strings),
//	                               confidence (double), resource
//	                               (map(string, string)) and
//	                               provider_signal_present (bool: confidence
//	                               came from a confidence_signal, not a
//	                               self-reported number; always false on the
//	                               human path) and confidence_source
//	                               (string: "logprobs", "consistency",
//	                               "self_reported" or "none"; "none" on
//	                               the human path) and injection_score
//	                               (double: the prompt-injection screen's
//	                               0–1 score; 0 on the human path),
//	                               value_labels (list(string): "secret"
//	                               and "untrusted", what the MCP proxy
//	                               recognized in the arguments; [] when
//	                               none) and canary_triggered (bool)
//
// agent (map(string, dyn)), the caller's verified identity: verified,
// method, id, issuer, issuer_name, subject, tenant and claims (see
// identity.go), user (map(string, dyn)), the verified user the agent acts
// for, with the same fields plus present (see user_permissions.go), and
// context.user_absent (bool: no verified user came with the call),
//
// and three the engine derives from action and args to find SQL and shell
// wherever it was sent (see codeargs.go): code_tool (bool), code_args
// (list(string)) and code_args_size (int).
//
// Expressions are compiled when the policy loads, and a policy with an
// expression that does not compile, does not return a bool, or is longer than
// maxWhenLength is rejected.
//
// An expression that fails at evaluation time never loosens a decision. That
// covers a missing key (args.amount when the call sent no amount), a type
// mismatch, and going over the cost limit:
//
//	deny, human_review   the rule applies, as if the condition were true
//	allow                the rule does not apply, as if it were false
//	compute              the request is denied: neither redirecting on input
//	                     the engine could not read nor running the original
//	                     action is safe
//
// Use has(args.amount) to treat a missing argument as false on purpose.

const (
	// maxWhenLength caps the source length of one condition.
	maxWhenLength = 2048
	// whenCostLimit caps the work one evaluation may do, in CEL cost units.
	// A comparison or field access costs about 1; string and list operations
	// cost in proportion to their size. 10,000 is far above any sensible
	// rule and keeps a hostile or runaway expression from stalling a request.
	whenCostLimit = 10_000
)

// whenEnv declares the variables a condition can use.
func whenEnv() (*cel.Env, error) {
	return cel.NewEnv(
		cel.Variable("action", cel.StringType),
		cel.Variable("actor", cel.StringType),
		cel.Variable("args", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("context", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("code_tool", cel.BoolType),
		cel.Variable("code_args", cel.ListType(cel.StringType)),
		cel.Variable("code_args_size", cel.IntType),
		cel.Variable("agent", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("user", cel.MapType(cel.StringType, cel.DynType)),
	)
}

// whenCondition is a compiled `when:` expression.
type whenCondition struct {
	src     string
	program cel.Program
}

// compileWhen compiles a rule's condition, or returns nil for an empty one.
func compileWhen(env *cel.Env, src string) (*whenCondition, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return nil, nil
	}
	if len(src) > maxWhenLength {
		return nil, fmt.Errorf("when is %d characters; the limit is %d", len(src), maxWhenLength)
	}
	ast, iss := env.Compile(src)
	if iss != nil && iss.Err() != nil {
		return nil, fmt.Errorf("when does not compile: %w", iss.Err())
	}
	// A condition typed dyn (args.flag, say) is checked at evaluation time.
	if out := ast.OutputType(); !out.IsExactType(types.BoolType) && !out.IsExactType(types.DynType) {
		return nil, fmt.Errorf("when must return a bool, not %s", out)
	}
	prg, err := env.Program(ast, cel.CostLimit(whenCostLimit), cel.InterruptCheckFrequency(100))
	if err != nil {
		return nil, fmt.Errorf("when: %w", err)
	}
	return &whenCondition{src: src, program: prg}, nil
}

// whenInput is what a condition is evaluated against.
type whenInput struct {
	action       string
	actor        string
	args         map[string]interface{}
	context      map[string]interface{}
	codeTool     bool
	codeArgs     []string
	codeArgsSize int64
	agent        map[string]interface{}
	user         map[string]interface{}
}

// agentWhenInput builds the condition input once per request; the rule loop
// reuses it, since gathering code_args walks every argument.
func agentWhenInput(req AgentAuthRequest) whenInput {
	codeTool := isCodeTool(req.Action)
	code, size := codeArgs(codeTool, req.Args, req.Resource)
	return whenInput{
		action:       req.Action,
		actor:        req.Actor,
		args:         req.Args,
		codeTool:     codeTool,
		codeArgs:     code,
		codeArgsSize: size,
		agent:        req.agentPolicyMap(),
		user:         req.userPolicyMap(),
		context: map[string]interface{}{
			"tenant_id":  req.TenantID,
			"acting_for": req.ActingFor,
			"scope":      req.Scope,
			"confidence": req.Confidence,
			"resource":   stringMap(req.Resource),
			// Lets a rule require a provider signal for risky actions, e.g.
			// when: '!context.provider_signal_present' → human_review (#253).
			"provider_signal_present": req.ProviderSignalPresent,
			// Tells a lower-assurance consistency signal apart from
			// log-probs, e.g. when: 'context.confidence_source ==
			// "consistency"' → human_review (#378).
			"confidence_source": req.confidenceSource(),
			// The prompt-injection screen's 0–1 score, e.g. when:
			// 'context.injection_score > 0.2' → human_review (#217).
			"injection_score": req.InjectionScore,
			// Where the argument values came from, as the MCP proxy saw
			// it, e.g. when: '"secret" in context.value_labels' →
			// human_review (#219).
			"value_labels":     codeArgsOrEmpty(req.ValueLabels),
			"canary_triggered": req.CanaryTriggered,
			// No verified user came with the call: the agent runs in the
			// background (#231), e.g. when: 'context.user_absent' →
			// human_review.
			"user_absent": !req.User.Verified,
		},
	}
}

func humanWhenInput(req AuthRequest) whenInput {
	return whenInput{
		action:   req.Action,
		actor:    req.UserID,
		codeArgs: []string{},
		agent:    Identity{}.policyMap(),
		context: map[string]interface{}{
			"tenant_id":               req.TenantID,
			"resource":                stringMap(req.Resource),
			"provider_signal_present": false,
			"confidence_source":       "none",
			"injection_score":         0.0,
			"value_labels":            []string{},
			"canary_triggered":        false,
		},
	}
}

func stringMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// celArgs prepares call arguments for CEL. CEL reads a json.Number as an int
// when it fits int64 and otherwise as a double, which would round an integer
// between 2^63 and 2^64; those become uint64 here, which CEL compares exactly
// with other numbers. Beyond 2^64 CEL has no exact type and a double is used.
func celArgs(args map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(args))
	for k, v := range args {
		out[k] = celNumber(v)
	}
	return out
}

func celNumber(v interface{}) interface{} {
	switch t := v.(type) {
	case json.Number:
		if _, err := t.Int64(); err == nil {
			return t
		}
		if u, err := strconv.ParseUint(t.String(), 10, 64); err == nil {
			return u
		}
	case map[string]interface{}:
		return celArgs(t)
	case []interface{}:
		out := make([]interface{}, len(t))
		for i, e := range t {
			out[i] = celNumber(e)
		}
		return out
	}
	return v
}

// eval reports whether the condition holds. err is non-nil when it could not
// be evaluated: a missing key, a type error, the cost limit, or a non-bool
// result.
func (w *whenCondition) eval(ctx context.Context, in whenInput) (bool, error) {
	args := celArgs(in.args)
	out, _, err := w.program.ContextEval(ctx, map[string]interface{}{
		"action":         in.action,
		"actor":          in.actor,
		"args":           args,
		"context":        in.context,
		"code_tool":      in.codeTool,
		"code_args":      codeArgsOrEmpty(in.codeArgs),
		"code_args_size": in.codeArgsSize,
		"agent":          celArgs(agentOrEmpty(in.agent)),
		"user":           celArgs(userOrEmpty(in.user)),
	})
	if err != nil {
		return false, err
	}
	b, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("when returned %s, not a bool", out.Type())
	}
	return b, nil
}

func userOrEmpty(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return AgentAuthRequest{}.userPolicyMap()
	}
	return m
}

func agentOrEmpty(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return Identity{}.policyMap()
	}
	return m
}

func codeArgsOrEmpty(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// whenOutcome says what a rule's condition means for that rule.
type whenOutcome int

const (
	whenSkip    whenOutcome = iota // the rule does not apply
	whenApply                      // the rule applies
	whenDenyErr                    // a compute rule's condition failed: deny
)

// checkWhen applies the error rules in the package comment: an evaluation
// error makes deny and review rules apply, allow rules not apply, and compute
// rules deny.
func checkWhen(ctx context.Context, rule PatternRule, in whenInput) (whenOutcome, error) {
	if rule.when == nil {
		return whenApply, nil
	}
	ok, err := rule.when.eval(ctx, in)
	if err == nil {
		if ok {
			return whenApply, nil
		}
		return whenSkip, nil
	}
	switch rule.Decision {
	case "allow":
		return whenSkip, err
	case "compute":
		return whenDenyErr, err
	default: // deny, human_review
		return whenApply, err
	}
}

// compileRuleConditions compiles every rule's `when:` in place.
func compileRuleConditions(p *Policy) error {
	needed := false
	for _, r := range p.Rules {
		if strings.TrimSpace(r.When) != "" {
			needed = true
			break
		}
	}
	if !needed {
		return nil
	}
	env, err := whenEnv()
	if err != nil {
		return fmt.Errorf("when: build CEL environment: %w", err)
	}
	for i := range p.Rules {
		w, err := compileWhen(env, p.Rules[i].When)
		if err != nil {
			return fmt.Errorf("rules[%d] (%q): %w", i, p.Rules[i].ID, err)
		}
		p.Rules[i].when = w
	}
	return nil
}
