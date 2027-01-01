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
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/simulate"
)

// Exit codes for `lelu-cli policy test`.
const (
	policyTestOK     = 0 // every case passed
	policyTestFailed = 1 // at least one case failed or could not be evaluated
	policyTestUsage  = 2 // bad arguments, unreadable policy or cases file
)

const policyTestUsageText = `Usage:
  lelu-cli policy test --policy <policy.yaml|.rego|.cedar> --cases <cases.yaml> [options]

Runs table-driven test cases against a policy and fails if any decision
differs from the expected one. Use it in CI on every policy change.
` + "`lelu-cli policy replay --json`" + ` lists real decisions to copy into cases.

Options:
  --policy path        policy to test: YAML, Rego (.rego file or a directory)
                       or Cedar (.cedar file)
  --cases path         test cases, YAML or JSON (see below)
  --rego-query query   Rego query for Rego policies (default "data.lelu.authz")
  --json               print the results as JSON

Cases file:
  cases:
    - name: small refunds go through
      actor: billing_bot             # agent name (kind: agent, the default)
      action: refund_payment
      args: {amount: 20}             # optional, for when:, Rego input.args
                                     # and Cedar context.args
      confidence: 0.95               # optional, default 1.0
      provider_signal_present: true  # optional, default false
      confidence_source: logprobs    # optional: logprobs | consistency | self_reported
      injection_score: 0.3           # optional, 0-1: what policies read as
                                     # injection_score (the screen does not run)
      value_labels: [secret]         # optional: secret | untrusted
      canary_triggered: true         # optional, default false
      expect: allow                  # allow | review | deny | compute | read_only
    - name: big refunds need a human
      actor: billing_bot
      action: refund_payment
      args: {amount: 5000}
      expect: review
      reason_contains: needs approval  # optional substring of the reason

  Other optional fields: kind (agent | human), user_id (human cases),
  tenant_id, resource (map of strings), acting_for, scope.

The test runs the confidence gate and the policy only, like policy replay. It
does not apply the injection screen, risk model, MCP tool pinning or session
taint, which the live engine also applies.

Exit status: 0 all cases passed, 1 a case failed, 2 usage or input error.
`

// policyTestFile is the cases file. Unknown keys are rejected so a typo such
// as "expected:" fails loudly instead of silently testing nothing.
type policyTestFile struct {
	Cases []policyTestCase `yaml:"cases" json:"cases"`
}

type policyTestCase struct {
	Name                  string                 `yaml:"name,omitempty" json:"name"`
	Kind                  string                 `yaml:"kind,omitempty" json:"kind"`
	TenantID              string                 `yaml:"tenant_id,omitempty" json:"tenant_id"`
	UserID                string                 `yaml:"user_id,omitempty" json:"user_id"`
	Actor                 string                 `yaml:"actor,omitempty" json:"actor"`
	Action                string                 `yaml:"action" json:"action"`
	Resource              map[string]string      `yaml:"resource,omitempty" json:"resource"`
	Args                  map[string]interface{} `yaml:"args,omitempty" json:"args"`
	ActingFor             string                 `yaml:"acting_for,omitempty" json:"acting_for"`
	Scope                 string                 `yaml:"scope,omitempty" json:"scope"`
	Confidence            *float64               `yaml:"confidence,omitempty" json:"confidence"`
	ProviderSignalPresent bool                   `yaml:"provider_signal_present,omitempty" json:"provider_signal_present"`
	ConfidenceSource      string                 `yaml:"confidence_source,omitempty" json:"confidence_source,omitempty"`
	InjectionScore        float64                `yaml:"injection_score,omitempty" json:"injection_score,omitempty"`
	ValueLabels           []string               `yaml:"value_labels,omitempty" json:"value_labels,omitempty"`
	CanaryTriggered       bool                   `yaml:"canary_triggered,omitempty" json:"canary_triggered,omitempty"`
	Expect                string                 `yaml:"expect" json:"expect"`
	ReasonContains        string                 `yaml:"reason_contains,omitempty" json:"reason_contains"`
}

// policyTestResult is one case's outcome, also the --json shape.
type policyTestResult struct {
	Name     string `json:"name"`
	Passed   bool   `json:"passed"`
	Expected string `json:"expected"`
	Got      string `json:"got,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Error    string `json:"error,omitempty"`
}

// expectOutcomes maps accepted spellings of an expected decision to the
// replay outcome names the simulator reports.
var expectOutcomes = map[string]string{
	"allow":        simulate.OutcomeAllow,
	"allowed":      simulate.OutcomeAllow,
	"deny":         simulate.OutcomeDeny,
	"denied":       simulate.OutcomeDeny,
	"review":       simulate.OutcomeReview,
	"human_review": simulate.OutcomeReview,
	"compute":      simulate.OutcomeCompute,
	"read_only":    simulate.OutcomeReadOnly,
}

func runPolicyTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("policy test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, policyTestUsageText) }
	policyPath := fs.String("policy", "", "")
	casesPath := fs.String("cases", "", "")
	regoQuery := fs.String("rego-query", "data.lelu.authz", "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return policyTestOK
		}
		return policyTestUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "policy test: unexpected argument %q\n\n%s", fs.Arg(0), policyTestUsageText)
		return policyTestUsage
	}
	if *policyPath == "" || *casesPath == "" {
		fmt.Fprintf(stderr, "policy test: --policy and --cases are required\n\n%s", policyTestUsageText)
		return policyTestUsage
	}

	eval, _, err := loadPolicyFile(*policyPath, *regoQuery)
	if err != nil {
		fmt.Fprintf(stderr, "policy test: --policy: %v\n", err)
		return policyTestUsage
	}
	cases, err := readPolicyTestCases(*casesPath)
	if err != nil {
		fmt.Fprintf(stderr, "policy test: --cases: %v\n", err)
		return policyTestUsage
	}

	sim := simulate.Evaluator{Gate: confidence.New()}
	results := make([]policyTestResult, 0, len(cases))
	failed := 0
	for _, c := range cases {
		r := runPolicyTestCase(context.Background(), &sim, eval, c)
		if !r.Passed {
			failed++
		}
		results = append(results, r)
	}

	if *asJSON {
		out := struct {
			Policy  string             `json:"policy"`
			Cases   string             `json:"cases"`
			Total   int                `json:"total"`
			Passed  int                `json:"passed"`
			Failed  int                `json:"failed"`
			Results []policyTestResult `json:"results"`
		}{*policyPath, *casesPath, len(results), len(results) - failed, failed, results}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			fmt.Fprintf(stderr, "policy test: write result: %v\n", err)
			return policyTestUsage
		}
	} else {
		for _, r := range results {
			switch {
			case r.Passed:
				fmt.Fprintf(stdout, "PASS  %s\n", r.Name)
			case r.Error != "":
				fmt.Fprintf(stdout, "FAIL  %s: %s\n", r.Name, r.Error)
			default:
				fmt.Fprintf(stdout, "FAIL  %s: expected %s, got %s (reason: %s)\n", r.Name, r.Expected, r.Got, r.Reason)
			}
		}
		fmt.Fprintf(stdout, "\n%d case(s): %d passed, %d failed\n", len(results), len(results)-failed, failed)
	}
	if failed > 0 {
		return policyTestFailed
	}
	return policyTestOK
}

// readPolicyTestCases parses and checks the cases file. Every problem with the
// file itself is reported before any case runs.
func readPolicyTestCases(path string) ([]policyTestCase, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data)) // YAML is a superset of JSON
	dec.KnownFields(true)
	var f policyTestFile
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s is empty", path)
		}
		return nil, err
	}
	if len(f.Cases) == 0 {
		return nil, fmt.Errorf("%s has no cases", path)
	}
	seen := map[string]bool{}
	for i := range f.Cases {
		c := &f.Cases[i]
		label := fmt.Sprintf("case %d", i+1)
		if c.Name != "" {
			label = fmt.Sprintf("case %d (%q)", i+1, c.Name)
		} else {
			c.Name = label
		}
		if seen[c.Name] {
			return nil, fmt.Errorf("%s: duplicate name", label)
		}
		seen[c.Name] = true
		if strings.TrimSpace(c.Action) == "" {
			return nil, fmt.Errorf("%s: action is required", label)
		}
		if _, ok := expectOutcomes[strings.ToLower(strings.TrimSpace(c.Expect))]; !ok {
			return nil, fmt.Errorf("%s: expect must be one of allow, review, deny, compute, read_only (got %q)", label, c.Expect)
		}
		kind := strings.ToLower(strings.TrimSpace(c.Kind))
		switch kind {
		case "", "agent":
			if strings.TrimSpace(c.Actor) == "" {
				return nil, fmt.Errorf("%s: actor is required for an agent case", label)
			}
		case "human":
			if strings.TrimSpace(c.UserID) == "" {
				return nil, fmt.Errorf("%s: user_id is required for a human case", label)
			}
		default:
			return nil, fmt.Errorf("%s: kind must be agent or human (got %q)", label, c.Kind)
		}
		if c.Confidence != nil && (*c.Confidence < 0 || *c.Confidence > 1) {
			return nil, fmt.Errorf("%s: confidence must be between 0 and 1", label)
		}
		if !(c.InjectionScore >= 0 && c.InjectionScore <= 1) {
			return nil, fmt.Errorf("%s: injection_score must be between 0 and 1", label)
		}
		for _, l := range c.ValueLabels {
			if l != "secret" && l != "untrusted" {
				return nil, fmt.Errorf("%s: value_labels may hold secret and untrusted (got %q)", label, l)
			}
		}
		args, err := asJSONArgs(c.Args)
		if err != nil {
			return nil, fmt.Errorf("%s: args: %w", label, err)
		}
		c.Args = args
	}
	return f.Cases, nil
}

func runPolicyTestCase(ctx context.Context, sim *simulate.Evaluator, eval *evaluator.Evaluator, c policyTestCase) policyTestResult {
	expected := expectOutcomes[strings.ToLower(strings.TrimSpace(c.Expect))]
	res := policyTestResult{Name: c.Name, Expected: expected}

	kind := strings.ToLower(strings.TrimSpace(c.Kind))
	if kind == "" {
		kind = "agent"
	}
	tr := simulate.Trace{
		ID:                    c.Name,
		Kind:                  kind,
		TenantID:              c.TenantID,
		UserID:                c.UserID,
		Actor:                 c.Actor,
		Action:                c.Action,
		Resource:              c.Resource,
		ActingFor:             c.ActingFor,
		Scope:                 c.Scope,
		Args:                  c.Args,
		ProviderSignalPresent: c.ProviderSignalPresent,
		ConfidenceSource:      c.ConfidenceSource,
		InjectionScore:        c.InjectionScore,
		ValueLabels:           c.ValueLabels,
		CanaryTriggered:       c.CanaryTriggered,
	}
	if kind == "agent" {
		conf := 1.0
		if c.Confidence != nil {
			conf = *c.Confidence
		}
		tr.Confidence = &conf
	}

	d, err := sim.Evaluate(ctx, eval, tr)
	if err != nil {
		res.Error = "evaluation error: " + err.Error()
		return res
	}
	res.Got = simulate.SimulatedOutcome(d)
	res.Reason = d.Reason
	res.Passed = res.Got == expected
	if res.Passed && c.ReasonContains != "" && !strings.Contains(d.Reason, c.ReasonContains) {
		res.Passed = false
		res.Error = fmt.Sprintf("decision was %s as expected, but the reason %q does not contain %q", res.Got, d.Reason, c.ReasonContains)
	}
	return res
}

// asJSONArgs gives args the types the engine sees for a JSON request body:
// YAML reads `amount: 20` as an int, the engine's JSON decoder as a float64,
// and a test should exercise the policy the way live traffic does.
func asJSONArgs(args map[string]interface{}) (map[string]interface{}, error) {
	if args == nil {
		return nil, nil
	}
	b, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	var out map[string]interface{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}
