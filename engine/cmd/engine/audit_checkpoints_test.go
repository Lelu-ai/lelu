package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

func TestSetupAuditCheckpoints(t *testing.T) {
	dir := t.TempDir()
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	cp, err := setupAuditCheckpoints(env(nil), "")
	if err != nil {
		t.Fatal(err)
	}
	if lines := cp.describe(); len(lines) != 1 || !strings.Contains(lines[0], "checkpoints off") {
		t.Fatalf("describe with nothing set: %v", lines)
	}

	logPath := filepath.Join(dir, "audit.jsonl")
	logFile, err := audit.OpenFileSink(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	if _, err := setupAuditCheckpoints(env(map[string]string{audit.EnvCheckpointPath: logPath}), logPath); err == nil {
		t.Fatal("accepted the audit log itself as the checkpoint file")
	}

	cpPath := filepath.Join(dir, "checkpoints.jsonl")
	cp, err = setupAuditCheckpoints(env(map[string]string{audit.EnvCheckpointPath: cpPath, audit.EnvCheckpointEvery: "50"}), logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer cp.close()
	var cfg audit.Config
	cp.apply(&cfg)
	if len(cfg.CheckpointSinks) != 1 || cfg.CheckpointEvery != 50 || cfg.CheckpointInterval != audit.DefaultCheckpointInterval {
		t.Fatalf("config: %+v", cfg)
	}
	if lines := cp.describe(); !strings.Contains(lines[0], "every 50 events or 1m0s to "+cpPath) {
		t.Fatalf("describe: %v", lines)
	}
}
