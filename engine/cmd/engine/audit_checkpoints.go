package main

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/audit/siem"
)

// auditCheckpoints holds the checkpoint destinations (#252) the environment
// asks for, so main can hand them to the audit writer and close them after it.
type auditCheckpoints struct {
	settings audit.CheckpointSettings
	file     *audit.FileSink
	webhook  *siem.CheckpointWebhook
}

// setupAuditCheckpoints reads LELU_AUDIT_CHECKPOINT_* and opens the
// destinations. auditLogPath is the LELU_AUDIT_LOG_PATH file, if any: the
// checkpoint file must be a different file, since a checkpoint stored with
// the log it vouches for can be rewritten along with it.
func setupAuditCheckpoints(getenv func(string) string, auditLogPath string) (*auditCheckpoints, error) {
	s, err := audit.CheckpointSettingsFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	cp := &auditCheckpoints{settings: s}
	if s.Path != "" {
		path := s.Path
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		if auditLogPath != "" && audit.SameFile(path, auditLogPath) {
			return nil, fmt.Errorf("%s must not be the audit log file (%s)", audit.EnvCheckpointPath, audit.EnvLogPath)
		}
		if cp.file, err = audit.OpenFileSink(path); err != nil {
			return nil, fmt.Errorf("%s: %w", audit.EnvCheckpointPath, err)
		}
	}
	if cp.webhook, err = siem.CheckpointWebhookFromEnv(getenv); err != nil {
		cp.close()
		return nil, err
	}
	return cp, nil
}

// apply adds the destinations and triggers to the writer's config.
func (cp *auditCheckpoints) apply(cfg *audit.Config) {
	if cp.file != nil {
		cfg.CheckpointSinks = append(cfg.CheckpointSinks, audit.CheckpointLineSink{W: cp.file})
	}
	if cp.webhook != nil {
		cfg.CheckpointSinks = append(cfg.CheckpointSinks, cp.webhook)
	}
	cfg.CheckpointEvery = cp.settings.Every
	cfg.CheckpointInterval = cp.settings.Interval
}

// describe returns the startup log lines.
func (cp *auditCheckpoints) describe() []string {
	if !cp.settings.Enabled() {
		return []string{fmt.Sprintf("audit: checkpoints off — set %s or %s to publish signed checkpoints outside the engine, so a rewritten or truncated log can be detected", audit.EnvCheckpointPath, audit.EnvCheckpointURL)}
	}
	trigger := ""
	switch s := cp.settings; {
	case s.Every > 0 && s.Interval > 0:
		trigger = fmt.Sprintf("every %d events or %s", s.Every, s.Interval)
	case s.Every > 0:
		trigger = fmt.Sprintf("every %d events", s.Every)
	default:
		trigger = fmt.Sprintf("every %s", cp.settings.Interval)
	}
	var lines []string
	if cp.file != nil {
		lines = append(lines, fmt.Sprintf("audit: signed checkpoints %s to %s (%s)", trigger, cp.file.Path(), audit.EnvCheckpointPath))
		if !cp.file.Locked() {
			lines = append(lines, fmt.Sprintf("audit: WARNING %s is not locked (file locking is not supported on this platform)", cp.file.Path()))
		}
	}
	if cp.webhook != nil {
		lines = append(lines, fmt.Sprintf("audit: signed checkpoints %s to the webhook in %s", trigger, audit.EnvCheckpointURL))
	}
	return lines
}

// close releases the destinations. Call it after the audit writer's Close,
// which publishes a final checkpoint.
func (cp *auditCheckpoints) close() {
	if cp == nil {
		return
	}
	if cp.webhook != nil {
		cp.webhook.Close(10 * time.Second)
	}
	if cp.file != nil {
		_ = cp.file.Close()
	}
}
