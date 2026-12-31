// Package server exposes the Auth Permission Engine over HTTP/JSON and,
// once proto stubs are generated via `make generate`, over gRPC as well.
// The HTTP layer is production-ready from day one; gRPC is wired in Phase 2.
package server

import (
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/trace"

	"github.com/lelu-ai/lelu/engine/internal/alignment"
	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/fallback"
	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/injection"
	"github.com/lelu-ai/lelu/engine/internal/mcpauth"
	"github.com/lelu-ai/lelu/engine/internal/mcptools"
	"github.com/lelu-ai/lelu/engine/internal/nhi"
	"github.com/lelu-ai/lelu/engine/internal/observability"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/ratelimit"
	"github.com/lelu-ai/lelu/engine/internal/shadow"
	"github.com/lelu-ai/lelu/engine/internal/telemetry"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
	"github.com/lelu-ai/lelu/engine/internal/vault"
)

// ─── Metrics ──────────────────────────────────────────────────────────────────

var (
	httpRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "lelu_http_requests_total",
		Help: "Total number of HTTP requests",
	}, []string{"method", "path", "status"})

	httpRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "lelu_http_request_duration_seconds",
		Help:    "Duration of HTTP requests in seconds",
		Buckets: prometheus.DefBuckets,
	}, []string{"method", "path"})

	authDecisionsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "lelu_auth_decisions_total",
		Help: "Total number of authorization decisions",
	}, []string{"type", "allowed"})

	autoApproveTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "lelu_task_aligned_auto_approve_total",
		Help: "Calls held by a rule with auto_approve: task_aligned, by whether the engine approved them (#380)",
	}, []string{"approved"})

	injectionAttemptsTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "lelu_injection_attempts_total",
		Help: "Total number of detected prompt injection attempts",
	})

	shadowAgentsDetectedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "lelu_shadow_agents_detected_total",
		Help: "Total number of requests from unregistered (shadow) agents",
	})

	anomalyAlertsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "lelu_anomaly_alerts_total",
		Help: "Total number of anomaly spike alerts fired per actor",
	}, []string{"actor"})

	actorStatePressureTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "lelu_actor_state_pressure_total",
		Help: "Capacity pressure events in bounded per-actor state",
	}, []string{"store", "action"})

	// Audit pipeline loss. Previously the only way to notice that decisions
	// were going unrecorded was to compare lelu_auth_decisions_total against
	// a hand count of log lines — which nobody does, so silent loss stayed
	// silent. These are gauges rather than counters because they are read
	// from the writer's own totals.
	auditEventsDropped = promauto.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "lelu_audit_events_dropped_total",
		Help: "Audit events discarded because the writer queue was full. Non-zero means the audit log is incomplete and any chain verification over it attests only to what survived.",
	}, func() float64 { return float64(globalAuditWriter.Load().dropped()) })

	auditWriteErrors = promauto.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "lelu_audit_write_errors_total",
		Help: "Audit events that failed to reach the sink. The receipt chain does not advance past a failed write, so these are gaps too.",
	}, func() float64 { return float64(globalAuditWriter.Load().writeErrors()) })

	// Reviewer workload (#237): how much is waiting, how long decisions
	// take, and who makes them.
	reviewDecisionsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "lelu_review_decisions_total",
		Help: "Human-review items resolved, by decision (approved, denied) and reviewer. reviewer is the reviewer credential's name, or \"unauthenticated\" when the resolver was self-asserted in resolved_by, so request bodies cannot create unbounded series.",
	}, []string{"decision", "reviewer"})

	reviewTimeToDecision = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "lelu_review_time_to_decision_seconds",
		Help:    "Time from a call being held for human review to its final decision. A quorum item is decided when its last required approval arrives.",
		Buckets: []float64{10, 30, 60, 300, 900, 1800, 3600, 4 * 3600, 24 * 3600, 7 * 24 * 3600},
	}, []string{"decision"})

	reviewSLABreachesTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "lelu_review_sla_breaches_total",
		Help: "Reviews still pending past their deadline (the rule's review_sla, or LELU_REVIEW_ESCALATE_AFTER). Each item counts once, when it is escalated.",
	})

	reviewQueuePending = promauto.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "lelu_review_queue_pending",
		Help: "Human-review items waiting for a decision, across all tenants, read from the queue when scraped.",
	}, func() float64 { return globalReviewQueue.Load().pending() })
)

// globalReviewQueue lets lelu_review_queue_pending read the live queue, for
// the same reason as globalAuditWriter below.
var globalReviewQueue atomic.Pointer[reviewQueueView]

type reviewQueueView struct{ q *queue.Queue }

// pending is the number of items waiting for review, or 0 without a queue or
// when the queue cannot be read within the scrape budget.
func (v *reviewQueueView) pending() float64 {
	if v == nil || v.q == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	page, err := v.q.ListPendingPage(ctx, 1, 0)
	if err != nil {
		return 0
	}
	return float64(page.Total)
}

// recordReviewDecision updates the reviewer metrics for an item that has just
// reached its final decision.
func recordReviewDecision(item *queue.ReviewRequest, approved, reviewerAuthenticated bool, reviewer string, now time.Time) {
	decision := "denied"
	if approved {
		decision = "approved"
	}
	if !reviewerAuthenticated || reviewer == "" {
		reviewer = "unauthenticated"
	}
	reviewDecisionsTotal.WithLabelValues(decision, reviewer).Inc()
	if item != nil && !item.EnqueuedAt.IsZero() {
		if d := now.Sub(item.EnqueuedAt); d >= 0 {
			reviewTimeToDecision.WithLabelValues(decision).Observe(d.Seconds())
		}
	}
}

// globalAuditWriter lets the package-level metric collectors above read the
// live writer's counters. promauto registers at package init, before any
// Handler exists, so the collectors need a reference that can be filled in
// later rather than one captured at registration time.
var globalAuditWriter atomic.Pointer[auditCounters]

// auditCounters is the small read-only view the metrics need.
type auditCounters struct{ w *audit.Writer }

func (a *auditCounters) dropped() uint64 {
	if a == nil || a.w == nil {
		return 0
	}
	return a.w.Dropped()
}

func (a *auditCounters) writeErrors() uint64 {
	if a == nil || a.w == nil {
		return 0
	}
	return a.w.WriteErrors()
}

func init() {
	globalAuditWriter.Store(&auditCounters{})
	globalReviewQueue.Store(&reviewQueueView{})
}

// ─── Handler ──────────────────────────────────────────────────────────────────

// Handler wires all engine sub-services into HTTP endpoints.
type Handler struct {
	eval      *evaluator.Evaluator
	tokenSvc  *tokens.Service
	confGate  *confidence.Gate
	riskModel *riskModel
	// injectionScreen scores requests for prompt injection; nil means
	// injection.DefaultScreen().
	injectionScreen *injection.Screen
	// alignmentJudge judges task alignment for auto_approve: task_aligned
	// rules (#380); nil means alignment.Lexical. See SetAlignmentJudge.
	alignmentJudge alignment.Judge
	actorStat      *actorStats
	audit          *audit.Writer

	// securityAudit coalesces the audit events for 401 and 429 rejections,
	// which an unauthenticated caller can trigger at will. See
	// security_audit.go.
	securityAudit *securityAuditCoalescer

	// slack handles the Slack approve and deny buttons; nil unless
	// LELU_SLACK_SIGNING_SECRET is set (slack_interactions.go, #383).
	slack *slackInteractions
	// teams is the Teams bot that sends review cards with Approve and Deny
	// buttons and takes the clicks; nil unless LELU_TEAMS_APP_ID is set
	// (teams_bot.go, #387).
	teams *teamsBot

	// escalateAfter is LELU_REVIEW_ESCALATE_AFTER, the default review SLA
	// for items whose rule sets none; 0 when unset (#382).
	escalateAfter time.Duration

	queue     *queue.Queue
	apiKey    string
	keyVerify *keyVerifier // account-bound lelu_sk_ keys; nil unless PLATFORM_URL is set
	// reviewers is the separate credential class that identifies a human
	// resolving a review. nil when LELU_REVIEWER_KEYS is unset, which leaves
	// reviewer identity self-asserted — see handleQueueResolve.
	reviewers   *reviewerRegistry
	credStore   *CredentialStore
	strictAuth  bool
	authLogOnce sync.Once
	// verifiedActorMode decides what happens to an agent request whose
	// actor isn't proven by an agent token or a named agent key
	// (LELU_REQUIRE_VERIFIED_ACTOR=review|deny; see actor_binding.go).
	verifiedActorMode verifiedActorMode

	// tokenOwners maps minted JIT token IDs to the CredentialID of the agent
	// that minted them, so an agent can only revoke its own tokens.
	tokenOwnersMu sync.Mutex
	tokenOwners   map[string]string
	// tokenOwnerOrder lists token IDs oldest first, for eviction. It may
	// still name tokens already removed from tokenOwners.
	tokenOwnerOrder []string

	// injectGrants binds /v1/vault/inject calls to an approved decision's
	// trace_id, actor, user (acting_for or tenant_id), and server (single-use per provider).
	injectGrantsMu   sync.Mutex
	injectGrants     map[string]injectGrant
	injectGrantOrder []string
	// advertiseAS gates the /.well-known/ authorization-server documents.
	// Off unless LELU_ADVERTISE_AUTH_SERVER=true.
	advertiseAS bool
	// metricsPublic exempts /metrics from authentication. Off by default.
	metricsPublic bool
	// legacyCompute keeps allowed:true on compute redirects, the behaviour
	// before #115. Off unless LELU_LEGACY_COMPUTE=true; to be removed in the
	// release after.
	legacyCompute bool
	// sessionTaint remembers sessions that made a sensitive read (#151).
	sessionTaint *sessionTaintStore
	// receiptKey is the public half of the audit receipt signing key, held
	// here so /.well-known/jwks.json does not depend on the database.
	receiptKey   *rsa.PublicKey
	receiptKeyID string
	// policyWritable records whether policyPath can actually be written, so
	// PUT /v1/policy can say "this deployment cannot do that" instead of
	// failing at write time with a filesystem error.
	policyWritable bool
	confCfg        ConfidenceConfig
	mode           EnforcementMode
	shadow         *shadowStats
	incident       *incident.Notifier
	anomaly        *anomalyTracker
	rateLimit      *ratelimit.Limiter
	fallback       *fallback.Strategy
	tracer         trace.Tracer

	// Phase 1: Enhanced Observability
	agentTracer    *observability.AgentTracer
	correlationMgr *observability.CorrelationManager

	// Phase 2: Behavioral Analytics
	reputationMgr   *observability.ReputationManager
	anomalyDetector *observability.AnomalyDetector
	baselineMgr     *observability.BaselineManager
	alertMgr        *observability.AlertManager

	shadowDetector *shadow.Detector
	extAuditor     *confidence.ExternalAuditor
	confScorer     *confidence.Scorer
	confEscalator  *confidence.Escalator
	confCalibrator *confidence.GateCalibrator // calibrate stage: raw score → calibrated confidence

	// OAuth Token Vault
	vaultSvc *vault.Service

	// Feature 2: Durable Agent Identity + MCP OAuth 2.1
	identityReg *identity.Registry
	mcpAuth     *mcpauth.Server
	// tokenVerifier verifies agent (and user) tokens from trusted external
	// OIDC issuers (#230); nil when none are configured.
	tokenVerifier *oidcverify.Verifier

	// MCP tool definition pinning, description injection screening, and
	// server-name typosquatting guard (#147).
	mcpTools *mcptools.Registry

	// Feature 3: NHI Discovery + ISPM
	nhiInventory *nhi.Inventory

	// Policy management
	policyPath string
	policyMu   sync.Mutex // serialises validate→persist→swap
}

// SetPolicyPath configures the file path used by PUT /v1/policy to persist
// policy changes so they survive engine restarts.
// SetPolicyPath records where policy is persisted and probes whether that
// location is actually writable, so PUT /v1/policy can report a read-only
// deployment as a deployment fact at startup rather than as a runtime error
// on the first attempt.
func (h *Handler) SetPolicyPath(path string) {
	h.policyPath = path
	if path == "" {
		h.policyWritable = false
		return
	}
	dir := filepath.Dir(path)
	probe, err := os.CreateTemp(dir, ".policy-writable-*")
	if err != nil {
		h.policyWritable = false
		log.Printf("policy updates disabled: %s is not writable (PUT /v1/policy will report 501)", dir)
		return
	}
	name := probe.Name()
	probe.Close()
	os.Remove(name)
	h.policyWritable = true
}

// anomalyTracker counts recent denials for each actor.
//
// Actor identifiers are stored as fixed-size fingerprints and the number of
// live actor buckets is bounded so attacker-controlled actor churn cannot grow
// this map indefinitely.
const defaultAnomalyActorCapacity = 4096

type anomalyTracker struct {
	mu        sync.Mutex
	buckets   map[actorStateKey][]time.Time
	threshold int
	window    time.Duration
	capacity  int
}

func newAnomalyTracker(threshold int, window time.Duration) *anomalyTracker {
	return newAnomalyTrackerWithCapacity(
		threshold,
		window,
		defaultAnomalyActorCapacity,
	)
}

func newAnomalyTrackerWithCapacity(
	threshold int,
	window time.Duration,
	capacity int,
) *anomalyTracker {
	if threshold <= 0 {
		threshold = 5
	}
	if window <= 0 {
		window = 60 * time.Second
	}
	if capacity <= 0 {
		capacity = defaultAnomalyActorCapacity
	}

	return &anomalyTracker{
		buckets:   make(map[actorStateKey][]time.Time),
		threshold: threshold,
		window:    window,
		capacity:  capacity,
	}
}

func pruneAnomalyTimes(times []time.Time, cutoff time.Time) []time.Time {
	filtered := times[:0]

	for _, t := range times {
		if t.After(cutoff) {
			filtered = append(filtered, t)
		}
	}

	return filtered
}

func (a *anomalyTracker) pruneExpiredLocked(cutoff time.Time) {
	for key, times := range a.buckets {
		filtered := pruneAnomalyTimes(times, cutoff)

		if len(filtered) == 0 {
			delete(a.buckets, key)
			continue
		}

		a.buckets[key] = filtered
	}
}

// record registers a denial for the actor and returns true if the spike
// threshold has been crossed within the sliding window.
func (a *anomalyTracker) record(actor string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-a.window)
	key := actorKey(actor)

	if times, ok := a.buckets[key]; ok {
		filtered := pruneAnomalyTimes(times, cutoff)
		filtered = append(filtered, now)

		// Once threshold timestamps are retained, older timestamps no longer
		// affect either the spike decision or the risk factor.
		if len(filtered) > a.threshold {
			filtered = filtered[len(filtered)-a.threshold:]
		}

		a.buckets[key] = filtered
		return len(filtered) >= a.threshold
	}

	// Only pay the O(n) global-prune cost when capacity is actually under
	// pressure.
	if len(a.buckets) >= a.capacity {
		a.pruneExpiredLocked(cutoff)
	}

	if len(a.buckets) >= a.capacity {
		// Do not evict another actor's still-live denial history merely to
		// admit attacker-controlled churn.
		actorStatePressureTotal.WithLabelValues(
			"anomaly_tracker",
			"reject",
		).Inc()

		return false
	}

	a.buckets[key] = []time.Time{now}

	return a.threshold <= 1
}

func (a *anomalyTracker) currentCount(actor string) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-a.window)
	key := actorKey(actor)

	if times, ok := a.buckets[key]; ok {
		filtered := pruneAnomalyTimes(times, cutoff)

		if len(filtered) == 0 {
			// This is the subtle leak the maintainer pointed out:
			// remove the key itself, not just its expired timestamps.
			delete(a.buckets, key)
			return 0
		}

		a.buckets[key] = filtered
		return len(filtered)
	}

	// A lookup miss must never create an empty bucket.
	if len(a.buckets) >= a.capacity {
		a.pruneExpiredLocked(cutoff)

		if len(a.buckets) >= a.capacity {
			// The cache is full of still-live actor histories. An unseen actor
			// is therefore treated conservatively instead of receiving an
			// anomaly count of zero.
			return a.threshold
		}
	}

	return 0
}

type EnforcementMode string

const (
	EnforcementModeEnforce EnforcementMode = "enforce"
	EnforcementModeShadow  EnforcementMode = "shadow"
)

// ParseEnforcementMode reads LELU_MODE. Anything it doesn't recognise means
// enforce.
func ParseEnforcementMode(v string) EnforcementMode {
	mode, _ := parseEnforcementMode(v)
	return mode
}

func parseEnforcementMode(v string) (mode EnforcementMode, recognized bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "shadow", "observe", "observation":
		return EnforcementModeShadow, true
	case "enforce", "":
		return EnforcementModeEnforce, true
	default:
		return EnforcementModeEnforce, false
	}
}

// DescribeEnforcementMode is the startup log line for a LELU_MODE value. It
// warns about a value the engine doesn't recognise, so a typo in "shadow"
// doesn't enforce unnoticed.
func DescribeEnforcementMode(v string) string {
	mode, recognized := parseEnforcementMode(v)
	switch {
	case !recognized:
		return fmt.Sprintf("WARNING: LELU_MODE=%q is not recognised (use enforce or shadow); enforcement mode: %s", v, mode)
	case mode == EnforcementModeShadow:
		return "enforcement mode: shadow — decisions are audited with shadow_mode=true and every call is let through"
	default:
		return "enforcement mode: enforce"
	}
}

type MissingConfidenceMode string

const (
	MissingConfidenceDeny     MissingConfidenceMode = "deny"
	MissingConfidenceReview   MissingConfidenceMode = "review"
	MissingConfidenceReadOnly MissingConfidenceMode = "read_only"
)

type ConfidenceConfig struct {
	AllowUnverifiedConfidence bool
	MissingSignalMode         MissingConfidenceMode
	// Consistency holds the thresholds and minimum sample count for a
	// lower-assurance consistency signal (#378). Zero values take the
	// defaults in the confidence package; a threshold below its log-prob
	// counterpart is raised to it.
	Consistency confidence.ConsistencyConfig
}

func (c ConfidenceConfig) withDefaults() ConfidenceConfig {
	if c.MissingSignalMode == "" {
		c.MissingSignalMode = MissingConfidenceDeny
	}
	// New has already rejected a config this fails on.
	if cc, err := c.Consistency.WithDefaults(); err == nil {
		c.Consistency = cc
	}
	return c
}

func ParseMissingConfidenceMode(v string) MissingConfidenceMode {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "deny", "":
		return MissingConfidenceDeny
	case "review", "human_review", "requires_human_review":
		return MissingConfidenceReview
	case "read_only", "readonly":
		return MissingConfidenceReadOnly
	default:
		return MissingConfidenceDeny
	}
}

// New constructs a Handler from its dependencies.
func New(
	eval *evaluator.Evaluator,
	tokenSvc *tokens.Service,
	confGate *confidence.Gate,
	auditWriter *audit.Writer,
	q *queue.Queue,
	apiKey string,
	confCfg ConfidenceConfig,
	mode EnforcementMode,
	incidentNotifier *incident.Notifier,
	rl *ratelimit.Limiter,
	fb *fallback.Strategy,
	tp *telemetry.Provider,
	db *sql.DB,
) (*Handler, error) {
	if _, err := confCfg.Consistency.WithDefaults(); err != nil {
		return nil, fmt.Errorf("confidence: %w", err)
	}
	if mode == "" {
		mode = EnforcementModeEnforce
	}
	var tracer trace.Tracer
	if tp != nil {
		tracer = tp.Tracer()
	}

	// Initialize enhanced observability components (Phase 1)
	agentTracer := observability.NewAgentTracer("lelu-engine")
	correlationMgr := observability.NewCorrelationManager()

	// Initialize behavioral analytics components (Phase 2)
	var reputationMgr *observability.ReputationManager
	var anomalyDetector *observability.AnomalyDetector
	var baselineMgr *observability.BaselineManager
	var alertMgr *observability.AlertManager

	var shadowDet *shadow.Detector
	var mcpToolReg *mcptools.Registry
	if db != nil {
		// Initialize Phase 2 components with database
		reputationMgr = observability.NewReputationManager(db, observability.DefaultReputationConfig())
		anomalyDetector = observability.NewAnomalyDetector(db, observability.DefaultAnomalyConfig())
		baselineMgr = observability.NewBaselineManager(db, observability.DefaultBaselineConfig())
		alertMgr = observability.NewAlertManager(db, observability.DefaultAlertConfig())

		var sdErr error
		shadowDet, sdErr = shadow.NewWithDB(db)
		if sdErr != nil {
			log.Printf("warning: shadow detector init failed: %v", sdErr)
		} else {
			log.Printf("shadow agent detector ready")
		}

		var mcpErr error
		mcpToolReg, mcpErr = mcptools.NewSQLite(db)
		if mcpErr != nil {
			log.Printf("warning: MCP tool registry SQLite init failed (falling back to in-memory): %v", mcpErr)
			mcpToolReg = mcptools.NewInMemory()
		} else {
			log.Printf("MCP tool pinning registry ready (SQLite)")
		}

		log.Printf("Phase 2 behavioral analytics initialized")
	} else {
		mcpToolReg = mcptools.NewInMemory()
		log.Printf("Phase 2 behavioral analytics disabled (no database)")
	}

	// Account-bound API key verification (optional — only active when
	// PLATFORM_URL is configured)
	advertiseAS := strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_ADVERTISE_AUTH_SERVER")), "true")
	if advertiseAS {
		log.Printf("WARNING: advertising as an OAuth authorization server (/.well-known/oauth-authorization-server). Any resource server that trusts this issuer will accept tokens minted by any holder of a Lelu credential, bounded only by the client's registered scope. There is no resource-owner consent step.")
	}

	var credStore *CredentialStore
	if entries, rErr := parseNamedCredentialList("LELU_REVIEWER_KEYS", os.Getenv("LELU_REVIEWER_KEYS")); rErr == nil && len(entries) > 0 {
		credStore = NewCredentialStore(&CredentialConfig{Reviewers: entries})
	}

	keyVerify := newKeyVerifierFromEnv()

	// External confidence auditor (optional — only active when API key configured)
	extAuditor := confidence.NewExternalAuditorFromEnv()
	var confScorer *confidence.Scorer
	var confEscalator *confidence.Escalator
	if extAuditor != nil {
		confScorer = confidence.NewScorer(0.3)
		confEscalator = confidence.NewEscalator(q)
		log.Printf("external confidence auditor enabled")
	}

	riskCfg, err := NewRiskConfigFromEnv()
	if err != nil {
		return nil, fmt.Errorf("risk config: %w", err)
	}
	// A HighBand threshold tuned under a floor that makes it inert is not an
	// error — the floor is the stricter of the two — but it must not be a
	// silent no-op either. See https://github.com/Lelu-ai/lelu/issues/54.
	for _, w := range riskCfg.InertThresholdWarnings() {
		log.Printf("risk config: %s", w)
	}

	injScreen, err := injection.NewScreenFromEnv(nil)
	if err != nil {
		return nil, fmt.Errorf("injection screen: %w", err)
	}
	if name := injScreen.Detector.Name(); name != injection.HeuristicBackend {
		log.Printf("injection screen: detectors=%s deny>=%.2f review>=%.2f", name, injScreen.Bands.Deny, injScreen.Bands.Review)
	}

	h := &Handler{
		injectionScreen:   injScreen,
		alignmentJudge:    alignment.Lexical{},
		verifiedActorMode: verifiedActorModeFromEnv(),
		eval:              eval,
		tokenSvc:          tokenSvc,
		confGate:          confGate,
		confCalibrator:    confidence.NewGateCalibrator(),
		riskModel:         newRiskModel(riskCfg),
		actorStat:         newActorStats(),
		audit:             auditWriter,
		queue:             q,
		apiKey:            apiKey,
		keyVerify:         keyVerify,
		credStore:         credStore,
		tokenOwners:       make(map[string]string),
		advertiseAS:       advertiseAS,
		metricsPublic:     strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_METRICS_PUBLIC")), "true"),
		legacyCompute:     strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_LEGACY_COMPUTE")), "true"),
		sessionTaint:      newSessionTaintStore(),
		confCfg:           confCfg.withDefaults(),
		mode:              mode,
		shadow:            newShadowStats(),
		incident:          incidentNotifier,
		anomaly:           newAnomalyTracker(5, 60*time.Second),
		rateLimit:         rl,
		fallback:          fb,
		tracer:            tracer,

		// Phase 1: Enhanced Observability
		agentTracer:    agentTracer,
		correlationMgr: correlationMgr,

		// Phase 2: Behavioral Analytics
		reputationMgr:   reputationMgr,
		anomalyDetector: anomalyDetector,
		baselineMgr:     baselineMgr,
		alertMgr:        alertMgr,

		shadowDetector: shadowDet,
		extAuditor:     extAuditor,
		confScorer:     confScorer,
		confEscalator:  confEscalator,
		mcpTools:       mcpToolReg,
	}

	// Under LELU_AUDIT_PAYLOAD_MODE=redact or hash, the review item's copy of
	// the args is redacted the way a reviewer still needs it (keys on the
	// redact list and secret shapes replaced, everything else shown), and
	// dropped once the item is resolved: from then on only the audit log
	// needs it, and the audit log follows its own mode.
	if q != nil && auditWriter != nil {
		if pol := auditWriter.PayloadPolicy(); pol.Mode() != audit.PayloadModeFull {
			q.SetArgsPrivacy(queue.ArgsPrivacy{Redact: pol.RedactArgs, ClearOnResolve: true})
		}
	}

	if auditWriter != nil {
		h.securityAudit = newSecurityAuditCoalescer(auditWriter.Log)
	}

	// Let the package-level audit metrics read this writer's counters.
	globalAuditWriter.Store(&auditCounters{w: auditWriter})
	globalReviewQueue.Store(&reviewQueueView{q: q})

	// Escalates reviews past their deadline: the rule's review_sla, or
	// LELU_REVIEW_ESCALATE_AFTER (approvals.go, #382).
	h.slack = slackInteractionsFromEnv(h.slackReviewerNames())
	h.teams = teamsBotFromEnv(h.slackReviewerNames())
	if h.teams != nil && h.teams.canSend() {
		if h.incident == nil {
			h.incident = incident.New(incident.Config{})
		}
		h.incident.SetTeamsBot(h.teams)
	}
	h.escalateAfter = reviewEscalateAfter()
	h.startReviewEscalation()

	return h, nil
}

// SetVault attaches an OAuth token vault to the handler after construction.
func (h *Handler) SetVault(v *vault.Service) {
	h.vaultSvc = v
}

// SetIdentityRegistry attaches the durable agent identity registry.
func (h *Handler) SetIdentityRegistry(r *identity.Registry) {
	h.identityReg = r
}

// SetMCPAuth attaches the MCP OAuth 2.1 authorization server.
func (h *Handler) SetMCPAuth(m *mcpauth.Server) {
	h.mcpAuth = m
}

// SetNHIInventory attaches the NHI discovery and ISPM inventory, wiring the
// active policy evaluator and MCP tool registry so posture checks (COMBO-01)
// inspect live policy scopes and rules.
func (h *Handler) SetNHIInventory(inv *nhi.Inventory) {
	h.nhiInventory = inv
	if inv != nil {
		if h.eval != nil {
			inv.SetPolicyProvider(h.eval)
		}
		if h.mcpTools != nil {
			inv.SetToolProvider(mcpToolNamesAdapter{reg: h.mcpTools})
		}
	}
}

// SetCredentialStore attaches role-separated credentials and strict-auth mode.
func (h *Handler) SetCredentialStore(store *CredentialStore, strict bool) {
	h.credStore = store
	h.strictAuth = strict
}

// LogAuthMode logs the effective human-review and authentication modes once,
// reflecting any CredentialStore attached via SetCredentialStore.
func (h *Handler) LogAuthMode() {
	h.authLogOnce.Do(func() {
		humanReviewLog, authModeLog := h.authModeSummary()
		log.Print(humanReviewLog)
		log.Print(authModeLog)
	})
}

func (h *Handler) authModeSummary() (humanReviewLog, authModeLog string) {
	var agents, reviewers []string
	var hasAdmin bool
	if h.credStore != nil {
		agents = h.credStore.AgentNames()
		reviewers = h.credStore.ReviewerNames()
		hasAdmin = h.credStore.HasAdmin()
	}

	if len(reviewers) > 0 {
		humanReviewLog = fmt.Sprintf("human review: reviewer credentials configured for %s — resolver identity is taken from the credential", strings.Join(reviewers, ", "))
	} else {
		humanReviewLog = "WARNING: human review has no reviewer credentials (LELU_REVIEWER_KEYS and LELU_REVIEWER_KEY_HASHES unset) — human review approvals will be refused until LELU_REVIEWER_KEYS or LELU_REVIEWER_KEY_HASHES is configured."
	}

	hasRoleKeys := len(agents) > 0 || len(reviewers) > 0 || hasAdmin
	hasLegacyAPIKey := !h.strictAuth && h.apiKey != ""
	hasPrimaryAuth := len(agents) > 0 || hasAdmin || hasLegacyAPIKey
	devInsecure := !h.strictAuth && strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_DEV_INSECURE")), "true")

	formatRoleSummary := func() string {
		agentPart := "agents: none"
		if len(agents) > 0 {
			agentPart = "agents: " + strings.Join(agents, ", ")
		}
		reviewerPart := "reviewers: none"
		if len(reviewers) > 0 {
			reviewerPart = "reviewers: " + strings.Join(reviewers, ", ")
		}
		adminPart := "admin key unset"
		if hasAdmin {
			adminPart = "admin key set"
		}
		strictPart := "non-strict"
		if h.strictAuth {
			strictPart = "strict"
		} else if hasLegacyAPIKey {
			strictPart = "non-strict; legacy API_KEY also active"
		}
		return fmt.Sprintf("%s; %s; %s; %s", agentPart, reviewerPart, adminPart, strictPart)
	}

	switch {
	case h.keyVerify != nil && hasRoleKeys:
		authModeLog = fmt.Sprintf("auth mode: platform key verification enabled (account-bound lelu_sk_ keys accepted; per-principal authorization active) with role-separated keys (%s)", formatRoleSummary())
	case h.keyVerify != nil:
		authModeLog = "auth mode: platform key verification enabled (account-bound lelu_sk_ keys accepted; per-principal authorization active)"
	case !hasPrimaryAuth && devInsecure:
		if len(reviewers) > 0 {
			authModeLog = fmt.Sprintf("auth mode: unauthenticated dev bypass (LELU_DEV_INSECURE=true) — reviewer keys configured (%s), but every other caller has full admin authority", formatRoleSummary())
		} else {
			authModeLog = "auth mode: unauthenticated dev bypass (LELU_DEV_INSECURE=true) — every caller has full admin authority"
		}
	case hasPrimaryAuth && hasRoleKeys:
		authModeLog = fmt.Sprintf("auth mode: role-separated keys (%s)", formatRoleSummary())
	case hasRoleKeys:
		authModeLog = fmt.Sprintf("auth mode: reviewer-only (%s; non-reviewer routes fail closed)", formatRoleSummary())
	case hasLegacyAPIKey:
		authModeLog = "auth mode: single static admin credential (PLATFORM_URL unset) — every authenticated caller has full admin authority and per-principal checks are inactive"
	default:
		authModeLog = "auth mode: fail-closed (no active credentials configured — requests will be rejected)"
	}

	return humanReviewLog, authModeLog
}

// Shutdown gracefully shuts down the handler and its components
func (h *Handler) Shutdown() {
	// Write the coalesced 401/429 counts still pending; the caller closes
	// the audit writer after this returns.
	h.securityAudit.close()
	if h.reputationMgr != nil {
		h.reputationMgr.Shutdown()
	}
}

// RegisterRoutes attaches all engine endpoints to mux, wrapped in the
// central default-deny route authorization policy.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	h.LogAuthMode()
	h.registerRoutesOn(&policyMux{handler: h, inner: mux})
}

func (h *Handler) registerRoutesOn(mux routeRegistrar) {
	mux.HandleFunc("POST /v1/authorize", h.handleAuthorize)
	mux.HandleFunc("POST /v1/agent/authorize", h.handleAgentAuthorize)
	mux.HandleFunc("POST /v1/agent/delegate", h.handleAgentDelegate) // multi-agent delegation
	// External taint signal (#216), e.g. from the MCP proxy's output scan.
	mux.HandleFunc("POST /v1/sessions/{session_id}/taint", h.handleSessionTaint)
	mux.HandleFunc("POST /v1/simulator/replay", h.handleSimulatorReplay)
	mux.HandleFunc("GET /v1/shadow/summary", h.handleShadowSummary)
	mux.HandleFunc("POST /v1/tokens/mint", h.handleMintToken)
	mux.HandleFunc("DELETE /v1/tokens/{tokenID}", h.handleRevokeToken)

	// Phase 2 — Human approval queue
	mux.HandleFunc("GET /v1/queue/pending", h.handleQueueList)
	mux.HandleFunc("GET /v1/queue/{id}", h.handleQueueGet)
	mux.HandleFunc("GET /v1/queue/{id}/wait", h.handleQueueWait)
	mux.HandleFunc("POST /v1/queue/{id}/approve", h.handleQueueApprove)
	mux.HandleFunc("POST /v1/queue/{id}/deny", h.handleQueueDeny)
	mux.HandleFunc("POST /v1/queue/{id}/redeem", h.handleQueueRedeem)
	mux.HandleFunc("POST /v1/queue/{id}/executed", h.handleQueueExecuted)
	mux.HandleFunc("POST "+slackInteractionsPath, h.handleSlackInteraction)
	mux.HandleFunc("POST "+teamsMessagesPath, h.handleTeamsMessages)
	mux.HandleFunc("GET /v1/grants", h.handleGrantList)
	mux.HandleFunc("DELETE /v1/grants/{id}", h.handleGrantRevoke)

	// Output scanning — indirect injection defense
	mux.HandleFunc("POST /v1/scan/output", h.handleScanOutput)

	// MCP tool definition pinning, description injection scan, and typosquat guard (#147)
	mux.HandleFunc("POST /v1/mcp/tools/check", h.handleMCPToolCheck)
	mux.HandleFunc("POST /v1/mcp/tools/visible", h.handleMCPToolsVisible)
	mux.HandleFunc("GET /v1/mcp/tools", h.handleMCPToolList)
	mux.HandleFunc("POST /v1/mcp/tools/accept", h.handleMCPToolAccept)
	mux.HandleFunc("POST /v1/mcp/servers/trust", h.handleMCPServerTrust)
	mux.HandleFunc("GET /v1/mcp/servers", h.handleMCPServerList)

	// Policy management (admin API key required)
	mux.HandleFunc("GET /v1/policy", h.handlePolicyGet)
	mux.HandleFunc("PUT /v1/policy", h.handlePolicyPut)
	mux.HandleFunc("POST /v1/policy/validate", h.handlePolicyValidate)

	// Phase 2 — Behavioral Analytics API
	mux.HandleFunc("GET /v1/analytics/reputation/{agentID}", h.handleGetReputation)
	mux.HandleFunc("GET /v1/analytics/reputation", h.handleListReputations)
	mux.HandleFunc("GET /v1/analytics/anomalies/{agentID}", h.handleGetAnomalies)
	mux.HandleFunc("GET /v1/analytics/baseline/{agentID}", h.handleGetBaseline)
	mux.HandleFunc("POST /v1/analytics/baseline/{agentID}/refresh", h.handleRefreshBaseline)
	mux.HandleFunc("GET /v1/analytics/alerts", h.handleGetAlerts)
	mux.HandleFunc("POST /v1/analytics/alerts/{alertID}/acknowledge", h.handleAcknowledgeAlert)
	mux.HandleFunc("POST /v1/analytics/alerts/{alertID}/resolve", h.handleResolveAlert)

	mux.HandleFunc("GET /v1/fallback/status", h.handleFallbackStatus)
	mux.HandleFunc("GET /healthz", h.handleHealth)
	// /metrics names agents, actions and volumes, so it sits behind auth like
	// everything else. It is also the only place an operator can currently
	// see the audit pipeline's drop counters, which is a reason to keep it
	// reachable — not a reason to keep it anonymous. Set
	// LELU_METRICS_PUBLIC=true for a scrape path that cannot present a
	// credential (in which case bind it somewhere only your scraper reaches).
	mux.Handle("GET /metrics", promhttp.Handler())

	// OAuth Token Vault
	mux.HandleFunc("POST /v1/vault/store", h.handleVaultStore)
	mux.HandleFunc("GET /v1/vault/token", h.handleVaultGetToken)
	mux.HandleFunc("POST /v1/vault/inject", h.handleVaultInject)
	mux.HandleFunc("DELETE /v1/vault/credential", h.handleVaultRevoke)
	mux.HandleFunc("GET /v1/vault/list", h.handleVaultList)
	mux.HandleFunc("GET /v1/vault/providers", h.handleVaultProviders)

	// Feature 2: Durable Agent Identity (requires API key)
	mux.HandleFunc("POST /v1/agents", h.handleRegisterAgent)
	mux.HandleFunc("GET /v1/agents", h.handleListAgents)
	mux.HandleFunc("GET /v1/agents/{agentID}", h.handleGetAgent)
	mux.HandleFunc("DELETE /v1/agents/{agentID}", h.handleRevokeAgent)
	mux.HandleFunc("POST /v1/agents/{agentID}/suspend", h.handleSuspendAgent)
	mux.HandleFunc("POST /v1/agents/{agentID}/token", h.handleIssueAgentToken)

	// Feature 2: OIDC discovery + JWKS (public — no API key)
	// JWKS is always published: audit receipts are signed with this key and a
	// receipt nobody can verify is not evidence. Publishing a public key is
	// also the one thing here with no third-party consequence.
	mux.HandleFunc("GET /.well-known/jwks.json", h.handleJWKS)

	// The authorization-server documents are gated. Publishing them tells any
	// MCP resource server that Lelu is an authorization server it may trust,
	// and a resource server that takes that at face value will accept any
	// token this engine signs. Until an authorization here represents a
	// resource owner's decision — there is no consent step, only
	// authentication — the blast radius of that advertisement lands on third
	// parties rather than on this deployment, so it is opt-in rather than
	// automatic. Scope binding (see mcpauth.grantableScope) reduces what such
	// a token can claim; it does not make the advertisement consented.
	//
	// See Nate Howard's follow-up on finding #1.
	if h.advertiseAS {
		mux.HandleFunc("GET /.well-known/openid-configuration", h.handleOIDCDiscovery)
		mux.HandleFunc("GET /.well-known/oauth-authorization-server", h.handleMCPAuthServerMeta)
		mux.HandleFunc("GET /.well-known/oauth-protected-resource", h.handleMCPProtectedResourceMeta)
	}

	// Feature 2: MCP OAuth 2.1 endpoints (public — clients use their own auth)
	if h.mcpAuth != nil {
		h.mcpAuth.RegisterRoutesOn(mux)
	}

	// Feature 3: NHI Discovery + ISPM (requires API key)
	mux.HandleFunc("GET /v1/nhi", h.handleNHIList)
	mux.HandleFunc("GET /v1/nhi/inventory", h.handleNHIList)
	mux.HandleFunc("POST /v1/nhi/inventory", h.handleNHIReport)
	mux.HandleFunc("GET /v1/nhi/inventory/{id}", h.handleNHIGet)
	mux.HandleFunc("GET /v1/nhi/risks", h.handleNHITopRisks)
	mux.HandleFunc("POST /v1/nhi/scan", h.handleNHIScan)
	mux.HandleFunc("GET /v1/nhi/stats", h.handleNHIStats)
}

// ─── HTTP Server constructor ─────────────────────────────────────────────────

// NewHTTPServer builds a configured *http.Server ready to call ListenAndServe.
func NewHTTPServer(addr string, handler *Handler) *http.Server {
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	return &http.Server{
		Addr:         addr,
		Handler:      logging(bodyLimit(maxBodyBytes())(handler.authMiddleware(mux))),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
}

// ─── Middleware ───────────────────────────────────────────────────────────────

// responseRecorder intercepts the status code for metrics
type responseRecorder struct {
	http.ResponseWriter
	statusCode int
}

func (rec *responseRecorder) WriteHeader(statusCode int) {
	rec.statusCode = statusCode
	rec.ResponseWriter.WriteHeader(statusCode)
}

// Unwrap lets http.ResponseController reach the underlying ResponseWriter.
// Without it, SetWriteDeadline and SetReadDeadline on any request passing
// through the logging middleware (every request) return ErrNotSupported and
// change nothing, so the long-poll wait could not extend the server's 10 s
// timeouts and the client got an empty reply.
func (rec *responseRecorder) Unwrap() http.ResponseWriter {
	return rec.ResponseWriter
}

// defaultMaxBodyBytes caps the size of request bodies the engine will read.
// Every JSON handler decodes with json.NewDecoder(r.Body) and the prompt-injection
// scanner then runs O(n·m) work (Levenshtein over each bi/trigram × ~84 patterns)
// over the payload, so an unbounded body is a cheap CPU/memory amplification vector
// that ReadTimeout alone does not cap. 256 KiB is generous for auth requests and
// policy documents while eliminating the amplification.
const defaultMaxBodyBytes int64 = 256 << 10 // 256 KiB

// maxBodyBytes returns the request body limit, overridable via LELU_MAX_BODY_BYTES
// (a positive byte count) for operators whose endpoints legitimately need more.
func maxBodyBytes() int64 {
	if v := strings.TrimSpace(os.Getenv("LELU_MAX_BODY_BYTES")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return defaultMaxBodyBytes
}

// bodyLimit caps request body size to prevent DoS via oversized payloads. Requests
// that declare an over-limit Content-Length are rejected up front with 413; for
// chunked or unknown-length bodies, http.MaxBytesReader caps the bytes any handler
// (and the injection scanner) can read, so the decode fails before large work runs.
func bodyLimit(limit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > limit {
				writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
				return
			}
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (h *Handler) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip auth for health check, metrics, OIDC/MCP discovery, and the
		// OAuth token endpoint — the last one is protected by the OAuth
		// client's own PKCE verifier, client_secret, or refresh_token, which
		// is a separate, legitimate credential from a Lelu API key, and
		// requiring both would break the standard flow for a client that's
		// already been through /oauth/authorize.
		//
		// /oauth/revoke and /oauth/introspect skip it for the same reason as
		// /oauth/token: both carry their own credential (a token in hand for
		// revocation, per RFC 7009; client_secret for introspection, per RFC
		// 7662), and a resource server checking whether a token is still live
		// is not a party that holds a Lelu API key.
		//
		// /oauth/clients and /oauth/authorize deliberately do NOT skip auth:
		// with no gate here, anyone with network access could register a
		// client and get a code issued with no credential at all, then
		// exchange it for an RS256 JWT signed by Lelu's identity key — Lelu
		// itself would reject that token, but any external MCP resource
		// server that trusts Lelu as an issuer via /.well-known/jwks.json
		// would not. Both endpoints now require the same Bearer credential
		// as everything else — only someone who already has Lelu access can
		// mint a new OAuth client or get a code issued at all. See Nate
		// Howard's review, finding #1 — the only unauthenticated one.
		// /healthz answers everyone, so container and load-balancer probes
		// need no key. A valid credential, if one is presented, is attached
		// so handleHealth can return the detailed body; an invalid one is
		// ignored rather than rejected, because a probe that starts failing
		// on a stale header would take a healthy engine out of rotation.
		if r.URL.Path == "/healthz" {
			if p, ok := h.healthPrincipal(r); ok {
				r = r.WithContext(withPrincipal(r.Context(), p))
			}
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/.well-known/") ||
			r.URL.Path == "/oauth/token" ||
			r.URL.Path == "/oauth/revoke" ||
			r.URL.Path == "/oauth/introspect" {
			next.ServeHTTP(w, r)
			return
		}
		// Slack's button callbacks carry no Lelu credential; the handler
		// authenticates them by Slack's request signature instead, and
		// answers 404 when LELU_SLACK_SIGNING_SECRET is unset.
		// The same for the Teams bot, authenticated by the Bot Framework's
		// JWT, and 404 when LELU_TEAMS_APP_ID is unset.
		if r.URL.Path == slackInteractionsPath || r.URL.Path == teamsMessagesPath {
			next.ServeHTTP(w, r)
			return
		}
		// /metrics is authenticated unless explicitly published. It exposes
		// agent identifiers, action names and request volumes.
		if r.URL.Path == "/metrics" && h.metricsPublic {
			next.ServeHTTP(w, r)
			return
		}

		authHeader := r.Header.Get("Authorization")
		bearerToken, hasBearer := strings.CutPrefix(authHeader, "Bearer ")
		bearerToken = strings.TrimSpace(bearerToken)

		// X-Lelu-Reviewer-Key header: accepted standalone on any reviewer route,
		// and also accepted alongside a Bearer token on /approve or /deny so
		// existing SDK callers (approveQueueItem({ reviewerKey })) keep working.
		if revKey := strings.TrimSpace(r.Header.Get(reviewerHeader)); revKey != "" {
			isResolveRoute := strings.HasSuffix(r.URL.Path, "/approve") || strings.HasSuffix(r.URL.Path, "/deny")
			if !hasBearer || isResolveRoute {
				if name, ok := h.reviewerFromRequest(r); ok {
					r = r.WithContext(withPrincipal(r.Context(), Principal{
						Class:          ClassReviewer,
						CredentialName: name,
						CredentialID:   credentialID("reviewer", revKey),
					}))
					next.ServeHTTP(w, r)
					return
				}
			}
		}

		// Fail closed when no primary authentication is configured. The
		// unauthenticated dev bypass is only allowed when LELU_STRICT_AUTH is
		// false and the operator explicitly opts in via LELU_DEV_INSECURE.
		hasPrimaryAuth := (h.credStore != nil && (len(h.credStore.AgentNames()) > 0 || h.credStore.HasAdmin())) ||
			(!h.strictAuth && h.apiKey != "") ||
			h.keyVerify != nil

		if !hasPrimaryAuth {
			if !h.strictAuth && strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_DEV_INSECURE")), "true") {
				r = r.WithContext(withPrincipal(r.Context(), Principal{IsStaticAdminKey: true, CredentialID: "dev-insecure"}))
				next.ServeHTTP(w, r)
				return
			}
			// If only reviewer credentials are configured (no agent/admin/API_KEY),
			// allow Bearer reviewer keys to reach reviewer routes; everything else
			// fails closed.
			if h.credStore != nil && len(h.credStore.ReviewerNames()) > 0 && hasBearer && bearerToken != "" {
				if p, ok := h.credStore.Resolve(bearerToken); ok {
					r = r.WithContext(withPrincipal(r.Context(), p))
					next.ServeHTTP(w, r)
					return
				}
				h.auditAuthFailed(r)
				writeError(w, http.StatusUnauthorized, "unauthorized: invalid or missing credential")
				return
			}
			writeError(w, http.StatusInternalServerError,
				"server misconfigured: API key is required (set LELU_DEV_INSECURE=true for local dev)")
			return
		}

		// Role-separated credentials (agent, reviewer, admin).
		if h.credStore != nil && hasBearer && bearerToken != "" {
			if p, ok := h.credStore.Resolve(bearerToken); ok {
				r = r.WithContext(withPrincipal(r.Context(), p))
				next.ServeHTTP(w, r)
				return
			}
		}

		// Legacy static API_KEY (disabled when LELU_STRICT_AUTH=true).
		if !h.strictAuth && h.apiKey != "" {
			expected := "Bearer " + h.apiKey
			// Constant-time comparison to avoid leaking the key via response timing.
			if subtle.ConstantTimeCompare([]byte(authHeader), []byte(expected)) == 1 {
				r = r.WithContext(withPrincipal(r.Context(), Principal{IsStaticAdminKey: true, CredentialID: credentialID("static", h.apiKey)}))
				next.ServeHTTP(w, r)
				return
			}
		}

		// Account-bound keys (lelu_sk_…) resolved against the platform key store.
		if h.keyVerify != nil && hasBearer && strings.HasPrefix(bearerToken, "lelu_sk_") {
			if userID, valid := h.keyVerify.verify(r.Context(), bearerToken); valid {
				r = r.WithContext(withPrincipal(r.Context(), Principal{UserID: userID, CredentialID: credentialID("key", bearerToken)}))
				next.ServeHTTP(w, r)
				return
			}
		}

		h.auditAuthFailed(r)
		writeError(w, http.StatusUnauthorized, "unauthorized: invalid or missing credential")
	})
}

// healthPrincipal resolves the credential on a /healthz request, if it
// carries one this engine would accept on any other route. It never fails
// the request: a missing or invalid credential just means the caller is
// anonymous and gets liveness only.
func (h *Handler) healthPrincipal(r *http.Request) (Principal, bool) {
	if revKey := strings.TrimSpace(r.Header.Get(reviewerHeader)); revKey != "" {
		if name, ok := h.reviewerFromRequest(r); ok {
			return Principal{Class: ClassReviewer, CredentialName: name, CredentialID: credentialID("reviewer", revKey)}, true
		}
	}

	hasPrimaryAuth := (h.credStore != nil && (len(h.credStore.AgentNames()) > 0 || h.credStore.HasAdmin())) ||
		(!h.strictAuth && h.apiKey != "") ||
		h.keyVerify != nil
	// With no primary auth and the dev bypass on, every route treats every
	// caller as the admin, so there is nothing left to hide here.
	if !hasPrimaryAuth && !h.strictAuth && strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_DEV_INSECURE")), "true") {
		return Principal{IsStaticAdminKey: true, CredentialID: "dev-insecure"}, true
	}

	authHeader := r.Header.Get("Authorization")
	bearerToken, hasBearer := strings.CutPrefix(authHeader, "Bearer ")
	bearerToken = strings.TrimSpace(bearerToken)
	if !hasBearer || bearerToken == "" {
		return Principal{}, false
	}
	if h.credStore != nil {
		if p, ok := h.credStore.Resolve(bearerToken); ok {
			return p, true
		}
	}
	if !h.strictAuth && h.apiKey != "" &&
		subtle.ConstantTimeCompare([]byte(authHeader), []byte("Bearer "+h.apiKey)) == 1 {
		return Principal{IsStaticAdminKey: true, CredentialID: credentialID("static", h.apiKey)}, true
	}
	if h.keyVerify != nil && strings.HasPrefix(bearerToken, "lelu_sk_") {
		if userID, valid := h.keyVerify.verify(r.Context(), bearerToken); valid {
			return Principal{UserID: userID, CredentialID: credentialID("key", bearerToken)}, true
		}
	}
	return Principal{}, false
}

func logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		rec := &responseRecorder{
			ResponseWriter: w,
			statusCode:     http.StatusOK,
		}

		next.ServeHTTP(rec, r)

		duration := time.Since(start).Seconds()

		// Record metrics
		httpRequestsTotal.WithLabelValues(r.Method, r.URL.Path, fmt.Sprintf("%d", rec.statusCode)).Inc()
		httpRequestDuration.WithLabelValues(r.Method, r.URL.Path).Observe(duration)
		log.Printf("%s %s %d %.2fms", r.Method, r.URL.Path, rec.statusCode, ms(start))
	})
}
