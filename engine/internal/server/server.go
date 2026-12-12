// Package server exposes the Auth Permission Engine over HTTP/JSON and,
// once proto stubs are generated via `make generate`, over gRPC as well.
// The HTTP layer is production-ready from day one; gRPC is wired in Phase 2.
package server

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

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
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/ratelimit"
	"github.com/lelu-ai/lelu/engine/internal/shadow"
	"github.com/lelu-ai/lelu/engine/internal/simulate"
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
)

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

func init() { globalAuditWriter.Store(&auditCounters{}) }

// ─── Handler ──────────────────────────────────────────────────────────────────

// Handler wires all engine sub-services into HTTP endpoints.
type Handler struct {
	eval      *evaluator.Evaluator
	tokenSvc  *tokens.Service
	confGate  *confidence.Gate
	riskModel *riskModel
	actorStat *actorStats
	audit     *audit.Writer

	// securityAudit coalesces the audit events for 401 and 429 rejections,
	// which an unauthenticated caller can trigger at will. See
	// security_audit.go.
	securityAudit *securityAuditCoalescer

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
	// requireVerifiedActor rejects agent requests whose actor isn't proven
	// by an agent token or a named agent key (LELU_REQUIRE_VERIFIED_ACTOR).
	requireVerifiedActor bool

	// tokenOwners maps minted JIT token IDs to the CredentialID of the agent
	// that minted them, so an agent can only revoke its own tokens.
	tokenOwnersMu sync.Mutex
	tokenOwners   map[string]string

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

func ParseEnforcementMode(v string) EnforcementMode {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "shadow", "observe", "observation":
		return EnforcementModeShadow
	case "enforce", "":
		fallthrough
	default:
		return EnforcementModeEnforce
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
}

func (c ConfidenceConfig) withDefaults() ConfidenceConfig {
	if c.MissingSignalMode == "" {
		c.MissingSignalMode = MissingConfidenceDeny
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

	h := &Handler{
		requireVerifiedActor: requireVerifiedActorFromEnv(),
		eval:                 eval,
		tokenSvc:             tokenSvc,
		confGate:             confGate,
		confCalibrator:       confidence.NewGateCalibrator(),
		riskModel:            newRiskModel(riskCfg),
		actorStat:            newActorStats(),
		audit:                auditWriter,
		queue:                q,
		apiKey:               apiKey,
		keyVerify:            keyVerify,
		credStore:            credStore,
		tokenOwners:          make(map[string]string),
		advertiseAS:          advertiseAS,
		metricsPublic:        strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_METRICS_PUBLIC")), "true"),
		legacyCompute:        strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_LEGACY_COMPUTE")), "true"),
		sessionTaint:         newSessionTaintStore(),
		confCfg:              confCfg.withDefaults(),
		mode:                 mode,
		shadow:               newShadowStats(),
		incident:             incidentNotifier,
		anomaly:              newAnomalyTracker(5, 60*time.Second),
		rateLimit:            rl,
		fallback:             fb,
		tracer:               tracer,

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

	// Off unless LELU_REVIEW_ESCALATE_AFTER is set (approvals.go).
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

// SetNHIInventory attaches the NHI discovery and ISPM inventory.
func (h *Handler) SetNHIInventory(inv *nhi.Inventory) {
	h.nhiInventory = inv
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
	mux.HandleFunc("GET /v1/nhi/inventory", h.handleNHIList)
	mux.HandleFunc("GET /v1/nhi/inventory/{id}", h.handleNHIGet)
	mux.HandleFunc("GET /v1/nhi/risks", h.handleNHITopRisks)
	mux.HandleFunc("POST /v1/nhi/scan", h.handleNHIScan)
	mux.HandleFunc("GET /v1/nhi/stats", h.handleNHIStats)
}

// ─── Authorize ────────────────────────────────────────────────────────────────

type authorizeRequest struct {
	TenantID string            `json:"tenant_id"`
	UserID   string            `json:"user_id"`
	Action   string            `json:"action"`
	Resource map[string]string `json:"resource"`
}

type authorizeResponse struct {
	Allowed          bool   `json:"allowed"`
	Reason           string `json:"reason"`
	TraceID          string `json:"trace_id"`
	ShadowMode       bool   `json:"shadow_mode,omitempty"`
	WouldHaveAllowed *bool  `json:"would_have_allowed,omitempty"`
	WouldHaveReason  string `json:"would_have_reason,omitempty"`
}

func (h *Handler) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var req authorizeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// See the identical override in handleAgentAuthorize — a platform-
	// verified key's UserID is the trust boundary, not the self-reported
	// TenantID in the body. See Nate Howard's review, finding #2.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	if key := rateLimitKey(r.Context(), req.TenantID); h.rateLimit != nil && !h.rateLimit.AllowAuth(key) {
		h.writeRateLimitedAudited(w, r, key, "authorize", h.rateLimit.AuthRetryAfter(key))
		return
	}

	dec, err := h.eval.Evaluate(r.Context(), evaluator.AuthRequest{
		TenantID: req.TenantID,
		UserID:   req.UserID,
		Action:   req.Action,
		Resource: req.Resource,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	traceID := audit.NewTraceID()
	h.audit.LogDecision(r.Context(), req.TenantID, req.UserID, req.Action, req.Resource, dec.Allowed, dec.Reason, 0, ms(start))

	authDecisionsTotal.WithLabelValues("human", fmt.Sprintf("%t", dec.Allowed)).Inc()

	allowed := dec.Allowed
	reason := dec.Reason
	var wouldHaveAllowed *bool
	var wouldHaveReason string
	shadowMode := false
	if h.mode == EnforcementModeShadow {
		shadowMode = true
		wouldHaveAllowed = boolPtr(dec.Allowed)
		wouldHaveReason = dec.Reason
		h.shadow.record(outcomeFrom(dec.Allowed, false))
		allowed = true
		reason = "shadow mode: action allowed (observation only)"
	}
	h.notifyIncident(r.Context(), incident.Event{
		Type:                "authorization.denied",
		Severity:            "high",
		TenantID:            req.TenantID,
		Actor:               req.UserID,
		Action:              req.Action,
		TraceID:             traceID,
		Reason:              dec.Reason,
		Decision:            decisionString(allowed, false),
		RequiresHumanReview: false,
		Resource:            req.Resource,
	}, allowed, false)

	writeJSON(w, http.StatusOK, authorizeResponse{
		Allowed:          allowed,
		Reason:           reason,
		TraceID:          traceID,
		ShadowMode:       shadowMode,
		WouldHaveAllowed: wouldHaveAllowed,
		WouldHaveReason:  wouldHaveReason,
	})
}

// ─── Agent Authorize ─────────────────────────────────────────────────────────

type agentAuthorizeRequest struct {
	TenantID   string             `json:"tenant_id"`
	Actor      string             `json:"actor"`
	Action     string             `json:"action"`
	Resource   map[string]string  `json:"resource"`
	Confidence *float64           `json:"confidence,omitempty"`
	Signal     *confidence.Signal `json:"confidence_signal,omitempty"`
	ActingFor  string             `json:"acting_for"`
	Scope      string             `json:"scope"`
	// SessionID groups calls from one agent session for session taint
	// (#151). Optional and chosen by the caller.
	SessionID string `json:"session_id,omitempty"`
	// Args are structured call arguments forwarded to Rego as input.args.
	Args map[string]interface{} `json:"args,omitempty"`
	// MCPTool optionally carries the MCP tool definition (name, title,
	// description, inputSchema, outputSchema, annotations) for pinning, drift
	// detection, description injection scanning, and server typosquat checks.
	MCPTool *mcptools.ToolDefinition `json:"mcp_tool,omitempty"`
	// ValueLabels carries dataflow labels ("untrusted", "secret") detected
	// in call arguments by the MCP proxy (#219).
	ValueLabels []string `json:"value_labels,omitempty"`
	// CanaryTriggered is true when a proxy canary token from an untrusted
	// tool output appeared in the call's arguments (#219).
	CanaryTriggered bool `json:"canary_triggered,omitempty"`

	// injectionReview is set by checkPromptInjection when the screen found a
	// low-confidence injection signal. The request still goes through the
	// policy pipeline, which then requires human review at least. Never
	// decoded from the request body.
	injectionReview *injection.Result

	// Set by resolveAgentActor (actor_binding.go); never decoded from the
	// request body. actorVerified: a signed agent token or a named agent key
	// proves the actor. policyScope: the agent_scopes name from the verified
	// agent's registry entry, if any.
	identityResolved bool
	actorVerified    bool
	policyScope      string
}

type agentAuthorizeResponse struct {
	Allowed             bool   `json:"allowed"`
	Reason              string `json:"reason"`
	TraceID             string `json:"trace_id"`
	DowngradedScope     string `json:"downgraded_scope,omitempty"`
	EffectiveScope      string `json:"effective_scope,omitempty"`
	RequiresHumanReview bool   `json:"requires_human_review"`
	// ActorVerified is true only when Actor came from a signed WorkloadToken
	// (X-Lelu-Agent-Token) validated against the identity registry, not from
	// the self-reported "actor" field in the request body. Unlike
	// ProviderSignalPresent below, this one is a real cryptographic check,
	// not just "a well-formed value was present" — named to reflect that
	// difference, not to match it.
	ActorVerified bool `json:"actor_verified"`
	// ReviewID is the queue item ID when RequiresHumanReview is true — the
	// caller needs this to poll GET /v1/queue/{id}, long-poll
	// /v1/queue/{id}/wait, or resolve it via approve/deny. Without it, a
	// human_review decision is unaddressable: nothing to poll or resolve.
	ReviewID             string   `json:"review_id,omitempty"`
	ConfidenceUsed       float64  `json:"confidence_used"`
	RawConfidence        *float64 `json:"raw_confidence,omitempty"`
	CalibratedConfidence *float64 `json:"calibrated_confidence,omitempty"`
	TrustTier            string   `json:"trust_tier,omitempty"`
	// ProviderSignalPresent is true only when ConfidenceUsed came from a
	// caller-submitted confidence_signal (confidence.ExtractScore) rather
	// than the AllowUnverifiedConfidence self-reported fallback or a missing
	// signal. Deliberately not called "verified": Lelu never calls the
	// provider itself to confirm token_logprobs/token_probabilities actually
	// came from a real API response — it only checks the shape is
	// well-formed for providers that can expose it (rejects it outright for
	// Anthropic, which never exposes it at all). A caller can still submit
	// fabricated numbers shaped like a real signal for OpenAI/Bedrock and
	// this will be true. Was named ConfidenceVerified until Nate Howard's
	// review pointed out that name claimed more than the check establishes.
	ProviderSignalPresent bool    `json:"provider_signal_present"`
	RiskScore             float64 `json:"risk_score,omitempty"`
	RiskCriticality       float64 `json:"risk_criticality,omitempty"`
	// RiskCriticalitySource says where risk_criticality came from: policy,
	// annotation, keyword or default (#251).
	RiskCriticalitySource        string  `json:"risk_criticality_source,omitempty"`
	RiskReliability              float64 `json:"risk_reliability,omitempty"`
	RiskAnomalyFactor            float64 `json:"risk_anomaly_factor,omitempty"`
	ShadowMode                   bool    `json:"shadow_mode,omitempty"`
	WouldHaveAllowed             *bool   `json:"would_have_allowed,omitempty"`
	WouldHaveReason              string  `json:"would_have_reason,omitempty"`
	WouldHaveRequiresHumanReview *bool   `json:"would_have_requires_human_review,omitempty"`
	// Redirect is set when the engine routes the call to a safe alternative.
	// Allowed is false alongside it: the original action must not run, the
	// redirect's tool runs instead (#115).
	Redirect *computeRedirect `json:"redirect,omitempty"`
	// Compute, SafeTool and SafeArgs are the older form of Redirect, kept so
	// existing SDKs keep recognising a compute decision. Deprecated: read
	// Redirect.
	Compute  bool                   `json:"compute,omitempty"`
	SafeTool string                 `json:"safe_tool,omitempty"`
	SafeArgs map[string]interface{} `json:"safe_args,omitempty"`
	// Forensic fields for tamper-proof audit trails.
	InputHash    string `json:"input_hash,omitempty"`
	OutputHash   string `json:"output_hash,omitempty"`
	PolicyDigest string `json:"policy_digest,omitempty"`
	// MCP tool pinning / drift fields — present when mcp_tool was supplied.
	MCPToolHash       string   `json:"mcp_tool_hash,omitempty"`
	MCPPinStatus      string   `json:"mcp_pin_status,omitempty"`
	MCPChangedFields  []string `json:"mcp_changed_fields,omitempty"`
	MCPDriftSeverity  string   `json:"mcp_drift_severity,omitempty"`
	MCPTyposquatMatch string   `json:"mcp_typosquat_match,omitempty"`
}

// computeRedirect names the safe alternative a compute decision routes to.
type computeRedirect struct {
	Tool string                 `json:"tool"`
	Args map[string]interface{} `json:"args,omitempty"`
}

// payloadHash returns the SHA-256 hex of v serialised as JSON.
func payloadHash(v interface{}) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// externalEvidenceAuditRefs extracts only the compact correlation fields that
// belong in Lelu's audit record. The full provider response remains in the
// caller's evidence store and is never copied into the audit event.
func externalEvidenceAuditRefs(args map[string]interface{}) (string, string) {
	raw, ok := args["external_evidence"].(map[string]interface{})
	if !ok {
		return "", ""
	}
	ref, _ := raw["evidence_ref"].(string)
	digest, _ := raw["receipt_digest"].(string)
	return strings.TrimSpace(ref), strings.TrimSpace(digest)
}

// effectFingerprint hashes only the fields that determine what an action
// actually *does* — deliberately narrower than the inputHash covering the
// whole request.
//
// A human approving a review is approving an effect: this actor, in this
// tenant, taking this action, on this target, with these arguments, on behalf
// of this user, at this scope.
//
// Actor and TenantID are part of the effect, not context around it. A
// reviewer looking at "invoice_bot, in tenant t1, may refund $10 on
// refund-88" is not agreeing that anyone in any tenant may refund $10 on
// refund-88 — but that is exactly what the binding said while those two
// fields were excluded, since redemption recomputes the fingerprint from a
// caller-supplied payload and both fields could be swapped freely without
// changing the hash.
//
// It is not approving the confidence telemetry that happened to accompany the
// request. Including Confidence/Signal here would make redemption fail
// whenever an agent recomputed its confidence between the request and the
// execution — a false mismatch on a payload that is, in every way the
// reviewer cared about, identical.
//
// Fixed field set and fixed order via a struct (not a map, not string
// concatenation): the fingerprint is the thing an approval binds to, so its
// encoding has to be unambiguous. Two different payloads must never
// canonicalize to the same bytes.
func effectFingerprint(req agentAuthorizeRequest) string {
	return effectFingerprintOf(req.Actor, req.TenantID, req.Action, req.Resource, req.Args, req.ActingFor, req.Scope, mcpToolRef(req))
}

// mcpToolRef names the MCP tool definition a call's fingerprint binds, or
// nil for a call made without one.
func mcpToolRef(req agentAuthorizeRequest) *queue.MCPToolRef {
	if req.MCPTool == nil {
		return nil
	}
	toolHash, _ := mcptools.CanonicalHash(*req.MCPTool)
	return &queue.MCPToolRef{
		Server: strings.TrimSpace(req.MCPTool.Server),
		Name:   strings.TrimSpace(req.MCPTool.Name),
		Hash:   toolHash,
	}
}

// effectFingerprintOf is effectFingerprint over the individual fields. The
// two struct layouts are the fingerprint's wire format: changing a field,
// its order or its JSON name changes every fingerprint and strands every
// approval issued before the change.
func effectFingerprintOf(actor, tenantID, action string, resource map[string]string, args map[string]interface{}, actingFor, scope string, tool *queue.MCPToolRef) string {
	if tool == nil {
		return payloadHash(struct {
			Actor     string                 `json:"actor"`
			TenantID  string                 `json:"tenant_id"`
			Action    string                 `json:"action"`
			Resource  map[string]string      `json:"resource"`
			Args      map[string]interface{} `json:"args"`
			ActingFor string                 `json:"acting_for"`
			Scope     string                 `json:"scope"`
		}{
			Actor:     actor,
			TenantID:  tenantID,
			Action:    action,
			Resource:  resource,
			Args:      args,
			ActingFor: actingFor,
			Scope:     scope,
		})
	}
	return payloadHash(struct {
		Actor       string                 `json:"actor"`
		TenantID    string                 `json:"tenant_id"`
		Action      string                 `json:"action"`
		Resource    map[string]string      `json:"resource"`
		Args        map[string]interface{} `json:"args"`
		ActingFor   string                 `json:"acting_for"`
		Scope       string                 `json:"scope"`
		MCPServer   string                 `json:"mcp_server"`
		MCPToolName string                 `json:"mcp_tool_name"`
		MCPToolHash string                 `json:"mcp_tool_hash"`
	}{
		Actor:       actor,
		TenantID:    tenantID,
		Action:      action,
		Resource:    resource,
		Args:        args,
		ActingFor:   actingFor,
		Scope:       scope,
		MCPServer:   tool.Server,
		MCPToolName: tool.Name,
		MCPToolHash: tool.Hash,
	})
}

// pendingLimitReason is the denial reason when the actor's pending reviews
// are at LELU_QUEUE_MAX_PENDING_PER_ACTOR.
func (h *Handler) pendingLimitReason() string {
	return fmt.Sprintf("denied: this actor already has %d reviews awaiting a human decision, the most allowed (%s); wait for them to be resolved before requesting more",
		h.queue.MaxPendingPerActor(), queue.MaxPendingPerActorEnv)
}

// reviewItemFor builds the review item for an agent call: the effect fields,
// the fingerprint over them, and the same args and scope for the reviewer to
// see. Both enqueue paths go through here so the two can't drift apart.
func reviewItemFor(req agentAuthorizeRequest) queue.ReviewRequest {
	tool := mcpToolRef(req)
	return queue.ReviewRequest{
		TenantID:           req.TenantID,
		Actor:              req.Actor,
		Action:             req.Action,
		Resource:           req.Resource,
		ActingFor:          req.ActingFor,
		Args:               req.Args,
		Scope:              req.Scope,
		MCPTool:            tool,
		PayloadFingerprint: effectFingerprintOf(req.Actor, req.TenantID, req.Action, req.Resource, req.Args, req.ActingFor, req.Scope, tool),
	}
}

// checkShadowAgent runs shadow-agent detection for an agent authorize request.
// It returns true when a response has already been written and the caller must
// stop: on detector error it fails closed to human review. A detected-but-
// functioning shadow agent is logged and reported (incident) but allowed to
// continue down the pipeline, in which case it returns false.
func (h *Handler) checkShadowAgent(w http.ResponseWriter, r *http.Request, req agentAuthorizeRequest) bool {
	if h.shadowDetector == nil {
		return false
	}

	shadowReq := map[string]interface{}{
		"user_agent":     r.Header.Get("User-Agent"),
		"api_key_prefix": apiKeyPrefix(r),
		"actor":          req.Actor,
		"tenant_id":      req.TenantID,
		"endpoint":       r.URL.Path,
	}
	res, err := h.shadowDetector.Detect(shadowReq)
	if err != nil {
		// Fail-closed: when the shadow detector errors, escalate to human review
		// rather than silently allowing the request through.
		log.Printf("shadow detection error (failing closed): %v", err)
		traceID := audit.NewTraceID()
		h.notifyIncident(r.Context(), incident.Event{
			Type:                "shadow.detector.error",
			Severity:            "high",
			TenantID:            req.TenantID,
			Actor:               req.Actor,
			Action:              req.Action,
			TraceID:             traceID,
			Decision:            "human_review",
			RequiresHumanReview: true,
			Reason:              "shadow detector unavailable — request held for review",
		}, false, true)
		writeJSON(w, http.StatusOK, agentAuthorizeResponse{
			Allowed:               false,
			RequiresHumanReview:   true,
			Reason:                "shadow detection check failed — request escalated for safety",
			TraceID:               traceID,
			ConfidenceUsed:        0,
			ProviderSignalPresent: false,
		})
		return true
	}

	if res.IsShadow {
		shadowAgentsDetectedTotal.Inc()
		// Monitoring event, not an authorization decision — the policy pipeline
		// still runs and emits its own decision record for this request.
		h.audit.Log(audit.Event{
			TenantID: req.TenantID,
			Actor:    req.Actor,
			Action:   req.Action,
			Resource: req.Resource,
			Args:     req.Args,
			Decision: "shadow_detected",
			Reason:   "shadow agent detected: " + res.Reason,
		})
		// Fire incident so operators are notified of the unregistered agent.
		h.notifyIncident(r.Context(), incident.Event{
			Type:     "shadow.agent.detected",
			Severity: "medium",
			TenantID: req.TenantID,
			Actor:    req.Actor,
			Action:   req.Action,
			Decision: "shadow_detected",
			Reason:   "shadow agent detected: " + res.Reason,
		}, true, false)
	}
	return false
}

// checkPromptInjection runs the prompt-injection pre-filter.
//
// A high-confidence hit (an exact override phrase, decoded smuggled text, a
// fake tool-result boundary; see injection.Result.HighConfidence) is denied
// here: the denial response is written and handled is true, so the caller
// must stop.
//
// A low-confidence hit (fuzzy, structural or entropy heuristics, softer
// phrases, quoted mentions, anything scoring below 0.9) is not reliable enough
// to deny: those layers flag benign text such as "set CSS override; bypass
// cache". It is audited and reported, and returned as review so the caller
// runs the normal pipeline with the outcome raised to at least human review.
// The policy can still deny, and a standing grant cannot stand in for the
// reviewer.
func (h *Handler) checkPromptInjection(w http.ResponseWriter, r *http.Request, req agentAuthorizeRequest, span trace.Span, start time.Time) (handled bool, review *injection.Result) {
	hit := injection.DetectRequest(req.Action, req.Scope, req.Resource, req.Args)
	if !hit.Detected {
		return false, nil
	}
	injectionAttemptsTotal.Inc()
	if req.actorVerified && h.reputationMgr != nil {
		_ = h.reputationMgr.DemoteTrustTier(r.Context(), req.Actor, "prompt_injection")
	}

	if !hit.HighConfidence() {
		reason := injectionReviewReason(hit)
		// Monitoring event, not an authorization decision: the pipeline
		// still runs and records its own decision for this request.
		h.audit.Log(audit.Event{
			TenantID: req.TenantID,
			Actor:    req.Actor,
			Action:   req.Action,
			Resource: req.Resource,
			Args:     req.Args,
			Decision: "injection_suspected",
			Reason:   reason,
		})
		h.notifyIncidentArgs(r.Context(), req.Args, incident.Event{
			Type:                "security.injection_attempt",
			Severity:            "high",
			TenantID:            req.TenantID,
			Actor:               req.Actor,
			Action:              req.Action,
			Reason:              reason,
			Decision:            "human_review",
			RequiresHumanReview: true,
			Resource:            req.Resource,
		}, false, true)
		return false, &hit
	}

	traceID := audit.NewTraceID()
	reason := fmt.Sprintf("prompt injection detected in %s: %q", hit.Source, hit.Pattern)
	h.audit.LogDecisionArgs(r.Context(), req.TenantID, req.Actor, req.Action, req.Resource, req.Args, false, reason, 0, ms(start))

	// Record enhanced metrics
	observability.RecordAgentRequest(req.Actor, observability.AgentTypeAutonomous, req.Action, "injection_denied")

	h.notifyIncidentArgs(r.Context(), req.Args, incident.Event{
		Type:     "security.injection_attempt",
		Severity: "critical",
		TenantID: req.TenantID,
		Actor:    req.Actor,
		Action:   req.Action,
		TraceID:  traceID,
		Reason:   reason,
		Decision: "denied",
		Resource: req.Resource,
	}, false, false)

	if h.agentTracer != nil && span != nil {
		h.agentTracer.RecordDecision(span, false, false, 0, 1.0, "injection_denied")
	}

	// Shadow mode is observation only, so an injection hit is reported through
	// the same would_have_* fields as every other denial instead of blocking.
	writeJSON(w, http.StatusOK, h.applyShadowMode(agentAuthorizeResponse{
		Allowed: false,
		Reason:  reason,
		TraceID: traceID,
	}))
	return true, nil
}

// injectionReviewReason is the decision reason for a low-confidence
// injection hit routed to review.
func injectionReviewReason(hit injection.Result) string {
	return fmt.Sprintf("possible prompt injection in %s (%s, score %.2f): %q; human review required", hit.Source, hit.Method, hit.Score, hit.Pattern)
}

// recordAsyncAnalytics fires the post-decision observability work that must not
// block the response: external confidence auditing and Phase-2 behavioral
// analytics (reputation, baseline, anomaly, drift). Each runs in its own
// goroutine and only when its dependencies are configured. Reputation is not
// recorded here — it comes from review verdicts, see handleQueueResolve — but
// reputation alerts are checked for a verified actor.
func (h *Handler) recordAsyncAnalytics(req agentAuthorizeRequest, actorVerified bool, confidenceScore float64, outcome string, totalLatency float64) {
	// ── External confidence audit (async — does not block response) ──────────
	if h.extAuditor != nil {
		auditActor := req.Actor
		auditAction := req.Action
		auditScore := confidenceScore
		auditTenant := req.TenantID
		auditActingFor := req.ActingFor
		auditPromptCtx := req.Scope // use scope as proxy prompt context; real prompt not in request
		go func() {
			auditReq := &confidence.AuditRequest{
				Prompt:          auditPromptCtx,
				Action:          auditAction,
				ActorConfidence: auditScore,
				ActingForUserID: auditActingFor,
				TenantID:        auditTenant,
			}
			result, err := h.extAuditor.Audit(auditReq)
			if err != nil {
				log.Printf("external auditor error for actor=%s: %v", auditActor, err)
				return
			}
			severity := h.confScorer.AssessSeverity(result)
			if _, err := h.confEscalator.EnqueueReview(context.Background(), auditReq, result, severity); err != nil {
				log.Printf("escalator enqueue error for actor=%s: %v", auditActor, err)
			}
		}()
	}

	// ── Phase 2: Behavioral Analytics Integration ────────────────────────────
	if h.reputationMgr != nil && h.anomalyDetector != nil && h.baselineMgr != nil && h.alertMgr != nil {
		go func() {
			// Run behavioral analytics in background to avoid blocking response
			ctx := context.Background()

			// 1. Reputation is not recorded here. The engine's own decision
			// is not an outcome: counting a denial as "incorrect" made
			// reliability the deny rate, and a low reliability causes more
			// denials. Reputation takes human review verdicts instead, in
			// handleQueueResolve (#74).

			// 2. Update behavioral baseline
			if err := h.baselineMgr.UpdateBaseline(ctx, req.Actor, req.Action, outcome, confidenceScore, time.Duration(totalLatency)*time.Millisecond); err != nil {
				log.Printf("Failed to update behavioral baseline: %v", err)
			}

			// 3. Perform anomaly detection
			anomalyResult, err := h.anomalyDetector.DetectAnomaly(ctx, req.Actor, "autonomous", req.Action, confidenceScore, time.Duration(totalLatency)*time.Millisecond, outcome)
			if err != nil {
				log.Printf("Failed to detect anomaly: %v", err)
			} else if anomalyResult != nil && anomalyResult.IsAnomaly {
				// 4. Check for anomaly alerts
				if err := h.alertMgr.CheckAnomalyAlert(ctx, anomalyResult); err != nil {
					log.Printf("Failed to check anomaly alert: %v", err)
				}
			}

			// 5. Check reputation-based alerts
			if actorVerified {
				if reputation, err := h.reputationMgr.GetReputation(ctx, req.Actor); err == nil {
					if err := h.alertMgr.CheckReputationAlert(ctx, req.Actor, reputation); err != nil {
						log.Printf("Failed to check reputation alert: %v", err)
					}
				}
			}

			// 6. Check for baseline drift
			if driftAnalysis, err := h.baselineMgr.DetectDrift(ctx, req.Actor); err == nil && driftAnalysis != nil {
				if err := h.alertMgr.CheckDriftAlert(ctx, driftAnalysis); err != nil {
					log.Printf("Failed to check drift alert: %v", err)
				}
			}
		}()
	}
}

// agentDecisionResult carries the outcome of evaluateAgentDecision back to the
// handler: the response to write plus the values the async analytics needs.
type agentDecisionResult struct {
	resp agentAuthorizeResponse
	// actor is the identity the decision was made for: the verified agent ID
	// when a workload token was presented, otherwise the self-reported name.
	// The handler's own request still carries the self-reported name, so the
	// async analytics must take the actor from here.
	actor           string
	actorVerified   bool
	confidenceScore float64
	allowed         bool
	requiresReview  bool
	outcome         string
	totalLatency    float64
}

// evaluateAgentDecision runs the confidence → policy → risk pipeline, merges the
// layers to a final decision (most-restrictive wins), builds the response, and
// records the synchronous side effects (audit, incident, anomaly tracking).
//
// It returns handled=true when it has already written a response — a
// confidence/policy error, or the missing-signal path — and the caller must
// stop. When handled=false the result carries the response plus the inputs the
// async analytics needs.
func (h *Handler) evaluateAgentDecision(ctx context.Context, w http.ResponseWriter, r *http.Request, req agentAuthorizeRequest, span trace.Span, start time.Time, inputHash string) (agentDecisionResult, bool) {
	// Optional verified identity: if the caller presents a signed WorkloadToken,
	// override the self-reported Actor with the identity the token actually
	// proves rather than trusting the request body's claim. A token that's
	// present but invalid fails closed rather than silently falling back to
	// the unverified claim — falling back would let an attacker probe for a
	// working token for free, with a wrong guess costing nothing.
	// resolveAgentActor (actor_binding.go) also accepts a named agent key as
	// proof, and enforces LELU_REQUIRE_VERIFIED_ACTOR. handleAgentAuthorize
	// has normally run it already; it runs here too for direct callers.
	if status, msg := h.resolveAgentActor(ctx, r, &req); status != 0 {
		writeError(w, status, msg)
		return agentDecisionResult{}, true
	}
	actorVerified := req.actorVerified

	// Same tenant override as handleAgentAuthorize — repeated here (not just
	// there) so this function stays correct on its own for callers that
	// invoke it directly, such as the internal tests. A no-op on the normal
	// request path, where handleAgentAuthorize already applied it.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	// MCP tool definition pinning, description injection scanning, and server
	// typosquatting check (#147). Runs after actor/tenant identity resolution
	// so audit and pin namespaces bind to the verified principal.
	mcpRes, mcpHandled := h.evaluateMCPToolForAuthorize(ctx, w, req, span, start)
	if mcpHandled {
		return agentDecisionResult{}, true
	}

	confidenceScore, missingSignal, providerSignalPresent, err := h.resolveConfidence(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("confidence: %v", err))
		return agentDecisionResult{}, true
	}

	// Record confidence score metrics
	observability.RecordConfidenceScore(req.Actor, req.Action, confidenceScore)

	if missingSignal {
		traceID := audit.NewTraceID()
		resp := h.decisionForMissingSignal(r.Context(), req, traceID, start, mcpRes)

		// Record enhanced metrics
		observability.RecordAgentRequest(req.Actor, observability.AgentTypeAutonomous, req.Action, "missing_signal")
		if resp.RequiresHumanReview {
			observability.RecordHumanReview(req.Actor, "missing_confidence_signal")
		}

		evt := incident.Event{
			Type:                eventTypeFrom(resp.Allowed, resp.RequiresHumanReview),
			Severity:            severityFrom(resp.Allowed, resp.RequiresHumanReview),
			TenantID:            req.TenantID,
			Actor:               req.Actor,
			ActingFor:           req.ActingFor,
			Action:              req.Action,
			TraceID:             traceID,
			Reason:              resp.Reason,
			Decision:            decisionString(resp.Allowed, resp.RequiresHumanReview),
			RequiresHumanReview: resp.RequiresHumanReview,
			ConfidenceUsed:      resp.ConfidenceUsed,
			Resource:            req.Resource,
		}
		reviewIncidentFields(&evt, req, resp.ReviewID)
		h.notifyIncidentArgs(r.Context(), req.Args, evt, resp.Allowed, resp.RequiresHumanReview)

		if h.agentTracer != nil && span != nil {
			h.agentTracer.RecordDecision(span, resp.Allowed, resp.RequiresHumanReview, resp.ConfidenceUsed, 0, "missing_signal")
		}

		resp = h.applyShadowMode(resp)
		writeJSON(w, http.StatusOK, resp)
		return agentDecisionResult{}, true
	}

	// 1. Confidence gate with timing.
	// Pipeline (paper Fig. 1): extract → calibrate → gate. Calibrate maps the
	// raw score to a calibrated confidence learned from human-review outcomes; it
	// is a no-op (returns the raw score) until the calibrator has been fitted, so
	// this never changes behavior until real ground-truth data exists. The raw
	// score continues to flow to analytics and the review queue so calibrator
	// feedback trains on raw confidences, not already-calibrated ones.
	confStart := time.Now()
	trustTier := observability.TrustTierSupervised
	if actorVerified && h.reputationMgr != nil {
		trustTier = h.reputationMgr.GetTrustTier(ctx, req.Actor)
	}
	calibratedScore := confidenceScore
	if adj := h.confCalibrator.Calibrate(confidenceScore); adj < calibratedScore {
		calibratedScore = adj
	}
	if h.reputationMgr != nil {
		if adj, applied := h.reputationMgr.CalibrateConfidence(ctx, req.Actor, confidenceScore, actorVerified); applied && adj < calibratedScore {
			calibratedScore = adj
		}
	}
	confDec, err := h.confGate.Evaluate(r.Context(), calibratedScore, nil)
	confLatency := ms(confStart)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("confidence: %v", err))
		return agentDecisionResult{}, true
	}

	// 2. Policy evaluator with timing
	policyStart := time.Now()
	evalDec, err := h.eval.EvaluateAgent(ctx, evaluator.AgentAuthRequest{
		TenantID:        req.TenantID,
		Actor:           req.Actor,
		Action:          req.Action,
		Resource:        req.Resource,
		Confidence:      calibratedScore,
		ActingFor:       req.ActingFor,
		Scope:           req.Scope,
		Args:            req.Args,
		PolicyScope:     req.policyScope,
		TrustTier:       trustTier,
		ValueLabels:     req.ValueLabels,
		CanaryTriggered: req.CanaryTriggered,
	})
	policyLatency := ms(policyStart)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return agentDecisionResult{}, true
	}

	// Record policy evaluation in span
	if h.agentTracer != nil && span != nil {
		h.agentTracer.RecordPolicyEvaluation(span, "default_policy", "1.0", fmt.Sprintf("%t", evalDec.Allowed), policyLatency)
	}

	// 3. Risk model with timing
	riskStart := time.Now()
	// Per-actor reputation only applies to a verified identity. An unverified
	// actor is a name the caller chose, so keying reputation on it let a
	// caller reset a bad score by renaming (#18). Unverified requests get the
	// configured default and are not recorded below.
	//
	// For verified actors, actorStat is the always-on, in-memory fallback:
	// correct with zero setup, but reliability resets to the new-actor default
	// on every restart and isn't shared across replicas. When persistence is
	// configured (db != nil, see New()), prefer the SQLite-backed reputation
	// history instead — human review verdicts (#74), which survive restarts
	// on this host. Verdicts are sparse, so fall back to actorStat until the
	// agent has MinDecisionsForScore of them: one denied review would
	// otherwise set reliability to 0. A brand-new actor keeps the same
	// "trusted until proven otherwise" default either way; reputationMgr's
	// own zero-history default (0.5) is calibrated for its separate
	// calibration-score use, not for this risk formula's reliability term,
	// so it must not leak in here.
	reliability := h.riskModel.cfg.UnverifiedActorReliability
	if actorVerified {
		reliability = h.actorStat.reliability(req.Actor)
		if h.reputationMgr != nil {
			if rep, err := h.reputationMgr.GetReputation(ctx, req.Actor); err == nil && h.reputationMgr.HasHistory(rep) {
				reliability = rep.AccuracyRate
			}
		}
	}
	anomalyCount := h.anomaly.currentCount(req.Actor)
	// anomalyFactorDivisor: number of denials in the sliding window that maps to a
	// 50% increase in risk score. anomalyFactorCap: maximum fractional increase.
	// Both values are tuned for a 60-second window with threshold=5 (see newAnomalyTracker).
	const anomalyFactorDivisor = 10.0
	const anomalyFactorCap = 0.5
	anomalyFactor := 1.0 + minFloat(float64(anomalyCount)/anomalyFactorDivisor, anomalyFactorCap)
	criticality, criticalitySource := h.criticalityFor(req)
	riskDec := h.riskModel.evaluateCriticality(criticality, criticalitySource, confidenceScore, reliability, anomalyFactor)
	riskLatency := ms(riskStart)

	// Record risk score metrics
	observability.RecordRiskScore(req.Actor, req.Action, riskDec.Score)

	finalOutcome := outcomeAllow
	finalReason := evalDec.Reason

	if oc := confidenceOutcome(confDec); oc != outcomeAllow {
		merged := moreRestrictive(finalOutcome, oc)
		if merged != finalOutcome {
			finalOutcome = merged
			finalReason = confDec.Reason
		}
	}
	if oe := evaluatorOutcome(evalDec.Allowed, evalDec.RequiresHumanReview, evalDec.DowngradedScope); oe != outcomeAllow {
		merged := moreRestrictive(finalOutcome, oe)
		if merged != finalOutcome {
			finalOutcome = merged
			finalReason = evalDec.Reason
		}
	}
	if or := riskDec.Outcome; or != outcomeAllow {
		merged := moreRestrictive(finalOutcome, or)
		if merged != finalOutcome {
			finalOutcome = merged
			finalReason = riskDec.Reason
		}
	}
	// MCP tool guard layer (drift, typosquatting, and destructiveHint).
	// Merged strictly via moreRestrictive so untrusted MCP annotations can
	// only tighten a decision and never relax policy, confidence, or risk.
	mcpEscalated := false
	mcpOut, mcpReason := mcpOutcome(mcpRes)
	if mcpOut != outcomeAllow {
		merged := moreRestrictive(finalOutcome, mcpOut)
		if merged != finalOutcome {
			finalOutcome = merged
			finalReason = mcpReason
			mcpEscalated = true
		}
	}
	// Session taint (#151, #216): egress after a sensitive read or an
	// external taint, in the same session or by the same principal, goes to
	// review (session_taint.go). Like the MCP layer, it is about the session,
	// not the agent's own confidence, so it doesn't count toward reputation.
	// A tainted egress is never covered by a standing grant: the grant was
	// given for the action, not for sending data out after this read.
	taintEscalated := false
	if o, reason, escalated := h.applySessionTaint(ctx, req, actorVerified, finalOutcome, finalReason, time.Now()); escalated {
		finalOutcome, finalReason = o, reason
		mcpEscalated = true
		taintEscalated = true
	}
	// A low-confidence prompt-injection hit (see checkPromptInjection) needs
	// a human. Like the MCP layer it is about the request's content, not the
	// agent's own confidence, so the verdict doesn't count toward reputation.
	if req.injectionReview != nil {
		if merged := moreRestrictive(finalOutcome, outcomeReview); merged != finalOutcome {
			finalOutcome = merged
			finalReason = injectionReviewReason(*req.injectionReview)
		}
		mcpEscalated = true
	}

	// Canary token dataflow escalation (#219): a canary token planted by the
	// MCP proxy in an untrusted tool output appeared in this call's arguments.
	// Route to human review and never let a standing grant bypass it.
	canaryEscalated := false
	if req.CanaryTriggered {
		if merged := moreRestrictive(finalOutcome, outcomeReview); merged != finalOutcome {
			finalOutcome = merged
			finalReason = "canary token from untrusted tool output appeared in call arguments; human review required"
		}
		mcpEscalated = true
		canaryEscalated = true
	}

	// A standing grant (approvals.go) can stand in for a human on a
	// human_review outcome only (never a deny or read_only) and only when the
	// review isn't one a grant must not cover.
	approvalsRequired := 0
	if evalDec.RequiresHumanReview {
		approvalsRequired = evalDec.ApprovalsRequired
	}
	grantEligible := grantableReview(mcpOut != outcomeAllow || req.injectionReview != nil || taintEscalated || canaryEscalated, anomalyCount, approvalsRequired)
	if finalOutcome == outcomeReview && grantEligible {
		if g := h.matchStandingGrant(ctx, req, actorVerified); g != nil {
			finalOutcome = outcomeAllow
			finalReason = grantReason(g)
		}
	}

	allowed := false
	requiresReview := false
	downgradedScope := ""
	effectiveScope := ""

	switch finalOutcome {
	case outcomeAllow:
		allowed = true
	case outcomeReadOnly:
		// A read_only downgrade lets a read run and stops a write. A client
		// that checks only `allowed` must not run update_customer_record or
		// send_email because the scope was narrowed (#114).
		downgradedScope = "read_only"
		effectiveScope = "read_only"
		if isReadOnlyAction(req.Action) {
			allowed = true
		} else {
			finalReason += "; " + readOnlyWriteBlockedReason(req.Action)
		}
	case outcomeReview:
		requiresReview = true
	case outcomeDeny:
		// defaults are already deny.
	}

	if actorVerified {
		h.actorStat.record(req.Actor, finalOutcome)
	}

	// Record enhanced metrics and latency
	totalLatency := ms(start)
	outcome := "denied"
	if allowed {
		outcome = "allowed"
	} else if requiresReview {
		outcome = "review"
	}

	observability.RecordAgentRequest(req.Actor, observability.AgentTypeAutonomous, req.Action, outcome)
	observability.RecordDecisionLatency(req.Actor, "total", totalLatency/1000.0)
	observability.RecordDecisionLatency(req.Actor, "confidence_gate", confLatency/1000.0)
	observability.RecordDecisionLatency(req.Actor, "policy_eval", policyLatency/1000.0)
	observability.RecordDecisionLatency(req.Actor, "risk_eval", riskLatency/1000.0)

	// Record comprehensive span attributes
	if h.agentTracer != nil && span != nil {
		h.agentTracer.RecordDecision(span, allowed, requiresReview, confidenceScore, riskDec.Score, outcome)
		h.agentTracer.RecordLatency(span, totalLatency, confLatency, policyLatency, riskLatency)
	} else if span != nil {
		// Fallback span attributes
		span.SetAttributes(
			attribute.Float64("confidence_score", confidenceScore),
			attribute.Bool("allowed", allowed),
			attribute.Bool("requires_review", requiresReview),
			attribute.Float64("risk_score", riskDec.Score),
			attribute.Float64("latency_ms", totalLatency),
		)
	}

	traceID := audit.NewTraceID()

	authDecisionsTotal.WithLabelValues("agent", fmt.Sprintf("%t", allowed)).Inc()

	// Phase 2 — enqueue for human review when flagged.
	var reviewID string
	if requiresReview && h.queue != nil && h.mode != EnforcementModeShadow {
		// A verdict says something about the agent only when the agent is
		// proven and its own confidence or risk is what asked for a human.
		// When the policy reviews this action every time, the verdict is
		// about the action, so it doesn't count — even if a gate also
		// flagged it.
		reputationActor := ""
		if actorVerified && !evalDec.RequiresHumanReview && !mcpEscalated {
			reputationActor = req.Actor
		}
		item := reviewItemFor(req)
		if p, ok := principalFromContext(r.Context()); ok && p.Class == ClassAgent {
			item.CredentialName = p.CredentialName
		}
		item.ConfidenceScore = confidenceScore
		item.Reason = finalReason
		item.ReputationActor = reputationActor
		item.ApprovalsRequired = approvalsRequired
		item.ActorVerified = actorVerified
		item.GrantEligible = grantEligible
		id, err := h.queue.EnqueueRequest(r.Context(), item)
		if errors.Is(err, queue.ErrPendingLimit) {
			// The actor already has as many reviews waiting as it may.
			// Deny: answering human_review would promise a review that was
			// never created.
			allowed, requiresReview, outcome = false, false, "denied"
			finalReason = h.pendingLimitReason()
		} else if err != nil {
			observability.RecordHumanReview(req.Actor, finalReason)
			// The decision itself still stands and is audit-logged below — but
			// without an ID there is nothing for a caller to poll or resolve,
			// so a human_review decision silently becomes unaddressable. Log
			// it; don't fail the request over a queue write.
			log.Printf("queue enqueue error for actor=%s action=%s: %v", req.Actor, req.Action, err)
		} else {
			observability.RecordHumanReview(req.Actor, finalReason)
			reviewID = id
			if mcpNeedsPendingReviewBinding(mcpRes) && h.mcpTools != nil {
				if aerr := h.mcpTools.AttachReviewID(r.Context(), req.TenantID, mcpRes.Server, mcpRes.ToolName, mcpRes.ToolHash, id); aerr != nil {
					log.Printf("mcp tool attach review_id error for %s/%s: %v", mcpRes.Server, mcpRes.ToolName, aerr)
				}
			}
		}
	}

	// Compute decision: evaluator approved but redirected to a safe alternative.
	// Compute is only honoured when the final outcome is allow (confidence + risk
	// didn't override it to deny/review).
	isCompute := evalDec.Compute && allowed && !requiresReview
	if allowed || isCompute {
		grantUserID := req.ActingFor
		if grantUserID == "" {
			grantUserID = req.TenantID
		}
		var mcpServer string
		if ref := mcpToolRef(req); ref != nil {
			mcpServer = ref.Server
		}
		h.recordInjectGrant(traceID, grantUserID, req.Actor, mcpServer)
	}

	// A compute decision is not permission to run the original action, so
	// allowed is false. LELU_LEGACY_COMPUTE=true restores the old
	// allowed:true for one release, for clients that have not moved to the
	// redirect field yet.
	respAllowed := allowed
	var redirect *computeRedirect
	if isCompute {
		redirect = &computeRedirect{Tool: evalDec.SafeTool, Args: evalDec.SafeArgs}
		respAllowed = h.legacyCompute
	}

	rawConfCopy := confidenceScore
	calConfCopy := calibratedScore
	resp := agentAuthorizeResponse{
		Allowed:               respAllowed,
		Redirect:              redirect,
		Reason:                finalReason,
		TraceID:               traceID,
		DowngradedScope:       downgradedScope,
		EffectiveScope:        effectiveScope,
		RequiresHumanReview:   requiresReview,
		ReviewID:              reviewID,
		ConfidenceUsed:        confidenceScore,
		RawConfidence:         &rawConfCopy,
		CalibratedConfidence:  &calConfCopy,
		TrustTier:             trustTier,
		ProviderSignalPresent: providerSignalPresent,
		ActorVerified:         actorVerified,
		RiskScore:             riskDec.Score,
		RiskCriticality:       riskDec.Criticality,
		RiskCriticalitySource: riskDec.CriticalitySource,
		RiskReliability:       riskDec.Reliability,
		RiskAnomalyFactor:     riskDec.AnomalyFactor,
		Compute:               isCompute,
		SafeTool:              evalDec.SafeTool,
		SafeArgs:              evalDec.SafeArgs,
		PolicyDigest:          evalDec.PolicyDigest,
		InputHash:             inputHash,
	}
	attachMCPFields(&resp, mcpRes)
	resp.OutputHash = payloadHash(struct {
		TraceID  string `json:"trace_id"`
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}{traceID, decisionStringFull(allowed, requiresReview, isCompute), finalReason})

	// Audit log with full forensic fields. External evidence is represented
	// only by its reference and digest, never by the complete provider payload.
	evidenceRef, evidenceReceiptDigest := externalEvidenceAuditRefs(req.Args)
	h.audit.Log(audit.Event{
		TenantID:                      req.TenantID,
		TraceID:                       traceID,
		Actor:                         req.Actor,
		Action:                        req.Action,
		Resource:                      req.Resource,
		Args:                          req.Args,
		ConfidenceScore:               confidenceScore,
		RawConfidence:                 confidenceScore,
		CalibratedConfidence:          calibratedScore,
		TrustTier:                     trustTier,
		ProviderSignalPresent:         providerSignalPresent,
		ActorVerified:                 actorVerified,
		Decision:                      decisionStringFull(allowed, requiresReview, isCompute),
		Reason:                        finalReason,
		DowngradedScope:               downgradedScope,
		LatencyMS:                     totalLatency,
		InputHash:                     inputHash,
		OutputHash:                    resp.OutputHash,
		PolicyDigest:                  evalDec.PolicyDigest,
		ExternalEvidenceRef:           evidenceRef,
		ExternalEvidenceReceiptDigest: evidenceReceiptDigest,
	})
	// A compute redirect reports allowed:false to the caller, but the agent
	// did nothing wrong: count it as permitted for incidents and anomalies.
	permitted := resp.Allowed || resp.Redirect != nil
	evt := incident.Event{
		Type:                eventTypeFrom(permitted, resp.RequiresHumanReview),
		Severity:            severityFrom(permitted, resp.RequiresHumanReview),
		TenantID:            req.TenantID,
		Actor:               req.Actor,
		ActingFor:           req.ActingFor,
		Action:              req.Action,
		TraceID:             traceID,
		Reason:              resp.Reason,
		Decision:            decisionString(permitted, resp.RequiresHumanReview),
		RequiresHumanReview: resp.RequiresHumanReview,
		ConfidenceUsed:      confidenceScore,
		Resource:            req.Resource,
	}
	reviewIncidentFields(&evt, req, resp.ReviewID)
	h.notifyIncidentArgs(r.Context(), req.Args, evt, permitted, resp.RequiresHumanReview)

	// Anomaly tracking — record denials to the sliding window tracker.
	if !permitted && !resp.RequiresHumanReview {
		if spike := h.anomaly.record(req.Actor); spike {
			anomalyAlertsTotal.WithLabelValues(req.Actor).Inc()
			observability.UpdateAgentAnomalyScore(req.Actor, 1.0) // High anomaly score during spike
			h.notifyIncident(r.Context(), incident.Event{
				Type:     "security.anomaly_spike",
				Severity: "high",
				TenantID: req.TenantID,
				Actor:    req.Actor,
				Action:   req.Action,
				TraceID:  traceID,
				Reason:   fmt.Sprintf("anomaly: actor %q exceeded denial spike threshold", req.Actor),
				Decision: "denied",
				Resource: req.Resource,
			}, false, false)
		}
	} else {
		// Normal behavior, lower anomaly score
		observability.UpdateAgentAnomalyScore(req.Actor, 0.1)
	}

	return agentDecisionResult{
		resp:            resp,
		actor:           req.Actor,
		actorVerified:   actorVerified,
		confidenceScore: confidenceScore,
		allowed:         allowed,
		requiresReview:  requiresReview,
		outcome:         outcome,
		totalLatency:    totalLatency,
	}, false
}

func (h *Handler) handleAgentAuthorize(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	req, errMsg := decodeAndValidateAgentAuthorizeRequest(r, h.identityReg != nil)
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}

	// Compute input hash immediately after decode — tamper-proof record of the
	// request exactly as claimed, before any correction below.
	inputHash := payloadHash(req)

	// A platform-verified key's UserID is the trust boundary already
	// enforced elsewhere (handlePolicyPut, vault ownership, agent registry
	// scoping, rate limiting) — checkShadowAgent and checkPromptInjection
	// run before evaluateAgentDecision and build their own audit/incident
	// records, so the override has to happen here too, not only inside
	// evaluateAgentDecision, or those two paths keep attributing to
	// whatever TenantID the caller claimed. See Nate Howard's review,
	// finding #2.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	// Resolve who the actor is before anything records it, so the shadow
	// and injection checks below attribute to the verified actor too (#128).
	if status, msg := h.resolveAgentActor(r.Context(), r, &req); status != 0 {
		writeError(w, status, msg)
		return
	}

	// Start enhanced OpenTelemetry span with AI agent semantic conventions
	var span trace.Span
	ctx := r.Context()
	if h.agentTracer != nil {
		ctx, span = h.agentTracer.StartAuthorizationSpan(ctx, req.Actor, req.Action, getConfidenceFromRequest(req))
		defer span.End()

		// Add additional context attributes
		if span != nil {
			span.SetAttributes(
				attribute.String("tenant_id", req.TenantID),
				attribute.String(observability.AttrRequestActingFor, req.ActingFor),
				attribute.String(observability.AttrRequestScope, req.Scope),
			)
		}
	} else if h.tracer != nil {
		// Fallback to basic tracing
		ctx, span = h.tracer.Start(ctx, "agent.authorize")
		defer span.End()

		if span != nil {
			span.SetAttributes(
				attribute.String("actor", req.Actor),
				attribute.String("action", req.Action),
				attribute.String("tenant_id", req.TenantID),
			)
		}
	}

	if key := rateLimitKey(r.Context(), req.TenantID); h.rateLimit != nil && !h.rateLimit.AllowAuth(key) {
		h.writeRateLimitedAudited(w, r, key, "authorize", h.rateLimit.AuthRetryAfter(key))
		return
	}

	// ── Shadow agent detection ────────────────────────────────────────────────
	if h.checkShadowAgent(w, r, req) {
		return
	}

	// ── Prompt injection pre-filter (fastest path, before confidence gate) ──
	handled, injectionReview := h.checkPromptInjection(w, r, req, span, start)
	if handled {
		return
	}
	req.injectionReview = injectionReview

	res, handled := h.evaluateAgentDecision(ctx, w, r, req, span, start, inputHash)
	if handled {
		return
	}

	// Analytics must be keyed on the identity the decision was made for, not
	// the name in the request body.
	req.Actor = res.actor
	h.recordAsyncAnalytics(req, res.actorVerified, res.confidenceScore, res.outcome, res.totalLatency)

	writeJSON(w, http.StatusOK, h.applyShadowMode(res.resp))
}

// ─── Agent Delegate ────────────────────────────────────────────────────────────

type agentDelegateRequest struct {
	TenantID   string   `json:"tenant_id"`
	Delegator  string   `json:"delegator"`
	Delegatee  string   `json:"delegatee"`
	ScopedTo   []string `json:"scoped_to"`
	TTLSeconds int64    `json:"ttl_seconds"`
	Confidence float64  `json:"confidence"`
	ActingFor  string   `json:"acting_for"`
}

type agentDelegateResponse struct {
	Token         string   `json:"token"`
	TokenID       string   `json:"token_id"`
	ExpiresAt     int64    `json:"expires_at"`
	Delegator     string   `json:"delegator"`
	Delegatee     string   `json:"delegatee"`
	GrantedScopes []string `json:"granted_scopes"`
	TraceID       string   `json:"trace_id"`
}

func (h *Handler) handleAgentDelegate(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var req agentDelegateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.Delegator == "" || req.Delegatee == "" {
		writeError(w, http.StatusBadRequest, "delegator and delegatee are required")
		return
	}

	// See the identical override in handleAgentAuthorize. See Nate Howard's
	// review, finding #2.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	// Start enhanced delegation span with correlation tracking
	var span trace.Span
	ctx := r.Context()
	if h.agentTracer != nil {
		ctx, span = h.agentTracer.StartDelegationSpan(ctx, req.Delegator, req.Delegatee)
		defer span.End()

		// Start delegation chain tracking
		chainID := h.correlationMgr.StartDelegationChain(ctx, req.Delegator, req.Delegatee)
		if span != nil {
			span.SetAttributes(
				attribute.String("ai.correlation.chain_id", chainID),
				attribute.String("tenant_id", req.TenantID),
				attribute.Float64("confidence", req.Confidence),
				attribute.String(observability.AttrRequestActingFor, req.ActingFor),
			)
		}
	} else if h.tracer != nil {
		// Fallback to basic tracing
		var span trace.Span
		ctx, span = h.tracer.Start(ctx, "agent.delegate")
		defer span.End()
	}

	// Validate delegation rules via evaluator.
	dec, err := h.eval.CheckDelegation(ctx, req.Delegator, req.Delegatee, req.ScopedTo, req.Confidence)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !dec.Allowed {
		traceID := audit.NewTraceID()
		h.audit.LogEngineDecision(r.Context(), req.TenantID, req.Delegator,
			"agent:delegate", map[string]string{"delegatee": req.Delegatee},
			false, dec.Reason, req.Confidence, ms(start))

		// Record delegation metrics
		observability.RecordDelegation(req.Delegator, req.Delegatee, "denied")

		if h.agentTracer != nil && span != nil {
			h.agentTracer.RecordDecision(span, false, false, req.Confidence, 0, "delegation_denied")
		}

		writeJSON(w, http.StatusForbidden, map[string]any{
			"allowed":  false,
			"reason":   dec.Reason,
			"trace_id": traceID,
		})
		return
	}

	// Cap TTL to policy maximum.
	ttl := time.Duration(req.TTLSeconds) * time.Second
	if dec.MaxTTL > 0 {
		policyMax := time.Duration(dec.MaxTTL) * time.Second
		if ttl <= 0 || ttl > policyMax {
			ttl = policyMax
		}
	}
	if ttl <= 0 {
		ttl = 60 * time.Second // fallback
	}

	// Mint a child JIT token scoped to granted actions.
	scope := req.Delegatee
	if len(dec.GrantedScopes) > 0 {
		scope = strings.Join(dec.GrantedScopes, ",")
	}
	minted, err := h.tokenSvc.MintAgentToken(r.Context(), scope, req.ActingFor, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	traceID := audit.NewTraceID()
	h.audit.LogEngineDecision(r.Context(), req.TenantID, req.Delegator,
		"agent:delegate", map[string]string{"delegatee": req.Delegatee, "scope": scope},
		true, dec.Reason, req.Confidence, ms(start))

	// Record successful delegation metrics
	observability.RecordDelegation(req.Delegator, req.Delegatee, "allowed")

	if h.agentTracer != nil && span != nil {
		h.agentTracer.RecordDecision(span, true, false, req.Confidence, 0, "delegation_allowed")
		span.SetAttributes(
			attribute.StringSlice("granted_scopes", dec.GrantedScopes),
			attribute.String("token_id", minted.TokenID),
			attribute.Int64("ttl_seconds", int64(ttl.Seconds())),
		)
	}

	writeJSON(w, http.StatusOK, agentDelegateResponse{
		Token:         minted.Token,
		TokenID:       minted.TokenID,
		ExpiresAt:     minted.ExpiresAt.Unix(),
		Delegator:     req.Delegator,
		Delegatee:     req.Delegatee,
		GrantedScopes: dec.GrantedScopes,
		TraceID:       traceID,
	})
}

// resolveConfidence returns the confidence score to use, whether the request
// has no usable signal at all, and whether the score came from a
// caller-submitted provider signal (true) or a self-reported number accepted
// only because AllowUnverifiedConfidence is set (false). "true" here means
// confidence.ExtractScore accepted the signal's shape for that provider —
// not that Lelu confirmed it against the provider itself. See
// ProviderSignalPresent's doc comment on agentAuthorizeResponse.
func (h *Handler) resolveConfidence(req agentAuthorizeRequest) (score float64, missingSignal bool, providerSignalPresent bool, err error) {
	if req.Signal != nil {
		score, err = confidence.ExtractScore(req.Signal)
		return score, false, true, err
	}
	if h.confCfg.AllowUnverifiedConfidence && req.Confidence != nil {
		return *req.Confidence, false, false, nil
	}
	return 0, true, false, nil
}

func (h *Handler) decisionForMissingSignal(ctx context.Context, req agentAuthorizeRequest, traceID string, start time.Time, mcpRes *mcptools.CheckResult) agentAuthorizeResponse {
	var reason string
	var allowed bool
	var requiresReview bool
	var downgradedScope string

	// The policy is consulted before the missing-signal fallback. Confidence
	// can only ever loosen a decision the policy would otherwise make, so if
	// the policy denies this action even at full confidence, a request that
	// omits confidence is a deny too. Routing it to review instead turned
	// every hard deny into an approvable item just by leaving out an
	// optional field.
	policyDenied, policyReview, policyReason, policyApprovals, policyExplicitAllow := h.policyVerdictAtFullConfidence(ctx, req)
	if policyDenied {
		h.audit.LogDecisionArgs(ctx, req.TenantID, req.Actor, req.Action, req.Resource, req.Args, false, policyReason, 0, ms(start))
		authDecisionsTotal.WithLabelValues("agent", "false").Inc()
		resp := agentAuthorizeResponse{
			Allowed:               false,
			Reason:                policyReason,
			TraceID:               traceID,
			ConfidenceUsed:        0,
			ProviderSignalPresent: false,
		}
		attachMCPFields(&resp, mcpRes)
		return resp
	}

	// Only point at CONFIDENCE_MISSING_MODE=review when it isn't already the
	// mode — telling a user to set what lelu-mcp already set is confusing.
	missingSignalHint := " — pass a confidence_signal derived from your LLM provider's response"
	if h.confCfg.MissingSignalMode != MissingConfidenceReview {
		missingSignalHint += ", or set CONFIDENCE_MISSING_MODE=review on the engine during development"
	}
	// When the engine accepts self-reported confidence anyway (development
	// and lelu-mcp), an agent could send 0.99 and be allowed; sending
	// nothing shouldn't be worse than that for an action a policy rule
	// explicitly allows and that isn't high-risk. Otherwise the first session
	// of a client that leaves confidence out sends every read to review
	// (#273). High-criticality actions, MCP tool warnings, the injection
	// screen and session taint still apply below.
	criticality, _ := h.criticalityFor(req)
	explicitAllowWithoutSignal := h.confCfg.MissingSignalMode == MissingConfidenceReview &&
		h.confCfg.AllowUnverifiedConfidence &&
		policyExplicitAllow &&
		criticality < criticalityHigh

	switch h.confCfg.MissingSignalMode {
	case MissingConfidenceReview:
		if explicitAllowWithoutSignal {
			allowed = true
			reason = policyReason + " (no confidence signal was supplied; allowed because a policy rule explicitly allows this action)"
			break
		}
		reason = "no confidence signal detected; routed to human review" + missingSignalHint
		if policyReview {
			// The policy would have asked for a human anyway; say why, so a
			// reviewer sees the policy's reason rather than only the
			// missing-signal one.
			reason = policyReason + " (no confidence signal was supplied)"
		}
		requiresReview = true
	case MissingConfidenceReadOnly:
		reason = "no confidence signal detected; scope downgraded to read_only" + missingSignalHint
		downgradedScope = "read_only"
	case MissingConfidenceDeny:
		reason = "no confidence signal detected; request denied" + missingSignalHint
	default:
		reason = "no confidence signal detected; request denied" + missingSignalHint
	}

	// MCP drift, typosquatting, or destructiveHint=true can only tighten the
	// missing-signal outcome (e.g. read_only -> human_review) and never relax deny.
	mcpOut, mcpReason := mcpOutcome(mcpRes)
	// A low-confidence prompt-injection hit tightens this path the same way.
	if req.injectionReview != nil && mcpOut.severity() < outcomeReview.severity() {
		mcpOut, mcpReason = outcomeReview, injectionReviewReason(*req.injectionReview)
	}
	if allowed && mcpOut != outcomeAllow {
		allowed = false
		requiresReview = mcpOut != outcomeDeny
		reason = mcpReason + " (no confidence signal was supplied)"
	} else if mcpOut == outcomeReview {
		if downgradedScope != "" {
			downgradedScope = ""
			requiresReview = true
			reason = mcpReason
		} else if requiresReview && !policyReview {
			reason = mcpReason + " (no confidence signal was supplied)"
		}
	}

	// Session taint, as on the main path: egress from a tainted session goes
	// to review, and a sensitive read that may happen taints the session.
	taintEscalated := false
	if allowed || requiresReview {
		cur := outcomeAllow
		if requiresReview {
			cur = outcomeReview
		}
		if o, tr, escalated := h.applySessionTaint(ctx, req, req.actorVerified, cur, reason, time.Now()); escalated {
			taintEscalated = true
			allowed = false
			requiresReview = o == outcomeReview
			reason = tr
		}
	}

	// Same standing-grant rule as the main path. A tainted egress is never
	// covered by a standing grant.
	approvalsRequired := 0
	if policyReview {
		approvalsRequired = policyApprovals
	}
	grantEligible := grantableReview(mcpOut != outcomeAllow || taintEscalated, h.anomaly.currentCount(req.Actor), approvalsRequired)
	if requiresReview && grantEligible {
		if g := h.matchStandingGrant(ctx, req, req.actorVerified); g != nil {
			requiresReview = false
			allowed = true
			reason = grantReason(g)
		}
	}

	var reviewID string
	if requiresReview && h.queue != nil && h.mode != EnforcementModeShadow {
		item := reviewItemFor(req)
		if p, ok := principalFromContext(ctx); ok && p.Class == ClassAgent {
			item.CredentialName = p.CredentialName
		}
		item.Reason = reason
		item.ApprovalsRequired = approvalsRequired
		item.GrantEligible = grantEligible
		id, err := h.queue.EnqueueRequest(ctx, item)
		if errors.Is(err, queue.ErrPendingLimit) {
			allowed, requiresReview = false, false
			reason = h.pendingLimitReason()
		} else if err != nil {
			log.Printf("queue enqueue error for actor=%s action=%s: %v", req.Actor, req.Action, err)
		} else {
			reviewID = id
			if mcpNeedsPendingReviewBinding(mcpRes) && h.mcpTools != nil {
				if aerr := h.mcpTools.AttachReviewID(ctx, req.TenantID, mcpRes.Server, mcpRes.ToolName, mcpRes.ToolHash, id); aerr != nil {
					log.Printf("mcp tool attach review_id error for %s/%s: %v", mcpRes.Server, mcpRes.ToolName, aerr)
				}
			}
		}
	}

	// Logged after the enqueue, which can turn the review into a denial.
	h.audit.LogDecisionArgs(ctx, req.TenantID, req.Actor, req.Action, req.Resource, req.Args, allowed, reason, 0, ms(start))
	authDecisionsTotal.WithLabelValues("agent", fmt.Sprintf("%t", allowed)).Inc()

	resp := agentAuthorizeResponse{
		Allowed:               allowed,
		Reason:                reason,
		TraceID:               traceID,
		DowngradedScope:       downgradedScope,
		RequiresHumanReview:   requiresReview,
		ReviewID:              reviewID,
		ConfidenceUsed:        0,
		ProviderSignalPresent: false,
		ActorVerified:         req.actorVerified,
	}
	attachMCPFields(&resp, mcpRes)
	return resp
}

// policyVerdictAtFullConfidence evaluates the policy as if the caller had
// supplied maximum confidence. It reports whether the policy denies the
// action regardless of confidence (a rule-level or default deny), whether it
// routes the action to human review, and the policy's reason. Evaluation
// errors report neither, leaving the missing-signal mode to decide.
func (h *Handler) policyVerdictAtFullConfidence(ctx context.Context, req agentAuthorizeRequest) (denied, review bool, reason string, approvalsRequired int, explicitAllow bool) {
	if h.eval == nil {
		return false, false, "", 0, false
	}
	dec, err := h.eval.EvaluateAgent(ctx, evaluator.AgentAuthRequest{
		TenantID:        req.TenantID,
		Actor:           req.Actor,
		Action:          req.Action,
		Resource:        req.Resource,
		Confidence:      1.0,
		ActingFor:       req.ActingFor,
		Scope:           req.Scope,
		Args:            req.Args,
		PolicyScope:     req.policyScope,
		ValueLabels:     req.ValueLabels,
		CanaryTriggered: req.CanaryTriggered,
	})
	if err != nil || dec == nil {
		return false, false, "", 0, false
	}
	if dec.RequiresHumanReview {
		return false, true, dec.Reason, dec.ApprovalsRequired, false
	}
	if !dec.Allowed {
		return true, false, dec.Reason, 0, false
	}
	// A compute redirect is not a plain allow, so it doesn't count here.
	return false, false, dec.Reason, 0, dec.ExplicitAllow && !dec.Compute
}

func (h *Handler) applyShadowMode(resp agentAuthorizeResponse) agentAuthorizeResponse {
	if h.mode != EnforcementModeShadow {
		return resp
	}
	h.shadow.record(outcomeFrom(resp.Allowed || resp.Redirect != nil, resp.RequiresHumanReview))
	resp.ShadowMode = true
	resp.WouldHaveAllowed = boolPtr(resp.Allowed)
	resp.WouldHaveReason = resp.Reason
	resp.WouldHaveRequiresHumanReview = boolPtr(resp.RequiresHumanReview)
	resp.Allowed = true
	resp.RequiresHumanReview = false
	resp.DowngradedScope = ""
	resp.EffectiveScope = ""
	resp.Reason = "shadow mode: action allowed (observation only)"
	return resp
}

type shadowOutcome string

const (
	shadowOutcomeAllow  shadowOutcome = "allow"
	shadowOutcomeReview shadowOutcome = "review"
	shadowOutcomeDeny   shadowOutcome = "deny"
)

type shadowBucket struct {
	Allow  int `json:"allow"`
	Review int `json:"review"`
	Deny   int `json:"deny"`
}

type shadowStats struct {
	mu       sync.Mutex
	byMinute map[time.Time]*shadowBucket
}

func newShadowStats() *shadowStats {
	return &shadowStats{byMinute: make(map[time.Time]*shadowBucket)}
}

func (s *shadowStats) record(outcome shadowOutcome) {
	now := time.Now().UTC().Truncate(time.Minute)
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.byMinute[now]
	if !ok {
		b = &shadowBucket{}
		s.byMinute[now] = b
	}
	switch outcome {
	case shadowOutcomeAllow:
		b.Allow++
	case shadowOutcomeReview:
		b.Review++
	case shadowOutcomeDeny:
		b.Deny++
	default:
		b.Deny++
	}
}

type shadowSummaryBucket struct {
	Minute string `json:"minute"`
	Allow  int    `json:"allow"`
	Review int    `json:"review"`
	Deny   int    `json:"deny"`
}

type shadowSummaryResponse struct {
	Mode          EnforcementMode       `json:"mode"`
	WindowMinutes int                   `json:"window_minutes"`
	GeneratedAt   string                `json:"generated_at"`
	Totals        shadowBucket          `json:"totals"`
	Buckets       []shadowSummaryBucket `json:"buckets"`
}

func (h *Handler) handleShadowSummary(w http.ResponseWriter, r *http.Request) {
	windowMinutes := 60
	if raw := strings.TrimSpace(r.URL.Query().Get("window_minutes")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 || v > 24*60 {
			writeError(w, http.StatusBadRequest, "window_minutes must be an integer between 1 and 1440")
			return
		}
		windowMinutes = v
	}

	resp := shadowSummaryResponse{
		Mode:          h.mode,
		WindowMinutes: windowMinutes,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Totals:        shadowBucket{},
		Buckets:       []shadowSummaryBucket{},
	}

	if h.mode != EnforcementModeShadow {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	cutoff := time.Now().UTC().Add(-time.Duration(windowMinutes) * time.Minute).Truncate(time.Minute)
	h.shadow.mu.Lock()
	minutes := make([]time.Time, 0, len(h.shadow.byMinute))
	for minute := range h.shadow.byMinute {
		if !minute.Before(cutoff) {
			minutes = append(minutes, minute)
		}
	}
	sort.Slice(minutes, func(i, j int) bool { return minutes[i].Before(minutes[j]) })

	for _, minute := range minutes {
		b := h.shadow.byMinute[minute]
		resp.Totals.Allow += b.Allow
		resp.Totals.Review += b.Review
		resp.Totals.Deny += b.Deny
		resp.Buckets = append(resp.Buckets, shadowSummaryBucket{
			Minute: minute.Format(time.RFC3339),
			Allow:  b.Allow,
			Review: b.Review,
			Deny:   b.Deny,
		})
	}
	h.shadow.mu.Unlock()

	writeJSON(w, http.StatusOK, resp)
}

func outcomeFrom(allowed, requiresReview bool) shadowOutcome {
	if requiresReview {
		return shadowOutcomeReview
	}
	if allowed {
		return shadowOutcomeAllow
	}
	return shadowOutcomeDeny
}

// ─── Policy Simulator / Replay ──────────────────────────────────────────────

type simulatorReplayRequest struct {
	ProposedPolicyYAML string               `json:"proposed_policy_yaml"`
	Traces             []simulatorTraceItem `json:"traces"`
}

// The simulator's trace and decision types live in internal/simulate, shared
// with `lelu-cli policy replay`.
type simulatorTraceItem = simulate.Trace

type simulatorDecision = simulate.Decision

type simulatorReplayDelta struct {
	ID      string            `json:"id,omitempty"`
	Index   int               `json:"index"`
	Kind    string            `json:"kind"`
	Action  string            `json:"action"`
	Actor   string            `json:"actor,omitempty"`
	UserID  string            `json:"user_id,omitempty"`
	Changed bool              `json:"changed"`
	Before  simulatorDecision `json:"before"`
	After   simulatorDecision `json:"after"`
}

type simulatorReplaySummary struct {
	Total         int `json:"total"`
	Changed       int `json:"changed"`
	AllowToDeny   int `json:"allow_to_deny"`
	AllowToReview int `json:"allow_to_review"`
	ReviewToDeny  int `json:"review_to_deny"`
	DenyToAllow   int `json:"deny_to_allow"`
	ReviewToAllow int `json:"review_to_allow"`
	DenyToReview  int `json:"deny_to_review"`
	OtherChanges  int `json:"other_changes"`
}

type simulatorReplayResponse struct {
	Summary simulatorReplaySummary `json:"summary"`
	Items   []simulatorReplayDelta `json:"items"`
}

func (h *Handler) handleSimulatorReplay(w http.ResponseWriter, r *http.Request) {
	var req simulatorReplayRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.ProposedPolicyYAML) == "" {
		writeError(w, http.StatusBadRequest, "proposed_policy_yaml is required")
		return
	}

	proposed := evaluator.New()
	if err := proposed.LoadPolicyBytes([]byte(req.ProposedPolicyYAML)); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid proposed_policy_yaml: %v", err))
		return
	}

	resp := simulatorReplayResponse{
		Summary: simulatorReplaySummary{Total: len(req.Traces)},
		Items:   make([]simulatorReplayDelta, 0, len(req.Traces)),
	}

	for i, tr := range req.Traces {
		before, err := h.evaluateTraceForSimulator(r.Context(), h.eval, tr)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("trace[%d]: %v", i, err))
			return
		}
		after, err := h.evaluateTraceForSimulator(r.Context(), proposed, tr)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("trace[%d] against proposed policy: %v", i, err))
			return
		}

		changed := before.Outcome != after.Outcome || before.DowngradedScope != after.DowngradedScope
		if changed {
			resp.Summary.Changed++
			h.incrementTransitionCounter(&resp.Summary, before.Outcome, after.Outcome)
		}

		resp.Items = append(resp.Items, simulatorReplayDelta{
			ID:      tr.ID,
			Index:   i,
			Kind:    strings.ToLower(strings.TrimSpace(tr.Kind)),
			Action:  tr.Action,
			Actor:   tr.Actor,
			UserID:  tr.UserID,
			Changed: changed,
			Before:  before,
			After:   after,
		})
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) evaluateTraceForSimulator(ctx context.Context, eval *evaluator.Evaluator, tr simulatorTraceItem) (simulatorDecision, error) {
	sim := simulate.Evaluator{Gate: h.confGate, Calibrator: h.confCalibrator}
	return sim.Evaluate(ctx, eval, tr)
}

func (h *Handler) incrementTransitionCounter(summary *simulatorReplaySummary, before, after string) {
	transition := before + "->" + after
	switch transition {
	case "allow->deny":
		summary.AllowToDeny++
	case "allow->review":
		summary.AllowToReview++
	case "review->deny":
		summary.ReviewToDeny++
	case "deny->allow":
		summary.DenyToAllow++
	case "review->allow":
		summary.ReviewToAllow++
	case "deny->review":
		summary.DenyToReview++
	default:
		summary.OtherChanges++
	}
}

// ─── Mint Token ───────────────────────────────────────────────────────────────

type mintTokenRequest struct {
	TenantID   string `json:"tenant_id"`
	Scope      string `json:"scope"`
	ActingFor  string `json:"acting_for"`
	TTLSeconds int64  `json:"ttl_seconds"`
}

type mintTokenResponse struct {
	Token     string `json:"token"`
	TokenID   string `json:"token_id"`
	ExpiresAt int64  `json:"expires_at"`
}

func (h *Handler) handleMintToken(w http.ResponseWriter, r *http.Request) {
	var req mintTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return

	}

	if key := rateLimitKey(r.Context(), req.TenantID); h.rateLimit != nil && !h.rateLimit.AllowMint(key) {
		h.writeRateLimitedAudited(w, r, key, "token_mint", h.rateLimit.MintRetryAfter(key))
		return
	}

	principal, hasPrincipal := principalFromContext(r.Context())
	if hasPrincipal && principal.Class == ClassAgent {
		if errMsg := validateAgentMintRequest(req); errMsg != "" {
			writeError(w, http.StatusForbidden, errMsg)
			return
		}
	}

	ttl := time.Duration(req.TTLSeconds) * time.Second
	result, err := h.tokenSvc.MintAgentToken(r.Context(), req.Scope, req.ActingFor, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if hasPrincipal && principal.Class == ClassAgent && principal.CredentialID != "" {
		h.recordTokenOwner(result.TokenID, principal.CredentialID)
	}
	h.auditSecurityEvent(r, audit.ActionTokenMint, "allowed", "capability token minted", map[string]string{
		"token_id":   result.TokenID,
		"scope":      req.Scope,
		"acting_for": req.ActingFor,
		"expires_at": result.ExpiresAt.UTC().Format(time.RFC3339),
	})

	writeJSON(w, http.StatusOK, mintTokenResponse{
		Token:     result.Token,
		TokenID:   result.TokenID,
		ExpiresAt: result.ExpiresAt.Unix(),
	})
}

// validateAgentMintRequest ensures an agent credential can only mint
// short-lived, non-privileged scopes for itself.
func validateAgentMintRequest(req mintTokenRequest) string {
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		return "forbidden: agent token mint requires an explicit non-empty scope"
	}
	if req.TTLSeconds > 3600 {
		return "forbidden: agent token ttl_seconds cannot exceed 3600"
	}
	for _, tok := range strings.Fields(scope) {
		lower := strings.ToLower(tok)
		if lower == "*" ||
			lower == "admin" || strings.HasPrefix(lower, "admin:") ||
			lower == "reviewer" || strings.HasPrefix(lower, "reviewer:") ||
			lower == "policy" || strings.HasPrefix(lower, "policy:") ||
			lower == "vault" || strings.HasPrefix(lower, "vault:") {
			return fmt.Sprintf("forbidden: agent credentials cannot mint privileged scope %q", tok)
		}
	}
	return ""
}

const maxTrackedTokenOwners = 10_000

func (h *Handler) recordTokenOwner(tokenID, credentialID string) {
	h.tokenOwnersMu.Lock()
	defer h.tokenOwnersMu.Unlock()
	if h.tokenOwners == nil || len(h.tokenOwners) >= maxTrackedTokenOwners {
		h.tokenOwners = make(map[string]string)
	}
	h.tokenOwners[tokenID] = credentialID
}

func (h *Handler) checkAndDeleteTokenOwner(tokenID, credentialID string) bool {
	h.tokenOwnersMu.Lock()
	defer h.tokenOwnersMu.Unlock()
	owner, ok := h.tokenOwners[tokenID]
	if !ok || owner != credentialID {
		return false
	}
	delete(h.tokenOwners, tokenID)
	return true
}

// ─── Revoke Token ─────────────────────────────────────────────────────────────

func (h *Handler) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	tokenID := r.PathValue("tokenID")
	if tokenID == "" {
		writeError(w, http.StatusBadRequest, "missing token_id")
		return
	}
	if principal, ok := principalFromContext(r.Context()); ok && principal.Class == ClassAgent {
		if principal.CredentialID == "" || !h.checkAndDeleteTokenOwner(tokenID, principal.CredentialID) {
			writeError(w, http.StatusForbidden, "forbidden: agent credentials can only revoke tokens they minted")
			return
		}
	}
	if err := h.tokenSvc.RevokeToken(r.Context(), tokenID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.auditSecurityEvent(r, audit.ActionTokenRevoke, "allowed", "capability token revoked", map[string]string{
		"token_id": tokenID,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

// ─── OAuth Token Vault ────────────────────────────────────────────────────────

func (h *Handler) handleVaultStore(w http.ResponseWriter, r *http.Request) {
	if h.vaultSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "vault not configured")
		return
	}
	var req struct {
		AgentID      string   `json:"agent_id"`
		UserID       string   `json:"user_id"`
		Provider     string   `json:"provider"`
		AccessToken  string   `json:"access_token"`
		RefreshToken string   `json:"refresh_token,omitempty"`
		Scopes       []string `json:"scopes,omitempty"`
		ExpiresIn    int      `json:"expires_in,omitempty"` // seconds; 0 = non-expiring
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	storeReq := vault.StoreRequest{
		AgentID:      req.AgentID,
		UserID:       req.UserID,
		Provider:     req.Provider,
		AccessToken:  req.AccessToken,
		RefreshToken: req.RefreshToken,
		Scopes:       req.Scopes,
	}
	if req.ExpiresIn > 0 {
		storeReq.ExpiresAt = time.Now().UTC().Add(time.Duration(req.ExpiresIn) * time.Second)
	}

	entry, err := h.vaultSvc.Store(r.Context(), storeReq)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Identifiers only: the access and refresh tokens never reach the log.
	h.auditSecurityEvent(r, audit.ActionVaultStore, "allowed", "vault credential stored", map[string]string{
		"credential_id": entry.ID,
		"agent_id":      entry.AgentID,
		"user_id":       entry.UserID,
		"provider":      entry.Provider,
		"scopes":        strings.Join(entry.Scopes, " "),
	})
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"id":         entry.ID,
		"agent_id":   entry.AgentID,
		"user_id":    entry.UserID,
		"provider":   entry.Provider,
		"scopes":     entry.Scopes,
		"expires_at": nullTime(entry.ExpiresAt),
		"created_at": entry.CreatedAt,
	})
}

func (h *Handler) handleVaultGetToken(w http.ResponseWriter, r *http.Request) {
	if h.vaultSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "vault not configured")
		return
	}
	agentID := r.URL.Query().Get("agent_id")
	userID := r.URL.Query().Get("user_id")
	provider := r.URL.Query().Get("provider")
	if agentID == "" || userID == "" || provider == "" {
		writeError(w, http.StatusBadRequest, "agent_id, user_id, and provider are required")
		return
	}
	// user_id is caller-supplied — without this check, any valid account-bound
	// key could read any other account's decrypted provider access token by
	// naming their user_id. Only the static admin credential (self-hosted,
	// single operator) may act outside its own identity. See Nate Howard's
	// review.
	vaultRes := map[string]string{"agent_id": agentID, "user_id": userID, "provider": provider}
	if principal, ok := principalFromContext(r.Context()); !ok || !principalMayActAs(principal, userID) {
		h.auditSecurityEvent(r, audit.ActionVaultRead, "denied", "vault read for a different user_id", vaultRes)
		writeError(w, http.StatusForbidden, "cannot access vault credentials for a different user_id")
		return
	}

	entry, err := h.vaultSvc.Get(r.Context(), agentID, userID, provider)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if r.URL.Query().Get("format") == "handle" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"agent_id":          entry.AgentID,
			"user_id":           entry.UserID,
			"provider":          entry.Provider,
			"credential_handle": fmt.Sprintf("vault_handle:%s:%s:%s", entry.Provider, entry.AgentID, entry.UserID),
			"scopes":            entry.Scopes,
			"expires_at":        nullTime(entry.ExpiresAt),
		})
		return
	}
	// The decrypted token goes to the caller, never to the log.
	h.auditSecurityEvent(r, audit.ActionVaultRead, "allowed", "vault credential read", vaultRes)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"agent_id":     entry.AgentID,
		"user_id":      entry.UserID,
		"provider":     entry.Provider,
		"access_token": entry.AccessToken,
		"scopes":       entry.Scopes,
		"expires_at":   nullTime(entry.ExpiresAt),
		"refreshed":    entry.Refreshed,
	})
}

type vaultInjectRequest struct {
	AgentID  string `json:"agent_id"`
	UserID   string `json:"user_id"`
	Provider string `json:"provider"`
	Server   string `json:"server,omitempty"`
	TraceID  string `json:"trace_id,omitempty"`
}

type injectGrant struct {
	userID        string
	actor         string
	server        string
	expiresAt     time.Time
	usedProviders map[string]bool
}

const (
	injectGrantTTL        = 2 * time.Minute
	injectGrantMaxEntries = 10_000
)

func (h *Handler) recordInjectGrant(traceID, userID, actor, serverName string) {
	if traceID == "" || actor == "" {
		return
	}
	now := time.Now()
	h.injectGrantsMu.Lock()
	defer h.injectGrantsMu.Unlock()
	if h.injectGrants == nil {
		h.injectGrants = make(map[string]injectGrant)
	}
	// Evict expired grants from the front of the insertion/expiry-ordered queue (O(1) amortized).
	head := 0
	for head < len(h.injectGrantOrder) {
		oldestID := h.injectGrantOrder[head]
		g, ok := h.injectGrants[oldestID]
		if !ok {
			head++
			continue
		}
		if now.After(g.expiresAt) {
			delete(h.injectGrants, oldestID)
			head++
			continue
		}
		break
	}
	for len(h.injectGrants) >= injectGrantMaxEntries && head < len(h.injectGrantOrder) {
		oldestID := h.injectGrantOrder[head]
		head++
		delete(h.injectGrants, oldestID)
	}
	if head > 0 {
		remaining := len(h.injectGrantOrder) - head
		if head >= 256 || remaining == 0 {
			compacted := make([]string, remaining)
			copy(compacted, h.injectGrantOrder[head:])
			h.injectGrantOrder = compacted
		} else {
			h.injectGrantOrder = h.injectGrantOrder[head:]
		}
	}
	if _, exists := h.injectGrants[traceID]; !exists {
		h.injectGrantOrder = append(h.injectGrantOrder, traceID)
	}
	h.injectGrants[traceID] = injectGrant{
		userID:        userID,
		actor:         actor,
		server:        serverName,
		expiresAt:     now.Add(injectGrantTTL),
		usedProviders: make(map[string]bool),
	}
}

func (h *Handler) consumeInjectGrant(traceID, userID, actor, serverName, provider string) bool {
	if traceID == "" || userID == "" || actor == "" || provider == "" {
		return false
	}
	h.injectGrantsMu.Lock()
	defer h.injectGrantsMu.Unlock()
	if h.injectGrants == nil {
		return false
	}
	g, ok := h.injectGrants[traceID]
	if !ok {
		return false
	}
	if time.Now().After(g.expiresAt) {
		delete(h.injectGrants, traceID)
		return false
	}
	if g.actor != actor || g.userID != userID {
		return false
	}
	if g.server != "" && serverName != g.server {
		return false
	}
	if g.usedProviders[provider] {
		return false
	}
	g.usedProviders[provider] = true
	return true
}

// handleVaultInject resolves a stored credential for execution-time injection
// by the MCP proxy (ClassProxy or ClassAdmin only), bound to a single-use
// approved decision (trace_id, agent_id, user_id, server, provider), and writes
// an audit record naming which credential was used without its secret value.
func (h *Handler) handleVaultInject(w http.ResponseWriter, r *http.Request) {
	if h.vaultSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "vault not configured")
		return
	}
	var req vaultInjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.AgentID == "" || req.UserID == "" || req.Provider == "" || req.TraceID == "" {
		writeError(w, http.StatusBadRequest, "agent_id, user_id, provider, and trace_id are required")
		return
	}
	principal, ok := principalFromContext(r.Context())
	if !ok || (principal.Class != ClassProxy && !principalMayActAs(principal, req.UserID)) {
		writeError(w, http.StatusForbidden, "cannot inject vault credentials for a different user_id")
		return
	}
	if !h.consumeInjectGrant(req.TraceID, req.UserID, req.AgentID, req.Server, req.Provider) {
		writeError(w, http.StatusForbidden, "no valid approved decision for this trace_id, agent_id, server, and provider")
		return
	}
	entry, err := h.vaultSvc.Get(r.Context(), req.AgentID, req.UserID, req.Provider)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if h.audit != nil {
		res := map[string]string{
			"provider": req.Provider,
			"user_id":  req.UserID,
		}
		if req.Server != "" {
			res["server"] = req.Server
		}
		h.audit.Log(audit.Event{
			TenantID: req.UserID,
			TraceID:  req.TraceID,
			Actor:    req.AgentID,
			Action:   "vault:inject",
			Resource: res,
			Decision: "allowed",
			Reason:   fmt.Sprintf("injected %s credential for upstream execution", req.Provider),
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provider":     entry.Provider,
		"access_token": entry.AccessToken,
		"expires_at":   nullTime(entry.ExpiresAt),
	})
}

func (h *Handler) handleVaultRevoke(w http.ResponseWriter, r *http.Request) {
	if h.vaultSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "vault not configured")
		return
	}
	agentID := r.URL.Query().Get("agent_id")
	userID := r.URL.Query().Get("user_id")
	provider := r.URL.Query().Get("provider")
	if agentID == "" || userID == "" || provider == "" {
		writeError(w, http.StatusBadRequest, "agent_id, user_id, and provider are required")
		return
	}
	vaultRes := map[string]string{"agent_id": agentID, "user_id": userID, "provider": provider}
	if principal, ok := principalFromContext(r.Context()); !ok || !principalMayActAs(principal, userID) {
		h.auditSecurityEvent(r, audit.ActionVaultRevoke, "denied", "vault revoke for a different user_id", vaultRes)
		writeError(w, http.StatusForbidden, "cannot revoke vault credentials for a different user_id")
		return
	}
	if err := h.vaultSvc.Revoke(r.Context(), agentID, userID, provider); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	h.auditSecurityEvent(r, audit.ActionVaultRevoke, "allowed", "vault credential revoked", vaultRes)
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

func (h *Handler) handleVaultList(w http.ResponseWriter, r *http.Request) {
	if h.vaultSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "vault not configured")
		return
	}
	agentID := r.URL.Query().Get("agent_id")
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent_id is required")
		return
	}
	summaries, err := h.vaultSvc.ListByAgent(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.auditSecurityEvent(r, audit.ActionVaultList, "allowed", "vault credentials listed", map[string]string{
		"agent_id": agentID,
		"count":    strconv.Itoa(len(summaries)),
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{"credentials": summaries})
}

func (h *Handler) handleVaultProviders(w http.ResponseWriter, _ *http.Request) {
	if h.vaultSvc == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{"providers": []string{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"providers": h.vaultSvc.Providers()})
}

// ─── Human Approval Queue ─────────────────────────────────────────────────────

func (h *Handler) handleQueueList(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	// Pagination, and a real total. A fixed page of 50 with no cursor and no
	// count meant a reviewer could not tell "these are all of them" from
	// "these are the newest 50 of four thousand" — and an item pushed off the
	// page was invisible rather than merely on page two.
	limit := int64(50)
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	var offset int64
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			offset = n
		}
	}

	// An account-bound key sees only its own account's reviews. Every item's
	// TenantID was set from the verified principal at enqueue time, so it is
	// safe to filter on; only the static admin credential sees the whole
	// queue.
	principal, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, "unauthorized")
		return
	}
	var page queue.PendingPage
	var err error
	if principal.IsStaticAdminKey {
		page, err = h.queue.ListPendingPage(r.Context(), limit, offset)
	} else {
		page, err = h.queue.ListPendingPageForTenant(r.Context(), principal.UserID, limit, offset)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  page.Items,
		"count":  len(page.Items),
		"total":  page.Total,
		"offset": page.Offset,
		"limit":  page.Limit,
	})
}

// queueItemForCaller loads a review item and checks that the caller's
// account owns it, writing the error response itself when either fails. An
// item belonging to another account is reported exactly like a missing one,
// so review IDs can't be probed across accounts.
func (h *Handler) queueItemForCaller(w http.ResponseWriter, r *http.Request, id string) (*queue.ReviewRequest, bool) {
	item, err := h.queue.Get(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return nil, false
	}
	principal, ok := principalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("queue: item %q not found", id))
		return nil, false
	}
	if principal.Class == ClassAgent {
		if item.CredentialName != "" && principal.CredentialName != item.CredentialName {
			writeError(w, http.StatusNotFound, fmt.Sprintf("queue: item %q not found", id))
			return nil, false
		}
		// In non-strict mode, legacy reviews enqueued under API_KEY have no
		// CredentialName. Allowing access here preserves migration compatibility
		// while redeem still enforces the bound payload effectFingerprint.
		if item.CredentialName == "" && principal.CredentialName != "" && h.strictAuth {
			writeError(w, http.StatusNotFound, fmt.Sprintf("queue: item %q not found", id))
			return nil, false
		}
		return item, true
	}
	if principal.Class == ClassReviewer {
		return item, true
	}
	if !principalMayActAs(principal, item.TenantID) {
		writeError(w, http.StatusNotFound, fmt.Sprintf("queue: item %q not found", id))
		return nil, false
	}
	return item, true
}

func (h *Handler) handleQueueGet(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	item, ok := h.queueItemForCaller(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, item)
}

type resolveRequest struct {
	ResolvedBy string `json:"resolved_by"`
	Note       string `json:"note"`
	// Scope and TTLSeconds apply to approve only: "once" (default) approves
	// this call; "same_call" or "action" also create a standing grant for
	// TTLSeconds. See approvals.go.
	Scope      string `json:"scope,omitempty"`
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
}

func (h *Handler) handleQueueApprove(w http.ResponseWriter, r *http.Request) {
	h.handleQueueResolve(w, r, true)
}

func (h *Handler) handleQueueDeny(w http.ResponseWriter, r *http.Request) {
	h.handleQueueResolve(w, r, false)
}

// handleQueueResolve records a human decision on a flagged action.
//
// Reviewer identity comes from a reviewer credential when one is configured
// (LELU_REVIEWER_KEYS), and the request body's resolved_by is ignored in that
// mode. That is the only mode in which the pause-approve-resume guarantee
// actually holds, because it is the only one where the resolver is provably
// not the agent under review: the flagged agent holds an ordinary API key,
// the same credential this endpoint otherwise accepts.
//
// Without reviewer credentials the endpoint stays usable but is not a
// security control, and it now says so rather than implying otherwise:
// resolved_by is mandatory and non-empty, so an item can never be resolved
// with no attribution at all, and the response carries reviewer_authenticated
// so a consumer can tell an authenticated decision from a claimed one.
func (h *Handler) handleQueueResolve(w http.ResponseWriter, r *http.Request, approve bool) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	id := r.PathValue("id")
	var req resolveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	item, ok := h.queueItemForCaller(w, r, id)
	if !ok {
		return
	}

	var resolvedBy string
	reviewerAuthenticated := false

	if principal, ok := principalFromContext(r.Context()); ok && principal.Class == ClassReviewer {
		resolvedBy = principal.CredentialName
		reviewerAuthenticated = true
	} else if h.hasReviewerCredentials() {
		name, ok := h.reviewerFromRequest(r)
		if !ok {
			writeError(w, http.StatusForbidden,
				"a valid reviewer credential ("+reviewerHeader+" or Bearer token) is required to resolve a human_review item")
			return
		}
		// Identity from the credential, never from the body. The body value
		// is not merely untrusted here — accepting it at all would reopen the
		// gap the credential exists to close.
		resolvedBy = name
		reviewerAuthenticated = true
	} else {
		resolvedBy = strings.TrimSpace(req.ResolvedBy)
		// Required. The guard this replaces was `resolved_by != "" && ==
		// actor`, so omitting the field skipped the check entirely: the
		// easiest possible request body was the one that both defeated the
		// self-approval check and left the item recorded as resolved by
		// nobody.
		if resolvedBy == "" {
			writeError(w, http.StatusBadRequest,
				"resolved_by is required and must name the human resolving this item")
			return
		}
		// Closes the literal case only — an actor resolving under its own
		// name. Any other string still passes, with the same key. That is
		// inherent to self-asserted identity and is why the reviewer
		// credential above exists.
		if resolvedBy == item.Actor {
			writeError(w, http.StatusForbidden, "an actor cannot resolve its own human_review item")
			return
		}
	}

	// Captured before resolving so the calibrate stage can train on this real
	// reviewer outcome (approved ⇒ the action was safe).
	rawConfidence := item.ConfidenceScore

	var err error
	var vote queue.VoteResult
	if approve {
		if msg, code := checkApproval(item, req, reviewerAuthenticated); code != 0 {
			writeError(w, code, msg)
			return
		}
		vote, err = h.queue.ApproveVote(r.Context(), id, resolvedBy, req.Note)
	} else {
		err = h.queue.Deny(r.Context(), id, resolvedBy, req.Note)
	}
	if err != nil {
		if errors.Is(err, queue.ErrDuplicateApprover) {
			writeError(w, http.StatusConflict, "you have already approved this item; it needs approvals from other reviewers")
			return
		}
		// A resolution that lost the race must not report success. Reporting
		// {"success":true} to a reviewer whose denial was overwritten by a
		// concurrent approval is the specific failure this distinguishes.
		if errors.Is(err, queue.ErrAlreadyResolved) {
			current, cerr := h.queue.Get(r.Context(), id)
			status := ""
			if cerr == nil {
				status = string(current.Status)
			}
			writeJSON(w, http.StatusConflict, map[string]any{
				"success":        false,
				"error":          "this item was already resolved; your decision was not applied",
				"current_status": status,
			})
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// A quorum vote that doesn't complete the quorum leaves the item pending:
	// record the vote and stop. Nothing below may run until the item is
	// actually resolved.
	if approve && !vote.Approved {
		h.audit.LogEngineDecision(r.Context(), item.TenantID, "reviewer:"+resolvedBy, "review:approve-vote",
			map[string]string{
				"review_id":          id,
				"reviewed_actor":     item.Actor,
				"reviewed_action":    item.Action,
				"approvals":          strconv.Itoa(vote.Count),
				"approvals_required": strconv.Itoa(vote.Required),
			},
			true, fmt.Sprintf("human_review %s: approval %d of %d by %s: %s", id, vote.Count, vote.Required, resolvedBy, req.Note), rawConfidence, 0, req.Note)
		writeJSON(w, http.StatusOK, map[string]any{
			"success":                true,
			"status":                 string(queue.StatusPending),
			"approvals":              vote.Count,
			"approvals_required":     vote.Required,
			"resolved_by":            resolvedBy,
			"reviewer_authenticated": reviewerAuthenticated,
		})
		return
	}

	h.confCalibrator.RecordReview(rawConfidence, approve)

	// The resolution is a decision in its own right and goes in the signed
	// audit log, naming the resolver. Previously only the later redeem was
	// logged, attributed to the agent, so nothing in the trail said who
	// approved — or that the approver and the agent were the same key.
	verb, past := "deny", "denied"
	if approve {
		verb, past = "approve", "approved"
	}
	h.audit.LogEngineDecision(r.Context(), item.TenantID, "reviewer:"+resolvedBy, "review:"+verb,
		map[string]string{
			"review_id":              id,
			"reviewed_actor":         item.Actor,
			"reviewed_action":        item.Action,
			"reviewer_authenticated": strconv.FormatBool(reviewerAuthenticated),
		},
		approve, fmt.Sprintf("human_review %s %s by %s: %s", id, past, resolvedBy, req.Note), rawConfidence, 0, req.Note)

	// The verdict is the outcome signal for the agent's reputation (#74), but
	// only an authenticated reviewer's: a self-asserted resolved_by would let
	// an agent approve its own items under another name and raise its own
	// score. The calibrator above still takes claimed verdicts.
	if item.ReputationActor != "" && reviewerAuthenticated && h.reputationMgr != nil {
		if err := h.reputationMgr.RecordDecision(r.Context(), item.ReputationActor, "autonomous", rawConfidence, approve, "review:"+verb); err != nil {
			log.Printf("failed to record review verdict for reputation: %v", err)
		}
	}

	// If this review item was raised for an MCP tool definition drift or
	// server typosquat, propagate the human resolution to the pin registry.
	if h.mcpTools != nil {
		principal, _ := principalFromContext(r.Context())
		if approve {
			if acc, found, aerr := h.mcpTools.AcceptByReviewID(r.Context(), item.TenantID, principal.IsStaticAdminKey, id, resolvedBy); aerr != nil {
				log.Printf("mcp tool accept on review %s failed: %v", id, aerr)
			} else if found {
				h.logMCPToolAccepted(acc, id, reviewerAuthenticated)
			}
		} else {
			if _, rerr := h.mcpTools.RejectByReviewID(r.Context(), item.TenantID, principal.IsStaticAdminKey, id); rerr != nil {
				log.Printf("mcp tool reject on review %s failed: %v", id, rerr)
			}
		}
	}

	resp := map[string]any{
		"success":                true,
		"resolved_by":            resolvedBy,
		"reviewer_authenticated": reviewerAuthenticated,
	}
	if approve {
		resp["approvals"] = vote.Count
		resp["approvals_required"] = vote.Required
		// The approval stands even if the grant can't be stored; say so
		// rather than failing a decision that has already been recorded.
		if grant, gerr := h.createGrantFromApproval(r.Context(), item, req, resolvedBy); gerr != nil {
			log.Printf("standing grant for review %s failed: %v", id, gerr)
			resp["grant_error"] = gerr.Error()
		} else if grant != nil {
			resp["grant"] = grant
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleQueueRedeem re-checks an approval against the payload actually about
// to be executed.
//
// Without this step, a human approval binds to a review ID and nothing more:
// the agent gets one payload approved, and can then execute a different one
// under the same ID, because no later stage ever compares the two. The gap
// isn't that the approval is forgeable — it's that it was never bound to
// anything specific in the first place. Redemption closes it by recomputing
// the effect fingerprint from the payload presented here and requiring it to
// match what was fingerprinted at enqueue time.
//
// Deliberately a separate call rather than folding this into
// /v1/agent/authorize: an authorize request asks "may I?", a redemption
// asserts "I am about to". Those are different questions, and answering the
// second one requires the caller to commit to a specific payload.
func (h *Handler) handleQueueRedeem(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	id := r.PathValue("id")

	var req agentAuthorizeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Another account could otherwise spend this approval: the payload it
	// needs to match is readable from the item, and a redemption consumes
	// the approval the owning agent was waiting for.
	item, ok := h.queueItemForCaller(w, r, id)
	if !ok {
		return
	}
	// The fingerprint taken at enqueue covered tenant_id after authorize had
	// replaced it with the verified account, so the same must happen here or
	// an account-bound agent's redemption never matches its own approval.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	res, err := h.queue.Redeem(r.Context(), id, effectFingerprint(req), queue.DefaultApprovalTTL)
	if err != nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("review %q not found", id))
		return
	}

	traceID := audit.NewTraceID()
	decision := "denied"
	if res.Allowed {
		decision = "allowed"
		grantUserID := item.ActingFor
		if grantUserID == "" {
			grantUserID = item.TenantID
		}
		var mcpServer string
		if ref := mcpToolRef(req); ref != nil {
			mcpServer = ref.Server
		}
		h.recordInjectGrant(traceID, grantUserID, req.Actor, mcpServer)
	}
	// A redemption is a decision about whether an effect may happen, so it
	// belongs in the audit log exactly like an authorize decision does — a
	// refused redemption is the interesting record, and it would otherwise
	// leave no trace at all.
	h.audit.Log(audit.Event{
		TenantID:  item.TenantID,
		TraceID:   traceID,
		Actor:     req.Actor,
		Action:    req.Action,
		Resource:  req.Resource,
		Args:      req.Args,
		Decision:  decision,
		Reason:    "redeem review " + id + ": " + res.Reason,
		Timestamp: time.Now().UTC(),
	})

	status := http.StatusOK
	if !res.Allowed {
		status = http.StatusForbidden
	}
	writeJSON(w, status, map[string]any{
		"allowed":   res.Allowed,
		"reason":    res.Reason,
		"review_id": id,
		"trace_id":  traceID,
	})
}

// handleQueueWait long-polls until the item is resolved or the timeout elapses.
// Query param: timeout_ms (default 30000, max 60000).
// Returns 200 when approved/denied, 408 when still pending after timeout.
func (h *Handler) handleQueueWait(w http.ResponseWriter, r *http.Request) {
	if h.queue == nil {
		writeError(w, http.StatusServiceUnavailable, "queue not configured")
		return
	}
	id := r.PathValue("id")

	timeoutMs := 30_000
	if q := r.URL.Query().Get("timeout_ms"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			if v > 60_000 {
				v = 60_000
			}
			timeoutMs = v
		}
	}

	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	// The server-wide WriteTimeout (10 s) would cut a long poll off with no
	// response. Extend the write deadline for this request only. This needs
	// every ResponseWriter wrapper between the server and here to implement
	// Unwrap; if one doesn't, the call fails and the wait is cut off at 10 s,
	// so say so in the log rather than failing silently.
	if err := http.NewResponseController(w).SetWriteDeadline(deadline.Add(5 * time.Second)); err != nil {
		log.Printf("queue wait %s: could not extend write deadline, response may be cut off by the server WriteTimeout: %v", id, err)
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		item, ok := h.queueItemForCaller(w, r, id)
		if !ok {
			return
		}
		if item.Status != queue.StatusPending {
			writeJSON(w, http.StatusOK, item)
			return
		}
		if time.Now().After(deadline) {
			writeJSON(w, http.StatusRequestTimeout, item)
			return
		}
		select {
		case <-ticker.C:
		case <-r.Context().Done():
			return
		}
	}
}

// ─── Output Scanning (indirect injection defense) ─────────────────────────────

type scanOutputRequest struct {
	Output   string            `json:"output"`
	Actor    string            `json:"actor,omitempty"`
	Action   string            `json:"action,omitempty"`
	Resource map[string]string `json:"resource,omitempty"`
}

type scanOutputResponse struct {
	Safe     bool    `json:"safe"`
	Detected bool    `json:"detected"`
	Pattern  string  `json:"pattern,omitempty"`
	Source   string  `json:"source,omitempty"`
	Method   string  `json:"method,omitempty"`
	Score    float64 `json:"score,omitempty"`
}

func (h *Handler) handleScanOutput(w http.ResponseWriter, r *http.Request) {
	var req scanOutputRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Output == "" {
		writeError(w, http.StatusBadRequest, "output is required")
		return
	}
	result := injection.Detect(req.Output, req.Resource)
	writeJSON(w, http.StatusOK, scanOutputResponse{
		Safe:     !result.Detected,
		Detected: result.Detected,
		Pattern:  result.Pattern,
		Source:   result.Source,
		Method:   result.Method,
		Score:    result.Score,
	})
}

// ─── Policy Management ────────────────────────────────────────────────────────

func (h *Handler) handlePolicyGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"digest":      h.eval.PolicyDigest(),
		"policy_path": h.policyPath,
		"source":      "engine",
	})
}

func (h *Handler) handlePolicyValidate(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	probe := evaluator.New()
	if err := probe.LoadPolicyBytes(body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	out := map[string]any{
		"valid":  true,
		"digest": probe.PolicyDigest(),
	}
	if warnings := probe.PolicyWarnings(); len(warnings) > 0 {
		out["warnings"] = warnings
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) handlePolicyPut(w http.ResponseWriter, r *http.Request) {
	// Policy is one shared Rego file for the whole engine process — there is
	// no per-tenant policy to scope this to, so only the operator's static
	// admin credential may touch it, in every auth mode. The previous check
	// only ran `if h.apiKey != ""`, which meant it silently did nothing in
	// PLATFORM_URL mode: any account-bound lelu_sk_ key, from any customer,
	// could overwrite the global policy for every tenant on the engine. See
	// Nate Howard's review.
	principal, ok := principalFromContext(r.Context())
	if !ok || principal.EffectiveClass() != ClassAdmin {
		writeError(w, http.StatusForbidden, "policy mutation requires the admin API key")
		return
	}

	// Optimistic concurrency — If-Match must equal active digest when provided.
	if im := r.Header.Get("If-Match"); im != "" && im != h.eval.PolicyDigest() {
		writeError(w, http.StatusPreconditionFailed, "policy changed since last read; GET /v1/policy for the current digest and retry")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}

	h.policyMu.Lock()
	defer h.policyMu.Unlock()

	// Validate into a throwaway evaluator — never touch the live one on error.
	probe := evaluator.New()
	if err := probe.LoadPolicyBytes(body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Persist first (atomic rename). If the write fails, the live policy is
	// untouched and the new policy won't survive a restart if we were to swap it.
	if h.policyPath != "" {
		if !h.policyWritable {
			// Reported up front rather than as a filesystem error after the
			// fact. The stock compose mounts the policy directory read-only,
			// so this endpoint could never succeed there — an operator
			// deserves to be told that's a deployment choice, not a
			// transient failure.
			writeError(w, http.StatusNotImplemented,
				"policy updates are disabled in this deployment: the policy directory is mounted read-only. Mount it writable, or manage policy through your deployment pipeline.")
			return
		}
		if err := atomicWritePolicy(h.policyPath, body); err != nil {
			// Deliberately does not echo err: it names the internal temp path.
			log.Printf("policy persist failed for %s: %v", h.policyPath, err)
			writeError(w, http.StatusInsufficientStorage, "persist failed; policy unchanged")
			return
		}
	}

	// Swap — cannot fail: identical bytes were just parsed successfully.
	prev := h.eval.PolicyDigest()
	_ = h.eval.LoadPolicyBytes(body)
	for _, warning := range h.eval.PolicyWarnings() {
		log.Printf("policy warning: %s", warning)
	}

	h.audit.Log(audit.Event{
		Actor:     principal.AuditActor(),
		Action:    "policy:update",
		Decision:  "allowed",
		Reason:    fmt.Sprintf("replaced %s → %s", shortDigest(prev), shortDigest(h.eval.PolicyDigest())),
		TraceID:   audit.NewTraceID(),
		Timestamp: time.Now().UTC(),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"digest":          h.eval.PolicyDigest(),
		"previous_digest": prev,
		"loaded_at":       time.Now().UTC().Format(time.RFC3339),
	})
}

// atomicWritePolicy writes data to path using a temp-file + rename to avoid
// partial writes. Creates parent directories if needed.
func atomicWritePolicy(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".policy-*.yaml.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	tmp.Close()
	return os.Rename(name, path)
}

func shortDigest(d string) string {
	if len(d) > 8 {
		return d[:8]
	}
	return d
}

// ─── Fallback Status ─────────────────────────────────────────────────────────

func (h *Handler) handleFallbackStatus(w http.ResponseWriter, _ *http.Request) {
	if h.fallback == nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": "fallback not configured"})
		return
	}
	writeJSON(w, http.StatusOK, h.fallback.Status())
}

// ─── Health ───────────────────────────────────────────────────────────────────

// handleHealth reports liveness to everyone and detail only to callers that
// authenticated. The status code is the same either way, so probes need no
// credential. The detailed body names the version, the auth mode, whether
// reviewer keys and rate limiting are on, and dependency errors: a map of
// what to attack, which an anonymous caller does not get (#82).
func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	status := http.StatusOK
	deps := map[string]any{}

	if h.tokenSvc != nil {
		if err := h.tokenSvc.HealthCheck(ctx); err != nil {
			deps["redis"] = map[string]any{"status": "unhealthy", "error": err.Error()}
			status = http.StatusServiceUnavailable
		} else {
			deps["redis"] = map[string]any{"status": "ok"}
		}
	}

	if h.queue != nil {
		if err := h.queue.HealthCheck(ctx); err != nil {
			deps["queue"] = map[string]any{"status": "unhealthy", "error": err.Error()}
			status = http.StatusServiceUnavailable
		} else {
			deps["queue"] = map[string]any{"status": "ok"}
		}
	}

	if h.fallback != nil {
		deps["fallback"] = h.fallback.Status()
	}

	// The audit pipeline is a dependency like any other, and an engine that
	// is answering authorization requests while losing the record of them is
	// degraded — not "ok". A container that reports healthy in that state is
	// the reason nobody noticed.
	if h.audit != nil {
		dropped, werrs := h.audit.Dropped(), h.audit.WriteErrors()
		auditDep := map[string]any{
			"status":         "ok",
			"events_dropped": dropped,
			"write_errors":   werrs,
		}
		if dropped > 0 || werrs > 0 {
			auditDep["status"] = "degraded"
			auditDep["detail"] = "decisions were returned to callers with no durable audit record; sequence gaps in the log identify them"
			status = http.StatusServiceUnavailable
		}
		deps["audit"] = auditDep
	}

	// Subsystems that are configured-but-absent were previously visible only
	// as warning lines at boot, which scroll away. An operator asking the
	// health endpoint what is running should get an answer.
	deps["identity_registry"] = map[string]any{"configured": h.identityReg != nil}
	deps["mcp_oauth"] = map[string]any{"configured": h.mcpAuth != nil, "advertised": h.advertiseAS}
	deps["mcp_tool_pinning"] = map[string]any{"configured": h.mcpTools != nil}
	deps["human_review"] = map[string]any{
		"configured":             h.queue != nil,
		"reviewer_credentials":   h.hasReviewerCredentials(),
		"authenticated_reviewer": h.hasReviewerCredentials(),
	}
	deps["auth_mode"] = map[string]any{
		"platform_keys": h.keyVerify != nil,
		"static_admin":  h.keyVerify == nil,
	}
	deps["rate_limiting"] = map[string]any{"enabled": h.rateLimit.Enabled()}

	overall := "ok"
	if status != http.StatusOK {
		overall = "degraded"
	}
	if _, ok := principalFromContext(r.Context()); !ok {
		writeJSON(w, status, map[string]string{"status": overall})
		return
	}

	payload := map[string]any{
		"status":  overall,
		"service": "lelu-engine",
		"version": Version,
	}
	if len(deps) > 0 {
		payload["dependencies"] = deps
	}

	writeJSON(w, status, payload)
}

// Version is the engine release, injected at build time with
// -ldflags "-X github.com/lelu-ai/lelu/engine/internal/server.Version=0.2.1".
// Reported by /healthz (to authenticated callers) and `lelu-engine --version`.
var Version = "dev"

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

// ─── Helpers ─────────────────────────────────────────────────────────────────

type errorResponse struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorResponse{Error: msg})
}

// rateLimitedResponse is the 429 body. It has the same shape as a denial
// (allowed:false, decision:"deny", reason) so a client that only reads
// "allowed" fails closed without special handling (#239). "error" is kept for
// clients that already match on it.
type rateLimitedResponse struct {
	Allowed           bool   `json:"allowed"`
	Decision          string `json:"decision"`
	Reason            string `json:"reason"`
	RateLimited       bool   `json:"rate_limited"`
	RetryAfterSeconds int    `json:"retry_after"`
	Error             string `json:"error"`
}

const rateLimitedMessage = "rate limit exceeded for tenant"

// writeRateLimited answers a rate-limited call with 429, a Retry-After header
// (whole seconds, at least 1) and a denial-shaped body.
func writeRateLimited(w http.ResponseWriter, retry time.Duration) {
	secs := int((retry + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeJSON(w, http.StatusTooManyRequests, rateLimitedResponse{
		Allowed:           false,
		Decision:          "deny",
		Reason:            fmt.Sprintf("%s; retry after %ds", rateLimitedMessage, secs),
		RateLimited:       true,
		RetryAfterSeconds: secs,
		Error:             rateLimitedMessage,
	})
}

func ms(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000
}

func boolPtr(v bool) *bool {
	return &v
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// incidentPayload says which parts of an incident event are a caller's
// payload, so incident webhooks follow the audit log's payload mode
// (LELU_AUDIT_PAYLOAD_MODE): an operator who keeps payloads out of the audit
// log should not find them in Slack or PagerDuty instead.
type incidentPayload struct {
	// Args are the call's arguments. Never sent; used to find argument
	// values echoed in the reason.
	Args map[string]any
	// Engine marks a Resource the engine built (review IDs, MCP pin
	// hashes) rather than copied from the request.
	Engine bool
	// Text lists substrings of the reason that came from a caller or tool.
	Text []string
}

// notifyIncident sends an incident whose Resource, if any, is the caller's
// request resource, or (for mcp.* events) the engine's MCP pin record.
func (h *Handler) notifyIncident(ctx context.Context, evt incident.Event, allowed, requiresReview bool) {
	h.notifyIncidentWith(ctx, incidentPayload{Engine: strings.HasPrefix(evt.Type, "mcp.")}, evt, allowed, requiresReview)
}

// notifyIncidentArgs is notifyIncident for an event about a call with args.
func (h *Handler) notifyIncidentArgs(ctx context.Context, args map[string]any, evt incident.Event, allowed, requiresReview bool) {
	h.notifyIncidentWith(ctx, incidentPayload{Args: args}, evt, allowed, requiresReview)
}

func (h *Handler) notifyIncidentWith(_ context.Context, p incidentPayload, evt incident.Event, allowed, requiresReview bool) {
	if h.mode == EnforcementModeShadow {
		return
	}
	if h.incident == nil || !h.incident.Enabled() {
		return
	}
	if allowed && !requiresReview {
		return
	}
	if h.audit != nil {
		scrubbed := h.audit.PayloadPolicy().Apply(audit.Event{
			Actor:          evt.Actor,
			Action:         evt.Action,
			Resource:       evt.Resource,
			Reason:         evt.Reason,
			Args:           p.Args,
			EngineResource: p.Engine,
			PayloadText:    p.Text,
		})
		evt.Resource, evt.Reason = scrubbed.Resource, scrubbed.Reason
	}
	h.reviewArgsForIncident(&evt)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := h.incident.Notify(ctx, evt); err != nil {
			log.Printf("incident webhook notify failed: %v", err)
		}
	}()
}

// reviewArgsForIncident prepares the args of a review event for a chat or
// webhook message. A reviewer has to see what they approve, so args are
// sent, but the message leaves the engine for a third-party service, so they
// follow the audit payload mode: as stored on the review item in full mode
// (capped at queue.MaxReviewArgsBytes), redacted the same way as the item's
// copy in redact mode, and withheld in hash mode, where the message points at
// the review item instead (which an authorised reviewer can open).
func (h *Handler) reviewArgsForIncident(evt *incident.Event) {
	if evt.Args == nil {
		return
	}
	mode := audit.PayloadModeFull
	var pol audit.PayloadPolicy
	if h.audit != nil {
		pol = h.audit.PayloadPolicy()
		mode = pol.Mode()
	}
	switch mode {
	case audit.PayloadModeHash:
		evt.Args = nil
		evt.ArgsTruncated = false
		evt.ArgsNote = "Arguments withheld from this message (LELU_AUDIT_PAYLOAD_MODE=hash). Open the review item to see them before deciding: GET /v1/queue/" + evt.ReviewID
		return
	case audit.PayloadModeRedact:
		evt.Args, _ = pol.RedactArgs(evt.Args)
	case audit.PayloadModeFull:
	}
	var cut bool
	evt.Args, cut = queue.PreviewArgs(evt.Args, queue.MaxReviewArgsBytes)
	evt.ArgsTruncated = evt.ArgsTruncated || cut
}

// reviewIncidentFields fills in the review fields of an incident event for
// a call that went to review, so the alert shows what an approval binds.
func reviewIncidentFields(evt *incident.Event, req agentAuthorizeRequest, reviewID string) {
	if reviewID == "" {
		return
	}
	evt.ReviewID = reviewID
	evt.Scope = req.Scope
	evt.Args = req.Args
}

func eventTypeFrom(allowed, requiresReview bool) string {
	if requiresReview {
		return "authorization.review_required"
	}
	if !allowed {
		return "authorization.denied"
	}
	return "authorization.allowed"
}

func severityFrom(allowed, requiresReview bool) string {
	if !allowed {
		return "high"
	}
	if requiresReview {
		return "medium"
	}
	return "low"
}

func decisionString(allowed, requiresReview bool) string {
	if requiresReview {
		return "human_review"
	}
	if allowed {
		return "allowed"
	}
	return "denied"
}

// nullTime returns nil for a zero time.Time so it serialises as JSON null
// instead of Go's zero "0001-01-01T00:00:00Z".
func nullTime(t time.Time) interface{} {
	if t.IsZero() {
		return nil
	}
	return t
}

// decisionStringFull extends decisionString with the compute case.
func decisionStringFull(allowed, requiresReview, compute bool) string {
	if compute {
		return "compute"
	}
	return decisionString(allowed, requiresReview)
}

// apiKeyPrefix returns the first 8 characters of the Bearer token in the
// Authorization header, safe to store as an identifier without leaking the key.
func apiKeyPrefix(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(auth) > len(prefix) {
		key := auth[len(prefix):]
		if len(key) > 8 {
			return key[:8]
		}
		return key
	}
	return ""
}

// getConfidenceFromRequest extracts confidence score from request for tracing
func getConfidenceFromRequest(req agentAuthorizeRequest) float64 {
	if req.Confidence != nil {
		return *req.Confidence
	}
	if req.Signal != nil {
		if score, err := confidence.ExtractScore(req.Signal); err == nil {
			return score
		}
	}
	return 0.0
}

// ─── Phase 2: Behavioral Analytics API Handlers ─────────────────────────────

// handleGetReputation returns reputation information for a specific agent
func (h *Handler) handleGetReputation(w http.ResponseWriter, r *http.Request) {
	if h.reputationMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	agentID := r.PathValue("agentID")
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent ID required")
		return
	}

	reputation, err := h.reputationMgr.GetReputation(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get reputation: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, reputation)
}

// handleListReputations returns reputation information for all agents
func (h *Handler) handleListReputations(w http.ResponseWriter, r *http.Request) {
	if h.reputationMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	// Parse query parameters
	limitStr := r.URL.Query().Get("limit")
	limit := 50 // default
	if limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	sortBy := r.URL.Query().Get("sort")
	switch sortBy {
	case "top":
		agents, err := h.reputationMgr.GetTopAgents(r.Context(), limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get top agents: %v", err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"agents": agents,
			"total":  len(agents),
			"sort":   "top",
		})
	case "problematic":
		threshold := 0.4 // default threshold
		if thresholdStr := r.URL.Query().Get("threshold"); thresholdStr != "" {
			if parsed, err := strconv.ParseFloat(thresholdStr, 64); err == nil {
				threshold = parsed
			}
		}
		agents, err := h.reputationMgr.GetProblematicAgents(r.Context(), threshold)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get problematic agents: %v", err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"agents":    agents,
			"total":     len(agents),
			"sort":      "problematic",
			"threshold": threshold,
		})
	default:
		writeError(w, http.StatusBadRequest, "sort parameter must be 'top' or 'problematic'")
	}
}

// handleGetAnomalies returns recent anomalies for a specific agent
func (h *Handler) handleGetAnomalies(w http.ResponseWriter, r *http.Request) {
	if h.anomalyDetector == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	agentID := r.PathValue("agentID")
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent ID required")
		return
	}

	// Parse time window
	sinceStr := r.URL.Query().Get("since")
	since := time.Now().Add(-24 * time.Hour) // default: last 24 hours
	if sinceStr != "" {
		if parsed, err := time.Parse(time.RFC3339, sinceStr); err == nil {
			since = parsed
		}
	}

	anomalies, err := h.anomalyDetector.GetRecentAnomalies(r.Context(), agentID, since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get anomalies: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"agent_id":  agentID,
		"anomalies": anomalies,
		"total":     len(anomalies),
		"since":     since,
	})
}

// handleGetBaseline returns behavioral baseline information for a specific agent
func (h *Handler) handleGetBaseline(w http.ResponseWriter, r *http.Request) {
	if h.baselineMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	agentID := r.PathValue("agentID")
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent ID required")
		return
	}

	// Get baseline health assessment
	health, err := h.baselineMgr.AssessBaselineHealth(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to assess baseline health: %v", err))
		return
	}

	// Get drift analysis
	drift, err := h.baselineMgr.DetectDrift(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to detect drift: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"agent_id": agentID,
		"health":   health,
		"drift":    drift,
	})
}

// handleRefreshBaseline triggers a baseline refresh for a specific agent
func (h *Handler) handleRefreshBaseline(w http.ResponseWriter, r *http.Request) {
	if h.baselineMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	agentID := r.PathValue("agentID")
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent ID required")
		return
	}

	err := h.baselineMgr.RefreshBaseline(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to refresh baseline: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"agent_id": agentID,
		"status":   "baseline refreshed successfully",
	})
}

// handleGetAlerts returns active alerts
func (h *Handler) handleGetAlerts(w http.ResponseWriter, r *http.Request) {
	if h.alertMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	agentID := r.URL.Query().Get("agent_id")

	alerts, err := h.alertMgr.GetActiveAlerts(r.Context(), agentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to get alerts: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"alerts": alerts,
		"total":  len(alerts),
	})
}

// handleAcknowledgeAlert acknowledges an alert
func (h *Handler) handleAcknowledgeAlert(w http.ResponseWriter, r *http.Request) {
	if h.alertMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	alertID := r.PathValue("alertID")
	if alertID == "" {
		writeError(w, http.StatusBadRequest, "alert ID required")
		return
	}

	var req struct {
		AcknowledgedBy string `json:"acknowledged_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.AcknowledgedBy == "" {
		writeError(w, http.StatusBadRequest, "acknowledged_by required")
		return
	}

	err := h.alertMgr.AcknowledgeAlert(r.Context(), alertID, req.AcknowledgedBy)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to acknowledge alert: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"alert_id": alertID,
		"status":   "acknowledged",
	})
}

// handleResolveAlert resolves an alert
func (h *Handler) handleResolveAlert(w http.ResponseWriter, r *http.Request) {
	if h.alertMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "behavioral analytics not enabled")
		return
	}

	alertID := r.PathValue("alertID")
	if alertID == "" {
		writeError(w, http.StatusBadRequest, "alert ID required")
		return
	}

	err := h.alertMgr.ResolveAlert(r.Context(), alertID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to resolve alert: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"alert_id": alertID,
		"status":   "resolved",
	})
}

// ─── Agent Identity Registry ──────────────────────────────────────────────────

func (h *Handler) handleRegisterAgent(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	var req struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		AgentType   string         `json:"agent_type"`
		OwnerEmail  string         `json:"owner_email"`
		Scopes      []string       `json:"scopes"`
		Metadata    map[string]any `json:"metadata"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	// TenantID was never set here before — every agent registered through
	// this handler got the zero value, so tenant scoping on list/get/
	// suspend/revoke had nothing real to check against. Scope it to the
	// registering principal's UserID (empty for the static admin credential,
	// which bypasses ownership checks anyway — see principalMayActAs).
	principal, _ := principalFromContext(r.Context())
	agent, err := h.identityReg.Register(r.Context(), identity.RegisterRequest{
		TenantID:    principal.UserID,
		Name:        req.Name,
		Description: req.Description,
		AgentType:   identity.AgentType(req.AgentType),
		OwnerEmail:  req.OwnerEmail,
		Scopes:      req.Scopes,
		Metadata:    req.Metadata,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("register agent: %v", err))
		return
	}
	h.auditSecurityEvent(r, audit.ActionAgentRegister, "allowed", "agent registered", map[string]string{
		"agent_id":   agent.ID,
		"agent_name": agent.Name,
		"agent_type": string(agent.AgentType),
		"scopes":     strings.Join(agent.Scopes, " "),
	})
	writeJSON(w, http.StatusCreated, agent)
}

func (h *Handler) handleListAgents(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	// tenant_id was previously taken straight from the query string — an
	// empty value lists every tenant's agents (see Registry.List), so any
	// authenticated caller could enumerate every account's agent inventory
	// just by omitting it. A non-admin principal's own UserID always wins
	// over whatever the query param claims; only the static admin credential
	// may pass an arbitrary (or empty, meaning "all") value. See Nate
	// Howard's review.
	tenantID := r.URL.Query().Get("tenant_id")
	if principal, ok := principalFromContext(r.Context()); !ok {
		writeError(w, http.StatusForbidden, "unauthorized")
		return
	} else if !principal.IsStaticAdminKey {
		tenantID = principal.UserID
	}
	agents, err := h.identityReg.List(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("list agents: %v", err))
		return
	}
	if agents == nil {
		agents = []*identity.RegisteredAgent{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": agents, "count": len(agents)})
}

func (h *Handler) handleGetAgent(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	agent, ok := h.agentForCaller(w, r, r.PathValue("agentID"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, agent)
}

// agentForCaller fetches a registered agent and checks that the caller may
// act for the account that owns it. When it returns false it has already
// written the response.
//
// Fetch before checking, not the other way round: the agent's own TenantID
// is what ownership is checked against, and there's no way to know it
// without reading the record first. An agent owned by another account is
// reported exactly like a missing one (404, not 403), so a caller with no
// right to it can't confirm the ID exists. See Nate Howard's review.
//
// Every handler that reads or acts on one agent by ID must go through this:
// registry methods such as SetStatus and IssueToken take an ID alone and
// check no ownership themselves.
func (h *Handler) agentForCaller(w http.ResponseWriter, r *http.Request, agentID string) (*identity.RegisteredAgent, bool) {
	agent, err := h.identityReg.Get(r.Context(), agentID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("agent %q not found", agentID))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return nil, false
	}
	if principal, ok := principalFromContext(r.Context()); !ok || !principalMayActAs(principal, agent.TenantID) {
		writeError(w, http.StatusNotFound, fmt.Sprintf("agent %q not found", agentID))
		return nil, false
	}
	return agent, true
}

func (h *Handler) handleRevokeAgent(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	agentID := r.PathValue("agentID")
	// Fetch first — SetStatus mutates by ID alone with no ownership check,
	// so without reading the record first any authenticated caller could
	// revoke any tenant's agent. See Nate Howard's review.
	if _, ok := h.agentForCaller(w, r, agentID); !ok {
		return
	}
	if err := h.identityReg.SetStatus(r.Context(), agentID, identity.AgentStatusRevoked); err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("agent %q not found", agentID))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	h.auditSecurityEvent(r, audit.ActionAgentRevoke, "allowed", "agent revoked", map[string]string{"agent_id": agentID})
	writeJSON(w, http.StatusOK, map[string]string{"agent_id": agentID, "status": "revoked"})
}

func (h *Handler) handleSuspendAgent(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	agentID := r.PathValue("agentID")
	if _, ok := h.agentForCaller(w, r, agentID); !ok {
		return
	}
	if err := h.identityReg.SetStatus(r.Context(), agentID, identity.AgentStatusSuspended); err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("agent %q not found", agentID))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	h.auditSecurityEvent(r, audit.ActionAgentSuspend, "allowed", "agent suspended", map[string]string{"agent_id": agentID})
	writeJSON(w, http.StatusOK, map[string]string{"agent_id": agentID, "status": "suspended"})
}

func (h *Handler) handleIssueAgentToken(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "agent identity registry not configured")
		return
	}
	agentID := r.PathValue("agentID")
	// IssueToken looks the agent up by ID alone. Without this check any
	// authenticated caller could get a workload token for another account's
	// agent, while reading or revoking that agent answered 404.
	if _, ok := h.agentForCaller(w, r, agentID); !ok {
		return
	}
	tok, err := h.identityReg.IssueToken(r.Context(), agentID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("agent %q not found", agentID))
		} else if strings.Contains(err.Error(), "is suspended") || strings.Contains(err.Error(), "is revoked") {
			writeError(w, http.StatusForbidden, err.Error())
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	h.auditSecurityEvent(r, audit.ActionAgentTokenIssue, "allowed", "workload token issued", map[string]string{
		"agent_id":   agentID,
		"scopes":     strings.Join(tok.Scopes, " "),
		"expires_at": tok.ExpiresAt.UTC().Format(time.RFC3339),
	})
	writeJSON(w, http.StatusOK, tok)
}

// ─── OIDC / MCP OAuth Metadata ────────────────────────────────────────────────

func (h *Handler) handleOIDCDiscovery(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "identity registry not configured")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(h.identityReg.OIDCDiscovery())
}

// handleJWKS publishes the public half of the receipt signing key.
//
// Deliberately not gated on the identity registry. The registry needs a
// database; receipt signing does not — so tying JWKS to the registry meant a
// deployment whose database failed to open would happily sign every audit
// receipt with a key whose public half it then served as HTTP 503. Receipts
// nobody can ever verify are not receipts, and the failure announced itself
// only as a warning line at boot.
//
// The registry's key and the receipt key are the same key, so when the
// registry is up its response is used verbatim; when it is not, the key is
// published directly. Either way, if the engine is signing, the verifier is
// reachable.
func (h *Handler) handleJWKS(w http.ResponseWriter, r *http.Request) {
	var body any
	switch {
	case h.identityReg != nil:
		body = h.identityReg.JWKSResponse()
	case h.receiptKey != nil:
		body = jwksFromPublicKey(h.receiptKey, h.receiptKeyID)
	default:
		writeError(w, http.StatusServiceUnavailable, "no signing key is configured; this engine signs nothing")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(body)
}

// jwksFromPublicKey renders a single RSA public key as a JWKS document, in
// the same shape identity.Registry produces.
func jwksFromPublicKey(pub *rsa.PublicKey, keyID string) map[string]any {
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	return map[string]any{
		"keys": []map[string]any{{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": keyID,
			"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(eBytes),
		}},
	}
}

// SetReceiptKey records the public half of the audit receipt signing key so
// JWKS can be served without a database. Call it alongside
// audit.Writer.SetSigner.
func (h *Handler) SetReceiptKey(pub *rsa.PublicKey, keyID string) {
	h.receiptKey = pub
	h.receiptKeyID = keyID
}

func (h *Handler) handleMCPAuthServerMeta(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "identity registry not configured")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(h.identityReg.MCPAuthServerMetadata())
}

func (h *Handler) handleMCPProtectedResourceMeta(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "identity registry not configured")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(h.identityReg.MCPProtectedResourceMetadata())
}

// ─── NHI Discovery + ISPM ────────────────────────────────────────────────────

func (h *Handler) handleNHIList(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	entries, err := h.nhiInventory.List(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("list NHIs: %v", err))
		return
	}
	if entries == nil {
		entries = []*nhi.NHIEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nhis":  entries,
		"count": len(entries),
	})
}

func (h *Handler) handleNHIGet(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	id := r.PathValue("id")
	entry, err := h.nhiInventory.Get(r.Context(), id)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, fmt.Sprintf("NHI %q not found", id))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (h *Handler) handleNHITopRisks(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	limit := 10
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 100 {
			limit = v
		}
	}
	entries, err := h.nhiInventory.TopRisks(r.Context(), tenantID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("top risks: %v", err))
		return
	}
	if entries == nil {
		entries = []*nhi.NHIEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"top_risks": entries,
		"count":     len(entries),
	})
}

func (h *Handler) handleNHIScan(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	result, err := h.nhiInventory.Scan(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("scan: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) handleNHIStats(w http.ResponseWriter, r *http.Request) {
	if h.nhiInventory == nil {
		writeError(w, http.StatusServiceUnavailable, "NHI inventory not configured")
		return
	}
	tenantID := r.URL.Query().Get("tenant_id")
	stats, err := h.nhiInventory.Stats(r.Context(), tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("stats: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, stats)
}
