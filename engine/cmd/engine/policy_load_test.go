package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

func TestLoadStartupPolicies_WarnsWhenRegoReplacesYAML(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "auth.yaml")
	regoPath := filepath.Join(dir, "authz.rego")

	if err := os.WriteFile(yamlPath, []byte("version: \"1.0\"\nroles:\n  bot:\n    allow: [read]\n"), 0o600); err != nil {
		t.Fatalf("write yaml: %v", err)
	}
	if err := os.WriteFile(regoPath, []byte("package lelu.authz\ndefault allow := false\n"), 0o600); err != nil {
		t.Fatalf("write rego: %v", err)
	}

	capture := func(pPath, rPath string) []string {
		t.Helper()
		eval := evaluator.New()
		var logs []string
		err := loadStartupPolicies(eval, pPath, rPath, "data.lelu.authz", func(format string, args ...any) {
			logs = append(logs, fmt.Sprintf(format, args...))
		})
		if err != nil {
			t.Fatalf("loadStartupPolicies: %v", err)
		}
		return logs
	}

	// 1. YAML-only: no replacement warning.
	for _, line := range capture(yamlPath, "") {
		if strings.Contains(line, "replaces the YAML policy") {
			t.Fatalf("unexpected warning in YAML-only mode: %s", line)
		}
	}

	// 2. Rego-only (missing YAML file): no replacement warning.
	for _, line := range capture(filepath.Join(dir, "missing.yaml"), regoPath) {
		if strings.Contains(line, "replaces the YAML policy") {
			t.Fatalf("unexpected warning in Rego-only mode: %s", line)
		}
	}

	// 3. Both YAML and Rego: warning emitted once naming the YAML path.
	logs := capture(yamlPath, regoPath)
	warnings := 0
	for _, line := range logs {
		if strings.Contains(line, "replaces the YAML policy") && strings.Contains(line, yamlPath) {
			warnings++
		}
	}
	if warnings != 1 {
		t.Fatalf("expected exactly 1 warning naming %s, got %d (logs: %v)", yamlPath, warnings, logs)
	}
}

func TestLoadStartupPolicies_CedarByExtension(t *testing.T) {
	dir := t.TempDir()
	cedarPath := filepath.Join(dir, "auth.cedar")
	if err := os.WriteFile(cedarPath, []byte(`permit (principal, action == Action::"read", resource);`), 0o600); err != nil {
		t.Fatal(err)
	}
	eval := evaluator.New()
	if err := loadStartupPolicies(eval, cedarPath, "", "data.lelu.authz", nil); err != nil {
		t.Fatalf("loadStartupPolicies: %v", err)
	}
	if eval.PolicyFormat() != "cedar" {
		t.Fatalf("format = %q", eval.PolicyFormat())
	}

	if err := loadStartupPolicies(evaluator.New(), cedarPath, filepath.Join(dir, "x.rego"), "data.lelu.authz", nil); err == nil {
		t.Fatal("Cedar and Rego together should be refused")
	}
	if err := loadStartupPolicies(evaluator.New(), filepath.Join(dir, "missing.cedar"), "", "data.lelu.authz", nil); err == nil {
		t.Fatal("a missing .cedar file should fail startup, not start with an empty policy")
	}
}
