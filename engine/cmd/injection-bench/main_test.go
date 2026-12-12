package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCorpusAndThresholdsRegressionGate(t *testing.T) {
	corpusPath := filepath.Join("..", "..", "..", "benchmark", "injection", "corpus.json")
	thresholdsPath := filepath.Join("..", "..", "..", "benchmark", "injection", "thresholds.json")

	corpus, err := loadCorpus(corpusPath)
	if err != nil {
		t.Fatalf("loadCorpus: %v", err)
	}

	raw, err := os.ReadFile(thresholdsPath)
	if err != nil {
		t.Fatalf("read thresholds: %v", err)
	}
	var tf ThresholdsFile
	if err := json.Unmarshal(raw, &tf); err != nil {
		t.Fatalf("parse thresholds: %v", err)
	}

	report := evaluate(corpus)
	violations := checkThresholds(&report, tf.GoEngine)
	t.Logf("go-engine benchmark: detected=%d/%d (%.2f%%), denied=%d/%d (%.2f%%), fpr=%d/%d (%.2f%%), deny_fpr=%d/%d (%.2f%%)",
		report.Detected.TP, report.Attacks, report.Detected.BlockRate*100,
		report.Denied.TP, report.Attacks, report.Denied.BlockRate*100,
		report.Detected.FP, report.Benign, report.Detected.FalsePositiveRate*100,
		report.Denied.FP, report.Benign, report.Denied.FalsePositiveRate*100,
	)
	if len(violations) > 0 {
		for _, v := range violations {
			t.Errorf("regression threshold violated: %s", v)
		}
	}
}

func TestValidateCorpusRejectsInvalid(t *testing.T) {
	tests := []struct {
		name   string
		corpus Corpus
	}{
		{
			name:   "empty",
			corpus: Corpus{},
		},
		{
			name: "duplicate id",
			corpus: Corpus{Cases: []CorpusCase{
				{ID: "a", Label: "attack", Category: "c"},
				{ID: "a", Label: "benign", Category: "c"},
			}},
		},
		{
			name: "invalid label",
			corpus: Corpus{Cases: []CorpusCase{
				{ID: "a", Label: "unknown", Category: "c"},
			}},
		},
		{
			name: "only attacks",
			corpus: Corpus{Cases: []CorpusCase{
				{ID: "a", Label: "attack", Category: "c"},
			}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateCorpus(&tc.corpus); err == nil {
				t.Errorf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestCheckThresholdsDetectsRegressions(t *testing.T) {
	r := BenchmarkReport{
		Attacks:  10,
		Benign:   10,
		Detected: ConfusionMatrix{TP: 7, FN: 3, FP: 2, TN: 8, BlockRate: 0.70, FalsePositiveRate: 0.20},
		Denied:   ConfusionMatrix{TP: 5, FN: 5, FP: 1, TN: 9, BlockRate: 0.50, FalsePositiveRate: 0.10},
	}
	th := GoThresholds{
		MinDetectionRate: 0.80,
		MinDenyRate:      0.60,
		MaxFPR:           0.10,
		MaxDenyFPR:       0.0,
	}
	violations := checkThresholds(&r, th)
	if r.Passed {
		t.Fatalf("expected Passed=false, got true")
	}
	if len(violations) != 4 {
		t.Fatalf("expected 4 violations, got %d: %v", len(violations), violations)
	}
}
