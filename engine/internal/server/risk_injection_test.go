package server

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

// #217: the prompt-injection screen's score is one more multiplier on the
// risk score, 1 + weight × score.

func TestRiskModel_InjectionFactor(t *testing.T) {
	m := newRiskModel(DefaultRiskConfig())
	assert.Equal(t, 1.0, m.injectionFactor(0))
	assert.Equal(t, 1.0, m.injectionFactor(-0.2))
	assert.Equal(t, 1.0, m.injectionFactor(math.NaN()))
	assert.InDelta(t, 1.3, m.injectionFactor(0.3), 1e-12)
	assert.InDelta(t, 2.0, m.injectionFactor(1.7), 1e-12, "the score is clamped to 1")

	cfg := DefaultRiskConfig()
	cfg.InjectionWeight = 0
	assert.Equal(t, 1.0, newRiskModel(cfg).injectionFactor(0.8), "weight 0 turns it off")
	cfg.InjectionWeight = 2
	assert.InDelta(t, 1.6, newRiskModel(cfg).injectionFactor(0.3), 1e-12)
}

// A zero score leaves every decision exactly as evaluateCriticality makes it.
func TestRiskModel_ZeroInjectionScoreChangesNothing(t *testing.T) {
	m := newRiskModel(DefaultRiskConfig())
	for _, crit := range []float64{criticalityLow, criticalityDefault, criticalityMedium, criticalityHigh} {
		for conf := 0.0; conf <= 1.0; conf += 0.05 {
			want := m.evaluateCriticality(crit, "keyword", conf, 1, 1)
			got := m.evaluateWithInjection(crit, "keyword", conf, 1, 1, 0)
			assert.Equal(t, want.Outcome, got.Outcome)
			assert.Equal(t, want.Score, got.Score)
			assert.Equal(t, want.Reason, got.Reason)
			assert.Equal(t, 1.0, got.InjectionFactor)
		}
	}
}

// A score below the screen's review band raises the risk score, and with it
// the outcome.
func TestRiskModel_InjectionScoreRaisesOutcome(t *testing.T) {
	m := newRiskModel(DefaultRiskConfig())
	// Medium criticality, confidence 0.8: 0.6 × 0.2 = 0.12, under the mid
	// band's allow threshold (0.15). × 1.4 = 0.168: read_only.
	plain := m.evaluateWithInjection(criticalityMedium, "keyword", 0.8, 1, 1, 0)
	assert.Equal(t, outcomeAllow, plain.Outcome)
	raised := m.evaluateWithInjection(criticalityMedium, "keyword", 0.8, 1, 1, 0.4)
	assert.Equal(t, outcomeReadOnly, raised.Outcome)
	assert.InDelta(t, plain.Score*1.4, raised.Score, 1e-12)
	assert.Equal(t, 0.4, raised.InjectionScore)
	assert.InDelta(t, 1.4, raised.InjectionFactor, 1e-12)
	assert.Contains(t, raised.Reason, "possible prompt injection (score 0.40) raised the risk")
	assert.Contains(t, raised.Reason, "injection_factor=1.40")
	assert.Equal(t, 1.0, raised.AnomalyFactor, "anomaly_factor still reports the anomaly term alone")
	assert.True(t, raised.InjectionRaised)
	assert.False(t, plain.InjectionRaised)

	// A score that raises the risk score but not the outcome is not counted
	// as raising it.
	same := m.evaluateWithInjection(criticalityMedium, "keyword", 0.8, 1, 1, 0.1)
	assert.Equal(t, outcomeAllow, same.Outcome)
	assert.False(t, same.InjectionRaised)
}

// The injection factor never turns a call the rest of the formula would not
// deny into a denial: the screen denies on its own when it is sure.
func TestRiskModel_InjectionScoreNeverDeniesAlone(t *testing.T) {
	m := newRiskModel(DefaultRiskConfig())
	// Medium criticality, confidence 0.2: 0.6 × 0.8 = 0.48, review (mid
	// band review threshold 0.55). × 1.8 = 0.864 would deny.
	plain := m.evaluateWithInjection(criticalityMedium, "keyword", 0.2, 1, 1, 0)
	assert.Equal(t, outcomeReview, plain.Outcome)
	got := m.evaluateWithInjection(criticalityMedium, "keyword", 0.2, 1, 1, 0.8)
	assert.Equal(t, outcomeReview, got.Outcome)
	assert.Greater(t, got.Score, m.cfg.MidBand.Review)
	assert.Contains(t, got.Reason, "held for review, not denied")
	assert.False(t, got.InjectionRaised, "review either way")

	// A call the formula already denies stays denied.
	denied := m.evaluateWithInjection(criticalityMedium, "keyword", 0, 1, 1, 0.8)
	assert.Equal(t, outcomeDeny, denied.Outcome)
	assert.NotContains(t, denied.Reason, "held for review")

	// Across the whole grid: never deny where the zero-score decision
	// doesn't, and never less restrictive than it.
	for _, crit := range []float64{criticalityLow, criticalityDefault, criticalityMedium, criticalityHigh} {
		for conf := 0.0; conf <= 1.0; conf += 0.05 {
			for _, inj := range []float64{0.1, 0.3, 0.49, 0.7, 1} {
				base := m.evaluateWithInjection(crit, "keyword", conf, 1, 1, 0)
				got := m.evaluateWithInjection(crit, "keyword", conf, 1, 1, inj)
				assert.GreaterOrEqual(t, got.Outcome.severity(), base.Outcome.severity(), "crit %v conf %v inj %v", crit, conf, inj)
				if base.Outcome != outcomeDeny {
					assert.NotEqual(t, outcomeDeny, got.Outcome, "crit %v conf %v inj %v", crit, conf, inj)
				}
			}
		}
	}
}

func TestNewRiskConfigFromEnv_InjectionWeight(t *testing.T) {
	clearRiskEnv(t)
	cfg, err := NewRiskConfigFromEnv()
	assert.NoError(t, err)
	assert.Equal(t, 1.0, cfg.InjectionWeight)

	t.Setenv("RISK_INJECTION_WEIGHT", "0")
	cfg, _ = NewRiskConfigFromEnv()
	assert.Equal(t, 0.0, cfg.InjectionWeight)

	t.Setenv("RISK_INJECTION_WEIGHT", "2.5")
	cfg, _ = NewRiskConfigFromEnv()
	assert.Equal(t, 2.5, cfg.InjectionWeight)

	for _, bad := range []string{"-1", "9", "NaN", "heavy"} {
		t.Setenv("RISK_INJECTION_WEIGHT", bad)
		cfg, _ = NewRiskConfigFromEnv()
		assert.Equal(t, 1.0, cfg.InjectionWeight, "%q falls back to the default", bad)
	}
}
