package server

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

// ─── Security audit events (issue #117) ──────────────────────────────────────
//
// Failed authentication and rate-limit rejections are the two audited events
// an unauthenticated (401) or over-budget (429) caller can trigger as fast as
// it can send requests. Writing one audit event per rejection would hand that
// caller a lever on the audit log: every event is signed, chained and, with
// the default BlockOnFull, pushed onto the request path when the queue is
// full. A flood of bad logins would then either bury the log or stall every
// other request behind it.
//
// So both are coalesced per source. The first rejection from a source in a
// window is written immediately, with full detail. Further rejections from
// that source within the window are only counted; the count is written as
// one summary event when the window has passed (by a background sweep, by
// the next rejection from that source, or at shutdown). Nothing is silently
// lost — every rejection is either an event or part of a count — and the
// number of events per window is bounded by the number of tracked sources,
// which is itself capped: once the cap is reached, new sources share one
// overflow bucket per action. The worst case is therefore about 2*(maxKeys+2)
// events per window however many requests arrive.
//
// Everything else audited here (token mint, agent registry, vault) is only
// reachable with a valid credential and is written one event per call.

const (
	securityAuditWindow   = time.Minute
	securityAuditMaxKeys  = 1024
	securityAuditOverflow = "\x00overflow"
	maxAuditedPathLen     = 256
)

// coalescedEvent is the template a summary event is built from.
type coalescedEvent struct {
	tenantID string
	actor    string
	action   string
	resource map[string]string
}

type coalesceEntry struct {
	windowStart time.Time
	suppressed  uint64
	tmpl        coalescedEvent
}

type securityAuditCoalescer struct {
	window  time.Duration
	maxKeys int
	now     func() time.Time
	log     func(audit.Event)

	mu      sync.Mutex
	entries map[string]*coalesceEntry

	startOnce sync.Once
	stopOnce  sync.Once
	stop      chan struct{}
}

func newSecurityAuditCoalescer(log func(audit.Event)) *securityAuditCoalescer {
	return &securityAuditCoalescer{
		window:  securityAuditWindow,
		maxKeys: securityAuditMaxKeys,
		now:     time.Now,
		log:     log,
		entries: make(map[string]*coalesceEntry),
		stop:    make(chan struct{}),
	}
}

// record accounts for one rejection from key. It writes the event when it is
// the first from key in the current window, and counts it otherwise. The
// audit write happens outside the lock, so a blocked audit queue never holds
// up other sources' bookkeeping.
func (c *securityAuditCoalescer) record(key string, ev coalescedEvent, reason string) {
	if c == nil || c.log == nil {
		return
	}
	c.startOnce.Do(c.startSweeper)

	now := c.now()
	c.mu.Lock()
	ent, ok := c.entries[key]
	if !ok && len(c.entries) >= c.maxKeys {
		// One overflow bucket per action, so a summary never mixes 401s
		// with 429s.
		key = securityAuditOverflow + ev.action
		ent, ok = c.entries[key]
		ev.actor = "multiple"
		ev.resource = map[string]string{"source": "overflow"}
	}
	var carried uint64
	switch {
	case !ok:
		c.entries[key] = &coalesceEntry{windowStart: now, tmpl: ev}
	case now.Sub(ent.windowStart) < c.window:
		ent.suppressed++
		c.mu.Unlock()
		return
	default:
		carried = ent.suppressed
		ent.windowStart, ent.suppressed, ent.tmpl = now, 0, ev
	}
	c.mu.Unlock()

	if carried > 0 {
		reason += "; " + strconv.FormatUint(carried, 10) + " more from this source in the previous window"
	}
	c.emit(ev, reason, carried, now)
}

func (c *securityAuditCoalescer) emit(ev coalescedEvent, reason string, suppressed uint64, at time.Time) {
	res := make(map[string]string, len(ev.resource)+2)
	for k, v := range ev.resource {
		res[k] = v
	}
	if suppressed > 0 {
		res["suppressed_count"] = strconv.FormatUint(suppressed, 10)
		res["window_seconds"] = strconv.Itoa(int(c.window / time.Second))
	}
	c.log(audit.Event{
		TenantID:       ev.tenantID,
		TraceID:        audit.NewTraceID(),
		Actor:          ev.actor,
		Action:         ev.action,
		Resource:       res,
		EngineResource: true,
		Decision:       "denied",
		Reason:         reason,
		Timestamp:      at.UTC(),
	})
}

// sweep writes a summary for every source whose window has ended with
// rejections still uncounted, and forgets sources that have gone quiet. With
// all set it flushes every pending count regardless of age (shutdown).
func (c *securityAuditCoalescer) sweep(all bool) {
	now := c.now()
	type pending struct {
		tmpl  coalescedEvent
		count uint64
	}
	var out []pending
	c.mu.Lock()
	for k, ent := range c.entries {
		if !all && now.Sub(ent.windowStart) < c.window {
			continue
		}
		if ent.suppressed > 0 {
			out = append(out, pending{ent.tmpl, ent.suppressed})
		}
		delete(c.entries, k)
	}
	c.mu.Unlock()
	for _, p := range out {
		c.emit(p.tmpl, "summary: "+strconv.FormatUint(p.count, 10)+" further rejections from this source were coalesced", p.count, now)
	}
}

func (c *securityAuditCoalescer) startSweeper() {
	go func() {
		t := time.NewTicker(c.window / 2)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				c.sweep(false)
			case <-c.stop:
				return
			}
		}
	}()
}

// close stops the sweeper and writes every pending count. Must run before the
// audit writer is closed.
func (c *securityAuditCoalescer) close() {
	if c == nil {
		return
	}
	c.stopOnce.Do(func() { close(c.stop) })
	c.sweep(true)
}

// ─── Event helpers ───────────────────────────────────────────────────────────

// sourceAddr is the peer address of r without its port. Forwarding headers
// are deliberately ignored: they are caller-controlled, so keying on them
// would let a flooder pick a fresh coalescing bucket per request.
func sourceAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func truncatedPath(r *http.Request) string {
	p := r.URL.Path
	if len(p) > maxAuditedPathLen {
		p = p[:maxAuditedPathLen] + "…"
	}
	return p
}

// presentedCredential describes the credential a rejected request carried,
// without carrying it: the kind of credential and its fingerprint, the same
// short SHA-256 prefix used for Principal.CredentialID, so a revoked or
// mistyped key can be matched to the key it was meant to be. Never the key
// itself and never a literal prefix of it.
func presentedCredential(r *http.Request) (kind, fingerprint string) {
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		if bearer = strings.TrimSpace(bearer); bearer != "" {
			kind = "bearer"
			if strings.HasPrefix(bearer, "lelu_sk_") {
				kind = "key"
			}
			return kind, credentialID(kind, bearer)
		}
	}
	if rev := strings.TrimSpace(r.Header.Get(reviewerHeader)); rev != "" {
		return "reviewer", credentialID("reviewer", rev)
	}
	if r.Header.Get("Authorization") != "" {
		return "malformed", ""
	}
	return "none", ""
}

// auditAuthFailed records a 401 from authMiddleware, coalesced per source.
func (h *Handler) auditAuthFailed(r *http.Request) {
	if h.securityAudit == nil {
		return
	}
	kind, fp := presentedCredential(r)
	actor := "anonymous"
	if fp != "" {
		actor = "credential:" + fp
	}
	src := sourceAddr(r)
	h.securityAudit.record("auth|"+src, coalescedEvent{
		actor:  actor,
		action: audit.ActionAuthFailed,
		resource: map[string]string{
			"source":          src,
			"method":          r.Method,
			"path":            truncatedPath(r),
			"credential_kind": kind,
		},
	}, "invalid or missing credential")
}

// writeRateLimitedAudited answers 429 exactly like writeRateLimited and
// records the rejection, coalesced per rate-limit key and route.
func (h *Handler) writeRateLimitedAudited(w http.ResponseWriter, r *http.Request, key, limit string, retry time.Duration) {
	writeRateLimited(w, retry)
	if h.securityAudit == nil {
		return
	}
	p, ok := principalFromContext(r.Context())
	actor := "unknown"
	if ok {
		actor = p.AuditActor()
	}
	route := truncatedPath(r)
	h.securityAudit.record("ratelimit|"+limit+"|"+key, coalescedEvent{
		tenantID: p.UserID,
		actor:    actor,
		action:   audit.ActionRateLimited,
		resource: map[string]string{
			"limit":  limit,
			"method": r.Method,
			"path":   route,
		},
	}, "rate limit exceeded ("+limit+")")
}

// auditSecurityEvent records one non-decision security event made by an
// authenticated caller. resource must hold identifiers only, never secrets.
func (h *Handler) auditSecurityEvent(r *http.Request, action, decision, reason string, resource map[string]string) {
	if h.audit == nil {
		return
	}
	p, ok := principalFromContext(r.Context())
	actor := "unknown"
	if ok {
		actor = p.AuditActor()
	}
	h.audit.Log(audit.Event{
		TenantID:       p.UserID,
		TraceID:        audit.NewTraceID(),
		Actor:          actor,
		Action:         action,
		Resource:       resource,
		EngineResource: true,
		Decision:       decision,
		Reason:         reason,
		Timestamp:      time.Now().UTC(),
	})
}
