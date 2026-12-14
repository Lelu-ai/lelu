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

// StandingGrant is a pre-authorized approval grant returned by ListGrants or ApproveReview.
type StandingGrant struct {
	ID        string     `json:"id"`
	TenantID  string     `json:"tenant_id,omitempty"`
	Actor     string     `json:"actor"`
	Action    string     `json:"action"`
	Scope     string     `json:"scope"`
	GrantedBy string     `json:"granted_by,omitempty"`
	Note      string     `json:"note,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// ApproveOptions configures ApproveReview / DenyReview.
type ApproveOptions struct {
	ResolvedBy  string
	Note        string
	ReviewerKey string
	Scope       string
	TTLSeconds  int
}

// ApproveResult is returned by ApproveReview and DenyReview.
type ApproveResult struct {
	Success               bool           `json:"success"`
	ResolvedBy            string         `json:"resolved_by,omitempty"`
	ReviewerAuthenticated bool           `json:"reviewer_authenticated,omitempty"`
	Grant                 *StandingGrant `json:"grant,omitempty"`
}

// ExecutionReport records the outcome of executing an approved/authorized action.
type ExecutionReport struct {
	ReviewID string                 `json:"review_id,omitempty"`
	TraceID  string                 `json:"trace_id,omitempty"`
	Actor    string                 `json:"actor,omitempty"`
	Action   string                 `json:"action,omitempty"`
	Success  bool                   `json:"success"`
	Error    string                 `json:"error,omitempty"`
	Metadata map[string]interface{} `json:"metadata,omitempty"`
}

// ListPendingReviews returns pending human-review items via GET /v1/queue/pending.
// When the engine configures LELU_REVIEWER_KEYS, pass a reviewer secret as reviewerKey.
func (c *Client) ListPendingReviews(ctx context.Context, reviewerKey string) ([]ReviewItem, error) {
	var out struct {
		Items []ReviewItem `json:"items"`
	}
	var hdrs map[string]string
	if strings.TrimSpace(reviewerKey) != "" {
		hdrs = map[string]string{"X-Lelu-Reviewer-Key": reviewerKey}
	}
	if _, err := c.doJSONHeaders(ctx, c.httpClient, http.MethodGet, "/v1/queue/pending", hdrs, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// ApproveReview approves a pending review via POST /v1/queue/{id}/approve.
func (c *Client) ApproveReview(ctx context.Context, reviewID string, opts ApproveOptions) (*ApproveResult, error) {
	return c.resolveReview(ctx, reviewID, "/approve", opts)
}

// DenyReview denies a pending review via POST /v1/queue/{id}/deny.
func (c *Client) DenyReview(ctx context.Context, reviewID string, opts ApproveOptions) (*ApproveResult, error) {
	return c.resolveReview(ctx, reviewID, "/deny", opts)
}

func (c *Client) resolveReview(ctx context.Context, reviewID, suffix string, opts ApproveOptions) (*ApproveResult, error) {
	path, err := reviewPath(reviewID, suffix)
	if err != nil {
		return nil, err
	}
	body := map[string]interface{}{
		"resolved_by": opts.ResolvedBy,
		"note":        opts.Note,
	}
	if opts.Scope != "" {
		body["scope"] = opts.Scope
	}
	if opts.TTLSeconds > 0 {
		body["ttl_seconds"] = opts.TTLSeconds
	}
	var hdrs map[string]string
	if strings.TrimSpace(opts.ReviewerKey) != "" {
		hdrs = map[string]string{"X-Lelu-Reviewer-Key": opts.ReviewerKey}
	}
	var out ApproveResult
	if _, err := c.doJSONHeaders(ctx, c.httpClient, http.MethodPost, path, hdrs, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReportExecution reports whether an executed action succeeded via POST /v1/executions.
func (c *Client) ReportExecution(ctx context.Context, report ExecutionReport) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/executions", report, nil)
}

// ListGrants lists standing grants via GET /v1/grants.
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

// RevokeGrant revokes a standing grant via DELETE /v1/grants/{id}.
func (c *Client) RevokeGrant(ctx context.Context, grantID string) error {
	if strings.TrimSpace(grantID) == "" {
		return errors.New("grant ID is required")
	}
	return c.doJSON(ctx, http.MethodDelete, "/v1/grants/"+url.PathEscape(grantID), nil, nil)
}
