package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/queue"
)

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

const rateLimitedMessage = "rate limit exceeded for this credential"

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
	h.scrubIncident(p, &evt)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), h.incident.Budget())
		defer cancel()
		if err := h.incident.Notify(ctx, evt); err != nil {
			log.Printf("incident webhook notify failed: %v", err)
		}
	}()
}

// scrubIncident applies the audit payload mode to an event about to leave the
// engine: its resource and reason, and the args of a review event.
func (h *Handler) scrubIncident(p incidentPayload, evt *incident.Event) {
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
	h.reviewArgsForIncident(evt)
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
