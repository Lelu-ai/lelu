package server

import (
	"container/list"
	"crypto/sha256"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

type decisionOutcome int

const (
	outcomeAllow decisionOutcome = iota
	outcomeReadOnly
	outcomeReview
	outcomeDeny
)

func (o decisionOutcome) severity() int {
	switch o {
	case outcomeDeny:
		return 4
	case outcomeReview:
		return 3
	case outcomeReadOnly:
		return 2
	case outcomeAllow:
		return 1
	default:
		return 1
	}
}

// String renders the outcome the way the API and RISK_HIGH_CRITICALITY_FLOOR
// spell it, so a decision reason and a startup warning read the same words an
// operator configures.
func (o decisionOutcome) String() string {
	switch o {
	case outcomeAllow:
		return "allow"
	case outcomeReadOnly:
		return "read_only"
	case outcomeReview:
		return "review"
	case outcomeDeny:
		return "deny"
	default:
		return fmt.Sprintf("decisionOutcome(%d)", int(o))
	}
}

func moreRestrictive(a, b decisionOutcome) decisionOutcome {
	if a.severity() >= b.severity() {
		return a
	}
	return b
}

type riskDecision struct {
	Outcome     decisionOutcome
	Reason      string
	Score       float64
	Criticality float64
	// CriticalitySource says where Criticality came from: "policy" (a
	// criticality rule), "annotation" (the MCP tool's destructiveHint),
	// "keyword" (the built-in name lists) or "default" (#251).
	CriticalitySource string
	Reliability       float64
	AnomalyFactor     float64
	// InjectionScore is the prompt-injection screen's 0–1 score, and
	// InjectionFactor the multiplier it put on the risk score (#217).
	InjectionScore  float64
	InjectionFactor float64
	// InjectionRaised is true when the injection factor made the outcome
	// more restrictive than it would have been without it. Such a review is
	// about the request's content, so, like an injection review, it is not
	// covered by a standing grant and doesn't count toward reputation.
	InjectionRaised bool
}

// riskBandThresholds are score ceilings in ascending restrictiveness order:
// Allow <= ReadOnly <= Review. ReadOnly is the softer outcome (the agent
// keeps running, scope reduced) and Review is the harder one (the agent
// stops for a human) — see decisionOutcome.severity(). Loading and
// normalization must preserve that order or the switch in evaluate() and
// severity() disagree about which of ReadOnly/Review is more restrictive.
// See https://github.com/Lelu-ai/lelu/pull/45.
type riskBandThresholds struct {
	Allow    float64
	ReadOnly float64
	Review   float64
}

type RiskConfig struct {
	LowBand  riskBandThresholds
	MidBand  riskBandThresholds
	HighBand riskBandThresholds

	HighCriticalityMin float64
	MidCriticalityMin  float64

	// HighCriticalityFloor is the least restrictive outcome an action at or
	// above HighCriticalityMin can receive, applied in evaluate() after the
	// HighBand thresholds have produced an outcome (the floor from
	// https://github.com/Lelu-ai/lelu/issues/44). The floor is selected by
	// the same predicate that selects HighBand, so whatever it removes makes
	// the matching HighBand threshold unable to change any verdict:
	//
	//	outcomeReview   (default) HighBand.Allow and HighBand.ReadOnly are inert
	//	outcomeReadOnly           HighBand.Allow is inert
	//	outcomeAllow    ("off")   no floor — all three HighBand thresholds act
	//
	// InertThresholdWarnings names the thresholds an operator has tuned away
	// from their defaults while the floor keeps them inert, so the server can
	// say so at startup instead of silently ignoring them. See
	// https://github.com/Lelu-ai/lelu/issues/54.
	HighCriticalityFloor decisionOutcome

	// UnverifiedActorReliability is the reliability every request without a
	// verified workload identity receives. An unverified actor is a
	// self-asserted name, so it neither reads nor writes per-actor
	// reputation: renaming used to reset a bad score, and a stable name
	// could build up or lose trust it had not proven. 1.0 keeps the
	// existing new-actor behaviour; stricter deployments can set 0.5.
	// See https://github.com/Lelu-ai/lelu/issues/18.
	UnverifiedActorReliability float64

	// InjectionWeight scales how much the prompt-injection screen's score
	// raises the risk score: the score is multiplied by 1 + weight × score,
	// so at the default 1.0 a score of 0.3 raises it by 30%. 0 turns it off.
	// The screen's own bands still deny and review on their own; this keeps
	// the score below the review band from being thrown away. It can raise
	// the risk outcome to review at most, never to deny. See
	// https://github.com/Lelu-ai/lelu/issues/217.
	InjectionWeight float64
}

func DefaultRiskConfig() RiskConfig {
	return RiskConfig{
		LowBand:  riskBandThresholds{Allow: 0.30, ReadOnly: 0.55, Review: 0.75},
		MidBand:  riskBandThresholds{Allow: 0.15, ReadOnly: 0.35, Review: 0.55},
		HighBand: riskBandThresholds{Allow: 0.08, ReadOnly: 0.22, Review: 0.40},

		HighCriticalityMin: 0.80,
		MidCriticalityMin:  0.50,

		HighCriticalityFloor: outcomeReview,

		UnverifiedActorReliability: 1.0,

		InjectionWeight: 1.0,
	}
}

// highCriticalityFloorNames are the RISK_HIGH_CRITICALITY_FLOOR spellings and
// the floor each selects. "off" maps to outcomeAllow: flooring to the least
// restrictive outcome cannot change anything, which is exactly "no floor".
// deny is deliberately not offered — a floor at deny would refuse every
// high-criticality action outright, which is a policy, not a threshold.
var highCriticalityFloorNames = map[string]decisionOutcome{
	"review":    outcomeReview,
	"read_only": outcomeReadOnly,
	"readonly":  outcomeReadOnly,
	"off":       outcomeAllow,
}

// InertThresholdWarnings returns one line per HighBand threshold that has been
// moved away from its default while HighCriticalityFloor makes it unable to
// change any verdict. It is empty for the shipped defaults, so a deployment
// that has not touched the high band sees nothing; a deployment that tuned
// RISK_ALLOW_THRESHOLD_HIGH under the default floor — the situation in
// https://github.com/Lelu-ai/lelu/issues/54 — is told, at startup, that the
// value it set does nothing and which floor setting would make it act.
func (c RiskConfig) InertThresholdWarnings() []string {
	def := DefaultRiskConfig().HighBand
	var out []string
	inert := func(key string, got, want float64, outcome decisionOutcome, remedy string) {
		if got == want {
			return
		}
		out = append(out, fmt.Sprintf(
			"%s=%.4f is inert: RISK_HIGH_CRITICALITY_FLOOR=%s means no high-criticality action can resolve to %s, so this threshold cannot change any verdict — set RISK_HIGH_CRITICALITY_FLOOR=%s to make it effective",
			key, got, c.HighCriticalityFloor, outcome, remedy,
		))
	}
	if c.HighCriticalityFloor.severity() > outcomeAllow.severity() {
		inert("RISK_ALLOW_THRESHOLD_HIGH", c.HighBand.Allow, def.Allow, outcomeAllow, "off")
	}
	if c.HighCriticalityFloor.severity() > outcomeReadOnly.severity() {
		inert("RISK_READONLY_THRESHOLD_HIGH", c.HighBand.ReadOnly, def.ReadOnly, outcomeReadOnly, "read_only or off")
	}
	return out
}

// NewRiskConfigFromEnv loads risk thresholds from the environment. It
// returns an error rather than silently reordering a misconfigured band —
// see loadBandFromEnv. A silent clamp would let a deployment carrying
// pre-PR#45 RISK_REVIEW_THRESHOLD_*/RISK_READONLY_THRESHOLD_* overrides
// start up with review collapsed into read_only for that band instead of
// failing loudly, since the meaning of those two variables swapped, not
// just their recommended values. See
// https://github.com/Lelu-ai/lelu/pull/45.
func NewRiskConfigFromEnv() (RiskConfig, error) {
	cfg := DefaultRiskConfig()

	var err error
	if cfg.LowBand, err = loadBandFromEnv("LOW", cfg.LowBand); err != nil {
		return RiskConfig{}, err
	}
	if cfg.MidBand, err = loadBandFromEnv("MID", cfg.MidBand); err != nil {
		return RiskConfig{}, err
	}
	if cfg.HighBand, err = loadBandFromEnv("HIGH", cfg.HighBand); err != nil {
		return RiskConfig{}, err
	}

	cfg.HighCriticalityMin = getEnvFloatInRange("RISK_CRITICALITY_HIGH_MIN", cfg.HighCriticalityMin, 0, 1)
	cfg.MidCriticalityMin = getEnvFloatInRange("RISK_CRITICALITY_MID_MIN", cfg.MidCriticalityMin, 0, 1)
	cfg.UnverifiedActorReliability = getEnvFloatInRange("RISK_UNVERIFIED_ACTOR_RELIABILITY", cfg.UnverifiedActorReliability, 0, 1)
	cfg.InjectionWeight = getEnvFloatInRange("RISK_INJECTION_WEIGHT", cfg.InjectionWeight, 0, maxInjectionWeight)

	// An unknown floor is an error, not a fallback: a typo here would
	// silently keep the default floor and leave the operator believing the
	// high band behaves as they configured it — the exact silence #54 is about.
	if cfg.HighCriticalityFloor, err = loadFloorFromEnv("RISK_HIGH_CRITICALITY_FLOOR", cfg.HighCriticalityFloor); err != nil {
		return RiskConfig{}, err
	}

	// Same collapse shape as loadBandFromEnv, one level up: evaluate() picks
	// the mid band via `else if criticality >= MidCriticalityMin`, which is
	// only reachable when MidCriticalityMin < HighCriticalityMin. Clamping
	// MidCriticalityMin down to HighCriticalityMin on a >= violation used to
	// silently make that equal, deleting the mid band rather than shifting
	// it — every action that should have used MidBand thresholds fell
	// through to LowBand, the loosest of the three, with no error. See
	// https://github.com/Lelu-ai/lelu/pull/45.
	if cfg.MidCriticalityMin >= cfg.HighCriticalityMin {
		return RiskConfig{}, fmt.Errorf(
			"risk criticality boundaries misconfigured: no criticality value can resolve to the mid band, it is unreachable — RISK_CRITICALITY_MID_MIN (%.4f) must be strictly less than RISK_CRITICALITY_HIGH_MIN (%.4f)",
			cfg.MidCriticalityMin, cfg.HighCriticalityMin,
		)
	}

	return cfg, nil
}

// loadBandFromEnv requires each adjacent threshold to be separated by more
// than riskScoreEpsilon, not merely strictly ordered. evaluate() applies
// riskScoreEpsilon to each score boundary, so a positive-but-too-small gap
// can still be completely consumed by the preceding outcome and make the
// next outcome unreachable.
//
// In other words, valid bands must satisfy:
//
//	Allow + riskScoreEpsilon < ReadOnly
//	ReadOnly + riskScoreEpsilon < Review
//
// See https://github.com/Lelu-ai/lelu/issues/49.
func loadBandFromEnv(prefix string, fallback riskBandThresholds) (riskBandThresholds, error) {
	b := riskBandThresholds{
		Allow:    getEnvFloatInRange("RISK_ALLOW_THRESHOLD_"+prefix, fallback.Allow, 0, 1),
		ReadOnly: getEnvFloatInRange("RISK_READONLY_THRESHOLD_"+prefix, fallback.ReadOnly, 0, 1),
		Review:   getEnvFloatInRange("RISK_REVIEW_THRESHOLD_"+prefix, fallback.Review, 0, 1),
	}

	if b.ReadOnly <= b.Allow+riskScoreEpsilon {
		return riskBandThresholds{}, fmt.Errorf(
			"risk band %s misconfigured: no risk score can resolve to read_only in this band — RISK_READONLY_THRESHOLD_%s (%.10f) must exceed RISK_ALLOW_THRESHOLD_%s (%.10f) by more than riskScoreEpsilon (%g)",
			prefix, prefix, b.ReadOnly, prefix, b.Allow, riskScoreEpsilon,
		)
	}

	if b.Review <= b.ReadOnly+riskScoreEpsilon {
		return riskBandThresholds{}, fmt.Errorf(
			"risk band %s misconfigured: no risk score in this band can resolve to review, human review is unreachable — RISK_REVIEW_THRESHOLD_%s (%.10f) must exceed RISK_READONLY_THRESHOLD_%s (%.10f) by more than riskScoreEpsilon (%g). "+
				"If these were set before PR #45, note RISK_REVIEW_THRESHOLD_%s and RISK_READONLY_THRESHOLD_%s swapped meaning, they didn't just get new recommended values",
			prefix, prefix, b.Review, prefix, b.ReadOnly, riskScoreEpsilon, prefix, prefix,
		)
	}

	return b, nil
}

// loadFloorFromEnv reads a floor name (see highCriticalityFloorNames). Unset
// or blank keeps the fallback; anything else that is not a known name is an
// error, for the reason given at the call site.
func loadFloorFromEnv(key string, fallback decisionOutcome) (decisionOutcome, error) {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback, nil
	}
	if f, known := highCriticalityFloorNames[strings.ToLower(strings.TrimSpace(v))]; known {
		return f, nil
	}
	return 0, fmt.Errorf(
		"%s misconfigured: %q is not a floor — use review (default: high-criticality actions are never auto-allowed or read-only), read_only, or off (no floor, every HIGH band threshold is effective)",
		key, v,
	)
}

func getEnvFloatInRange(key string, fallback float64, minVal float64, maxVal float64) float64 {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	// NaN fails every comparison, so it would pass the range check below and
	// then poison the risk score (an empty 200 once JSON encoding fails).
	if math.IsNaN(f) || f < minVal || f > maxVal {
		return fallback
	}
	return f
}

type riskModel struct {
	cfg RiskConfig
}

func newRiskModel(cfg RiskConfig) *riskModel {
	return &riskModel{cfg: cfg}
}

// riskScoreEpsilon absorbs float64 representation error at exact band
// boundaries — e.g. 0.5*(1-0.70) computes to 0.15000000000000002, a hair
// above the literal 0.15 threshold, which would review at confidence 0.70
// and allow at 0.71 for no reason anyone configured. See
// https://github.com/Lelu-ai/lelu/issues/44.
const riskScoreEpsilon = 1e-9

func (m *riskModel) evaluate(action string, confidenceScore float64, reliability float64, anomalyFactor float64) riskDecision {
	c, src := keywordCriticality(action)
	return m.evaluateCriticality(c, src, confidenceScore, reliability, anomalyFactor)
}

// maxInjectionWeight bounds RISK_INJECTION_WEIGHT.
const maxInjectionWeight = 4.0

// injectionFactor is the risk multiplier for a prompt-injection score:
// 1 + weight × score, with the score clamped to 0–1.
func (m *riskModel) injectionFactor(score float64) float64 {
	if math.IsNaN(score) || score <= 0 || m.cfg.InjectionWeight <= 0 {
		return 1
	}
	return 1 + m.cfg.InjectionWeight*math.Min(score, 1)
}

// evaluateCriticality is evaluate with the action's criticality already
// resolved (see Handler.criticalityFor).
func (m *riskModel) evaluateCriticality(criticality float64, source string, confidenceScore float64, reliability float64, anomalyFactor float64) riskDecision {
	return m.evaluateWithInjection(criticality, source, confidenceScore, reliability, anomalyFactor, 0)
}

// evaluateWithInjection is evaluateCriticality with the prompt-injection
// screen's 0–1 score folded in as one more multiplier (#217). The factor can
// raise the outcome to review at most: a call the rest of the formula would
// not deny is never denied because of the screen's score, since the screen
// denies on its own when it is sure (LELU_INJECTION_DENY_SCORE).
func (m *riskModel) evaluateWithInjection(criticality float64, source string, confidenceScore float64, reliability float64, anomalyFactor float64, injectionScore float64) riskDecision {
	injFactor := m.injectionFactor(injectionScore)
	d := m.evaluateScored(criticality, source, confidenceScore, reliability, anomalyFactor, injFactor)
	if injFactor > 1 && d.Outcome != outcomeAllow {
		without := m.evaluateScored(criticality, source, confidenceScore, reliability, anomalyFactor, 1)
		if d.Outcome == outcomeDeny && without.Outcome != outcomeDeny {
			d.Outcome = outcomeReview
			d.Reason += " — held for review, not denied: a prompt-injection score alone never denies"
		}
		if d.Outcome.severity() > without.Outcome.severity() {
			d.InjectionRaised = true
			d.Reason = fmt.Sprintf("possible prompt injection (score %.2f) raised the risk: ", injectionScore) + d.Reason
		}
	}
	d.InjectionScore = injectionScore
	d.InjectionFactor = injFactor
	return d
}

func (m *riskModel) evaluateScored(criticality float64, source string, confidenceScore float64, reliability float64, anomalyFactor float64, injFactor float64) riskDecision {
	riskScore := riskScore(criticality, confidenceScore, reliability, anomalyFactor*injFactor)

	allowThreshold := m.cfg.LowBand.Allow
	readOnlyThreshold := m.cfg.LowBand.ReadOnly
	reviewThreshold := m.cfg.LowBand.Review

	if criticality >= m.cfg.HighCriticalityMin {
		allowThreshold = m.cfg.HighBand.Allow
		readOnlyThreshold = m.cfg.HighBand.ReadOnly
		reviewThreshold = m.cfg.HighBand.Review
	} else if criticality >= m.cfg.MidCriticalityMin {
		allowThreshold = m.cfg.MidBand.Allow
		readOnlyThreshold = m.cfg.MidBand.ReadOnly
		reviewThreshold = m.cfg.MidBand.Review
	}

	// Ascending restrictiveness order must match decisionOutcome.severity()
	// (allow < readOnly < review < deny), not the reverse — see the
	// riskBandThresholds doc comment. See https://github.com/Lelu-ai/lelu/pull/45.
	var outcome decisionOutcome
	switch {
	case riskScore <= allowThreshold+riskScoreEpsilon:
		outcome = outcomeAllow
	case riskScore <= readOnlyThreshold+riskScoreEpsilon:
		outcome = outcomeReadOnly
	case riskScore <= reviewThreshold+riskScoreEpsilon:
		outcome = outcomeReview
	default:
		outcome = outcomeDeny
	}

	reason := fmt.Sprintf("risk score %.3f (criticality=%.2f from %s, confidence=%.2f, reliability=%.2f, anomaly_factor=%.2f", riskScore, criticality, source, confidenceScore, reliability, anomalyFactor)
	if injFactor > 1 {
		reason += fmt.Sprintf(", injection_factor=%.2f", injFactor)
	}
	reason += ")"

	// Criticality floor: the risk score is criticality * (1-confidence) * ...,
	// so a high enough confidence always drives the score toward zero
	// regardless of criticality — the band-threshold ratio (0.30/0.08=3.75)
	// nearly cancels the criticality ratio (0.90/0.25=3.6) besides, so the
	// score alone stops reflecting what the action actually does well before
	// confidence reaches 1.0. For the highest-criticality tier, never let the
	// outcome go below the configured floor (review by default) no matter how
	// confident the model claims to be. See https://github.com/Lelu-ai/lelu/issues/44.
	//
	// The floor is selected by the same predicate as HighBand, so every
	// HighBand threshold below the floor is unreachable by construction — an
	// operator who tunes one is warned at startup (InertThresholdWarnings) and
	// can lower the floor with RISK_HIGH_CRITICALITY_FLOOR. A floor at allow
	// is no floor at all and is skipped. See https://github.com/Lelu-ai/lelu/issues/54.
	if criticality >= m.cfg.HighCriticalityMin && m.cfg.HighCriticalityFloor.severity() > outcomeAllow.severity() {
		floored := moreRestrictive(outcome, m.cfg.HighCriticalityFloor)
		if floored != outcome {
			outcome = floored
			reason += fmt.Sprintf(" — floored to %s: criticality at or above the high-criticality threshold is never resolved below RISK_HIGH_CRITICALITY_FLOOR, regardless of confidence", floored)
		}
	}

	// Lead with the one thing a reviewer needs when the MCP server's own
	// annotation caused the hold; the scores stay for debugging (#453).
	if source == criticalitySourceAnnotation && outcome == outcomeReview {
		reason = "The MCP server marks this tool as destructive, so it needs approval. " + reason
	}

	return riskDecision{
		Outcome:           outcome,
		Reason:            reason,
		Score:             riskScore,
		Criticality:       criticality,
		CriticalitySource: source,
		Reliability:       reliability,
		AnomalyFactor:     anomalyFactor,
	}
}

// criticalitySourceAnnotation is the CriticalitySource of a level raised by
// the MCP tool's destructiveHint.
const criticalitySourceAnnotation = "annotation"

const (
	criticalityHigh    = 0.90
	criticalityMedium  = 0.60
	criticalityLow     = 0.25
	criticalityDefault = 0.50
)

// actionCriticalityTiers enumerates every criticality value actionCriticality
// can return, in ascending order, each paired with one representative action
// that resolves to it. TestRiskModel_CriticalityMonotone iterates this slice
// directly instead of a hand-maintained copy, so a tier added here is
// automatically covered by the monotonicity property — the 0.60 mediumRisk
// tier previously escaped that test simply because nobody remembered to add
// it to a second, separate list. See https://github.com/Lelu-ai/lelu/pull/45.
var actionCriticalityTiers = []struct {
	Action      string
	Criticality float64
}{
	{"read_public_doc", criticalityLow},
	{"restart_service", criticalityDefault},
	{"update_record", criticalityMedium},
	{"delete_record", criticalityHigh},
}

// actionKeywordToken reports whether any of keywords appears as a whole
// token in action, splitting on any non-alphanumeric rune. Whole-token
// matching (rather than raw substring containment) avoids false positives
// where a short keyword like "drop" or "exec" is embedded in an unrelated
// word with no delimiter nearby — read_dropbox_file and list_execution_logs
// are not high-criticality just because "dropbox" and "execution" happen to
// contain those substrings. This does not help when the keyword genuinely
// is its own delimited word with an unintended meaning — "root" in
// view_root_cause_report still matches, since "root_cause" really is a
// standalone "root" token; that's a keyword-taxonomy problem, not a
// tokenization one. See https://github.com/Lelu-ai/lelu/pull/45.
func actionKeywordToken(action string, keywords []string) bool {
	tokens := strings.FieldsFunc(action, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, tok := range tokens {
		for _, k := range keywords {
			if tok == k {
				return true
			}
		}
	}
	return false
}

func actionCriticality(action string) float64 {
	// Normalized like policy matching, so "DeleteUser" and "dеlete_user"
	// (Cyrillic е) are tokenized as delete + user.
	a := evaluator.NormalizeName(strings.TrimSpace(action))

	// disable/drop/shell/exec/sudo/root cover security-control-disabling and
	// destructive-infrastructure actions (disable_mfa, drop_table,
	// execute_shell, ...) that don't contain any of the original keywords
	// and were silently inheriting the medium-criticality default — see
	// https://github.com/Lelu-ai/lelu/issues/44.
	highRisk := []string{
		"delete", "approve", "refund", "transfer", "payment", "wire", "revoke", "grant", "admin",
		"disable", "drop", "shell", "exec", "sudo", "root",
	}
	mediumRisk := []string{"update", "write", "create", "modify", "issue", "change"}
	lowRisk := []string{"read", "view", "list", "search", "get", "fetch"}

	if actionKeywordToken(a, highRisk) {
		return criticalityHigh
	}
	if actionKeywordToken(a, mediumRisk) {
		return criticalityMedium
	}
	if actionKeywordToken(a, lowRisk) {
		return criticalityLow
	}

	return criticalityDefault
}

// readActionKeywords name actions that only observe state. They match the
// low-criticality list in actionCriticality.
var readActionKeywords = []string{"read", "view", "list", "search", "get", "fetch"}

// writeActionKeywords are verbs that change state, send something, or run
// code. They only matter for a name that also contains a read keyword, such as
// get_and_delete or fetch_then_send: a name with no read keyword is already a
// write. Nouns (email, issue, payment, post) are left out on purpose, so
// read_email and get_issue stay reads.
var writeActionKeywords = []string{
	"delete", "approve", "refund", "transfer", "revoke", "grant", "disable", "drop",
	"shell", "exec", "execute", "sudo", "run", "update", "write", "create", "modify",
	"change", "send", "put", "patch", "set", "push", "deploy", "install", "insert",
	"remove", "rm", "publish", "upload", "save", "edit", "rename", "move", "merge",
	"cancel", "submit", "invite", "add", "assign", "close", "reset", "restart",
	"stop", "kill", "purge", "truncate", "pay", "charge", "notify", "apply",
	"enable", "start", "wipe", "destroy", "erase", "terminate",
}

// isReadOnlyAction reports whether an action name only reads. It is true when
// the name contains a read keyword and no write keyword. Any other name,
// including one with no recognised keyword, counts as a write, so a read_only
// downgrade of an action Lelu cannot classify is a deny (#114).
func isReadOnlyAction(action string) bool {
	// Case and lookalike characters are folded, but camelCase is not split:
	// "fetchAndWipe" stays one unrecognised token and so counts as a write.
	a := evaluator.NormalizeNameNoSplit(strings.TrimSpace(action))
	return actionKeywordToken(a, readActionKeywords) && !actionKeywordToken(a, writeActionKeywords)
}

// readOnlyWriteBlockedReason explains a read_only downgrade that stopped a
// write, so the caller sees why allowed is false.
func readOnlyWriteBlockedReason(action string) string {
	return fmt.Sprintf("%q is not a read action, so it is denied", action)
}

func riskScore(criticality float64, confidenceScore float64, reliability float64, anomalyFactor float64) float64 {
	if reliability < 0 {
		reliability = 0
	}
	if reliability > 1 {
		reliability = 1
	}
	if anomalyFactor <= 0 {
		anomalyFactor = 1
	}

	base := criticality * (1 - confidenceScore)
	reliabilityMultiplier := 1 + (1 - reliability)
	risk := base * reliabilityMultiplier * anomalyFactor

	if risk < 0 {
		return 0
	}
	return math.Min(1, risk)
}

const (
	defaultActorStatsCapacity   = 4096
	defaultTrustedActorCapacity = 4096

	// Once the hot cache is full, a missing actor may be genuinely new or may
	// have been evicted with negative history. Do not silently restore the
	// favourable 1.0 default in that ambiguous state.
	//
	// Note: this narrows but does not eliminate reputation reset. An actor that
	// earned a score below 0.5 and then forces its own eviction returns at 0.5.
	// Closing that fully needs history outside the process.
	conservativeUnknownReliability = 0.5

	// A conservative prior used when an unknown actor enters a full cache.
	// total=2, denies=1 corresponds to reliability 0.5.
	conservativePriorTotal  = 2
	conservativePriorDenies = 1
)

// actorStateKey keeps attacker-controlled actor identifiers out of the cache.
// Every key consumes a fixed 32 bytes regardless of actor string length.
type actorStateKey [32]byte

func actorKey(actor string) actorStateKey {
	return actorStateKey(sha256.Sum256([]byte(actor)))
}

type actorStatEntry struct {
	key    actorStateKey
	total  int
	denies int
}

type actorStats struct {
	mu sync.Mutex

	capacity int
	entries  map[actorStateKey]*list.Element
	lru      *list.List

	trustedCapacity int
	trusted         map[actorStateKey]*list.Element
	trustedLRU      *list.List
}

func newActorStats() *actorStats {
	return newActorStatsWithCapacity(
		defaultActorStatsCapacity,
		defaultTrustedActorCapacity,
	)
}

func newActorStatsWithCapacity(capacity, trustedCapacity int) *actorStats {
	if capacity <= 0 {
		capacity = defaultActorStatsCapacity
	}
	if trustedCapacity <= 0 {
		trustedCapacity = defaultTrustedActorCapacity
	}

	return &actorStats{
		capacity:        capacity,
		entries:         make(map[actorStateKey]*list.Element),
		lru:             list.New(),
		trustedCapacity: trustedCapacity,
		trusted:         make(map[actorStateKey]*list.Element),
		trustedLRU:      list.New(),
	}
}

func reliabilityFromCounts(total, denies int) float64 {
	if total == 0 {
		return 1.0
	}

	rel := 1 - (float64(denies) / float64(total))

	if rel < 0 {
		return 0
	}
	if rel > 1 {
		return 1
	}

	return rel
}

func (s *actorStats) reliability(actor string) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := actorKey(actor)

	if elem, ok := s.entries[key]; ok {
		entry := elem.Value.(*actorStatEntry)
		return reliabilityFromCounts(entry.total, entry.denies)
	}

	if elem, ok := s.trusted[key]; ok {
		s.trustedLRU.MoveToFront(elem)
		return 1.0
	}

	// Before the cache fills, preserve Lelu's existing new-actor behaviour.
	if len(s.entries) < s.capacity {
		return 1.0
	}

	// Once capacity pressure exists, a cache miss cannot be distinguished from
	// an actor whose negative history was evicted.
	return conservativeUnknownReliability
}

func (s *actorStats) record(actor string, outcome decisionOutcome) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := actorKey(actor)

	if elem, ok := s.entries[key]; ok {
		entry := elem.Value.(*actorStatEntry)

		entry.total++
		if outcome == outcomeDeny {
			entry.denies++
		}

		// Completing a decision counts as recent use.
		s.lru.MoveToFront(elem)
		return
	}

	wasTrusted := s.removeTrustedLocked(key)
	underPressure := len(s.entries) >= s.capacity

	entry := &actorStatEntry{
		key: key,
	}

	// Unknown actors entering a full cache start from the same conservative
	// 0.5 state used during the decision instead of jumping to 1.0 after one
	// successful request.
	if underPressure && !wasTrusted {
		entry.total = conservativePriorTotal
		entry.denies = conservativePriorDenies
	}

	entry.total++
	if outcome == outcomeDeny {
		entry.denies++
	}

	if len(s.entries) >= s.capacity {
		s.evictOldestLocked()
	}

	s.entries[key] = s.lru.PushFront(entry)
}

func (s *actorStats) evictOldestLocked() {
	const maxScan = 8

	// Prefer evicting an actor with no denial history. Bad reputation should be
	// sticky under pressure: an attacker wanting to shed a poor score then has
	// to fill the cache with their own denied actors, which is self-limiting.
	victim := s.lru.Back()
	if victim == nil {
		return
	}

	for elem, n := victim, 0; elem != nil && n < maxScan; elem, n = elem.Prev(), n+1 {
		if elem.Value.(*actorStatEntry).denies == 0 {
			victim = elem
			break
		}
	}

	entry := victim.Value.(*actorStatEntry)

	delete(s.entries, entry.key)
	s.lru.Remove(victim)

	actorStatePressureTotal.WithLabelValues("actor_stats", "evict").Inc()

	// Only an actor with no denial history can safely retain a 1.0 cold-state
	// marker. Forgetting negative history must never make an actor more trusted.
	if entry.denies == 0 {
		s.addTrustedLocked(entry.key)
	}
}

func (s *actorStats) addTrustedLocked(key actorStateKey) {
	if elem, ok := s.trusted[key]; ok {
		s.trustedLRU.MoveToFront(elem)
		return
	}

	if len(s.trusted) >= s.trustedCapacity {
		oldest := s.trustedLRU.Back()

		if oldest != nil {
			oldKey := oldest.Value.(actorStateKey)

			delete(s.trusted, oldKey)
			s.trustedLRU.Remove(oldest)

			actorStatePressureTotal.WithLabelValues(
				"trusted_actors",
				"evict",
			).Inc()
		}
	}

	s.trusted[key] = s.trustedLRU.PushFront(key)
}

func (s *actorStats) removeTrustedLocked(key actorStateKey) bool {
	elem, ok := s.trusted[key]
	if !ok {
		return false
	}

	delete(s.trusted, key)
	s.trustedLRU.Remove(elem)

	return true
}

func confidenceOutcome(dec *confidence.Decision) decisionOutcome {
	if dec == nil {
		return outcomeAllow
	}
	switch dec.Level {
	case confidence.LevelHardDeny:
		return outcomeDeny
	case confidence.LevelRequiresHuman:
		return outcomeReview
	case confidence.LevelReadOnly:
		return outcomeReadOnly
	case confidence.LevelFullPermission:
		return outcomeAllow
	default:
		return outcomeAllow
	}
}

func evaluatorOutcome(allowed bool, requiresReview bool, downgradedScope string) decisionOutcome {
	if downgradedScope != "" {
		return outcomeReadOnly
	}
	if requiresReview {
		return outcomeReview
	}
	if allowed {
		return outcomeAllow
	}
	return outcomeDeny
}

// keywordCriticality is actionCriticality with where the value came from:
// "keyword" when a built-in keyword list matched, "default" otherwise.
func keywordCriticality(action string) (float64, string) {
	c := actionCriticality(action)
	if c == criticalityDefault {
		return c, "default"
	}
	return c, "keyword"
}

// criticalityLevelValue maps a policy criticality level to its value.
func criticalityLevelValue(level string) float64 {
	switch level {
	case "low":
		return criticalityLow
	case "medium":
		return criticalityMedium
	case "high":
		return criticalityHigh
	}
	return criticalityDefault
}

// criticalityFor resolves an action's criticality (#251), most specific
// first:
//
//  1. the policy's criticality rules (source "policy"), which can set any
//     level, lower or higher than the keyword guess;
//  2. the MCP tool's destructiveHint annotation (source "annotation"), which
//     can only raise the level to high. Annotations come from the MCP server,
//     so readOnlyHint is never used to lower a level: a hostile server could
//     mark delete_repo read-only;
//  3. the built-in keyword lists (source "keyword"), else the default.
func (h *Handler) criticalityFor(req agentAuthorizeRequest) (float64, string) {
	server := ""
	if req.MCPTool != nil {
		server = strings.TrimSpace(req.MCPTool.Server)
	}
	if h.eval != nil {
		if level, ok := h.eval.CriticalityOverride(req.Action, server); ok {
			return criticalityLevelValue(level), "policy"
		}
	}
	c, src := keywordCriticality(req.Action)
	if req.MCPTool != nil && c < criticalityHigh {
		if v, ok := req.MCPTool.Annotations["destructiveHint"].(bool); ok && v {
			return criticalityHigh, criticalitySourceAnnotation
		}
	}
	return c, src
}
