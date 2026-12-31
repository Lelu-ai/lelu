package lelu

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Review statuses, as the engine reports them in ReviewItem.Status.
const (
	ReviewPending  = "pending"
	ReviewApproved = "approved"
	ReviewDenied   = "denied"
	// ReviewExpired: the item aged out with no human decision. Redeeming it
	// fails, as for a denied one.
	ReviewExpired = "expired"
)

// DefaultReviewWait is how long WaitForReview and WaitAndRedeem wait when
// the timeout passed is zero or negative.
const DefaultReviewWait = 30 * time.Second

// reviewPollCap bounds each long-poll. The engine caps a wait at 60s.
const reviewPollCap = 30 * time.Second

// ReviewItem is a human-review queue item, from GET /v1/queue/{id} and
// GET /v1/queue/{id}/wait.
type ReviewItem struct {
	ID              string                 `json:"id"`
	TenantID        string                 `json:"tenant_id,omitempty"`
	Actor           string                 `json:"actor"`
	Action          string                 `json:"action"`
	Resource        map[string]string      `json:"resource,omitempty"`
	ConfidenceScore float64                `json:"confidence_score"`
	Reason          string                 `json:"reason"`
	ActingFor       string                 `json:"acting_for,omitempty"`
	Args            map[string]interface{} `json:"args,omitempty"`
	Scope           string                 `json:"scope,omitempty"`
	EnqueuedAt      time.Time              `json:"enqueued_at"`
	// Status is ReviewPending, ReviewApproved, ReviewDenied or ReviewExpired.
	Status         string     `json:"status"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
	ResolvedBy     string     `json:"resolved_by,omitempty"`
	ResolutionNote string     `json:"resolution_note,omitempty"`
	// PayloadFingerprint binds an approval to actor, action, resource, args,
	// acting_for and scope.
	PayloadFingerprint string     `json:"payload_fingerprint,omitempty"`
	ApprovalsRequired  int        `json:"approvals_required,omitempty"`
	RedeemedAt         *time.Time `json:"redeemed_at,omitempty"`
}

// Pending reports whether no decision has been made yet.
func (r *ReviewItem) Pending() bool { return r != nil && r.Status == ReviewPending }

// Approved reports whether a reviewer approved the item. An approval still has
// to be redeemed with RedeemReview before the action runs.
func (r *ReviewItem) Approved() bool { return r != nil && r.Status == ReviewApproved }

// RedeemResult is the engine's answer to redeeming an approval. Allowed is
// false for every refusal (not approved, already redeemed, or a request that
// differs from the one approved), with the reason.
type RedeemResult struct {
	Allowed  bool   `json:"allowed"`
	Reason   string `json:"reason"`
	ReviewID string `json:"review_id,omitempty"`
	TraceID  string `json:"trace_id,omitempty"`
}

func reviewPath(reviewID, suffix string) (string, error) {
	if strings.TrimSpace(reviewID) == "" {
		return "", errors.New("review ID is required: use AuthDecision.ReviewID from a human_review decision (RequestID is the trace ID and will not work)")
	}
	return "/v1/queue/" + url.PathEscape(reviewID) + suffix, nil
}

// GetReview fetches a review queue item, via GET /v1/queue/{id}.
func (c *Client) GetReview(ctx context.Context, reviewID string) (*ReviewItem, error) {
	path, err := reviewPath(reviewID, "")
	if err != nil {
		return nil, err
	}
	var item ReviewItem
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &item); err != nil {
		return nil, err
	}
	return &item, nil
}

// WaitForReview blocks until a reviewer resolves the review or timeout passes
// (DefaultReviewWait when timeout <= 0), long-polling GET /v1/queue/{id}/wait.
// It returns the item either way: check Pending() and Approved().
//
// An approval only says a reviewer agreed to the call they saw. Before running
// the action, redeem it with RedeemReview, or use WaitAndRedeem.
//
// Each long-poll runs without the client's Timeout (bounded by ctx and
// timeout instead), so a short ClientConfig.Timeout does not cut it off.
func (c *Client) WaitForReview(ctx context.Context, reviewID string, timeout time.Duration) (*ReviewItem, error) {
	path, err := reviewPath(reviewID, "/wait")
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = DefaultReviewWait
	}
	deadline := time.Now().Add(timeout)

	// A copy of the caller's client without its overall Timeout: same
	// transport, cookies and redirect policy.
	hc := *c.httpClient
	hc.Timeout = 0

	var last *ReviewItem
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if last != nil {
				return last, nil
			}
			return c.GetReview(ctx, reviewID)
		}
		poll := remaining
		if poll > reviewPollCap {
			poll = reviewPollCap
		}
		// At least 1 ms: the engine reads 0 as "use the default".
		ms := poll.Milliseconds()
		if ms < 1 {
			ms = 1
		}

		pctx, cancel := context.WithTimeout(ctx, poll+10*time.Second)
		var item ReviewItem
		// 408 is the engine's "still pending at the end of this poll", with
		// the item: an answer, not an error.
		_, err := c.doJSONStatus(pctx, &hc, http.MethodGet, path+"?timeout_ms="+strconv.FormatInt(ms, 10), nil, &item, http.StatusRequestTimeout)
		cancel()
		if err != nil {
			return nil, err
		}
		if !item.Pending() {
			return &item, nil
		}
		last = &item
	}
}

// RedeemReview checks an approval against the request about to run, via
// POST /v1/queue/{id}/redeem. Pass the AuthorizeRequest given to Authorize:
// the engine compares its actor, action, resource, args, acting_for and scope
// with the ones approved and refuses a request that differs. Confidence is
// not compared. An approval redeems once.
//
// A refusal is a RedeemResult with Allowed false, not an error.
func (c *Client) RedeemReview(ctx context.Context, reviewID string, req AuthorizeRequest) (*RedeemResult, error) {
	path, err := reviewPath(reviewID, "/redeem")
	if err != nil {
		return nil, err
	}
	body, err := authorizeBody(req)
	if err != nil {
		return nil, err
	}
	var out RedeemResult
	// The engine answers a refusal with 403 and the reason in the body.
	if _, err := c.doJSONStatus(ctx, c.httpClient, http.MethodPost, path, body, &out, http.StatusForbidden); err != nil {
		return nil, err
	}
	return &out, nil
}

// WaitAndRedeem waits for a reviewer's decision (see WaitForReview), then on
// approval redeems it against req (see RedeemReview). This is the call to make
// after a human_review decision. Allowed is false, with a reason, when the
// review is still pending at the timeout, was denied or expired, or req no
// longer matches what was approved.
func (c *Client) WaitAndRedeem(ctx context.Context, reviewID string, req AuthorizeRequest, timeout time.Duration) (*RedeemResult, error) {
	if timeout <= 0 {
		timeout = DefaultReviewWait
	}
	item, err := c.WaitForReview(ctx, reviewID, timeout)
	if err != nil {
		return nil, err
	}
	if item.Pending() {
		return &RedeemResult{Allowed: false, Reason: fmt.Sprintf("still pending after %s", timeout), ReviewID: reviewID}, nil
	}
	if !item.Approved() {
		return &RedeemResult{Allowed: false, Reason: "review was " + item.Status, ReviewID: reviewID}, nil
	}
	return c.RedeemReview(ctx, reviewID, req)
}

// ─── Reviewer side ────────────────────────────────────────────────────────────
//
// These calls are for the program a reviewer uses, not for the agent under
// review. The engine refuses them for an agent's API key: listing reviews and
// managing grants needs a client whose APIKey is a reviewer or admin key, and
// approving or denying needs a reviewer key (one of the engine's
// LELU_REVIEWER_KEYS secrets). Never give an agent a reviewer key.

// PendingReviews is a page of the review queue.
type PendingReviews struct {
	Items []ReviewItem `json:"items"`
	Count int          `json:"count"`
	// Total counts every pending item; Items is the newest page of them.
	Total int `json:"total"`
}

// ApprovalScope says what an approval covers, in ApproveOptions.Scope.
type ApprovalScope string

const (
	// ApproveOnce approves this call only. The default.
	ApproveOnce ApprovalScope = "once"
	// ApproveSameCall also creates a standing grant for calls with the same payload.
	ApproveSameCall ApprovalScope = "same_call"
	// ApproveAction also creates a standing grant for the same actor and
	// action, with any arguments.
	ApproveAction ApprovalScope = "action"
)

// ResolveOptions says who resolves a review, for DenyReview and ApproveReview.
type ResolveOptions struct {
	// ReviewerKey is sent as X-Lelu-Reviewer-Key. Leave it empty when the
	// client's APIKey is a reviewer key.
	ReviewerKey string
	// ResolvedBy names the human. The engine ignores it when it knows the
	// reviewer from their key.
	ResolvedBy string
	Note       string
}

// ApproveOptions is passed to ApproveReview.
type ApproveOptions struct {
	ResolveOptions
	// Scope other than ApproveOnce also creates a standing grant, and needs TTL.
	Scope ApprovalScope
	// TTL is how long the standing grant lasts, in whole seconds.
	TTL time.Duration
}

// ApproveResult is the engine's answer to an approval.
type ApproveResult struct {
	Success               bool   `json:"success"`
	ResolvedBy            string `json:"resolved_by,omitempty"`
	ReviewerAuthenticated bool   `json:"reviewer_authenticated,omitempty"`
	// Status is ReviewPending while an item that needs several reviewers
	// still waits for more, and empty once the item is approved.
	Status            string `json:"status,omitempty"`
	Approvals         int    `json:"approvals,omitempty"`
	ApprovalsRequired int    `json:"approvals_required,omitempty"`
	// Grant is the standing grant an ApproveSameCall or ApproveAction
	// approval created.
	Grant *StandingGrant `json:"grant,omitempty"`
	// GrantError is set when the approval succeeded but its grant could not
	// be stored.
	GrantError string `json:"grant_error,omitempty"`
	// MCPToolError is set when the approval succeeded but the MCP tool
	// definition under review could not be accepted.
	MCPToolError string `json:"mcp_tool_error,omitempty"`
}

// StandingGrant lets matching calls that would go to human review run without
// a new one, until it expires or is revoked. It never overrides a deny.
type StandingGrant struct {
	ID            string        `json:"id"`
	TenantID      string        `json:"tenant_id,omitempty"`
	Actor         string        `json:"actor"`
	ActorVerified bool          `json:"actor_verified"`
	Action        string        `json:"action"`
	Scope         ApprovalScope `json:"scope"`
	Fingerprint   string        `json:"fingerprint,omitempty"`
	ReviewID      string        `json:"review_id"`
	GrantedBy     string        `json:"granted_by"`
	CreatedAt     time.Time     `json:"created_at"`
	ExpiresAt     time.Time     `json:"expires_at"`
	RevokedAt     *time.Time    `json:"revoked_at,omitempty"`
	RevokedBy     string        `json:"revoked_by,omitempty"`
}

// ListPendingReviews returns the newest reviews waiting for a decision, via
// GET /v1/queue/pending.
func (c *Client) ListPendingReviews(ctx context.Context) (*PendingReviews, error) {
	var out PendingReviews
	if err := c.doJSON(ctx, http.MethodGet, "/v1/queue/pending", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ApproveReview approves a review, via POST /v1/queue/{id}/approve. The
// waiting agent can then redeem it.
func (c *Client) ApproveReview(ctx context.Context, reviewID string, opts ApproveOptions) (*ApproveResult, error) {
	body := map[string]any{"resolved_by": opts.ResolvedBy, "note": opts.Note}
	if opts.Scope != "" {
		body["scope"] = opts.Scope
	}
	if opts.TTL != 0 {
		body["ttl_seconds"] = int64(opts.TTL / time.Second)
	}
	var out ApproveResult
	if err := c.resolveReview(ctx, reviewID, "/approve", opts.ReviewerKey, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DenyReview denies a review, via POST /v1/queue/{id}/deny.
func (c *Client) DenyReview(ctx context.Context, reviewID string, opts ResolveOptions) error {
	body := map[string]any{"resolved_by": opts.ResolvedBy, "note": opts.Note}
	return c.resolveReview(ctx, reviewID, "/deny", opts.ReviewerKey, body, nil)
}

func (c *Client) resolveReview(ctx context.Context, reviewID, suffix, reviewerKey string, body, out any) error {
	path, err := reviewPath(reviewID, suffix)
	if err != nil {
		return err
	}
	var headers map[string]string
	if reviewerKey != "" {
		headers = map[string]string{"X-Lelu-Reviewer-Key": reviewerKey}
	}
	_, err = c.doJSONHeaders(ctx, c.httpClient, http.MethodPost, path, headers, body, out)
	return err
}

// ListGrants returns standing grants, via GET /v1/grants. With activeOnly,
// expired and revoked ones are left out.
func (c *Client) ListGrants(ctx context.Context, activeOnly bool) ([]StandingGrant, error) {
	path := "/v1/grants"
	if activeOnly {
		path += "?active=true"
	}
	var out struct {
		Grants []StandingGrant `json:"grants"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Grants, nil
}

// RevokeGrant revokes a standing grant now, via DELETE /v1/grants/{id}.
func (c *Client) RevokeGrant(ctx context.Context, grantID string) (*StandingGrant, error) {
	if strings.TrimSpace(grantID) == "" {
		return nil, errors.New("grant ID is required")
	}
	var out struct {
		Grant StandingGrant `json:"grant"`
	}
	if err := c.doJSON(ctx, http.MethodDelete, "/v1/grants/"+url.PathEscape(grantID), nil, &out); err != nil {
		return nil, err
	}
	return &out.Grant, nil
}

// ─── Execution report ─────────────────────────────────────────────────────────

// Execution outcomes, for ExecutionReport.Status.
const (
	ExecutionSucceeded = "succeeded"
	ExecutionFailed    = "failed"
)

// ExecutionReport says what happened when the agent ran a call it redeemed.
type ExecutionReport struct {
	// Status is ExecutionSucceeded or ExecutionFailed.
	Status string `json:"status"`
	// OutputHash is a hash of the result to put on record, never the result.
	OutputHash string `json:"output_hash,omitempty"`
	Error      string `json:"error,omitempty"`
	// ReportedAt is set by the engine.
	ReportedAt *time.Time `json:"reported_at,omitempty"`
}

// ReportExecution records what happened when the agent ran a call it redeemed,
// via POST /v1/queue/{id}/executed. Call it once, with the agent's own key,
// after a successful RedeemReview or WaitAndRedeem and after the action ran.
func (c *Client) ReportExecution(ctx context.Context, reviewID string, report ExecutionReport) (*ExecutionReport, error) {
	path, err := reviewPath(reviewID, "/executed")
	if err != nil {
		return nil, err
	}
	report.ReportedAt = nil
	var out struct {
		Execution ExecutionReport `json:"execution"`
	}
	if err := c.doJSON(ctx, http.MethodPost, path, report, &out); err != nil {
		return nil, err
	}
	return &out.Execution, nil
}
