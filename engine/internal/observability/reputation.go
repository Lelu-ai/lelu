package observability

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// ReputationManager handles agent reputation scoring and tracking
type ReputationManager struct {
	db     *sql.DB
	mutex  sync.RWMutex
	cache  map[string]*AgentReputation
	config ReputationConfig

	// Prometheus metrics
	reputationGauge  prometheus.GaugeVec
	accuracyGauge    prometheus.GaugeVec
	calibrationGauge prometheus.GaugeVec
	decisionCounter  prometheus.CounterVec

	// Shutdown handling
	shutdown chan struct{}
	done     chan struct{}
}

// Trust tiers for graduated autonomy (#265).
const (
	TrustTierSupervised = "supervised"
	TrustTierAssisted   = "assisted"
	TrustTierAutonomous = "autonomous"
)

// CalibrationBucket holds observed approval statistics for one 0.1-wide
// claimed confidence interval (e.g. 0.9-1.0).
type CalibrationBucket struct {
	Bucket        int     `json:"bucket"`
	Label         string  `json:"label"`
	TotalCount    int64   `json:"total_count"`
	ApprovedCount int64   `json:"approved_count"`
	ObservedRate  float64 `json:"observed_rate"`
	AvgClaimed    float64 `json:"avg_claimed"`
	Gap           float64 `json:"gap"`
}

// AgentReputation represents an agent's reputation metrics
type AgentReputation struct {
	AgentID          string    `json:"agent_id"`
	ReputationScore  float64   `json:"reputation_score"`  // 0-1 trust score
	DecisionCount    int64     `json:"decision_count"`    // Total decisions made
	AccuracyRate     float64   `json:"accuracy_rate"`     // % correct decisions
	CalibrationScore float64   `json:"calibration_score"` // Confidence vs accuracy alignment
	CalibrationGap   float64   `json:"calibration_gap"`   // Expected calibration error across buckets
	TrustTier        string    `json:"trust_tier"`        // supervised | assisted | autonomous
	LastUpdated      time.Time `json:"last_updated"`

	// Detailed metrics
	ConfidenceSum      float64             `json:"confidence_sum"`    // Sum of all confidence scores
	CorrectDecisions   int64               `json:"correct_decisions"` // Number of correct decisions
	HighConfErrors     int64               `json:"high_conf_errors"`  // High confidence but wrong
	LowConfCorrect     int64               `json:"low_conf_correct"`  // Low confidence but correct
	CalibrationBuckets []CalibrationBucket `json:"calibration_buckets,omitempty"`
}

// ReputationConfig configures reputation calculation parameters
type ReputationConfig struct {
	DecayFactor          float64       // How much to weight recent vs historical performance
	MinDecisionsForScore int64         // Minimum decisions needed for reliable score
	MinBucketSamples     int64         // Minimum verdicts in a bucket before calibration applies
	TierUpgradeCooldown  time.Duration // Rate limit on how fast an agent can climb trust tiers
	CalibrationWeight    float64       // Weight of calibration in overall reputation
	AccuracyWeight       float64       // Weight of accuracy in overall reputation
	UpdateInterval       time.Duration // How often to recalculate reputation
	HighConfidenceThresh float64       // Threshold for "high confidence" decisions
	LowConfidenceThresh  float64       // Threshold for "low confidence" decisions
}

// DefaultReputationConfig returns sensible defaults for reputation calculation
func DefaultReputationConfig() ReputationConfig {
	return ReputationConfig{
		DecayFactor:          0.95, // 5% decay for older decisions
		MinDecisionsForScore: 10,   // Need at least 10 decisions
		MinBucketSamples:     5,    // Need at least 5 verdicts in a bucket to calibrate
		TierUpgradeCooldown:  time.Hour,
		CalibrationWeight:    0.3, // 30% weight on calibration
		AccuracyWeight:       0.7, // 70% weight on accuracy
		UpdateInterval:       5 * time.Minute,
		HighConfidenceThresh: 0.8, // >80% confidence
		LowConfidenceThresh:  0.4, // <40% confidence
	}
}

// NewReputationManager creates a new reputation manager
func NewReputationManager(db *sql.DB, config ReputationConfig) *ReputationManager {
	reg := prometheus.DefaultRegisterer
	registerGaugeVec := func(opts prometheus.GaugeOpts, labels []string) prometheus.GaugeVec {
		gv := prometheus.NewGaugeVec(opts, labels)
		if err := reg.Register(gv); err != nil {
			if are, ok := err.(prometheus.AlreadyRegisteredError); ok {
				if existing, ok := are.ExistingCollector.(*prometheus.GaugeVec); ok {
					return *existing
				}
			}
		}
		return *gv
	}
	cv := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ai_agent_decisions_total",
			Help: "Total decisions made by AI agents",
		},
		[]string{"agent_id", "agent_type", "outcome", "confidence_bucket"},
	)
	if err := reg.Register(cv); err != nil {
		if are, ok := err.(prometheus.AlreadyRegisteredError); ok {
			if existing, ok := are.ExistingCollector.(*prometheus.CounterVec); ok {
				cv = existing
			}
		}
	}

	rm := &ReputationManager{
		db:       db,
		cache:    make(map[string]*AgentReputation),
		config:   config,
		shutdown: make(chan struct{}),
		done:     make(chan struct{}),

		reputationGauge: registerGaugeVec(prometheus.GaugeOpts{
			Name: "ai_agent_reputation_score",
			Help: "Current reputation score for AI agents (0-1)",
		}, []string{"agent_id", "agent_type"}),

		accuracyGauge: registerGaugeVec(prometheus.GaugeOpts{
			Name: "ai_agent_accuracy_rate",
			Help: "Decision accuracy rate for AI agents (0-1)",
		}, []string{"agent_id", "agent_type"}),

		calibrationGauge: registerGaugeVec(prometheus.GaugeOpts{
			Name: "ai_agent_calibration_score",
			Help: "Confidence calibration score for AI agents (0-1)",
		}, []string{"agent_id", "agent_type"}),

		decisionCounter: *cv,
	}

	rm.ensureCalibrationTables(context.Background())

	// Start background reputation updates
	go rm.startReputationUpdater()

	return rm
}

// HasHistory reports whether rep holds enough recorded outcomes for its
// AccuracyRate to stand in for the agent's reliability. Below
// MinDecisionsForScore a single outcome would swing the rate between 0 and 1.
func (rm *ReputationManager) HasHistory(rep *AgentReputation) bool {
	return rep.DecisionCount >= rm.config.MinDecisionsForScore
}

// RecordDecision records a decision outcome for reputation calculation
func (rm *ReputationManager) RecordDecision(ctx context.Context, agentID, agentType string,
	confidence float64, wasCorrect bool, _ string) error {

	// Record metrics
	confidenceBucket := rm.getConfidenceBucket(confidence)
	outcomeLabel := "correct"
	if !wasCorrect {
		outcomeLabel = "incorrect"
	}

	rm.decisionCounter.WithLabelValues(agentID, agentType, outcomeLabel, confidenceBucket).Inc()

	// Update reputation in database
	query := `
		INSERT INTO agent_review_reputation (
			agent_id, reputation_score, decision_count, accuracy_rate, 
			calibration_score, last_updated, confidence_sum, correct_decisions,
			high_conf_errors, low_conf_correct
		) VALUES (?, 0.5, 1, ?, 0.5, ?, ?, ?, ?, ?)
		ON CONFLICT(agent_id) DO UPDATE SET
			decision_count = decision_count + 1,
			confidence_sum = confidence_sum + ?,
			correct_decisions = correct_decisions + ?,
			high_conf_errors = high_conf_errors + ?,
			low_conf_correct = low_conf_correct + ?,
			accuracy_rate = CAST(correct_decisions + ? AS FLOAT) / (decision_count + 1),
			last_updated = ?
	`

	correctInt := int64(0)
	if wasCorrect {
		correctInt = 1
	}

	highConfError := int64(0)
	if !wasCorrect && confidence >= rm.config.HighConfidenceThresh {
		highConfError = 1
	}

	lowConfCorrect := int64(0)
	if wasCorrect && confidence <= rm.config.LowConfidenceThresh {
		lowConfCorrect = 1
	}

	now := time.Now()
	initialAccuracyRate := 1.0
	if !wasCorrect {
		initialAccuracyRate = 0.0
	}

	_, err := rm.db.ExecContext(ctx, query,
		agentID, initialAccuracyRate, now, confidence, correctInt, highConfError, lowConfCorrect,
		confidence, correctInt, highConfError, lowConfCorrect, correctInt, now)

	if err != nil {
		return fmt.Errorf("failed to record decision: %w", err)
	}

	if err := rm.recordCalibrationAndTier(ctx, agentID, confidence, wasCorrect, now); err != nil {
		return err
	}

	// Invalidate cache for this agent
	rm.mutex.Lock()
	delete(rm.cache, agentID)
	rm.mutex.Unlock()

	return nil
}

func confidenceBucketIndex(conf float64) int {
	if conf < 0 {
		conf = 0
	}
	if conf >= 1 {
		return 9
	}
	return int(conf * 10)
}

func bucketLabel(idx int) string {
	return fmt.Sprintf("%.1f-%.1f", float64(idx)/10.0, float64(idx+1)/10.0)
}

func (rm *ReputationManager) ensureCalibrationTables(ctx context.Context) {
	if rm.db == nil {
		return
	}
	_, _ = rm.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS agent_confidence_calibration (
			agent_id TEXT NOT NULL,
			bucket INTEGER NOT NULL,
			total_count INTEGER NOT NULL DEFAULT 0,
			approved_count INTEGER NOT NULL DEFAULT 0,
			confidence_sum REAL NOT NULL DEFAULT 0.0,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (agent_id, bucket)
		);
		CREATE TABLE IF NOT EXISTS agent_trust_tiers (
			agent_id TEXT PRIMARY KEY,
			trust_tier TEXT NOT NULL DEFAULT 'supervised',
			window_total INTEGER NOT NULL DEFAULT 0,
			window_correct INTEGER NOT NULL DEFAULT 0,
			last_upgrade_at TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
	`)
}

func (rm *ReputationManager) recordCalibrationAndTier(ctx context.Context, agentID string, confidence float64, wasCorrect bool, now time.Time) error {
	clamped := confidence
	if clamped < 0 {
		clamped = 0
	}
	if clamped > 1 {
		clamped = 1
	}
	bucket := confidenceBucketIndex(clamped)
	approved := int64(0)
	if wasCorrect {
		approved = 1
	}
	_, err := rm.db.ExecContext(ctx, `
		INSERT INTO agent_confidence_calibration (agent_id, bucket, total_count, approved_count, confidence_sum, updated_at)
		VALUES (?, ?, 1, ?, ?, ?)
		ON CONFLICT(agent_id, bucket) DO UPDATE SET
			total_count = total_count + 1,
			approved_count = approved_count + ?,
			confidence_sum = confidence_sum + ?,
			updated_at = ?
	`, agentID, bucket, approved, clamped, now, approved, clamped, now)
	if err != nil {
		return fmt.Errorf("failed to record confidence calibration: %w", err)
	}

	if !wasCorrect {
		return rm.DemoteTrustTier(ctx, agentID, "denied_review")
	}
	return rm.maybePromoteTrustTier(ctx, agentID, now)
}

// DemoteTrustTier immediately drops an agent's trust tier to supervised,
// resets its promotion window, and starts a new cooldown so a demoted agent
// cannot climb straight back on the next approval.
func (rm *ReputationManager) DemoteTrustTier(ctx context.Context, agentID, _ string) error {
	if rm == nil || rm.db == nil || agentID == "" {
		return nil
	}
	now := time.Now()
	_, err := rm.db.ExecContext(ctx, `
		INSERT INTO agent_trust_tiers (agent_id, trust_tier, window_total, window_correct, last_upgrade_at, updated_at)
		VALUES (?, 'supervised', 0, 0, ?, ?)
		ON CONFLICT(agent_id) DO UPDATE SET
			trust_tier = 'supervised',
			window_total = 0,
			window_correct = 0,
			last_upgrade_at = ?,
			updated_at = ?
	`, agentID, now, now, now, now)
	rm.mutex.Lock()
	delete(rm.cache, agentID)
	rm.mutex.Unlock()
	return err
}

func (rm *ReputationManager) maybePromoteTrustTier(ctx context.Context, agentID string, now time.Time) error {
	_, ece, err := rm.loadCalibrationBuckets(ctx, agentID)
	if err != nil {
		return nil
	}

	tx, err := rm.db.BeginTx(ctx, nil)
	if err != nil {
		return nil
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO agent_trust_tiers (agent_id, trust_tier, window_total, window_correct, updated_at)
		VALUES (?, 'supervised', 1, 1, ?)
		ON CONFLICT(agent_id) DO UPDATE SET
			window_total = window_total + 1,
			window_correct = window_correct + 1,
			updated_at = ?
	`, agentID, now, now); err != nil {
		return nil
	}

	var currentTier string
	var winTotal, winCorrect int64
	var lastUpgrade sql.NullTime
	if err := tx.QueryRowContext(ctx, `
		SELECT trust_tier, window_total, window_correct, last_upgrade_at
		FROM agent_trust_tiers WHERE agent_id = ?
	`, agentID).Scan(&currentTier, &winTotal, &winCorrect, &lastUpgrade); err != nil || winTotal == 0 {
		return nil
	}

	cooldown := rm.config.TierUpgradeCooldown
	if cooldown <= 0 {
		cooldown = time.Hour
	}
	if lastUpgrade.Valid && now.Sub(lastUpgrade.Time) < cooldown {
		return tx.Commit()
	}

	acc := float64(winCorrect) / float64(winTotal)
	nextTier := currentTier
	switch currentTier {
	case "", TrustTierSupervised:
		if winTotal >= 10 && acc >= 0.80 && ece <= 0.15 {
			nextTier = TrustTierAssisted
		}
	case TrustTierAssisted:
		if winTotal >= 25 && acc >= 0.90 && ece <= 0.10 {
			nextTier = TrustTierAutonomous
		}
	}
	if nextTier != currentTier {
		if _, err := tx.ExecContext(ctx, `
			UPDATE agent_trust_tiers
			SET trust_tier = ?, last_upgrade_at = ?, updated_at = ?
			WHERE agent_id = ?
		`, nextTier, now, now, agentID); err != nil {
			return nil
		}
	}
	return tx.Commit()
}

func (rm *ReputationManager) loadCalibrationBuckets(ctx context.Context, agentID string) ([]CalibrationBucket, float64, error) {
	rows, err := rm.db.QueryContext(ctx, `
		SELECT bucket, total_count, approved_count, confidence_sum
		FROM agent_confidence_calibration
		WHERE agent_id = ?
		ORDER BY bucket ASC
	`, agentID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var buckets []CalibrationBucket
	var totalSamples int64
	var weightedErr float64
	for rows.Next() {
		var b CalibrationBucket
		var confSum float64
		if err := rows.Scan(&b.Bucket, &b.TotalCount, &b.ApprovedCount, &confSum); err != nil {
			continue
		}
		b.Label = bucketLabel(b.Bucket)
		if b.TotalCount > 0 {
			b.ObservedRate = float64(b.ApprovedCount) / float64(b.TotalCount)
			b.AvgClaimed = confSum / float64(b.TotalCount)
			b.Gap = math.Abs(b.AvgClaimed - b.ObservedRate)
			totalSamples += b.TotalCount
			weightedErr += b.Gap * float64(b.TotalCount)
		}
		buckets = append(buckets, b)
	}
	ece := 0.0
	if totalSamples > 0 {
		ece = weightedErr / float64(totalSamples)
	}
	return buckets, ece, nil
}

// GetTrustTier returns the agent's current trust tier (defaults to supervised).
func (rm *ReputationManager) GetTrustTier(ctx context.Context, agentID string) string {
	if rm == nil || rm.db == nil || agentID == "" {
		return TrustTierSupervised
	}
	var tier string
	err := rm.db.QueryRowContext(ctx, `SELECT trust_tier FROM agent_trust_tiers WHERE agent_id = ?`, agentID).Scan(&tier)
	if err != nil || tier == "" {
		return TrustTierSupervised
	}
	return tier
}

// CalibrateConfidence tightens rawConf down to the agent's observed approval
// rate in the matching confidence bucket when over-confident and backed by at
// least MinBucketSamples verdicts. Never maps confidence up.
func (rm *ReputationManager) CalibrateConfidence(ctx context.Context, agentID string, rawConf float64, verified bool) (float64, bool) {
	if rm == nil || rm.db == nil || !verified || agentID == "" {
		return rawConf, false
	}
	minSamples := rm.config.MinBucketSamples
	if minSamples <= 0 {
		minSamples = 5
	}
	bucket := confidenceBucketIndex(rawConf)
	var total, approved int64
	err := rm.db.QueryRowContext(ctx, `
		SELECT total_count, approved_count
		FROM agent_confidence_calibration
		WHERE agent_id = ? AND bucket = ?
	`, agentID, bucket).Scan(&total, &approved)
	if err != nil || total < minSamples {
		return rawConf, false
	}
	observed := float64(approved) / float64(total)
	if observed < rawConf {
		return observed, true
	}
	return rawConf, false
}

// GetReputation retrieves the current reputation for an agent
func (rm *ReputationManager) GetReputation(ctx context.Context, agentID string) (*AgentReputation, error) {
	// Check cache first
	rm.mutex.RLock()
	if cached, exists := rm.cache[agentID]; exists {
		rm.mutex.RUnlock()
		return cached, nil
	}
	rm.mutex.RUnlock()

	// Load from database
	query := `
		SELECT agent_id, reputation_score, decision_count, accuracy_rate,
			   calibration_score, last_updated, confidence_sum, correct_decisions,
			   high_conf_errors, low_conf_correct
		FROM agent_review_reputation 
		WHERE agent_id = ?
	`

	var rep AgentReputation
	err := rm.db.QueryRowContext(ctx, query, agentID).Scan(
		&rep.AgentID, &rep.ReputationScore, &rep.DecisionCount, &rep.AccuracyRate,
		&rep.CalibrationScore, &rep.LastUpdated, &rep.ConfidenceSum, &rep.CorrectDecisions,
		&rep.HighConfErrors, &rep.LowConfCorrect,
	)

	if err == sql.ErrNoRows {
		// Return default reputation for new agents
		return &AgentReputation{
			AgentID:          agentID,
			ReputationScore:  0.5, // Neutral starting reputation
			DecisionCount:    0,
			AccuracyRate:     0.0,
			CalibrationScore: 0.5,
			TrustTier:        TrustTierSupervised,
			LastUpdated:      time.Now(),
		}, nil
	}

	if err != nil {
		return nil, fmt.Errorf("failed to get reputation: %w", err)
	}

	buckets, ece, bErr := rm.loadCalibrationBuckets(ctx, agentID)
	if bErr == nil {
		rep.CalibrationBuckets = buckets
		rep.CalibrationGap = ece
	}
	rep.TrustTier = rm.GetTrustTier(ctx, agentID)

	// Cache the result
	rm.mutex.Lock()
	rm.cache[agentID] = &rep
	rm.mutex.Unlock()

	return &rep, nil
}

// CalculateReputation recalculates reputation score based on current metrics
func (rm *ReputationManager) CalculateReputation(rep *AgentReputation) float64 {
	if rep.DecisionCount < rm.config.MinDecisionsForScore {
		return 0.5 // Neutral score for insufficient data
	}

	// Calculate accuracy component
	accuracyScore := rep.AccuracyRate

	// Calculate calibration component (how well confidence aligns with accuracy)
	calibrationScore := rm.calculateCalibration(rep)

	// Weighted combination
	reputationScore := (rm.config.AccuracyWeight * accuracyScore) +
		(rm.config.CalibrationWeight * calibrationScore)

	// Apply decay factor for recency bias
	daysSinceUpdate := time.Since(rep.LastUpdated).Hours() / 24
	decayMultiplier := math.Pow(rm.config.DecayFactor, daysSinceUpdate)

	// Blend with neutral score based on decay
	finalScore := (reputationScore * decayMultiplier) + (0.5 * (1 - decayMultiplier))

	// Ensure score is within bounds
	if finalScore < 0 {
		finalScore = 0
	}
	if finalScore > 1 {
		finalScore = 1
	}

	return finalScore
}

// calculateCalibration computes how well an agent's confidence aligns with actual accuracy
func (rm *ReputationManager) calculateCalibration(rep *AgentReputation) float64 {
	if rep.DecisionCount == 0 {
		return 0.5
	}

	// Average confidence
	avgConfidence := rep.ConfidenceSum / float64(rep.DecisionCount)

	// Actual accuracy
	actualAccuracy := rep.AccuracyRate

	// Calibration penalty for overconfidence and underconfidence
	confidenceError := math.Abs(avgConfidence - actualAccuracy)

	// Additional penalties for specific miscalibration patterns
	overconfidencePenalty := float64(rep.HighConfErrors) / float64(rep.DecisionCount)
	underconfidencePenalty := float64(rep.LowConfCorrect) / float64(rep.DecisionCount)

	// Calculate calibration score (1.0 = perfect calibration, 0.0 = terrible)
	calibrationScore := 1.0 - confidenceError - (overconfidencePenalty * 0.5) - (underconfidencePenalty * 0.3)

	if calibrationScore < 0 {
		calibrationScore = 0
	}

	return calibrationScore
}

// UpdateAllReputations recalculates reputation scores for all agents
func (rm *ReputationManager) UpdateAllReputations(ctx context.Context) error {
	query := `
		SELECT agent_id, reputation_score, decision_count, accuracy_rate,
			   calibration_score, last_updated, confidence_sum, correct_decisions,
			   high_conf_errors, low_conf_correct
		FROM agent_review_reputation
	`

	rows, err := rm.db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("failed to query agent reputations: %w", err)
	}

	// Collect all rows before closing the cursor — required for SQLite (MaxOpenConns=1)
	// so ExecContext below can acquire the connection without deadlocking.
	var agents []AgentReputation
	for rows.Next() {
		var rep AgentReputation
		if err := rows.Scan(
			&rep.AgentID, &rep.ReputationScore, &rep.DecisionCount, &rep.AccuracyRate,
			&rep.CalibrationScore, &rep.LastUpdated, &rep.ConfidenceSum, &rep.CorrectDecisions,
			&rep.HighConfErrors, &rep.LowConfCorrect,
		); err != nil {
			continue
		}
		agents = append(agents, rep)
	}
	rows.Close()

	updateQuery := `
		UPDATE agent_review_reputation
		SET reputation_score = ?, accuracy_rate = ?, calibration_score = ?, last_updated = ?
		WHERE agent_id = ?
	`

	now := time.Now()
	for _, rep := range agents {
		// Recalculate accuracy rate
		if rep.DecisionCount > 0 {
			rep.AccuracyRate = float64(rep.CorrectDecisions) / float64(rep.DecisionCount)
		}

		// Recalculate calibration and reputation
		rep.CalibrationScore = rm.calculateCalibration(&rep)
		newReputationScore := rm.CalculateReputation(&rep)

		// Update database
		_, err = rm.db.ExecContext(ctx, updateQuery,
			newReputationScore, rep.AccuracyRate, rep.CalibrationScore, now, rep.AgentID)
		if err != nil {
			continue
		}

		// Update metrics
		rm.reputationGauge.WithLabelValues(rep.AgentID, "unknown").Set(newReputationScore)
		rm.accuracyGauge.WithLabelValues(rep.AgentID, "unknown").Set(rep.AccuracyRate)
		rm.calibrationGauge.WithLabelValues(rep.AgentID, "unknown").Set(rep.CalibrationScore)

		// Update cache
		rep.ReputationScore = newReputationScore
		rep.LastUpdated = now
		rm.mutex.Lock()
		rm.cache[rep.AgentID] = &rep
		rm.mutex.Unlock()
	}

	return nil
}

// getConfidenceBucket categorizes confidence scores into buckets for metrics
func (rm *ReputationManager) getConfidenceBucket(confidence float64) string {
	switch {
	case confidence >= 0.9:
		return "very_high"
	case confidence >= 0.7:
		return "high"
	case confidence >= 0.5:
		return "medium"
	case confidence >= 0.3:
		return "low"
	default:
		return "very_low"
	}
}

// startReputationUpdater runs background reputation updates
func (rm *ReputationManager) startReputationUpdater() {
	ticker := time.NewTicker(rm.config.UpdateInterval)
	defer ticker.Stop()
	defer close(rm.done)

	for {
		select {
		case <-rm.shutdown:
			// Shutdown requested, exit gracefully
			return
		case <-ticker.C:
			// Check if database is still available
			rm.mutex.RLock()
			dbClosed := rm.db == nil
			rm.mutex.RUnlock()

			if dbClosed {
				// Database closed, stop updating
				return
			}

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			err := rm.UpdateAllReputations(ctx)
			if err != nil {
				// Check if error is due to closed database
				if strings.Contains(err.Error(), "database is closed") ||
					strings.Contains(err.Error(), "sql: database is closed") {
					cancel()
					return
				}
				// Log other errors but continue. This goes to the logger
				// (stderr): stdout carries only audit events.
				log.Printf("error updating reputations: %v", err)
			}
			cancel()
		}
	}
}

// Shutdown gracefully stops the reputation updater. Safe to call multiple times.
func (rm *ReputationManager) Shutdown() {
	// Use a select with default to guard against double-close.
	select {
	case <-rm.shutdown:
		// Already closed — nothing to do.
		return
	default:
		close(rm.shutdown)
	}
	<-rm.done // Wait for updater to finish.

	rm.mutex.Lock()
	rm.db = nil
	rm.mutex.Unlock()
}

// GetTopAgents returns agents with highest reputation scores
func (rm *ReputationManager) GetTopAgents(ctx context.Context, limit int) ([]*AgentReputation, error) {
	query := `
		SELECT agent_id, reputation_score, decision_count, accuracy_rate,
			   calibration_score, last_updated, confidence_sum, correct_decisions,
			   high_conf_errors, low_conf_correct
		FROM agent_review_reputation 
		WHERE decision_count >= ?
		ORDER BY reputation_score DESC 
		LIMIT ?
	`

	rows, err := rm.db.QueryContext(ctx, query, rm.config.MinDecisionsForScore, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to get top agents: %w", err)
	}
	defer rows.Close()

	var agents []*AgentReputation
	for rows.Next() {
		var rep AgentReputation
		err := rows.Scan(
			&rep.AgentID, &rep.ReputationScore, &rep.DecisionCount, &rep.AccuracyRate,
			&rep.CalibrationScore, &rep.LastUpdated, &rep.ConfidenceSum, &rep.CorrectDecisions,
			&rep.HighConfErrors, &rep.LowConfCorrect,
		)
		if err != nil {
			continue
		}
		agents = append(agents, &rep)
	}

	return agents, nil
}

// GetProblematicAgents returns agents with low reputation scores
func (rm *ReputationManager) GetProblematicAgents(ctx context.Context, threshold float64) ([]*AgentReputation, error) {
	query := `
		SELECT agent_id, reputation_score, decision_count, accuracy_rate,
			   calibration_score, last_updated, confidence_sum, correct_decisions,
			   high_conf_errors, low_conf_correct
		FROM agent_review_reputation 
		WHERE reputation_score < ? AND decision_count >= ?
		ORDER BY reputation_score ASC
	`

	rows, err := rm.db.QueryContext(ctx, query, threshold, rm.config.MinDecisionsForScore)
	if err != nil {
		return nil, fmt.Errorf("failed to get problematic agents: %w", err)
	}
	defer rows.Close()

	var agents []*AgentReputation
	for rows.Next() {
		var rep AgentReputation
		err := rows.Scan(
			&rep.AgentID, &rep.ReputationScore, &rep.DecisionCount, &rep.AccuracyRate,
			&rep.CalibrationScore, &rep.LastUpdated, &rep.ConfidenceSum, &rep.CorrectDecisions,
			&rep.HighConfErrors, &rep.LowConfCorrect,
		)
		if err != nil {
			continue
		}
		agents = append(agents, &rep)
	}

	return agents, nil
}
