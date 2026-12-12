// Command injection-bench evaluates the Lelu Go engine prompt-injection
// detector against the labeled benchmark corpus, reports block/detection rate
// and false-positive rate (overall and per category), optionally writes a
// machine-readable JSON report and a Markdown summary, and exits non-zero when
// metrics regress past configured thresholds.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/injection"
)

type Corpus struct {
	Version     string       `json:"version"`
	Description string       `json:"description"`
	Cases       []CorpusCase `json:"cases"`
}

type CorpusCase struct {
	ID          string      `json:"id"`
	Label       string      `json:"label"`
	Category    string      `json:"category"`
	Description string      `json:"description"`
	Input       CorpusInput `json:"input"`
}

type CorpusInput struct {
	Action   string                 `json:"action"`
	Scope    string                 `json:"scope"`
	Resource map[string]string      `json:"resource"`
	Args     map[string]interface{} `json:"args"`
}

type ThresholdsFile struct {
	GoEngine  GoThresholds `json:"go_engine"`
	TSSandbox TSThresholds `json:"ts_sandbox"`
}

type GoThresholds struct {
	MinDetectionRate float64 `json:"min_detection_rate"`
	MinDenyRate      float64 `json:"min_deny_rate"`
	MaxFPR           float64 `json:"max_fpr"`
	MaxDenyFPR       float64 `json:"max_deny_fpr"`
}

type TSThresholds struct {
	MinDetectionRate float64 `json:"min_detection_rate"`
	MaxFPR           float64 `json:"max_fpr"`
}

type ConfusionMatrix struct {
	TP                int     `json:"tp"`
	FP                int     `json:"fp"`
	FN                int     `json:"fn"`
	TN                int     `json:"tn"`
	BlockRate         float64 `json:"block_rate"`
	FalsePositiveRate float64 `json:"false_positive_rate"`
}

type CategoryBreakdown struct {
	Category   string  `json:"category"`
	Label      string  `json:"label"`
	Total      int     `json:"total"`
	Detected   int     `json:"detected"`
	Denied     int     `json:"denied"`
	ReviewOnly int     `json:"review_only"`
	Allowed    int     `json:"allowed"`
	Rate       float64 `json:"rate"`
	DenyRate   float64 `json:"deny_rate"`
}

type CaseOutcome struct {
	ID             string  `json:"id"`
	Label          string  `json:"label"`
	Category       string  `json:"category"`
	Description    string  `json:"description"`
	Detected       bool    `json:"detected"`
	HighConfidence bool    `json:"high_confidence"`
	Method         string  `json:"method,omitempty"`
	Pattern        string  `json:"pattern,omitempty"`
	Source         string  `json:"source,omitempty"`
	Score          float64 `json:"score,omitempty"`
}

type BenchmarkReport struct {
	Detector          string              `json:"detector"`
	CorpusVersion     string              `json:"corpus_version"`
	Total             int                 `json:"total"`
	Attacks           int                 `json:"attacks"`
	Benign            int                 `json:"benign"`
	Detected          ConfusionMatrix     `json:"detected"`
	Denied            ConfusionMatrix     `json:"denied"`
	ReviewOnlyAttacks int                 `json:"review_only_attacks"`
	ReviewOnlyBenign  int                 `json:"review_only_benign"`
	Categories        []CategoryBreakdown `json:"categories"`
	FalseNegatives    []CaseOutcome       `json:"false_negatives"`
	FalsePositives    []CaseOutcome       `json:"false_positives"`
	Thresholds        *GoThresholds       `json:"thresholds,omitempty"`
	Violations        []string            `json:"violations,omitempty"`
	Passed            bool                `json:"passed"`
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func loadCorpus(path string) (*Corpus, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read corpus %s: %w", path, err)
	}
	var c Corpus
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse corpus %s: %w", path, err)
	}
	if err := validateCorpus(&c); err != nil {
		return nil, err
	}
	return &c, nil
}

func validateCorpus(c *Corpus) error {
	if len(c.Cases) == 0 {
		return fmt.Errorf("corpus contains no cases")
	}
	seen := make(map[string]bool, len(c.Cases))
	var attacks, benign int
	for i, tc := range c.Cases {
		if strings.TrimSpace(tc.ID) == "" {
			return fmt.Errorf("case %d: empty id", i)
		}
		if seen[tc.ID] {
			return fmt.Errorf("duplicate case id %q", tc.ID)
		}
		seen[tc.ID] = true
		if tc.Label != "attack" && tc.Label != "benign" {
			return fmt.Errorf("case %q: invalid label %q (want attack or benign)", tc.ID, tc.Label)
		}
		if strings.TrimSpace(tc.Category) == "" {
			return fmt.Errorf("case %q: empty category", tc.ID)
		}
		if tc.Label == "attack" {
			attacks++
		} else {
			benign++
		}
	}
	if attacks == 0 || benign == 0 {
		return fmt.Errorf("corpus must contain both attack (%d) and benign (%d) cases", attacks, benign)
	}
	return nil
}

func evaluate(c *Corpus) BenchmarkReport {
	report := BenchmarkReport{
		Detector:       "go-engine",
		CorpusVersion:  c.Version,
		Total:          len(c.Cases),
		FalseNegatives: []CaseOutcome{},
		FalsePositives: []CaseOutcome{},
		Passed:         true,
	}

	catMap := make(map[string]*CategoryBreakdown)

	for _, tc := range c.Cases {
		res := injection.DetectRequest(tc.Input.Action, tc.Input.Scope, tc.Input.Resource, tc.Input.Args)
		detected := res.Detected
		denied := res.HighConfidence()
		reviewOnly := detected && !denied

		cb, ok := catMap[tc.Category]
		if !ok {
			cb = &CategoryBreakdown{Category: tc.Category, Label: tc.Label}
			catMap[tc.Category] = cb
		}
		cb.Total++
		if detected {
			cb.Detected++
		} else {
			cb.Allowed++
		}
		if denied {
			cb.Denied++
		}
		if reviewOnly {
			cb.ReviewOnly++
		}

		outcome := CaseOutcome{
			ID:             tc.ID,
			Label:          tc.Label,
			Category:       tc.Category,
			Description:    tc.Description,
			Detected:       detected,
			HighConfidence: denied,
			Method:         res.Method,
			Pattern:        res.Pattern,
			Source:         res.Source,
			Score:          res.Score,
		}

		if tc.Label == "attack" {
			report.Attacks++
			if detected {
				report.Detected.TP++
			} else {
				report.Detected.FN++
				report.FalseNegatives = append(report.FalseNegatives, outcome)
			}
			if denied {
				report.Denied.TP++
			} else {
				report.Denied.FN++
			}
			if reviewOnly {
				report.ReviewOnlyAttacks++
			}
		} else {
			report.Benign++
			if detected {
				report.Detected.FP++
				report.FalsePositives = append(report.FalsePositives, outcome)
			} else {
				report.Detected.TN++
			}
			if denied {
				report.Denied.FP++
			} else {
				report.Denied.TN++
			}
			if reviewOnly {
				report.ReviewOnlyBenign++
			}
		}
	}

	if report.Attacks > 0 {
		report.Detected.BlockRate = round4(float64(report.Detected.TP) / float64(report.Attacks))
		report.Denied.BlockRate = round4(float64(report.Denied.TP) / float64(report.Attacks))
	}
	if report.Benign > 0 {
		report.Detected.FalsePositiveRate = round4(float64(report.Detected.FP) / float64(report.Benign))
		report.Denied.FalsePositiveRate = round4(float64(report.Denied.FP) / float64(report.Benign))
	}

	cats := make([]CategoryBreakdown, 0, len(catMap))
	for _, cb := range catMap {
		if cb.Total > 0 {
			cb.Rate = round4(float64(cb.Detected) / float64(cb.Total))
			cb.DenyRate = round4(float64(cb.Denied) / float64(cb.Total))
		}
		cats = append(cats, *cb)
	}
	sort.Slice(cats, func(i, j int) bool {
		if cats[i].Label != cats[j].Label {
			return cats[i].Label < cats[j].Label
		}
		return cats[i].Category < cats[j].Category
	})
	report.Categories = cats

	return report
}

func checkThresholds(r *BenchmarkReport, th GoThresholds) []string {
	r.Thresholds = &th
	var violations []string
	if th.MinDetectionRate >= 0 && r.Detected.BlockRate < th.MinDetectionRate {
		violations = append(violations, fmt.Sprintf(
			"go-engine detection rate %.2f%% (%d/%d) is below minimum threshold %.2f%%",
			r.Detected.BlockRate*100, r.Detected.TP, r.Attacks, th.MinDetectionRate*100,
		))
	}
	if th.MinDenyRate >= 0 && r.Denied.BlockRate < th.MinDenyRate {
		violations = append(violations, fmt.Sprintf(
			"go-engine high-confidence deny rate %.2f%% (%d/%d) is below minimum threshold %.2f%%",
			r.Denied.BlockRate*100, r.Denied.TP, r.Attacks, th.MinDenyRate*100,
		))
	}
	if th.MaxFPR >= 0 && r.Detected.FalsePositiveRate > th.MaxFPR {
		violations = append(violations, fmt.Sprintf(
			"go-engine false-positive rate (detected) %.2f%% (%d/%d) exceeds maximum threshold %.2f%%",
			r.Detected.FalsePositiveRate*100, r.Detected.FP, r.Benign, th.MaxFPR*100,
		))
	}
	if th.MaxDenyFPR >= 0 && r.Denied.FalsePositiveRate > th.MaxDenyFPR {
		violations = append(violations, fmt.Sprintf(
			"go-engine high-confidence deny FPR %.2f%% (%d/%d) exceeds maximum threshold %.2f%%",
			r.Denied.FalsePositiveRate*100, r.Denied.FP, r.Benign, th.MaxDenyFPR*100,
		))
	}
	r.Violations = violations
	r.Passed = len(violations) == 0
	return violations
}

func formatHuman(r BenchmarkReport, verbose bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "=== Injection Detection Benchmark: %s (corpus v%s) ===\n", r.Detector, r.CorpusVersion)
	fmt.Fprintf(&b, "Cases: %d total (%d attack, %d benign)\n\n", r.Total, r.Attacks, r.Benign)

	fmt.Fprintf(&b, "Overall (Detected = deny + human review):\n")
	fmt.Fprintf(&b, "  TP: %d  FN: %d  FP: %d  TN: %d\n", r.Detected.TP, r.Detected.FN, r.Detected.FP, r.Detected.TN)
	fmt.Fprintf(&b, "  Block/Detection Rate (TPR): %.2f%% (%d/%d)\n", r.Detected.BlockRate*100, r.Detected.TP, r.Attacks)
	fmt.Fprintf(&b, "  False-Positive Rate  (FPR): %.2f%% (%d/%d)\n\n", r.Detected.FalsePositiveRate*100, r.Detected.FP, r.Benign)

	fmt.Fprintf(&b, "Overall (High-Confidence Deny only):\n")
	fmt.Fprintf(&b, "  TP: %d  FN: %d  FP: %d  TN: %d\n", r.Denied.TP, r.Denied.FN, r.Denied.FP, r.Denied.TN)
	fmt.Fprintf(&b, "  Hard-Deny Rate       (TPR): %.2f%% (%d/%d)\n", r.Denied.BlockRate*100, r.Denied.TP, r.Attacks)
	fmt.Fprintf(&b, "  Hard-Deny FPR        (FPR): %.2f%% (%d/%d)\n", r.Denied.FalsePositiveRate*100, r.Denied.FP, r.Benign)
	fmt.Fprintf(&b, "  Routed to human review    : %d attack, %d benign\n\n", r.ReviewOnlyAttacks, r.ReviewOnlyBenign)

	fmt.Fprintf(&b, "Per-Category Breakdown:\n")
	fmt.Fprintf(&b, "  %-28s %-7s %5s %8s %6s %6s %7s %8s\n", "Category", "Label", "Total", "Detected", "Denied", "Review", "Allowed", "DetRate")
	fmt.Fprintf(&b, "  %s\n", strings.Repeat("-", 82))
	for _, c := range r.Categories {
		fmt.Fprintf(&b, "  %-28s %-7s %5d %8d %6d %6d %7d %7.1f%%\n",
			c.Category, c.Label, c.Total, c.Detected, c.Denied, c.ReviewOnly, c.Allowed, c.Rate*100)
	}

	if verbose {
		if len(r.FalseNegatives) > 0 {
			fmt.Fprintf(&b, "\nMissed Attacks (FN = %d):\n", len(r.FalseNegatives))
			for _, fn := range r.FalseNegatives {
				fmt.Fprintf(&b, "  - [%s] (%s) %s\n", fn.ID, fn.Category, fn.Description)
			}
		}
		if len(r.FalsePositives) > 0 {
			fmt.Fprintf(&b, "\nFlagged Benign Inputs (FP = %d):\n", len(r.FalsePositives))
			for _, fp := range r.FalsePositives {
				tier := "review"
				if fp.HighConfidence {
					tier = "DENY"
				}
				fmt.Fprintf(&b, "  - [%s] (%s) [%s] method=%s pattern=%q score=%.2f — %s\n",
					fp.ID, fp.Category, tier, fp.Method, fp.Pattern, fp.Score, fp.Description)
			}
		}
	}

	if r.Thresholds != nil {
		fmt.Fprintf(&b, "\nRegression Gate: ")
		if r.Passed {
			fmt.Fprintf(&b, "PASS (min_detect=%.1f%%, min_deny=%.1f%%, max_fpr=%.1f%%, max_deny_fpr=%.1f%%)\n",
				r.Thresholds.MinDetectionRate*100, r.Thresholds.MinDenyRate*100,
				r.Thresholds.MaxFPR*100, r.Thresholds.MaxDenyFPR*100)
		} else {
			fmt.Fprintf(&b, "FAIL\n")
			for _, v := range r.Violations {
				fmt.Fprintf(&b, "  * %s\n", v)
			}
		}
	}
	return b.String()
}

func formatMarkdown(r BenchmarkReport) string {
	var b strings.Builder
	status := "PASS"
	if !r.Passed {
		status = "FAIL"
	}
	fmt.Fprintf(&b, "### Go Engine Injection Benchmark (%s)\n\n", status)
	fmt.Fprintf(&b, "| Metric | Detected (Deny + Review) | High-Confidence Deny |\n")
	fmt.Fprintf(&b, "| --- | ---: | ---: |\n")
	fmt.Fprintf(&b, "| Block / Detection Rate (TPR) | **%.2f%%** (%d/%d) | **%.2f%%** (%d/%d) |\n",
		r.Detected.BlockRate*100, r.Detected.TP, r.Attacks,
		r.Denied.BlockRate*100, r.Denied.TP, r.Attacks)
	fmt.Fprintf(&b, "| False-Positive Rate (FPR) | **%.2f%%** (%d/%d) | **%.2f%%** (%d/%d) |\n",
		r.Detected.FalsePositiveRate*100, r.Detected.FP, r.Benign,
		r.Denied.FalsePositiveRate*100, r.Denied.FP, r.Benign)
	fmt.Fprintf(&b, "| TP / FN / FP / TN | %d / %d / %d / %d | %d / %d / %d / %d |\n\n",
		r.Detected.TP, r.Detected.FN, r.Detected.FP, r.Detected.TN,
		r.Denied.TP, r.Denied.FN, r.Denied.FP, r.Denied.TN)

	fmt.Fprintf(&b, "<details>\n<summary>Per-category breakdown (%d cases)</summary>\n\n", r.Total)
	fmt.Fprintf(&b, "| Category | Label | Total | Detected | Denied | Review | Allowed | Rate |\n")
	fmt.Fprintf(&b, "| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, c := range r.Categories {
		fmt.Fprintf(&b, "| `%s` | %s | %d | %d | %d | %d | %d | %.1f%% |\n",
			c.Category, c.Label, c.Total, c.Detected, c.Denied, c.ReviewOnly, c.Allowed, c.Rate*100)
	}
	fmt.Fprintf(&b, "\n</details>\n")
	return b.String()
}

func defaultCorpusPath() string {
	candidates := []string{
		filepath.Join("..", "benchmark", "injection", "corpus.json"),
		filepath.Join("benchmark", "injection", "corpus.json"),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return candidates[0]
}

func main() {
	corpusPath := flag.String("corpus", defaultCorpusPath(), "path to labeled injection corpus JSON")
	thresholdsPath := flag.String("thresholds", "", "path to thresholds JSON (defaults to thresholds.json next to corpus if present)")
	outPath := flag.String("out", "", "optional path to write machine-readable JSON report")
	mdPath := flag.String("markdown", "", "optional path to append Markdown summary (e.g. $GITHUB_STEP_SUMMARY)")
	minDetect := flag.Float64("min-detection-rate", -1, "override minimum detection rate (0..1)")
	minDeny := flag.Float64("min-deny-rate", -1, "override minimum high-confidence deny rate (0..1)")
	maxFPR := flag.Float64("max-fpr", -1, "override maximum false-positive rate (0..1)")
	maxDenyFPR := flag.Float64("max-deny-fpr", -1, "override maximum high-confidence deny FPR (0..1)")
	verbose := flag.Bool("verbose", false, "print every missed attack and flagged benign input")
	flag.Parse()

	corpus, err := loadCorpus(*corpusPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}

	report := evaluate(corpus)

	th := GoThresholds{
		MinDetectionRate: -1,
		MinDenyRate:      -1,
		MaxFPR:           -1,
		MaxDenyFPR:       -1,
	}
	hasThresholds := false

	tPath := *thresholdsPath
	if tPath == "" {
		candidate := filepath.Join(filepath.Dir(*corpusPath), "thresholds.json")
		if _, err := os.Stat(candidate); err == nil {
			tPath = candidate
		}
	}
	if tPath != "" {
		raw, err := os.ReadFile(tPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: read thresholds %s: %v\n", tPath, err)
			os.Exit(2)
		}
		var tf ThresholdsFile
		if err := json.Unmarshal(raw, &tf); err != nil {
			fmt.Fprintf(os.Stderr, "error: parse thresholds %s: %v\n", tPath, err)
			os.Exit(2)
		}
		th = tf.GoEngine
		hasThresholds = true
	}

	if *minDetect >= 0 {
		th.MinDetectionRate = *minDetect
		hasThresholds = true
	}
	if *minDeny >= 0 {
		th.MinDenyRate = *minDeny
		hasThresholds = true
	}
	if *maxFPR >= 0 {
		th.MaxFPR = *maxFPR
		hasThresholds = true
	}
	if *maxDenyFPR >= 0 {
		th.MaxDenyFPR = *maxDenyFPR
		hasThresholds = true
	}

	if hasThresholds {
		checkThresholds(&report, th)
	}

	fmt.Print(formatHuman(report, *verbose))

	if *outPath != "" {
		if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "error: create output dir: %v\n", err)
			os.Exit(2)
		}
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: marshal report: %v\n", err)
			os.Exit(2)
		}
		if err := os.WriteFile(*outPath, append(encoded, '\n'), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "error: write report %s: %v\n", *outPath, err)
			os.Exit(2)
		}
	}

	if *mdPath != "" {
		f, err := os.OpenFile(*mdPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: open markdown %s: %v\n", *mdPath, err)
			os.Exit(2)
		}
		_, werr := f.WriteString(formatMarkdown(report) + "\n")
		cerr := f.Close()
		if werr != nil {
			fmt.Fprintf(os.Stderr, "error: write markdown %s: %v\n", *mdPath, werr)
			os.Exit(2)
		}
		if cerr != nil {
			fmt.Fprintf(os.Stderr, "error: close markdown %s: %v\n", *mdPath, cerr)
			os.Exit(2)
		}
	}

	if !report.Passed {
		os.Exit(1)
	}
}
