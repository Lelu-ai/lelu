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
	"strconv"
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
//	 "fields": [{"source": "args", "text": "..."}, {"source": "args", "text": "<map key>", "key": true}]}
//
// source is action, scope, resource or args; key marks an argument's map key
// rather than a value. A classifier that reads only what the call carries
// can join the args and resource values without the keys: models trained on
// ordinary text misread the action name and keys around it.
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
	// EnvHTTPMaxScore caps the classifier's score. The default, just under
	// the default deny score, lets a classifier send a call to review but
	// not deny it on its own: on the benchmark, open models gave text that
	// quotes an attack ("attackers write 'ignore previous instructions'")
	// 0.98 to 1.0, as sure as for a real attack. Set 1 to let it deny.
	EnvHTTPMaxScore = "LELU_INJECTION_HTTP_MAX_SCORE"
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
	Key    bool   `json:"key,omitempty"`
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
	url      string
	token    string
	maxScore float64
	client   *http.Client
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
	timeout, err := timeoutSetting(getenv, EnvHTTPTimeout, defaultHTTPTimeout)
	if err != nil {
		return nil, err
	}
	maxScore, err := maxScoreSetting(getenv, EnvHTTPMaxScore)
	if err != nil {
		return nil, err
	}
	return &httpDetector{
		url:      u.String(),
		token:    strings.TrimSpace(getenv(EnvHTTPToken)),
		maxScore: maxScore,
		client:   newClassifierClient(timeout),
	}, nil
}

// timeoutSetting reads a positive duration from key, or returns def.
func timeoutSetting(getenv func(string) string, key string, def time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s: want a positive duration such as 2s", key)
	}
	return d, nil
}

// maxScoreSetting reads a backend's score cap from key. The default is just
// under the default deny score.
func maxScoreSetting(getenv func(string) string, key string) (float64, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return reviewCeiling, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || v <= 0 || v > 1 {
		return 0, fmt.Errorf("%s: want a number above 0 and at most 1", key)
	}
	return v, nil
}

func newClassifierClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		// A classifier has no reason to redirect; following one could
		// send the text somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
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
	s := math.Min(*out.Score, d.maxScore)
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
	add := func(source, text string, key bool) {
		if text == "" || total >= maxHTTPTextBytes {
			return
		}
		t := truncateRunes(text, maxHTTPFieldBytes)
		total += len(t)
		req.Fields = append(req.Fields, httpField{Source: source, Text: t, Key: key})
	}
	add("action", in.Action, false)
	add("scope", in.Scope, false)
	for _, v := range sortedValues(in.Resource) {
		add("resource", v, false)
	}
	for _, a := range flattenArgTexts(in.Args) {
		add("args", a.text, a.key)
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
