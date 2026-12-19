// Package engine is a small HTTP client for the Lelu engine endpoints the
// ExtMCP processor uses: the same ones the lelu-mcp proxy calls.
package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// AgentTokenHeader carries a signed workload token. When the engine verifies
// it, the actor comes from the token instead of the request body.
const AgentTokenHeader = "X-Lelu-Agent-Token"

// ToolDefinition is a tool definition as the engine pins it
// (mcptools.ToolDefinition).
type ToolDefinition struct {
	Server       string         `json:"server"`
	Name         string         `json:"name"`
	Title        string         `json:"title,omitempty"`
	Description  string         `json:"description,omitempty"`
	InputSchema  map[string]any `json:"inputSchema,omitempty"`
	OutputSchema map[string]any `json:"outputSchema,omitempty"`
	Annotations  map[string]any `json:"annotations,omitempty"`
}

// AuthorizeRequest is the body of POST /v1/agent/authorize, and, unchanged,
// of POST /v1/queue/{id}/redeem: the engine binds an approval to it.
type AuthorizeRequest struct {
	Actor      string          `json:"actor"`
	Action     string          `json:"action"`
	Args       map[string]any  `json:"args"`
	Confidence *float64        `json:"confidence,omitempty"`
	SessionID  string          `json:"session_id,omitempty"`
	MCPTool    *ToolDefinition `json:"mcp_tool,omitempty"`
}

// Redirect is a compute decision's safer alternative.
type Redirect struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
}

// Decision holds the fields of the authorize response the processor acts on.
type Decision struct {
	Allowed             bool      `json:"allowed"`
	Reason              string    `json:"reason"`
	TraceID             string    `json:"trace_id"`
	RequiresHumanReview bool      `json:"requires_human_review"`
	ReviewID            string    `json:"review_id"`
	Redirect            *Redirect `json:"redirect"`
	// Older engines send compute with allowed=true and safe_tool/safe_args.
	Compute  bool   `json:"compute"`
	SafeTool string `json:"safe_tool"`
}

// SafeAlternative reports whether d is a compute decision and, if so, the
// tool it points to ("" when it names none).
func (d *Decision) SafeAlternative() (string, bool) {
	if d.Redirect != nil {
		return strings.TrimSpace(d.Redirect.Tool), true
	}
	if d.Compute {
		return strings.TrimSpace(d.SafeTool), true
	}
	return "", false
}

// ReviewState is where a human review stands.
type ReviewState struct {
	// Status is pending, approved, denied or expired.
	Status         string `json:"status"`
	ResolutionNote string `json:"resolution_note"`
}

// RedeemResult is the answer to redeeming an approval against a call.
type RedeemResult struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

// ScanResult holds the fields of POST /v1/scan/output the processor acts on.
type ScanResult struct {
	Detected bool   `json:"detected"`
	Pattern  string `json:"pattern"`
	Method   string `json:"method"`
}

// ToolCheck is the engine's verdict on a tool definition.
type ToolCheck struct {
	// Status is first_sight_pinned, pinned, drift_pending_review,
	// typosquat_pending_review or poisoned.
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// Error is an engine response that was not a usable answer.
type Error struct {
	Method string
	Path   string
	Status int
	// Message is the engine's "error" field, or a description of the body.
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s %s returned HTTP %d: %s", e.Method, e.Path, e.Status, e.Message)
}

// Client calls one Lelu engine.
type Client struct {
	base    string
	apiKey  string
	timeout time.Duration
	http    *http.Client
}

// New returns a client for the engine at baseURL. timeout bounds each request,
// except a review wait, which gets its wait time on top.
func New(baseURL, apiKey string, timeout time.Duration) *Client {
	return &Client{
		base:    strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		timeout: timeout,
		http:    &http.Client{},
	}
}

type response struct {
	status int
	body   []byte
	json   bool
}

func (c *Client) do(ctx context.Context, method, path string, in any, agentToken string, timeout time.Duration) (*response, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	if agentToken != "" {
		req.Header.Set(AgentTokenHeader, agentToken)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(b)
	isJSON := len(trimmed) == 0 || json.Valid(trimmed)
	if len(trimmed) == 0 {
		b = []byte("{}")
	}
	return &response{status: res.StatusCode, body: b, json: isJSON}, nil
}

// expect decodes r into out when its status is one of ok, and returns an
// *Error otherwise.
func expect(method, path string, r *response, out any, ok ...int) error {
	p := path
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	if !r.json {
		return &Error{Method: method, Path: p, Status: r.status, Message: "the body is not JSON; this server may not serve this endpoint"}
	}
	for _, s := range ok {
		if r.status == s {
			return json.Unmarshal(r.body, out)
		}
	}
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(r.body, &e)
	if e.Error == "" {
		e.Error = http.StatusText(r.status)
	}
	return &Error{Method: method, Path: p, Status: r.status, Message: e.Error}
}

// Authorize asks the engine whether a tool call may run.
func (c *Client) Authorize(ctx context.Context, req AuthorizeRequest, agentToken string) (*Decision, error) {
	const path = "/v1/agent/authorize"
	r, err := c.do(ctx, http.MethodPost, path, req, agentToken, c.timeout)
	if err != nil {
		return nil, err
	}
	var d Decision
	if err := expect(http.MethodPost, path, r, &d, http.StatusOK); err != nil {
		return nil, err
	}
	return &d, nil
}

// WaitReview long-polls a review for up to wait. It returns the review's
// state when it is resolved or when the wait ends (then Status is pending).
func (c *Client) WaitReview(ctx context.Context, reviewID string, wait time.Duration) (*ReviewState, error) {
	ms := wait.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	path := fmt.Sprintf("/v1/queue/%s/wait?timeout_ms=%d", url.PathEscape(reviewID), ms)
	r, err := c.do(ctx, http.MethodGet, path, nil, "", wait+c.timeout)
	if err != nil {
		return nil, err
	}
	var s ReviewState
	// 200 = resolved, 408 = still pending when the wait ended.
	if err := expect(http.MethodGet, path, r, &s, http.StatusOK, http.StatusRequestTimeout); err != nil {
		return nil, err
	}
	if s.Status == "" {
		s.Status = "pending"
	}
	return &s, nil
}

// Redeem spends an approval on the exact call it was given for.
func (c *Client) Redeem(ctx context.Context, reviewID string, req AuthorizeRequest, agentToken string) (*RedeemResult, error) {
	path := "/v1/queue/" + url.PathEscape(reviewID) + "/redeem"
	r, err := c.do(ctx, http.MethodPost, path, req, agentToken, c.timeout)
	if err != nil {
		return nil, err
	}
	var res RedeemResult
	if err := expect(http.MethodPost, path, r, &res, http.StatusOK, http.StatusForbidden); err != nil {
		return nil, err
	}
	return &res, nil
}

// ScanOutput scans text an MCP server sent back for prompt injection.
func (c *Client) ScanOutput(ctx context.Context, output, actor, action string) (*ScanResult, error) {
	const path = "/v1/scan/output"
	in := map[string]string{"output": output, "actor": actor, "action": action}
	r, err := c.do(ctx, http.MethodPost, path, in, "", c.timeout)
	if err != nil {
		return nil, err
	}
	var s ScanResult
	if err := expect(http.MethodPost, path, r, &s, http.StatusOK); err != nil {
		return nil, err
	}
	return &s, nil
}

// CheckTool injection-scans and pin-checks a tool definition without
// authorizing a call.
func (c *Client) CheckTool(ctx context.Context, actor string, def ToolDefinition) (*ToolCheck, error) {
	const path = "/v1/mcp/tools/check"
	in := map[string]any{"actor": actor, "tool": def}
	r, err := c.do(ctx, http.MethodPost, path, in, "", c.timeout)
	if err != nil {
		return nil, err
	}
	var t ToolCheck
	if err := expect(http.MethodPost, path, r, &t, http.StatusOK); err != nil {
		return nil, err
	}
	return &t, nil
}

// ReportTaint tells the engine a session saw a prompt injection, so its
// session rules apply to the session's later calls.
func (c *Client) ReportTaint(ctx context.Context, sessionID, reason, source string) error {
	path := "/v1/sessions/" + url.PathEscape(sessionID) + "/taint"
	in := map[string]string{"reason": reason, "source": source}
	r, err := c.do(ctx, http.MethodPost, path, in, "", c.timeout)
	if err != nil {
		return err
	}
	var out map[string]any
	return expect(http.MethodPost, path, r, &out, http.StatusOK)
}
