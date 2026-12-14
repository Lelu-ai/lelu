package observability

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func newTestReputationDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`
		CREATE TABLE agent_review_reputation (
			agent_id TEXT PRIMARY KEY,
			reputation_score REAL NOT NULL DEFAULT 0.5,
			decision_count INTEGER NOT NULL DEFAULT 0,
			accuracy_rate REAL NOT NULL DEFAULT 0.0,
			calibration_score REAL NOT NULL DEFAULT 0.5,
			last_updated TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			confidence_sum REAL NOT NULL DEFAULT 0.0,
			correct_decisions INTEGER NOT NULL DEFAULT 0,
			high_conf_errors INTEGER NOT NULL DEFAULT 0,
			low_conf_correct INTEGER NOT NULL DEFAULT 0
		);
	`)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}
	return db
}

func TestConfidenceCalibration_TighteningOnlyAndGuards(t *testing.T) {
	db := newTestReputationDB(t)
	cfg := DefaultReputationConfig()
	cfg.MinBucketSamples = 5
	cfg.TierUpgradeCooldown = time.Hour
	rm := NewReputationManager(db, cfg)
	defer rm.Shutdown()

	ctx := context.Background()
	agent := "overconfident-bot"

	// Below MinBucketSamples (4 verdicts): calibration must not apply.
	for i := 0; i < 4; i++ {
		if err := rm.RecordDecision(ctx, agent, "autonomous", 0.95, false, "review:deny"); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	if cal, applied := rm.CalibrateConfidence(ctx, agent, 0.95, true); applied || cal != 0.95 {
		t.Fatalf("expected no calibration below MinBucketSamples, got cal=%v applied=%v", cal, applied)
	}

	// 5th verdict (2/5 approved = 0.40 observed in 0.9-1.0 bucket): tightens 0.95 -> 0.20 (1/5) or 0.40 (2/5).
	if err := rm.RecordDecision(ctx, agent, "autonomous", 0.95, true, "review:approve"); err != nil {
		t.Fatalf("record 5: %v", err)
	}
	// Unverified actor must never be calibrated.
	if cal, applied := rm.CalibrateConfidence(ctx, agent, 0.95, false); applied || cal != 0.95 {
		t.Fatalf("expected unverified actor not to be calibrated, got cal=%v applied=%v", cal, applied)
	}
	// Verified actor is tightened down to 0.20 (1/5).
	cal, applied := rm.CalibrateConfidence(ctx, agent, 0.95, true)
	if !applied || cal != 0.20 {
		t.Fatalf("expected tightening to 0.20, got cal=%v applied=%v", cal, applied)
	}

	// Under-confident bucket (0.7-0.8, 5/5 approved = 1.0): must NEVER map up.
	for i := 0; i < 5; i++ {
		if err := rm.RecordDecision(ctx, agent, "autonomous", 0.75, true, "review:approve"); err != nil {
			t.Fatalf("record underconf %d: %v", i, err)
		}
	}
	if calUp, appliedUp := rm.CalibrateConfidence(ctx, agent, 0.75, true); appliedUp || calUp != 0.75 {
		t.Fatalf("calibration must never map confidence up, got cal=%v applied=%v", calUp, appliedUp)
	}

	rep, err := rm.GetReputation(ctx, agent)
	if err != nil {
		t.Fatalf("GetReputation: %v", err)
	}
	if len(rep.CalibrationBuckets) != 2 || rep.CalibrationGap <= 0 {
		t.Fatalf("expected 2 calibration buckets and positive CalibrationGap, got buckets=%d gap=%v", len(rep.CalibrationBuckets), rep.CalibrationGap)
	}
}

func TestTrustTiers_RateLimitedClimbAndImmediateDemotion(t *testing.T) {
	db := newTestReputationDB(t)
	cfg := DefaultReputationConfig()
	cfg.TierUpgradeCooldown = time.Hour
	rm := NewReputationManager(db, cfg)
	defer rm.Shutdown()

	ctx := context.Background()
	agent := "climbing-bot"

	if got := rm.GetTrustTier(ctx, agent); got != TrustTierSupervised {
		t.Fatalf("expected initial tier supervised, got %q", got)
	}

	// 25 well-calibrated approvals in rapid succession: climbs supervised -> assisted,
	// but rate-limit cooldown prevents jumping straight to autonomous in the same hour.
	for i := 0; i < 25; i++ {
		if err := rm.RecordDecision(ctx, agent, "autonomous", 0.95, true, "review:approve"); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	if got := rm.GetTrustTier(ctx, agent); got != TrustTierAssisted {
		t.Fatalf("expected tier assisted (rate-limited from autonomous), got %q", got)
	}

	// Immediate demotion on injection hit or denied review.
	if err := rm.DemoteTrustTier(ctx, agent, "prompt_injection"); err != nil {
		t.Fatalf("demote: %v", err)
	}
	if got := rm.GetTrustTier(ctx, agent); got != TrustTierSupervised {
		t.Fatalf("expected immediate demotion to supervised, got %q", got)
	}

	// Demotion resets the promotion window & cooldown: a subsequent approval must NOT
	// immediately climb back to assisted.
	if err := rm.RecordDecision(ctx, agent, "autonomous", 0.95, true, "review:approve"); err != nil {
		t.Fatalf("post-demotion record: %v", err)
	}
	if got := rm.GetTrustTier(ctx, agent); got != TrustTierSupervised {
		t.Fatalf("expected demoted agent to stay supervised after 1 approval, got %q", got)
	}
}
