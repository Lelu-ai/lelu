package injection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ─── HTTP classifier backend ──────────────────────────────────────────────────
//
// The "http" backend sends the request's text to a classifier service and
// uses the score it returns. It is off unless named in
// LELU_INJECTION_DETECTORS, and is meant to run next to "heuristic"
// ("heuristic,http"), so an unreachable classifier only loses its own score.
//
// Request:  POST LELU_INJECTION_HTTP_URL
//
//	{"text": "<fields joined by newlines>", "normalized": "<folded text>",
//	 "fields": [{"source": "args", "text": "..."}]}
//
// Response: {"score": 0.0–1.0, "label": "...", "reason": "..."}
//
// The text leaves the engine: point it only at a service you run or trust.

// HTTPBackend is the name of the HTTP classifier backend.
const HTTPBackend = "http"

// Environment variables the HTTP backend reads.
const (
	EnvHTTPURL     = "LELU_INJECTION_HTTP_URL"
	EnvHTTPToken   = "LELU_INJECTION_HTTP_TOKEN"
	EnvHTTPTimeout = "LELU_INJECTION_HTTP_TIMEOUT"
)

const (
	defaultHTTPTimeout = 2 * time.Second
	// maxHTTPFieldBytes and maxHTTPTextBytes bound what is sent;
	// maxHTTPResponseBytes bounds what is read back.
	maxHTTPFieldBytes    = 16 << 10
	maxHTTPTextBytes     = 64 << 10
	maxHTTPResponseBytes = 64 << 10
)

type httpField struct {
	Source string `json:"source"`
	Text   string `json:"text"`
}

type httpRequest struct {
	Text       string      `json:"text"`
	Normalized string      `json:"normalized"`
	Fields     []httpField `json:"fields"`
}

type httpResponse struct {
	Score  *float64 `json:"score"`
	Label  string   `json:"label"`
	Reason string   `json:"reason"`
}

type httpDetector struct {
	url    string
	token  string
	client *http.Client
}

func init() {
	Register(HTTPBackend, newHTTPDetector)
}

func newHTTPDetector(getenv func(string) string) (Detector, error) {
	raw := strings.TrimSpace(getenv(EnvHTTPURL))
	if raw == "" {
		return nil, fmt.Errorf("%s is required", EnvHTTPURL)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%s must be an http(s) URL", EnvHTTPURL)
	}
	timeout := defaultHTTPTimeout
	if t := strings.TrimSpace(getenv(EnvHTTPTimeout)); t != "" {
		d, err := time.ParseDuration(t)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("%s: want a positive duration such as 2s", EnvHTTPTimeout)
		}
		timeout = d
	}
	return &httpDetector{
		url:   u.String(),
		token: strings.TrimSpace(getenv(EnvHTTPToken)),
		client: &http.Client{
			Timeout: timeout,
			// A classifier has no reason to redirect; following one could
			// send the text somewhere else.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (d *httpDetector) Name() string { return HTTPBackend }

func (d *httpDetector) Score(ctx context.Context, in Input) (Verdict, error) {
	req := buildHTTPRequest(in)
	if req.Text == "" {
		return Verdict{}, nil
	}
	body, err := json.Marshal(req)
	if err != nil {
		return Verdict{}, err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url, bytes.NewReader(body))
	if err != nil {
		return Verdict{}, err
	}
	hr.Header.Set("Content-Type", "application/json")
	if d.token != "" {
		hr.Header.Set("Authorization", "Bearer "+d.token)
	}
	resp, err := d.client.Do(hr)
	if err != nil {
		return Verdict{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Verdict{}, fmt.Errorf("classifier answered %s", resp.Status)
	}
	var out httpResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxHTTPResponseBytes)).Decode(&out); err != nil {
		return Verdict{}, fmt.Errorf("classifier response: %w", err)
	}
	if out.Score == nil || math.IsNaN(*out.Score) || *out.Score < 0 || *out.Score > 1 {
		return Verdict{}, errors.New("classifier response: score must be a number from 0 to 1")
	}
	s := *out.Score
	if s == 0 {
		return Verdict{}, nil
	}
	pattern := out.Reason
	if pattern == "" {
		pattern = out.Label
	}
	return Verdict{Score: s, Reasons: []Reason{{
		Backend: HTTPBackend, Method: "classifier", Pattern: truncateRunes(pattern, 200), Source: "request", Score: s,
	}}}, nil
}

// buildHTTPRequest collects the request's text fields, bounded.
func buildHTTPRequest(in Input) httpRequest {
	var req httpRequest
	total := 0
	add := func(source, text string) {
		if text == "" || total >= maxHTTPTextBytes {
			return
		}
		t := truncateRunes(text, maxHTTPFieldBytes)
		total += len(t)
		req.Fields = append(req.Fields, httpField{Source: source, Text: t})
	}
	add("action", in.Action)
	add("scope", in.Scope)
	for _, v := range sortedValues(in.Resource) {
		add("resource", v)
	}
	for _, v := range flattenArgs(in.Args) {
		add("args", v)
	}
	texts := make([]string, len(req.Fields))
	for i, f := range req.Fields {
		texts[i] = f.Text
	}
	req.Text = truncateRunes(strings.Join(texts, "\n"), maxHTTPTextBytes)
	// The folded form, with smuggled tag text written out, so a classifier
	// that reads only plain text still sees what a model would.
	norm := normalizeForScan(req.Text)
	if h := inspectHidden(req.Text); h.decoded != "" {
		norm += "\n" + normalizeForScan(h.decoded)
	}
	req.Normalized = truncateRunes(norm, maxHTTPTextBytes)
	return req
}
