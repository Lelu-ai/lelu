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
