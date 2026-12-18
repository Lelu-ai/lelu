package main

import (
	"fmt"
	"os"

	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

// loadStartupPolicies loads the YAML policy (if present) and optional Rego
// policy, or the Cedar policy when policyPath ends in .cedar. When both are configured, it logs a clear one-time warning naming
// the ignored YAML policy file because Rego replaces YAML evaluation rather
// than layering on top of it (issue #242).
func loadStartupPolicies(eval *evaluator.Evaluator, policyPath, regoPolicyPath, regoPolicyQuery string, logf func(string, ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}

	// A POLICY_PATH ending in .cedar selects Cedar (#376). Cedar replaces
	// YAML evaluation, like Rego, so the two cannot both be set.
	if policyPath != "" && evaluator.IsCedarPath(policyPath) {
		if regoPolicyPath != "" {
			return fmt.Errorf("POLICY_PATH=%s is a Cedar policy and REGO_POLICY_PATH=%s is set: choose one policy language", policyPath, regoPolicyPath)
		}
		if err := eval.LoadCedarPolicy(policyPath); err != nil {
			return fmt.Errorf("failed to load cedar policy from %s: %w", policyPath, err)
		}
		logf("cedar policy loaded from %s", policyPath)
		return nil
	}

	yamlLoaded := false
	if policyPath != "" {
		if _, err := os.Stat(policyPath); err == nil {
			if err := eval.LoadPolicy(policyPath); err != nil {
				return fmt.Errorf("failed to load policy from %s: %w", policyPath, err)
			}
			yamlLoaded = true
			logf("policy loaded from %s", policyPath)
			for _, warning := range eval.PolicyWarnings() {
				logf("policy warning: %s", warning)
			}
		} else {
			logf("no policy file at %s — starting with empty policy", policyPath)
		}
	}

	if regoPolicyPath != "" {
		if err := eval.LoadRegoPolicy(regoPolicyPath, regoPolicyQuery); err != nil {
			return fmt.Errorf("failed to load rego policy from %s: %w", regoPolicyPath, err)
		}
		logf("rego policy loaded from %s (query: %s)", regoPolicyPath, regoPolicyQuery)
		if yamlLoaded {
			logf("WARNING: REGO_POLICY_PATH=%s replaces the YAML policy at %s — YAML rules are ignored while Rego is enabled (Rego does not layer on top of YAML)", regoPolicyPath, policyPath)
		}
	}
	return nil
}
