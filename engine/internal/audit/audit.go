// Package audit provides a buffered audit log pipeline with signed, chained
// receipts.
//
// Events are queued in-memory and flushed to an output sink in batches on a
// background goroutine, keeping the hot path latency near zero. Three
// properties exist specifically so that a "verified" chain means something an
// auditor can rely on:
//
//   - Every event gets a monotonic Seq at Log() time, before any drop or
//     buffering decision. A verifier that sees 1,2,3,7 knows three events are
//     missing. Without this the chain is blind by construction: a dropped
//     event never reaches the flush loop, so the chain never records a gap and
//     VerifyChain returns VERIFIED over an arbitrarily incomplete log.
//   - The chain survives the process. lastHash and the sequence high-water
//     mark are persisted (Config.StatePath) and reloaded on start, so a
//     restart continues the existing chain instead of opening a fresh genesis.
//     Without this, deleting a whole epoch of events is indistinguishable from
//     an honest restart, because every remaining epoch still verifies from its
//     own genesis.
//   - Drops are counted and reportable (Dropped()), so an operator can see the
//     gap rather than infer it from a metric mismatch.
//
// See Nate Howard's dynamic review, findings A1–A5.
package audit

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// ─── Event ────────────────────────────────────────────────────────────────────

// DecisionPath confidence_source values (#250).
const (
	ConfidenceSourceProviderSignal = "provider_signal"
	ConfidenceSourceConsistency    = "consistency"
	ConfidenceSourceSelfReported   = "self_reported"
	ConfidenceSourceMissing        = "missing"
)

// DecisionPath records how the engine arrived at an authorization decision
// (#250): which policy rule matched, where the confidence score came from,
// what missing-signal mode applied when no signal was supplied, and the
// checks/overrides that fired along the way. It never carries raw call
// arguments and is covered by the event hash and receipt signature.
type DecisionPath struct {
	MatchedRule       string   `json:"matched_rule,omitempty"`
	ConfidenceSource  string   `json:"confidence_source,omitempty"`
	MissingSignalMode string   `json:"missing_signal_mode,omitempty"`
	Checks            []string `json:"checks,omitempty"`
}

// TaskAlignment is the audit record of a task-aligned auto-approve decision
// (#380). Its shape is fixed because it is signed. It names fields, never
// their values. OriginalRequest is the user's request text as the agent sent
// it; the redact and hash payload modes remove it and keep only its digest.
type TaskAlignment struct {
	Mode                  string   `json:"mode"`
	Rule                  string   `json:"rule,omitempty"`
	Judge                 string   `json:"judge,omitempty"`
	Aligned               bool     `json:"aligned"`
	AutoApproved          bool     `json:"auto_approved"`
	Excluded              []string `json:"excluded,omitempty"`
	Reason                string   `json:"reason,omitempty"`
	Grounded              []string `json:"grounded,omitempty"`
	Ungrounded            []string `json:"ungrounded,omitempty"`
	OriginalRequestSHA256 string   `json:"original_request_sha256,omitempty"`
	OriginalRequestBytes  int      `json:"original_request_bytes"`
	OriginalRequest       string   `json:"original_request,omitempty"`
}

// Event represents a single immutable audit record.
type Event struct {
	// Seq is a per-log monotonic sequence number assigned in Log(), before
	// the event is queued and therefore before it can be dropped. It is what
	// makes absence countable: the chain can only attest to events that
	// reached the flush loop, so without a number assigned upstream of the
	// drop decision, a dropped event leaves no trace anywhere and a verified
	// chain says nothing about completeness. Gaps in Seq are the signal.
	// Persisted across restarts via Config.StatePath, so it does not reset.
	Seq                  uint64            `json:"seq"`
	TenantID             string            `json:"tenant_id,omitempty"`
	TraceID              string            `json:"trace_id"`
	Timestamp            time.Time         `json:"timestamp"`
	Actor                string            `json:"actor"`
	Action               string            `json:"action"`
	Resource             map[string]string `json:"resource,omitempty"`
	ConfidenceScore      float64           `json:"confidence_score,omitempty"`
	RawConfidence        float64           `json:"raw_confidence,omitempty"`
	CalibratedConfidence float64           `json:"calibrated_confidence,omitempty"`
	TrustTier            string            `json:"trust_tier,omitempty"`
	// ProviderSignalPresent is true only when ConfidenceScore came from a
	// caller-submitted provider signal rather than the self-reported
	// fallback — not a claim that the signal was confirmed against the
	// provider itself. See agentAuthorizeResponse.ProviderSignalPresent in
	// the server package for the full explanation; renamed from
	// ConfidenceVerified for the same reason.
	ProviderSignalPresent bool `json:"provider_signal_present,omitempty"`
	// ConfidenceSource says where ConfidenceScore came from: "logprobs",
	// "consistency" (a lower-assurance signal for providers without
	// log-probs, #378) or "self_reported". Empty on events that predate it
	// and on decisions made without any confidence.
	ConfidenceSource string `json:"confidence_source,omitempty"`
	// ActorVerified is true only when Actor came from a signed WorkloadToken
	// validated against the identity registry, not the self-reported "actor"
	// field.
	ActorVerified bool `json:"actor_verified,omitempty"`
	// ActorMethod and ActorIssuer say how the actor was proven (#230):
	// "oidc" with the trusted issuer's iss, "registry" with the engine's own
	// issuer, or "agent_key". Empty for an unverified actor, and in events
	// written before these fields existed.
	ActorMethod string `json:"actor_method,omitempty"`
	ActorIssuer string `json:"actor_issuer,omitempty"`
	// DelegationChain records who the call was made for and through whom
	// (#231): the user first, then any agents named in the user token's
	// RFC 8693 act claim, then the agents that delegated the call, then the
	// calling agent. Empty when the call names no user and is not delegated.
	DelegationChain []DelegationLink `json:"delegation_chain,omitempty"`
	Decision        string           `json:"decision"` // "allowed" | "denied" | "human_review" | "compute" | "shadow_detected"
	Reason          string           `json:"reason,omitempty"`
	Guidance        string           `json:"guidance,omitempty"`
	DowngradedScope string           `json:"downgraded_scope,omitempty"`
	LatencyMS       float64          `json:"latency_ms"`
	// InputHash is the SHA-256 of the normalized request payload — tamper-proof
	// record of exactly what the agent asked for.
	InputHash string `json:"input_hash,omitempty"`
	// OutputHash is the SHA-256 of the serialized decision — tamper-proof record
	// of exactly what was decided and why.
	OutputHash string `json:"output_hash,omitempty"`
	// PolicyDigest is the SHA-256 of the policy bytes active at evaluation time,
	// proving which policy version authorized this decision.
	PolicyDigest string `json:"policy_digest,omitempty"`
	// ExternalEvidenceRef and ExternalEvidenceReceiptDigest retain only the
	// compact correlation fields from an optional provider-neutral external
	// evidence signal. The complete provider response stays outside Lelu's
	// ordinary audit record.
	ExternalEvidenceRef           string `json:"external_evidence_ref,omitempty"`
	ExternalEvidenceReceiptDigest string `json:"external_evidence_receipt_digest,omitempty"`

	// ─── Payload privacy (LELU_AUDIT_PAYLOAD_MODE) — see payload.go.
	//
	// PayloadMode is "redact" or "hash" when the writer rewrote this event to
	// keep payload out of the log, and empty in full mode (so a full-mode log
	// is unchanged from before modes existed). It is signed, so an auditor
	// knows from the event itself what it can and cannot contain.
	PayloadMode string `json:"payload_mode,omitempty"`
	// PayloadHash (hash mode only) is the hex SHA-256 of the canonical JSON
	// of the call's original args and resource (PayloadDigest). Distinct from
	// InputHash, which covers the whole authorize request as received.
	PayloadHash string `json:"payload_hash,omitempty"`
	// PayloadKeys (hash mode only) lists the top-level payload keys, as
	// "args.<key>" and "resource.<key>", sorted.
	PayloadKeys []string `json:"payload_keys,omitempty"`

	// Origin says who chose this event's action and resource: OriginEngine
	// for a record the engine wrote about something it did (a review
	// verdict, a grant, a policy update), OriginCaller for a decision about
	// a call whose action and resource came from a request. Without it, a
	// caller could authorize an action named "review:approve" and leave an
	// event that reads like a verdict. Log sets it on every event, and it is
	// signed. Empty only in logs written before the field existed.
	Origin string `json:"origin,omitempty"`

	// TaskAlignment is set when the call was held by a policy rule that
	// opted into auto_approve: task_aligned (#380). It records whether the
	// engine approved the call without a reviewer, why or why not, and the
	// inputs of that judgment. Signed; absent on every other event.
	TaskAlignment *TaskAlignment `json:"task_alignment,omitempty"`

	// DecisionPath records the matched rule, confidence source, missing-signal
	// mode, and checks that produced this decision (#250). Signed; absent on
	// non-decision events and on logs written before this field existed.
	DecisionPath *DecisionPath `json:"decision_path,omitempty"`
	// Source identifies an external compliance log source for imported,
	// non-enforced events (SourceClaudeCompliance).
	// Empty for decisions produced by the Lelu engine itself.
	Source string `json:"source,omitempty"`
	// Enforced records whether Lelu enforced this decision inline. Nil
	// (omitted) on engine-enforced events so existing logs and receipt
	// signatures remain backward compatible; explicitly false on imported
	// compliance events so they are never confused with enforced decisions
	// in the audit log, dashboard, or SIEM export.
	Enforced *bool `json:"enforced,omitempty"`
	// ShadowMode is true when the engine ran with LELU_MODE=shadow, so
	// Decision is what enforcement would have done and the call was let
	// through (#418). Signed; absent in enforce mode.
	ShadowMode bool `json:"shadow_mode,omitempty"`
	// ReviewID is the review this decision opened or joined, so the log alone
	// ties a held call to the review:approve or review:deny event about it
	// (#418). Signed; absent when there is no review.
	ReviewID string `json:"review_id,omitempty"`

	// Args, EngineResource and PayloadText are inputs to the payload policy
	// and are never written: Log clears them before the event is queued.
	//
	// Args are the call's arguments. The log has never stored them; hash
	// mode needs them for PayloadHash, and the redact and hash modes use them
	// to find argument values echoed in Reason.
	Args map[string]any `json:"-"`
	// EngineResource marks a Resource the engine built itself (review,
	// grant, delegation and MCP pin records) rather than copied from a
	// caller's request. Hash mode keeps it: it is evidence about the engine,
	// not the caller's payload. It also makes the event OriginEngine, so never
	// set it on an event whose action came from a request.
	EngineResource bool `json:"-"`
	// PayloadText lists substrings of Reason that came from a person or a
	// tool (a reviewer's note, a tool's error text). Hash mode removes them.
	PayloadText []string `json:"-"`

	// ─── Receipt fields (AARM R5/R6) — populated only when the Writer has a
	// signer configured via SetSigner(); zero-valued otherwise, so an
	// unsigned deployment's events are unchanged from before this field
	// existed. See the "Receipts" section below for what these do and don't
	// establish on their own.
	//
	// PrevHash chains this event to the one immediately before it in this
	// Writer's own flush order, so deleting or reordering an event breaks the
	// chain at a detectable point — content tampering alone (leaving the
	// chain intact) is caught by Signature instead.
	PrevHash string `json:"prev_hash,omitempty"`
	// Signature is an RS256 signature (base64url, unpadded) over the
	// JSON-encoded receiptCore for this event — never over a hand-built
	// delimited string. A receipt's evidentiary value depends on an
	// unambiguous canonical encoding; see canonicalizeReceipt for why that's
	// JSON and not string concatenation.
	Signature string `json:"signature,omitempty"`
	// KeyID identifies which public key (from /.well-known/jwks.json)
	// verifies Signature — lets a verifier handle key rotation without
	// guessing which key produced a given event.
	KeyID string `json:"kid,omitempty"`
}

// ─── Writer ───────────────────────────────────────────────────────────────────

// Writer is a buffered audit log writer.
type Writer struct {
	queue       chan Event
	sink        io.Writer
	batchSize   int
	flushEvery  time.Duration
	blockOnFull bool
	// logMu keeps queue order the same as sequence order; see Log.
	logMu       sync.Mutex
	statePath   string
	signWorkers int
	payload     PayloadPolicy
	wg          sync.WaitGroup
	once        sync.Once

	// Where the chain was picked up at startup (see ChainStart).
	startSeq  uint64
	startHash string

	// midLine is set when a write to the sink stopped part-way through a
	// line. Touched only by the writer goroutine (see writeLine).
	midLine bool

	// seq is the sequence high-water mark. Incremented in Log() before the
	// queue send, so a number is burned even for an event that is then
	// dropped — that burned number is the gap a verifier counts.
	seq atomic.Uint64
	// dropped and writeErrs are operational counters, exposed so the server
	// can surface them as metrics and as a degraded health signal. A silent
	// drop that only shows up as a mismatch between a request counter and a
	// line count is not a signal an operator will notice.
	dropped   atomic.Uint64
	writeErrs atomic.Uint64

	signerMu sync.RWMutex
	signer   *rsa.PrivateKey
	keyID    string

	// taps receive a copy of every event after it has reached the sink.
	// See AddTap.
	tapsMu sync.RWMutex
	taps   []Tap

	// Merkle tree and checkpoints (see checkpoint_writer.go). Touched only
	// by the flush goroutine, except the counters.
	tree               merkleFrontier
	treeFirstSeq       uint64
	treeHeadSeq        uint64
	treeHeadHash       string
	cpSinks            []CheckpointSink
	cpEvery            int
	cpInterval         time.Duration
	lastCheckpointSize uint64
	lastCheckpointAt   time.Time
	pendingCps         []pendingCheckpoint
	checkpoints        atomic.Uint64
	checkpointErrs     atomic.Uint64
}

// Tap receives a copy of each audit event after the event has been written
// to the Writer's sink, with its receipt fields (PrevHash, Signature, KeyID)
// already set. Taps feed secondary destinations such as a SIEM.
//
// Offer is called on the Writer's flush goroutine, so it must not block: a
// tap that cannot keep up must drop and count, never apply backpressure.
// The sink stays the source of truth. A tap never changes what is written
// there, never affects the receipt chain, and is never consulted by
// BlockOnFull, which applies to the Writer's own queue only.
type Tap interface {
	Offer(Event)
}

// AddTap registers a tap. Safe to call while the Writer is running; events
// written before the call are not replayed to it.
func (w *Writer) AddTap(t Tap) {
	if t == nil {
		return
	}
	w.tapsMu.Lock()
	w.taps = append(append([]Tap(nil), w.taps...), t)
	w.tapsMu.Unlock()
}

// offerTaps hands e to every tap. Called only after e reached the sink.
func (w *Writer) offerTaps(e Event) {
	w.tapsMu.RLock()
	taps := w.taps
	w.tapsMu.RUnlock()
	for _, t := range taps {
		t.Offer(e)
	}
}

// Config holds constructor options for Writer.
type Config struct {
	QueueDepth int           // channel buffer depth (default 4096)
	BatchSize  int           // max events per flush (default 100)
	FlushEvery time.Duration // flush interval (default 250 ms)
	Sink       io.Writer     // destination (default os.Stdout)

	// BlockOnFull makes Log() block until the queue has room instead of
	// dropping. It trades hot-path latency for the guarantee that an
	// authorization decision cannot be returned to a caller without a
	// corresponding audit event being at least queued. Off by default
	// because it lets a slow sink become a request-latency problem; on is
	// the right choice for any deployment where the audit log is evidence
	// rather than telemetry.
	BlockOnFull bool

	// StatePath is where the chain's continuity state (last chain hash and
	// sequence high-water mark) is persisted, so the chain survives a
	// restart instead of starting a fresh genesis. Empty disables
	// persistence, which means every process start opens a new chain —
	// acceptable only where nobody relies on the log to be complete across
	// restarts, because an attacker can then delete a whole epoch and every
	// remaining epoch still verifies.
	StatePath string

	// SignWorkers is how many goroutines sign receipts in parallel within a
	// batch. Defaults to GOMAXPROCS. Chaining stays strictly sequential (it
	// has to — each link depends on the previous); only the RSA signatures,
	// which are independent once the digests are known, are parallelized.
	SignWorkers int

	// Payload selects how much of each call's payload is stored
	// (LELU_AUDIT_PAYLOAD_MODE). The zero value is full mode. Applied in Log,
	// before the event is chained and signed. See payload.go.
	Payload PayloadPolicy

	// CheckpointSinks receive a signed checkpoint (see checkpoint.go) every
	// CheckpointEvery events or CheckpointInterval, whichever comes first;
	// zero turns that trigger off. With no sinks, no checkpoints are made.
	// Checkpoints need a signer (SetSigner), like receipts.
	CheckpointSinks    []CheckpointSink
	CheckpointEvery    int
	CheckpointInterval time.Duration
}

// chainState is the durable continuity record for a log. Small enough to
// rewrite atomically on every flush.
type chainState struct {
	ChainHash string `json:"chain_hash"`
	NextSeq   uint64 `json:"next_seq"`
	// The Merkle tree over the events written so far, as its frontier (see
	// merkle.go), so checkpoints after a restart cover the whole tree.
	TreeSize     uint64   `json:"tree_size,omitempty"`
	TreeFirstSeq uint64   `json:"tree_first_seq,omitempty"`
	TreeFrontier []string `json:"tree_frontier,omitempty"`
}

// New creates and starts a Writer. Call Close() on shutdown to drain the queue.
func New(cfg ...Config) *Writer {
	c := Config{}
	if len(cfg) > 0 {
		c = cfg[0]
	}
	if c.QueueDepth <= 0 {
		c.QueueDepth = 4096
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 100
	}
	if c.FlushEvery <= 0 {
		c.FlushEvery = 250 * time.Millisecond
	}
	if c.Sink == nil {
		c.Sink = os.Stdout
	}
	if c.SignWorkers <= 0 {
		c.SignWorkers = runtime.GOMAXPROCS(0)
	}

	w := &Writer{
		queue:       make(chan Event, c.QueueDepth),
		sink:        c.Sink,
		batchSize:   c.BatchSize,
		flushEvery:  c.FlushEvery,
		blockOnFull: c.BlockOnFull,
		statePath:   c.StatePath,
		signWorkers: c.SignWorkers,
		payload:     c.Payload,
		cpSinks:     c.CheckpointSinks,
		cpEvery:     c.CheckpointEvery,
		cpInterval:  c.CheckpointInterval,
	}
	w.lastCheckpointAt = time.Now()

	seed := chainState{}
	if c.StatePath != "" {
		if st, err := loadChainState(c.StatePath); err == nil {
			seed = st
		}
	}
	w.seq.Store(seed.NextSeq)
	w.startSeq, w.startHash = seed.NextSeq, seed.ChainHash
	if seed.ChainHash != "" {
		w.loadTree(seed)
	}
	w.start(seed.ChainHash)
	return w
}

// ChainStart reports where this writer picked the chain up when it started:
// the hash its first event links to and the sequence number that event gets.
// A writer with no persisted state starts a new chain: prevHash is empty and
// firstSeq is 1. prevHash is also empty, with firstSeq above 1, when the
// events written so far were unsigned: there is a sequence to continue and no
// hash to link to.
//
// An operator needs prevHash to verify a log that begins part-way through a
// chain, for example a file that LELU_AUDIT_LOG_PATH was pointed at after the
// engine had already been running: it is the value for
// `lelu-cli audit verify --genesis-prev-hash`.
func (w *Writer) ChainStart() (prevHash string, firstSeq uint64) {
	return w.startHash, w.startSeq + 1
}

// HighWater returns the highest sequence number assigned so far — that is,
// how many events this log has ever created, including ones that were dropped
// or failed to write.
//
// A verifier needs this number. Sequence gaps reveal events missing *between*
// two events that were written, but they cannot reveal events missing after
// the last one, because there is no later event to compare against. Deleting
// the tail of a log is both the easiest tampering to perform and the most
// likely to be worth performing — the newest records are the incriminating
// ones — so completeness cannot be established from the events alone.
//
// This value is persisted in the chain state file (Config.StatePath) as
// next_seq, so it survives the process and is available to an auditor who
// does not have the running writer.
func (w *Writer) HighWater() uint64 { return w.seq.Load() }

// PayloadPolicy returns the writer's payload policy, for code outside the
// audit log that exports the same payloads (incident webhooks) and must apply
// the same rules.
func (w *Writer) PayloadPolicy() PayloadPolicy { return w.payload }

// Dropped returns how many events were discarded because the queue was full.
// Non-zero means the log is incomplete and any VerifyChain result over it
// attests only to what survived.
func (w *Writer) Dropped() uint64 { return w.dropped.Load() }

// WriteErrors returns how many events failed to reach the sink. The chain
// does not advance past a failed write, so these are also gaps.
func (w *Writer) WriteErrors() uint64 { return w.writeErrs.Load() }

// loadChainState reads persisted continuity state. A missing or unreadable
// file yields a zero state and an error: the caller starts a fresh chain,
// which is correct for a first run and is the honest fallback otherwise.
func loadChainState(path string) (chainState, error) {
	var st chainState
	b, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return chainState{}, err
	}
	return st, nil
}

// ReadChainState returns the persisted chain hash and sequence high-water mark
// from a writer's state file, for use by an independent verifier. The
// high-water mark is what makes tail truncation detectable — see HighWater.
func ReadChainState(path string) (chainHash string, highWater uint64, err error) {
	st, err := loadChainState(path)
	if err != nil {
		return "", 0, err
	}
	return st.ChainHash, st.NextSeq, nil
}

// saveChainState rewrites the continuity state atomically (write + rename),
// so a crash mid-write can never leave a truncated state file that would
// silently reset the chain on the next start.
func saveChainState(path string, st chainState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ─── Receipts (AARM R5/R6) ──────────────────────────────────────────────────
//
// What a signed, chained event does and doesn't establish:
//
//   - Signature proves this exact event content was produced by whoever
//     holds the private key for KeyID — not that the underlying decision was
//     correct, only that the record of it wasn't altered after the fact.
//   - PrevHash proves this event's position in a specific sequence — deleting
//     or reordering an event breaks the chain at a detectable point, even
//     though the deleted event's own signature (if an attacker kept a copy)
//     would still verify in isolation. Signature alone cannot catch deletion;
//     the chain is what catches it. This holds across restarts only when
//     Config.StatePath is set: without it each process opens a fresh genesis,
//     and deleting every event of one process lifetime leaves a log that is
//     structurally identical to an honest log with one fewer restart.
//   - Seq proves how many events were meant to exist. The chain covers only
//     events that reached the flush loop, so on its own it cannot see an
//     event dropped under load — a fully verified chain can be missing most
//     of the decisions the engine actually made. Seq gaps are what make that
//     visible, which is why the number is assigned before the drop decision
//     and signed as part of the receipt.
//   - Neither one proves the decision was delivered to or acted on by the
//     caller — only that the engine recorded it. A receipt is evidence about
//     what the engine decided and logged, not a receipt from the caller
//     that they received it.
//
// SetSigner attaches a receipt signer. Until this is called, events are
// written exactly as before — signing is opt-in and additive, never a
// behavior change for a deployment that doesn't configure it.
//
// v1 reuses whatever RSA key the caller already manages (in practice, the
// same key backing the identity registry's WorkloadTokens) rather than
// provisioning a second one — one key an operator has to generate, persist,
// and rotate is real operational cost, and RS256 signatures over this
// package's JSON receipt shape aren't confusable with an RS256 JWT's shape.
// If key-purpose isolation becomes a real requirement later, mint a
// dedicated key under its own kid in the JWKS set — nothing here assumes
// key reuse, it just doesn't require avoiding it for v1.
func (w *Writer) SetSigner(key *rsa.PrivateKey, keyID string) {
	w.signerMu.Lock()
	defer w.signerMu.Unlock()
	w.signer = key
	w.keyID = keyID
}

// DeriveKeyID computes the same key-fingerprint scheme the identity registry
// uses (SHA-256 of the DER-encoded public key, first 8 bytes, base64url) —
// so a caller reusing the same RSA key for both gets the same kid in both
// places, without this package importing the identity package to share the
// constant.
func DeriveKeyID(pub *rsa.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", fmt.Errorf("audit: marshal public key: %w", err)
	}
	sum := sha256.Sum256(der)
	return base64.RawURLEncoding.EncodeToString(sum[:8]), nil
}

// receiptCore is the exact, fixed-shape payload that gets signed for each
// event: every substantive Event field except the receipt metadata fields
// themselves (PrevHash is threaded in explicitly as the previous link, not
// copied from the event; Signature and KeyID are outputs of signing, not
// inputs — a field can't usefully sign over itself). Anything not listed
// here is not covered by the signature, so this is deliberately meant to be
// "the whole event," not a curated subset — a narrower core would mean
// tampering with an excluded field (e.g. Reason, the field explaining *why*
// a decision was made) goes undetected while the signature still verifies.
//
// Always JSON-encoded, never hand-concatenated into a delimited string. A
// delimited string ("actor|action|...") is exactly the kind of ambiguous
// canonicalization that lets two different logical events collide onto the
// same signed bytes if a field happens to contain the delimiter; a
// struct-typed JSON encoding with a fixed field set doesn't have that
// failure mode. Map fields (Resource) are safe here because encoding/json
// sorts map keys, so the encoding is deterministic.
type receiptCore struct {
	PrevHash              string            `json:"prev_hash"`
	Seq                   uint64            `json:"seq"`
	TenantID              string            `json:"tenant_id"`
	TraceID               string            `json:"trace_id"`
	Timestamp             time.Time         `json:"timestamp"`
	Actor                 string            `json:"actor"`
	Action                string            `json:"action"`
	Resource              map[string]string `json:"resource"`
	ConfidenceScore       float64           `json:"confidence_score"`
	RawConfidence         float64           `json:"raw_confidence,omitempty"`
	CalibratedConfidence  float64           `json:"calibrated_confidence,omitempty"`
	TrustTier             string            `json:"trust_tier,omitempty"`
	ProviderSignalPresent bool              `json:"provider_signal_present"`
	// omitempty so events written before it existed canonicalize as they
	// did when they were signed.
	ConfidenceSource string `json:"confidence_source,omitempty"`
	ActorVerified    bool   `json:"actor_verified"`
	Decision         string `json:"decision"`
	Reason           string `json:"reason"`
	// omitempty so events written before guidance existed canonicalize
	// identically to how they were signed.
	Guidance                      string  `json:"guidance,omitempty"`
	DowngradedScope               string  `json:"downgraded_scope"`
	LatencyMS                     float64 `json:"latency_ms"`
	InputHash                     string  `json:"input_hash"`
	OutputHash                    string  `json:"output_hash"`
	PolicyDigest                  string  `json:"policy_digest"`
	ExternalEvidenceRef           string  `json:"external_evidence_ref,omitempty"`
	ExternalEvidenceReceiptDigest string  `json:"external_evidence_receipt_digest,omitempty"`
	// omitempty, like the two fields above, so events written before these
	// fields existed (and every full-mode event) canonicalize exactly as
	// they did when they were signed.
	PayloadMode string   `json:"payload_mode,omitempty"`
	PayloadHash string   `json:"payload_hash,omitempty"`
	PayloadKeys []string `json:"payload_keys,omitempty"`
	Origin      string   `json:"origin,omitempty"`
	// omitempty for the same reason: events without a verified identity
	// canonicalize as they did before #230.
	ActorMethod string `json:"actor_method,omitempty"`
	ActorIssuer string `json:"actor_issuer,omitempty"`
	// Omitted when empty, like the fields above (#231).
	DelegationChain []DelegationLink `json:"delegation_chain,omitempty"`
	// omitempty: events without a task alignment canonicalize as before.
	TaskAlignment *TaskAlignment `json:"task_alignment,omitempty"`
	// omitempty: events without a decision path canonicalize as before (#250).
	DecisionPath *DecisionPath `json:"decision_path,omitempty"`
	// omitempty: existing enforced events without Source/Enforced
	// canonicalize identically to before these fields existed.
	Source   string `json:"source,omitempty"`
	Enforced *bool  `json:"enforced,omitempty"`
	// omitempty: events without them canonicalize as before (#418).
	ShadowMode bool   `json:"shadow_mode,omitempty"`
	ReviewID   string `json:"review_id,omitempty"`
}

// SourceClaudeCompliance is the Event.Source of a record imported from the
// Claude Compliance API.
const SourceClaudeCompliance = "claude_compliance"

// IsEnforced reports whether the event represents an inline-enforced Lelu
// decision. Events with Enforced == nil are treated as enforced for backward
// compatibility with logs written before the field existed.
func (e Event) IsEnforced() bool {
	return e.Enforced == nil || *e.Enforced
}

// BoolPtr returns a pointer to b, useful when setting Event.Enforced.
func BoolPtr(b bool) *bool { return &b }

// DelegationLink is one principal in an audit event's delegation chain.
type DelegationLink struct {
	// Role is "user", "agent" (the first agent acting for the user) or
	// "sub_agent" (an agent acting for that agent).
	Role string `json:"role"`
	ID   string `json:"id"`
	// Issuer is the iss of the token that proved or named this principal.
	Issuer string `json:"issuer,omitempty"`
	// Verified: a signed token or credential proved this principal.
	Verified bool `json:"verified"`
	// Source says how: "token" (its own verified token), "act" (named in
	// the act claim of the verified user token), "registry", "agent_key",
	// "delegation" (delegated the call to the next agent, with the token
	// TokenID), or "claimed" (only the request body says so).
	Source string `json:"source"`
	// TokenID is the delegation token this principal issued. Set only for
	// source "delegation", so other links sign the same bytes as before.
	TokenID string `json:"token_id,omitempty"`
}

func canonicalizeReceipt(e Event, prevHash string) ([]byte, error) {
	return json.Marshal(receiptCore{
		PrevHash:                      prevHash,
		Seq:                           e.Seq,
		TenantID:                      e.TenantID,
		TraceID:                       e.TraceID,
		Timestamp:                     e.Timestamp,
		Actor:                         e.Actor,
		Action:                        e.Action,
		Resource:                      e.Resource,
		ConfidenceScore:               e.ConfidenceScore,
		RawConfidence:                 e.RawConfidence,
		CalibratedConfidence:          e.CalibratedConfidence,
		TrustTier:                     e.TrustTier,
		ProviderSignalPresent:         e.ProviderSignalPresent,
		ConfidenceSource:              e.ConfidenceSource,
		ActorVerified:                 e.ActorVerified,
		Decision:                      e.Decision,
		Reason:                        e.Reason,
		Guidance:                      e.Guidance,
		DowngradedScope:               e.DowngradedScope,
		LatencyMS:                     e.LatencyMS,
		InputHash:                     e.InputHash,
		OutputHash:                    e.OutputHash,
		PolicyDigest:                  e.PolicyDigest,
		ExternalEvidenceRef:           e.ExternalEvidenceRef,
		ExternalEvidenceReceiptDigest: e.ExternalEvidenceReceiptDigest,
		PayloadMode:                   e.PayloadMode,
		PayloadHash:                   e.PayloadHash,
		PayloadKeys:                   e.PayloadKeys,
		Origin:                        e.Origin,
		ActorMethod:                   e.ActorMethod,
		ActorIssuer:                   e.ActorIssuer,
		DelegationChain:               e.DelegationChain,
		TaskAlignment:                 e.TaskAlignment,
		DecisionPath:                  e.DecisionPath,
		Source:                        e.Source,
		Enforced:                      e.Enforced,
		ShadowMode:                    e.ShadowMode,
		ReviewID:                      e.ReviewID,
	})
}

// signEvent computes PrevHash/Signature/KeyID for e given the previous
// event's chain hash, and returns e's own chain hash for the next call. Only
// needs key material, not a Writer — kept as a free function so nothing
// about signing depends on Writer's queue/sink machinery. Must only be
// called from a single-threaded context (the flush loop): the chain has no
// meaning if two events could compute their PrevHash concurrently from the
// same prior state.
func signEvent(signer *rsa.PrivateKey, keyID string, e Event, prevHash string) (Event, string, error) {
	e, err := storedForm(e)
	if err != nil {
		return e, prevHash, err
	}
	core, err := canonicalizeReceipt(e, prevHash)
	if err != nil {
		return e, prevHash, err
	}
	// The chain hash IS the pre-signature digest of this event's core (which
	// itself embeds prevHash) — one hash serves both roles, no need to
	// compute it twice.
	digest := sha256.Sum256(core)
	chainHashHex := base64.RawURLEncoding.EncodeToString(digest[:])

	sig, err := rsa.SignPKCS1v15(rand.Reader, signer, crypto.SHA256, digest[:])
	if err != nil {
		return e, prevHash, fmt.Errorf("audit: sign receipt: %w", err)
	}

	e.PrevHash = prevHash
	e.Signature = base64.RawURLEncoding.EncodeToString(sig)
	e.KeyID = keyID
	return e, chainHashHex, nil
}

// SeqGap is a run of missing sequence numbers: the numbers strictly between
// After and Before were assigned to events that never reached the log.
type SeqGap struct {
	After  uint64 `json:"after"`
	Before uint64 `json:"before"`
	Count  uint64 `json:"count"`
}

// ChainReport is the full result of verifying a log: link integrity *and*
// completeness. Both halves are needed for the result to mean anything.
//
// A chain-only answer is actively misleading. The chain can only ever attest
// to events that reached the flush loop, so a log that dropped most of its
// decisions under load still verifies end to end — every link intact, every
// signature valid, and most of the evidence absent. Reporting Missing
// alongside FirstInvalidIndex is what turns "VERIFIED" into a claim an
// auditor can actually use.
type ChainReport struct {
	// Events is how many events were supplied.
	Events int `json:"events"`
	// FirstInvalidIndex is the index of the first event whose PrevHash or
	// Signature failed, or -1 when every link verifies.
	FirstInvalidIndex int `json:"first_invalid_index"`
	// Gaps are the runs of sequence numbers that are missing from the
	// supplied events.
	Gaps []SeqGap `json:"gaps,omitempty"`
	// PreSigning counts unsigned events accepted by VerifyOptions.UnsignedBefore.
	PreSigning int `json:"pre_signing,omitempty"`
	// Missing is the total count of absent sequence numbers.
	Missing uint64 `json:"missing"`
	// Unnumbered counts events with no Seq — records written before
	// sequencing existed. Their absence cannot be detected, so a log
	// containing them cannot be certified complete.
	Unnumbered int `json:"unnumbered"`
	// Truncated is how many events were assigned a sequence number after the
	// last event present here — events the log should contain and does not.
	// Only meaningful when HighWaterKnown is true.
	Truncated uint64 `json:"truncated"`
	// HighWaterKnown records whether the verifier was given the writer's
	// sequence high-water mark. Without it, truncation of the tail is
	// undetectable and completeness cannot be certified at all.
	HighWaterKnown bool `json:"high_water_known"`
	// StateMismatch is true when the chain state file does not describe this
	// log: the hash it holds is of no event here, though nothing else is
	// wrong. The high-water mark then belongs to another log and says nothing
	// about this one's end. Set only by VerifyLog.
	StateMismatch bool `json:"state_mismatch,omitempty"`
	// HeadMissing is how many sequence numbers are absent before the first
	// event, when the log was verified as starting from genesis. Set only by
	// VerifyLog.
	HeadMissing uint64 `json:"head_missing,omitempty"`
	// OutOfOrder lists events whose sequence number is not greater than the
	// one before them: a reordered or duplicated record. Set only by
	// VerifyLog.
	OutOfOrder []SeqDisorder `json:"out_of_order,omitempty"`
	// Failures lists every event that failed a link or signature check, up to
	// maxReportedFailures; FailureCount is the full count. Set only by
	// VerifyLog. FirstInvalidIndex always reflects the first of them.
	Failures     []LinkFailure `json:"failures,omitempty"`
	FailureCount int           `json:"failure_count,omitempty"`
}

// Complete reports whether this log can be certified whole: every link
// verifies, no sequence number is missing between events, every event is
// numbered, and nothing was cut from the end.
//
// It returns false when the high-water mark was not supplied, and that is
// deliberate rather than pedantic. Events are only comparable to their
// neighbours, so a log whose last N events were deleted looks exactly like a
// log that ended N events earlier. Without knowing how many events the writer
// actually created, "no gaps found" means "no gaps found in what I was
// given" — which is not the question an auditor is asking.
func (r ChainReport) Complete() bool {
	return r.FirstInvalidIndex == -1 &&
		r.Missing == 0 &&
		r.HeadMissing == 0 &&
		len(r.OutOfOrder) == 0 &&
		r.Unnumbered == 0 &&
		r.PreSigning == 0 &&
		r.HighWaterKnown && r.Truncated == 0 && !r.StateMismatch
}

// VerifyChainReportAt is VerifyChainReport plus the writer's sequence
// high-water mark (from Writer.HighWater, or ReadChainState on the persisted
// state file). Supplying it is what lets the result distinguish "the log ends
// here" from "the log was cut here", and it is required for Complete() to
// return true.
func VerifyChainReportAt(events []Event, pub *rsa.PublicKey, genesisPrevHash string, highWater uint64) ChainReport {
	rep := VerifyChainReport(events, pub, genesisPrevHash)
	rep.HighWaterKnown = true

	var lastSeq uint64
	for _, e := range events {
		if e.Seq > lastSeq {
			lastSeq = e.Seq
		}
	}
	if highWater > lastSeq {
		rep.Truncated = highWater - lastSeq
	}
	return rep
}

// VerifyChainReport checks link integrity and completeness together. Events
// must be supplied in flush order. Sequence gaps are computed from the Seq
// field, which is assigned before an event can be dropped, so a gap means an
// event was created and never durably recorded.
//
// Note that gap detection describes the supplied slice: verifying a window of
// a log will naturally show the numbers outside it as absent. Feed it whole
// logs, or expect to interpret the edges.
//
// This function cannot see events removed from the end of the log — there is
// no following event to reveal the gap. Use VerifyChainReportAt with the
// writer's high-water mark when you need to detect that.
func VerifyChainReport(events []Event, pub *rsa.PublicKey, genesisPrevHash string) ChainReport {
	gaps, missing, unnumbered := SeqGaps(events)
	rep := ChainReport{
		Events:     len(events),
		Gaps:       gaps,
		Missing:    missing,
		Unnumbered: unnumbered,
	}
	// A nil key means "count the gaps, skip the signatures". An unsigned
	// deployment still needs to know whether its log is whole, and that
	// question does not depend on any key.
	if pub == nil {
		rep.FirstInvalidIndex = -1
		return rep
	}
	rep.FirstInvalidIndex = VerifyChain(events, pub, genesisPrevHash)
	return rep
}

// SeqGaps reports the sequence numbers absent from events, which are the
// events the engine created and never durably recorded. Needs no key: absence
// is arithmetic, not cryptography, and an operator should be able to count
// their losses without holding the verification key.
func SeqGaps(events []Event) (gaps []SeqGap, missing uint64, unnumbered int) {
	// Gaps are computed over the set of numbers present, not over file order,
	// so a reordered log reports its reordering (see VerifyLog) instead of a
	// phantom loss. For a log in order this is identical to a linear scan.
	seqs := make([]uint64, 0, len(events))
	for _, e := range events {
		if e.Seq == 0 {
			unnumbered++
			continue
		}
		seqs = append(seqs, e.Seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	for i := 1; i < len(seqs); i++ {
		prev, cur := seqs[i-1], seqs[i]
		if cur > prev+1 {
			n := cur - prev - 1
			gaps = append(gaps, SeqGap{After: prev, Before: cur, Count: n})
			missing += n
		}
	}
	return gaps, missing, unnumbered
}

// VerifyChain independently checks a sequence of events in flush order
// against a public key: each event's Signature must verify against its own
// receiptCore, and each event's PrevHash must equal the chain hash computed
// from the event immediately before it (the first event's PrevHash is
// checked against genesisPrevHash, typically ""). Returns the index of the
// first event that fails either check, or -1 if the whole sequence verifies.
//
// This checks link integrity only. It cannot see an event that was never
// written — a dropped event never enters the chain, so no gap is created and
// this function happily returns -1 over a log missing most of its decisions.
// Use VerifyChainReport, whose result carries sequence gaps alongside the
// link result; -1 from this function on its own is not evidence the log is
// complete.
//
// Deliberately a free function operating only on (events, key) — not a
// Writer method — so a verifier never depends on the engine process that
// produced the log, per the same reasoning that public keys must not arrive
// through the same channel as the receipts they verify: a verifier that can
// only run inside the writer that made the claims isn't independent of them.
func VerifyChain(events []Event, pub *rsa.PublicKey, genesisPrevHash string) int {
	if pub == nil {
		// Nothing can be verified without a key. Reporting the first event as
		// failing is the fail-closed answer; returning -1 would claim a
		// verification that never happened.
		if len(events) == 0 {
			return -1
		}
		return 0
	}
	prevHash := genesisPrevHash
	for i, e := range events {
		if e.PrevHash != prevHash {
			return i
		}
		digest, ok, err := receiptDigest(e, signedBy(pub, e.Signature))
		if err != nil || !ok {
			return i
		}
		prevHash = base64.RawURLEncoding.EncodeToString(digest[:])
	}
	return -1
}

// Log enqueues an event, assigning it a sequence number first.
//
// The Seq assignment happens before the queue send, and deliberately so: if
// the number were assigned by the flush loop, an event dropped here would
// consume no number and leave the log with no evidence it ever existed. A
// burned number is the entire mechanism by which a later verifier can say
// "four thousand decisions are missing" instead of "this chain verifies".
//
// When the queue is full the event is dropped and counted, unless
// BlockOnFull is set, in which case Log blocks until there is room —
// backpressure onto the hot path rather than a silent hole in the evidence.
//
// The payload policy is applied first, so the queued event is already what
// will be stored: the chain and the signature cover exactly the stored bytes,
// and raw arguments never sit in the queue.
//
// Origin becomes OriginCaller unless the event is explicitly the engine's
// own, so a call site that forgets to say is never trusted as engine-written.
func (w *Writer) Log(e Event) {
	if e.EngineResource || e.Origin == OriginEngine {
		e.Origin = OriginEngine
	} else {
		e.Origin = OriginCaller
	}
	e = w.payload.Apply(e)
	if e.TraceID == "" {
		e.TraceID = uuid.NewString()
	}
	if e.Timestamp.IsZero() {
		e.Timestamp = time.Now().UTC()
	}
	// Numbering and queueing are one step: otherwise two concurrent calls
	// could queue their events in the opposite order to their numbers, and an
	// untouched log would fail verification for order.
	w.logMu.Lock()
	defer w.logMu.Unlock()
	e.Seq = w.seq.Add(1)

	// A send on a closed queue (Log racing Close during shutdown) must not
	// take the process down. The event is lost either way, so it is counted
	// as a drop — which is also what makes it show up as a seq gap rather
	// than as nothing at all.
	defer func() {
		if recover() != nil {
			w.dropped.Add(1)
		}
	}()

	if w.blockOnFull {
		w.queue <- e
		return
	}

	select {
	case w.queue <- e:
	default:
		w.dropped.Add(1)
	}
}

// Close drains remaining events and shuts down the background goroutine.
func (w *Writer) Close() {
	w.once.Do(func() {
		close(w.queue)
		w.wg.Wait()
	})
}

// ─── Background flush loop ────────────────────────────────────────────────────

// syncer is implemented by sinks that can force their buffered data to
// storage (*os.File is one). Flushing to it shrinks the window in which a
// SIGKILL loses already-written events; it cannot close that window entirely,
// which is why BlockOnFull plus a short FlushEvery is the real answer for a
// deployment that treats the log as evidence.
type syncer interface{ Sync() error }

// emitErr distinguishes a per-event problem (skip this one, keep going) from
// a sink problem (stop; the chain must not advance past an event that never
// landed).
type emitErr struct {
	fatal bool
	err   error
}

// emit serialises and writes one event, checking the write. The unchecked
// Fprintf this replaces made a failing sink indistinguishable from a working
// one — every event "written", none of them stored.
func (w *Writer) emit(e Event) *emitErr {
	b, err := json.Marshal(e)
	if err != nil {
		w.writeErrs.Add(1)
		return &emitErr{fatal: false, err: err}
	}
	b = append(b, '\n')
	if err := w.writeLine(b); err != nil {
		w.writeErrs.Add(1)
		return &emitErr{fatal: true, err: err}
	}
	w.offerTaps(e)
	return nil
}

// writeLine writes one complete line to the sink. Every write to the sink
// goes through it.
//
// If the previous write stopped part-way through a line (a full disk, for
// example), the sink now ends with a fragment that has no newline. Writing the
// next line straight after it would join the two, and a verifier would lose
// the good event along with the cut one. So the fragment is closed with a
// newline first, and the next line starts on its own.
//
// Called only from the writer goroutine.
func (w *Writer) writeLine(b []byte) error {
	if w.midLine {
		if _, err := w.sink.Write([]byte{'\n'}); err != nil {
			return err
		}
		w.midLine = false
	}
	n, err := w.sink.Write(b)
	if err != nil {
		if n > 0 && n < len(b) {
			w.midLine = true
		}
		return err
	}
	return nil
}

// persist records chain continuity so the next process resumes this chain
// rather than opening a new genesis.
func (w *Writer) persist(lastHash string) {
	if w.statePath == "" {
		return
	}
	// NextSeq is read from the live counter, not from the last written
	// event, so numbers burned by dropped events stay burned across a
	// restart and the gap they left remains countable.
	st := chainState{ChainHash: lastHash, NextSeq: w.seq.Load()}
	if w.tree.size > 0 {
		st.TreeSize, st.TreeFirstSeq, st.TreeFrontier = w.tree.size, w.treeFirstSeq, w.tree.encode()
	}
	_ = saveChainState(w.statePath, st)
}

// signBatch signs each prepared digest. Chaining is inherently sequential —
// every link depends on the one before — but the RSA signatures are
// independent once the digests exist, so they are computed in parallel. This
// is the difference between an audit writer that tops out near one core's
// RSA throughput (~1k signatures/sec, i.e. ~500 decisions/sec) and one that
// scales with the machine. The single-threaded version was the mechanism by
// which ordinary load silently emptied the log.
func (w *Writer) signBatch(signer *rsa.PrivateKey, digests [][32]byte) ([]string, []error) {
	sigs := make([]string, len(digests))
	errs := make([]error, len(digests))

	workers := w.signWorkers
	if workers > len(digests) {
		workers = len(digests)
	}
	if workers <= 1 {
		for i, d := range digests {
			sig, err := rsa.SignPKCS1v15(rand.Reader, signer, crypto.SHA256, d[:])
			if err != nil {
				errs[i] = err
				continue
			}
			sigs[i] = base64.RawURLEncoding.EncodeToString(sig)
		}
		return sigs, errs
	}

	var next atomic.Int64
	var wg sync.WaitGroup
	for n := 0; n < workers; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(digests) {
					return
				}
				sig, err := rsa.SignPKCS1v15(rand.Reader, signer, crypto.SHA256, digests[i][:])
				if err != nil {
					errs[i] = err
					continue
				}
				sigs[i] = base64.RawURLEncoding.EncodeToString(sig)
			}
		}()
	}
	wg.Wait()
	return sigs, errs
}

func (w *Writer) start(seedHash string) {
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		ticker := time.NewTicker(w.flushEvery)
		defer ticker.Stop()
		buf := make([]Event, 0, w.batchSize)
		// lastHash continues the chain this log already had — seeded from
		// persisted state at startup, not reset to genesis on every boot.
		lastHash := seedHash

		flush := func() {
			if len(buf) == 0 {
				return
			}
			defer func() {
				buf = buf[:0]
				if sy, ok := w.sink.(syncer); ok {
					_ = sy.Sync()
				}
				w.persist(lastHash)
				// After the sync: a checkpoint must never commit to
				// events that a crash could still lose.
				w.publishCheckpoints()
			}()

			w.signerMu.RLock()
			signer, keyID := w.signer, w.keyID
			w.signerMu.RUnlock()

			if signer == nil {
				for i, e := range buf {
					if ee := w.emit(e); ee != nil && ee.fatal {
						// Sink is broken: everything still buffered after
						// this one is lost too, and counted as lost. emit
						// already counted the event that failed.
						w.writeErrs.Add(uint64(len(buf) - i - 1))
						return
					}
				}
				return
			}

			// ── Pass 1: chain sequentially (cheap SHA-256 only) ──────────
			prepared := make([]Event, 0, len(buf))
			digests := make([][32]byte, 0, len(buf))
			chainHashes := make([]string, 0, len(buf))
			h := lastHash
			for i, e := range buf {
				// Sign what a verifier will read back, not what is in
				// memory: see storedForm.
				e, err := storedForm(e)
				var core []byte
				if err == nil {
					core, err = canonicalizeReceipt(e, h)
				}
				if err != nil {
					// Cannot chain past an event we cannot canonicalize;
					// abandon the rest of the batch and count it. The seq
					// gap makes the loss visible to a verifier.
					_ = w.writeLine([]byte(fmt.Sprintf(`{"error":"audit canonicalize failed","seq":%d,"trace_id":%q,"detail":%q}`+"\n", e.Seq, e.TraceID, err.Error())))
					w.writeErrs.Add(uint64(len(buf) - i))
					break
				}
				d := sha256.Sum256(core)
				e.PrevHash = h
				e.KeyID = keyID
				h = base64.RawURLEncoding.EncodeToString(d[:])

				prepared = append(prepared, e)
				digests = append(digests, d)
				chainHashes = append(chainHashes, h)
			}

			// ── Pass 2: sign in parallel ─────────────────────────────────
			sigs, sigErrs := w.signBatch(signer, digests)

			// ── Pass 3: write sequentially; the chain advances only after
			// the event has actually reached the sink. Advancing first meant
			// the chain could move past an event that was never stored,
			// making the next event's PrevHash reference a link nobody can
			// see.
			for i := range prepared {
				if sigErrs[i] != nil {
					// A signing failure truncates the batch rather than
					// emitting an unsigned event into a signed stream. An
					// unsigned record with an empty PrevHash breaks
					// verification at that point and at every point after
					// it — permanently. Stopping here leaves a countable
					// seq gap instead, and the next batch chains cleanly
					// from the last event that really was written.
					_ = w.writeLine([]byte(fmt.Sprintf(`{"error":"audit sign failed","seq":%d,"trace_id":%q,"detail":%q}`+"\n",
						prepared[i].Seq, prepared[i].TraceID, sigErrs[i].Error())))
					w.writeErrs.Add(uint64(len(prepared) - i))
					return
				}
				prepared[i].Signature = sigs[i]
				if ee := w.emit(prepared[i]); ee != nil {
					// Either way the chain must not advance past an event
					// that did not reach the sink, and the rest of the batch
					// was chained onto it — so the remainder is abandoned
					// and counted. emit already counted event i itself.
					w.writeErrs.Add(uint64(len(prepared) - i - 1))
					return
				}
				lastHash = chainHashes[i]
				w.addLeaf(digests[i], prepared[i].Seq, chainHashes[i])
			}
		}

		for {
			select {
			case e, ok := <-w.queue:
				if !ok {
					flush()
					w.checkpointIfDue(time.Now(), true)
					return
				}
				buf = append(buf, e)
				if len(buf) >= w.batchSize {
					flush()
				}
			case <-ticker.C:
				flush()
				w.checkpointIfDue(time.Now(), false)
			}
		}
	}()
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

// NewTraceID generates a fresh trace ID.
func NewTraceID() string { return uuid.NewString() }

// LogDecision logs an allow/deny decision on a caller's request. resource is
// treated as the caller's payload.
func (w *Writer) LogDecision(ctx context.Context, tenantID, actor, action string, resource map[string]string, allowed bool, reason string, conf float64, latencyMS float64) {
	w.LogDecisionArgs(ctx, tenantID, actor, action, resource, nil, allowed, reason, conf, latencyMS)
}

// LogDecisionArgs is LogDecision for a call that carried arguments. The
// arguments are not stored; the payload policy uses them (see Event.Args).
func (w *Writer) LogDecisionArgs(_ context.Context, tenantID, actor, action string, resource map[string]string, args map[string]any, allowed bool, reason string, conf float64, latencyMS float64) {
	w.Log(Event{
		TenantID:        tenantID,
		Actor:           actor,
		Action:          action,
		Resource:        resource,
		Args:            args,
		ConfidenceScore: conf,
		Decision:        decisionWord(allowed),
		Reason:          reason,
		LatencyMS:       latencyMS,
	})
}

// LogEngineDecision logs a decision whose resource the engine built itself
// (review, grant and delegation records), so the payload modes keep it.
// payloadText lists substrings of reason written by a person or a tool, such
// as a reviewer's note; hash mode removes them.
func (w *Writer) LogEngineDecision(_ context.Context, tenantID, actor, action string, resource map[string]string, allowed bool, reason string, conf float64, latencyMS float64, payloadText ...string) {
	w.Log(Event{
		TenantID:        tenantID,
		Actor:           actor,
		Action:          action,
		Resource:        resource,
		EngineResource:  true,
		PayloadText:     payloadText,
		ConfidenceScore: conf,
		Decision:        decisionWord(allowed),
		Reason:          reason,
		LatencyMS:       latencyMS,
	})
}

func decisionWord(allowed bool) string {
	if allowed {
		return "allowed"
	}
	return "denied"
}
