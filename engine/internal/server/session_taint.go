package server

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

// Session taint (#151, #216). Each authorization looks at one action, so an
// agent could read a secret and then send it out with two actions that are
// each allowed. A sensitive read (matched by the policy's session_rules) that
// was not denied taints the session, and every egress action later in that
// session goes to human review. POST /v1/sessions/{session_id}/taint taints a
// session from outside, for example when the MCP proxy's output scan flags a
// tool result; that works with or without session_rules.
//
// Taint is kept at three levels, all scoped to the tenant:
//
//   - the session: (tenant, session_id). With no session_id, the session is
//     the principal's default session, derived from the level below.
//   - the principal: (tenant, credential, actor). The credential is a hash
//     of the API key that authenticated the call; the actor is the agent
//     token's subject when X-Lelu-Agent-Token verified, else the claimed
//     actor. Every sensitive read marks this level too, so sending a fresh
//     session_id after the read does not escape review.
//   - the credential: (tenant, credential). Only an external taint that names
//     no actor marks this level, and it covers every actor on that key and
//     tenant.
//
// The tenant is part of every key: the hosted cloud reaches the engine with
// one shared API key and tells tenants apart by tenant_id.
//
// Remaining limits: an unverified actor name is chosen by the caller, so a
// caller that changes its actor name (and session_id) after the read is not
// linked to it; a verified agent token closes that. Taint lives in memory and
// does not survive a restart.

const (
	defaultSessionTaintTTL = 24 * time.Hour
	maxTaintedSessionKeys  = 10_000

	maxTaintSessionIDBytes = 512
	maxTaintReasonBytes    = 512
	maxTaintSourceBytes    = 64
	// Caps on what a taint entry stores, so each entry stays small whatever
	// the caller sends.
	maxTaintActionBytes = 128
	maxTaintPathBytes   = 256
)

// defaultEgressPatterns decide what counts as egress when the policy's
// session_rules has no egress list. They match the action name only. "post"
// is matched as a whole word so that postgres_query is not egress.
var defaultEgressPatterns = []string{
	"send_*", "*email*", "http_*",
	"post", "post_*", "*_post", "*_post_*",
	"*upload*", "*webhook*",
	"fetch*", "curl*", "wget*",
}

type sessionTaintSource struct {
	Action string // the sensitive read; empty for an external signal
	Path   string // the resource or argument that matched; empty when the action name did
	Source string // who sent an external signal, e.g. "mcp-proxy"
	Reason string // the external signal's reason
	At     time.Time
}

func (s sessionTaintSource) external() bool { return s.Action == "" }

type taintEntry struct {
	src    sessionTaintSource
	tenant string // hashed tenant, for fair eviction
	// touched is when the entry was last marked. Eviction goes by it, so a
	// principal that keeps reading (while rotating session ids) keeps its
	// taint while the one-off session entries go first.
	touched time.Time
}

// sessionTaintStore is bounded in memory: at most max entries. When full,
// expired entries go first, then the least recently marked entry of the
// tenant holding the most entries, so one tenant filling the store evicts its
// own taint and not another tenant's. Keys are SHA-256 hashes, and stored strings are capped,
// so each entry has a fixed upper size. It does not survive an engine restart.
type sessionTaintStore struct {
	mu        sync.Mutex
	entries   map[string]taintEntry
	perTenant map[string]int
	max       int
}

func newSessionTaintStore() *sessionTaintStore {
	return &sessionTaintStore{
		entries:   make(map[string]taintEntry),
		perTenant: make(map[string]int),
		max:       maxTaintedSessionKeys,
	}
}

// taintHash builds a store key from its parts. Each part is length-prefixed,
// so no two different part lists hash the same input, and raw values (a
// session id, a tenant id) are never kept.
func taintHash(parts ...string) string {
	h := sha256.New()
	var n [8]byte
	for _, p := range parts {
		binary.BigEndian.PutUint64(n[:], uint64(len(p)))
		h.Write(n[:])
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *sessionTaintStore) deleteLocked(key string) {
	e, ok := s.entries[key]
	if !ok {
		return
	}
	delete(s.entries, key)
	if s.perTenant[e.tenant] <= 1 {
		delete(s.perTenant, e.tenant)
	} else {
		s.perTenant[e.tenant]--
	}
}

// mark taints key and returns the taint in force for it. A live entry is
// kept, so the reason names where the taint started.
func (s *sessionTaintStore) mark(tenant, key string, src sessionTaintSource, ttl time.Duration) sessionTaintSource {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.entries[key]; ok {
		if src.At.Sub(old.src.At) < ttl {
			if src.At.After(old.touched) {
				old.touched = src.At
				s.entries[key] = old
			}
			return old.src
		}
		s.deleteLocked(key)
	}
	if len(s.entries) >= s.max {
		for k, e := range s.entries {
			if src.At.Sub(e.src.At) >= ttl {
				s.deleteLocked(k)
			}
		}
	}
	if len(s.entries) >= s.max {
		var biggest string
		for t, n := range s.perTenant {
			if biggest == "" || n > s.perTenant[biggest] || (n == s.perTenant[biggest] && t < biggest) {
				biggest = t
			}
		}
		var oldestKey string
		var oldest time.Time
		for k, e := range s.entries {
			if e.tenant == biggest && (oldestKey == "" || e.touched.Before(oldest)) {
				oldestKey, oldest = k, e.touched
			}
		}
		s.deleteLocked(oldestKey)
	}
	s.entries[key] = taintEntry{src: src, tenant: tenant, touched: src.At}
	s.perTenant[tenant]++
	return src
}

func (s *sessionTaintStore) get(key string, ttl time.Duration, now time.Time) (sessionTaintSource, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok || now.Sub(e.src.At) >= ttl {
		return sessionTaintSource{}, false
	}
	return e.src, true
}

func (s *sessionTaintStore) size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func sessionTaintTTL(rules evaluator.SessionRules) time.Duration {
	if rules.TTLSeconds <= 0 {
		return defaultSessionTaintTTL
	}
	return time.Duration(rules.TTLSeconds) * time.Second
}

// taintLevel says which key a taint was found under, for the review reason.
type taintLevel int

const (
	taintFromSession taintLevel = iota
	taintFromDefaultSession
	taintFromPrincipal
	taintFromCredential
)

// taintScope holds the store keys for one caller and session.
type taintScope struct {
	tenant     string // hashed tenant id
	session    string // equals principal when the caller sent no session_id
	principal  string // tenant + credential + actor; empty when the actor is unknown
	credential string // tenant + credential, any actor
	defaultSet bool   // no session_id was sent
}

// newTaintScope derives the keys from the authenticated principal in ctx.
// With no session_id, the session is the principal's default session.
func newTaintScope(ctx context.Context, tenantID, sessionID, actor string, actorVerified bool) taintScope {
	cred := "unauthenticated"
	if p, ok := principalFromContext(ctx); ok && p.CredentialID != "" {
		cred = p.CredentialID
	}
	sc := taintScope{
		tenant:     taintHash("tenant", tenantID),
		credential: taintHash("credential", tenantID, cred),
	}
	if actor != "" {
		actorID := "claimed:" + actor
		if actorVerified {
			actorID = "verified:" + actor
		}
		sc.principal = taintHash("principal", tenantID, cred, actorID)
	}
	if sessionID == "" {
		sc.session = sc.principal
		sc.defaultSet = true
	} else {
		sc.session = taintHash("session", tenantID, sessionID)
	}
	return sc
}

// lookup returns the taint that applies to this scope: the session's own,
// then the principal's from another session, then the credential's.
func (s *sessionTaintStore) lookup(sc taintScope, ttl time.Duration, now time.Time) (sessionTaintSource, taintLevel, bool) {
	if sc.session != "" {
		if src, ok := s.get(sc.session, ttl, now); ok {
			if sc.defaultSet {
				return src, taintFromDefaultSession, true
			}
			return src, taintFromSession, true
		}
	}
	if sc.principal != "" && sc.principal != sc.session {
		if src, ok := s.get(sc.principal, ttl, now); ok {
			return src, taintFromPrincipal, true
		}
	}
	if src, ok := s.get(sc.credential, ttl, now); ok {
		return src, taintFromCredential, true
	}
	return sessionTaintSource{}, 0, false
}

// sessionTaintReason says why an egress action went to review and where the
// taint came from.
func sessionTaintReason(action string, level taintLevel, actor string, src sessionTaintSource) string {
	var scope string
	switch level {
	case taintFromSession:
		scope = "this session"
	case taintFromDefaultSession:
		scope = "this agent's default session (the call sent no session_id)"
	case taintFromPrincipal:
		scope = fmt.Sprintf("another session of the same agent (actor %q on this credential)", actor)
	case taintFromCredential:
		scope = "this credential, for this tenant,"
	}
	at := src.At.UTC().Format(time.RFC3339)
	if src.external() {
		return fmt.Sprintf("%q sends data out, and %s was flagged as tainted by %q: %q (at %s); routed to human review",
			action, scope, src.Source, src.Reason, at)
	}
	what := src.Action
	if src.Path != "" {
		what = fmt.Sprintf("%s (%s)", src.Action, src.Path)
	}
	return fmt.Sprintf("%q sends data out, and earlier in %s %s was a sensitive read (at %s); routed to human review",
		action, scope, what, at)
}

// sessionTaintSubjects are what session_rules patterns are matched against:
// the action name, then every resource value and the path-like arguments.
func sessionTaintSubjects(req agentAuthorizeRequest) (action string, paths []string) {
	keys := make([]string, 0, len(req.Resource))
	for k := range req.Resource {
		keys = append(keys, k)
	}
	sort.Strings(keys) // a stable order, so the reason names the same path each time
	for _, k := range keys {
		if v := req.Resource[k]; v != "" {
			paths = append(paths, v)
		}
	}
	for _, k := range []string{"path", "file", "file_path", "url"} {
		if v, ok := req.Args[k].(string); ok && v != "" {
			paths = append(paths, v)
		}
	}
	return req.Action, paths
}

// sessionTaintMatch reports whether any pattern matches the action or one of
// the paths, and which path matched ("" for the action itself).
func sessionTaintMatch(patterns []string, req agentAuthorizeRequest) (string, bool) {
	action, paths := sessionTaintSubjects(req)
	if evaluator.MatchAnyPattern(patterns, action) {
		return "", true
	}
	for _, path := range paths {
		if evaluator.MatchAnyPattern(patterns, path) {
			return path, true
		}
	}
	return "", false
}

// isSessionEgress reports whether req sends data out: the policy's
// session_rules egress list when it has one (matched against the action and
// its paths), else defaultEgressPatterns against the action name.
func isSessionEgress(rules evaluator.SessionRules, req agentAuthorizeRequest) bool {
	if len(rules.Egress) > 0 {
		_, ok := sessionTaintMatch(rules.Egress, req)
		return ok
	}
	return evaluator.MatchAnyPattern(defaultEgressPatterns, req.Action)
}

// truncateUTF8 cuts s to at most n bytes without splitting a rune.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// applySessionTaint routes egress to review when the session, the principal
// or the credential is tainted, then records this action if it is a
// sensitive read that was not denied. It returns the outcome and reason to
// use, and whether taint is why this call needs review (true also when the
// call was already going to review; the taint is then added to the reason).
// It only ever tightens. Egress is checked even without session_rules,
// because an external signal can taint a session on its own.
func (h *Handler) applySessionTaint(ctx context.Context, req agentAuthorizeRequest, actorVerified bool, outcome decisionOutcome, reason string, now time.Time) (decisionOutcome, string, bool) {
	if h.sessionTaint == nil || h.eval == nil {
		return outcome, reason, false
	}
	rules := h.eval.SessionRules()
	ttl := sessionTaintTTL(rules)
	sc := newTaintScope(ctx, req.TenantID, req.SessionID, req.Actor, actorVerified)
	escalated := false

	if isSessionEgress(rules, req) {
		if src, level, tainted := h.sessionTaint.lookup(sc, ttl, now); tainted {
			switch merged := moreRestrictive(outcome, outcomeReview); {
			case merged != outcome:
				outcome = merged
				reason = sessionTaintReason(req.Action, level, req.Actor, src)
				escalated = true
			case outcome == outcomeReview:
				reason += "; " + sessionTaintReason(req.Action, level, req.Actor, src)
				escalated = true
			}
		}
	}

	// A denied read did not happen. A read sent to review may be approved,
	// and the engine does not track that here, so it taints too.
	if outcome != outcomeDeny && len(rules.SensitiveRead) > 0 {
		if path, isRead := sessionTaintMatch(rules.SensitiveRead, req); isRead {
			src := sessionTaintSource{
				Action: truncateUTF8(req.Action, maxTaintActionBytes),
				Path:   truncateUTF8(path, maxTaintPathBytes),
				At:     now,
			}
			if sc.session != "" {
				h.sessionTaint.mark(sc.tenant, sc.session, src, ttl)
			}
			if sc.principal != "" && sc.principal != sc.session {
				h.sessionTaint.mark(sc.tenant, sc.principal, src, ttl)
			}
			if sc.principal == "" && sc.session == "" {
				// No actor and no session_id: the credential is all there is.
				h.sessionTaint.mark(sc.tenant, sc.credential, src, ttl)
			}
		}
	}
	return outcome, reason, escalated
}

// ─── POST /v1/sessions/{session_id}/taint ───────────────────────────────────

type sessionTaintRequest struct {
	Reason   string `json:"reason"`
	Source   string `json:"source"`
	TenantID string `json:"tenant_id,omitempty"`
	// Actor optionally narrows the principal-level taint to one actor. With
	// no actor (and no verified agent token) the taint covers every actor on
	// the calling credential for this tenant.
	Actor string `json:"actor,omitempty"`
}

type sessionTaintResponse struct {
	SessionID string `json:"session_id"`
	Tainted   bool   `json:"tainted"`
	ExpiresAt string `json:"expires_at"`
}

// handleSessionTaint taints a session from outside the engine (#216), for
// example when the MCP proxy's output scan flags a tool result. Egress in that
// session, and by the calling principal in any session, then goes to review
// until the taint expires (session_rules.ttl_seconds, default 24 hours).
// Authenticated, and tenant-scoped, the same way as /v1/agent/authorize.
func (h *Handler) handleSessionTaint(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("session_id")
	if strings.TrimSpace(sessionID) == "" {
		writeError(w, http.StatusBadRequest, "session_id is required")
		return
	}
	if len(sessionID) > maxTaintSessionIDBytes {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("session_id must be at most %d bytes", maxTaintSessionIDBytes))
		return
	}

	var req sessionTaintRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		writeError(w, http.StatusBadRequest, "reason is required")
		return
	}
	// Overlong values are cut rather than rejected: refusing a taint signal
	// over its wording would let the session go on untainted.
	reason = truncateUTF8(reason, maxTaintReasonBytes)
	source := truncateUTF8(strings.TrimSpace(req.Source), maxTaintSourceBytes)
	if source == "" {
		source = "external"
	}

	// Same tenant resolution as handleAgentAuthorize: a platform-verified
	// key's account is the tenant, whatever the body claims.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}
	if key := rateLimitKey(r.Context(), req.TenantID); h.rateLimit != nil && !h.rateLimit.AllowAuth(key) {
		h.writeRateLimitedAudited(w, r, key, "authorize", h.rateLimit.AuthRetryAfter(key))
		return
	}

	// The same proof of the actor as authorize, so the taint is stored under
	// the key authorize looks up; a bad agent token fails closed. An actor
	// nothing proves is still accepted under LELU_REQUIRE_VERIFIED_ACTOR:
	// refusing the signal would leave the session untainted.
	ident := agentAuthorizeRequest{Actor: strings.TrimSpace(req.Actor), TenantID: req.TenantID}
	if status, msg := h.proveAgentActor(r.Context(), r, &ident); status != 0 {
		writeError(w, status, msg)
		return
	}
	actor, actorVerified := ident.Actor, ident.actorVerified

	if h.sessionTaint == nil {
		writeError(w, http.StatusServiceUnavailable, "session taint is not available")
		return
	}
	ttl := defaultSessionTaintTTL
	if h.eval != nil {
		ttl = sessionTaintTTL(h.eval.SessionRules())
	}
	now := time.Now()
	sc := newTaintScope(r.Context(), req.TenantID, sessionID, actor, actorVerified)
	src := sessionTaintSource{Source: source, Reason: reason, At: now}
	inForce := h.sessionTaint.mark(sc.tenant, sc.session, src, ttl)
	principalScope := "credential"
	if sc.principal != "" {
		h.sessionTaint.mark(sc.tenant, sc.principal, src, ttl)
		principalScope = "actor"
	} else {
		h.sessionTaint.mark(sc.tenant, sc.credential, src, ttl)
	}
	expiresAt := inForce.At.Add(ttl).UTC().Format(time.RFC3339)

	auditActor := actor
	if auditActor == "" {
		auditActor = "source:" + source
	}
	h.audit.Log(audit.Event{
		TenantID:      req.TenantID,
		TraceID:       audit.NewTraceID(),
		Actor:         auditActor,
		ActorVerified: actorVerified,
		Action:        "session:taint",
		Origin:        audit.OriginEngine,
		Resource: map[string]string{
			"session_id":      sessionID,
			"source":          source,
			"principal_scope": principalScope,
			"expires_at":      expiresAt,
		},
		Decision:  "tainted",
		Reason:    reason,
		Timestamp: now.UTC(),
	})

	writeJSON(w, http.StatusOK, sessionTaintResponse{SessionID: sessionID, Tainted: true, ExpiresAt: expiresAt})
}
