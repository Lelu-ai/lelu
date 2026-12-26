package llmproxy

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

const defaultMaxBodyBytes int64 = 10 << 20 // 10 MiB

// Config configures the Lelu LLM reverse proxy.
type Config struct {
	// UpstreamURL is the base URL of the LLM provider (e.g.
	// "https://api.openai.com" or an AWS Bedrock runtime endpoint).
	UpstreamURL string
	// Provider hints which response parser to use: "openai", "bedrock", or
	// "auto" (empty defaults to "auto").
	Provider string
	// Secret is the shared HMAC-SHA256 key (LELU_LLM_PROXY_SECRET) used to
	// sign ObservedReceipts. Must never be exposed to agents.
	Secret []byte
	// ReceiptTTL is how long minted receipts remain valid. Defaults to
	// DefaultReceiptTTL (5 minutes).
	ReceiptTTL time.Duration
	// MaxBodyBytes caps the upstream response bytes buffered for logprob
	// extraction. Defaults to 10 MiB.
	MaxBodyBytes int64
	// Transport optionally overrides the upstream HTTP RoundTripper.
	Transport http.RoundTripper
	// Now optionally overrides the clock (for deterministic tests).
	Now func() time.Time
}

// Handler is an http.Handler that reverse-proxies LLM requests to an upstream
// provider, computes observed confidence from the real upstream response, and
// attaches a signed ObservedReceipt in the X-Lelu-Observed-Confidence header.
type Handler struct {
	proxy        *httputil.ReverseProxy
	provider     string
	secret       []byte
	ttl          time.Duration
	maxBodyBytes int64
	now          func() time.Time
}

// NewHandler constructs a validated LLM proxy Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if strings.TrimSpace(cfg.UpstreamURL) == "" {
		return nil, errors.New("llmproxy: UpstreamURL is required")
	}
	target, err := url.Parse(cfg.UpstreamURL)
	if err != nil || target.Scheme == "" || target.Host == "" {
		return nil, fmt.Errorf("llmproxy: invalid UpstreamURL %q", cfg.UpstreamURL)
	}
	if len(cfg.Secret) == 0 {
		return nil, errors.New("llmproxy: Secret is required")
	}
	ttl := cfg.ReceiptTTL
	if ttl <= 0 {
		ttl = DefaultReceiptTTL
	}
	maxBytes := cfg.MaxBodyBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBodyBytes
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	h := &Handler{
		provider:     strings.ToLower(strings.TrimSpace(cfg.Provider)),
		secret:       append([]byte(nil), cfg.Secret...),
		ttl:          ttl,
		maxBodyBytes: maxBytes,
		now:          nowFn,
	}

	rp := httputil.NewSingleHostReverseProxy(target)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.Host = target.Host
	}
	if cfg.Transport != nil {
		rp.Transport = cfg.Transport
	}
	rp.ModifyResponse = h.modifyResponse
	h.proxy = rp
	return h, nil
}

// ServeHTTP proxies the request to the configured LLM provider.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.proxy.ServeHTTP(w, r)
}

func (h *Handler) modifyResponse(resp *http.Response) error {
	// Always strip any upstream-supplied header so an untrusted upstream or
	// intermediary cannot spoof an observed confidence receipt.
	resp.Header.Del(HeaderObservedConfidence)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.Contains(ct, "application/json") && ct != "" {
		// Streaming (text/event-stream) or non-JSON responses are passed through
		// without minting a receipt.
		return nil
	}

	origBody := resp.Body
	rawBody, err := io.ReadAll(io.LimitReader(origBody, h.maxBodyBytes+1))
	if err != nil {
		_ = origBody.Close()
		return err
	}
	if int64(len(rawBody)) > h.maxBodyBytes {
		// Body exceeded inspection cap; stream the remaining bytes unmodified
		// without truncating or minting a receipt.
		resp.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.MultiReader(bytes.NewReader(rawBody), origBody),
			Closer: origBody,
		}
		return nil
	}
	_ = origBody.Close()
	// Restore the exact original upstream bytes for the caller.
	resp.Body = io.NopCloser(bytes.NewReader(rawBody))

	inspectBody := rawBody
	if strings.EqualFold(strings.TrimSpace(resp.Header.Get("Content-Encoding")), "gzip") {
		gz, gerr := gzip.NewReader(bytes.NewReader(rawBody))
		if gerr != nil {
			return nil
		}
		decompressed, derr := io.ReadAll(io.LimitReader(gz, h.maxBodyBytes))
		_ = gz.Close()
		if derr != nil {
			return nil
		}
		inspectBody = decompressed
	}

	reqPath := ""
	if resp.Request != nil && resp.Request.URL != nil {
		reqPath = resp.Request.URL.Path
	}

	sig, ok, err := ExtractFromResponse(h.provider, reqPath, resp.Header, inspectBody)
	if err != nil || !ok {
		return nil
	}

	now := h.now()
	receipt, err := SignReceipt(ObservedReceipt{
		Confidence: sig.Confidence,
		Provider:   sig.Provider,
		Model:      sig.Model,
		ResponseID: sig.ResponseID,
		TokenCount: sig.TokenCount,
		IssuedAt:   now.Unix(),
		ExpiresAt:  now.Add(h.ttl).Unix(),
	}, h.secret)
	if err != nil {
		return nil
	}

	encoded, err := EncodeReceipt(receipt)
	if err != nil {
		return nil
	}
	resp.Header.Set(HeaderObservedConfidence, encoded)
	return nil
}
