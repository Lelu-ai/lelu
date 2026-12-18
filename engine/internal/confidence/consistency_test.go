package confidence_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/confidence"
)

func f64(v float64) *float64 { return &v }

func TestExtract_SelfConsistency(t *testing.T) {
	score, src, err := confidence.Extract(&confidence.Signal{
		Provider:    confidence.ProviderAnthropic,
		Consistency: &confidence.Consistency{Samples: 5, Agreeing: 4},
	}, 3)
	require.NoError(t, err)
	assert.Equal(t, confidence.SourceConsistency, src)
	assert.InDelta(t, 0.8, score, 1e-9)

	// The provider may be left out.
	score, src, err = confidence.Extract(&confidence.Signal{
		Consistency: &confidence.Consistency{Method: "self_consistency", Samples: 3, Agreeing: 3},
	}, 3)
	require.NoError(t, err)
	assert.Equal(t, confidence.SourceConsistency, src)
	assert.Equal(t, 1.0, score)
}

func TestExtract_Verifier(t *testing.T) {
	score, src, err := confidence.Extract(&confidence.Signal{
		Provider:    confidence.ProviderBedrock,
		Consistency: &confidence.Consistency{Method: "verifier", Score: f64(0.85)},
	}, 3)
	require.NoError(t, err)
	assert.Equal(t, confidence.SourceConsistency, src)
	assert.Equal(t, 0.85, score)
}

func TestExtract_LogProbsSource(t *testing.T) {
	_, src, err := confidence.Extract(&confidence.Signal{
		Provider:      confidence.ProviderOpenAI,
		TokenLogProbs: []float64{-0.01},
	}, 3)
	require.NoError(t, err)
	assert.Equal(t, confidence.SourceLogProbs, src)
}

func TestExtract_ConsistencyRejects(t *testing.T) {
	cases := map[string]*confidence.Signal{
		"too few samples":       {Consistency: &confidence.Consistency{Samples: 2, Agreeing: 2}},
		"no samples":            {Consistency: &confidence.Consistency{}},
		"agreeing over samples": {Consistency: &confidence.Consistency{Samples: 5, Agreeing: 6}},
		"negative agreeing":     {Consistency: &confidence.Consistency{Samples: 5, Agreeing: -1}},
		"too many samples":      {Consistency: &confidence.Consistency{Samples: 1001, Agreeing: 1001}},
		"score on self":         {Consistency: &confidence.Consistency{Samples: 5, Agreeing: 5, Score: f64(1)}},
		"verifier no score":     {Consistency: &confidence.Consistency{Method: "verifier"}},
		"verifier out of range": {Consistency: &confidence.Consistency{Method: "verifier", Score: f64(1.2)}},
		"verifier with samples": {Consistency: &confidence.Consistency{Method: "verifier", Score: f64(0.9), Samples: 5}},
		"unknown method":        {Consistency: &confidence.Consistency{Method: "vibes", Samples: 5, Agreeing: 5}},
		"unknown provider":      {Provider: "custom", Consistency: &confidence.Consistency{Samples: 5, Agreeing: 5}},
		// Mixing would let a caller dress a consistency score up as log-probs.
		"mixed with logprobs": {Provider: confidence.ProviderOpenAI, TokenLogProbs: []float64{-0.01}, Consistency: &confidence.Consistency{Samples: 5, Agreeing: 5}},
	}
	for name, sig := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := confidence.Extract(sig, 3)
			assert.Error(t, err)
		})
	}
}

func TestExtract_MinSamplesIsConfigurable(t *testing.T) {
	sig := &confidence.Signal{Consistency: &confidence.Consistency{Samples: 5, Agreeing: 5}}
	_, _, err := confidence.Extract(sig, 7)
	assert.Error(t, err)
	_, _, err = confidence.Extract(sig, 5)
	assert.NoError(t, err)
}

func TestConsistencyConfig_Defaults(t *testing.T) {
	c, err := confidence.ConsistencyConfig{}.WithDefaults()
	require.NoError(t, err)
	assert.Equal(t, confidence.ConsistencyConfig{FullPermissionAbove: 0.95, HumanReviewAbove: 0.80, HardDenyBelow: 0.60, MinSamples: 3}, c)
}

func TestConsistencyConfig_NeverBelowLogProbThresholds(t *testing.T) {
	c, err := confidence.ConsistencyConfig{FullPermissionAbove: 0.5, HumanReviewAbove: 0.4, HardDenyBelow: 0.1}.WithDefaults()
	require.NoError(t, err)
	assert.Equal(t, confidence.ThresholdFull, c.FullPermissionAbove)
	assert.Equal(t, confidence.ThresholdHuman, c.HumanReviewAbove)
	assert.Equal(t, confidence.ThresholdHardDeny, c.HardDenyBelow)
}

func TestConsistencyConfig_RejectsBadThresholds(t *testing.T) {
	_, err := confidence.ConsistencyConfig{FullPermissionAbove: 1.5}.WithDefaults()
	assert.Error(t, err)
	_, err = confidence.ConsistencyConfig{FullPermissionAbove: 0.92, HumanReviewAbove: 0.97}.WithDefaults()
	assert.Error(t, err)
}

func TestGate_EvaluateSource_ConsistencyHasItsOwnThresholds(t *testing.T) {
	g := confidence.New()
	ctx := context.Background()
	cfg := confidence.ConsistencyConfig{}

	// 0.92 runs on its own as log-probs but needs a human as consistency.
	dec, err := g.EvaluateSource(ctx, 0.92, confidence.SourceLogProbs, cfg)
	require.NoError(t, err)
	assert.Equal(t, confidence.LevelFullPermission, dec.Level)

	dec, err = g.EvaluateSource(ctx, 0.92, confidence.SourceConsistency, cfg)
	require.NoError(t, err)
	assert.Equal(t, confidence.LevelRequiresHuman, dec.Level)
	assert.Contains(t, dec.Reason, "lower-assurance consistency signal")

	for _, tc := range []struct {
		agreeing int
		want     confidence.Level
	}{
		{5, confidence.LevelFullPermission},
		{4, confidence.LevelRequiresHuman},
		{3, confidence.LevelReadOnly},
		{2, confidence.LevelHardDeny},
	} {
		score := float64(tc.agreeing) / 5
		dec, err := g.EvaluateSource(ctx, score, confidence.SourceConsistency, cfg)
		require.NoError(t, err)
		assert.Equal(t, tc.want, dec.Level, "%d/5", tc.agreeing)
	}

	// Configured thresholds apply.
	dec, err = g.EvaluateSource(ctx, 0.96, confidence.SourceConsistency, confidence.ConsistencyConfig{FullPermissionAbove: 0.99})
	require.NoError(t, err)
	assert.Equal(t, confidence.LevelRequiresHuman, dec.Level)
}
