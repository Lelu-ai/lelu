package siem

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Formats accepted by LELU_SIEM_FORMAT.
const (
	FormatOCSF      = "ocsf"
	FormatSplunkHEC = "splunk_hec"
	FormatElastic   = "elastic"
)

// FromEnv builds the exporters the environment asks for. getenv is
// os.Getenv in production. It returns no exporters when neither
// LELU_SIEM_URL nor LELU_OTLP_LOGS_ENDPOINT is set.
//
//	LELU_SIEM_URL            endpoint for the SIEM exporter (enables it)
//	LELU_SIEM_FORMAT         ocsf (default) | splunk_hec | elastic
//	LELU_SIEM_TOKEN          sent as "Splunk <t>" (splunk_hec), "ApiKey <t>"
//	                         (elastic) or "Bearer <t>" (ocsf)
//	LELU_SIEM_HEADERS        extra headers, "k1=v1,k2=v2" (values URL-decoded)
//	LELU_SIEM_SPLUNK_SOURCETYPE, LELU_SIEM_SPLUNK_INDEX, LELU_SIEM_ELASTIC_INDEX
//	LELU_OTLP_LOGS_ENDPOINT  OTLP/HTTP logs endpoint (enables the OTLP exporter);
//	                         "/v1/logs" is appended when the URL has no path
//	OTEL_EXPORTER_OTLP_LOGS_HEADERS, OTEL_EXPORTER_OTLP_HEADERS
//	                         OTLP headers, same "k=v,k2=v2" form
//	LELU_SIEM_BATCH_SIZE, LELU_SIEM_FLUSH_INTERVAL, LELU_SIEM_QUEUE_DEPTH,
//	LELU_SIEM_MAX_RETRIES, LELU_SIEM_TIMEOUT      tuning, shared by both
//	LELU_SIEM_ALLOW_HTTP=true          allow http:// to a non-loopback host
//	LELU_SIEM_INSECURE_SKIP_VERIFY=true  disable TLS verification (testing only)
func FromEnv(getenv func(string) string, version string) ([]*Exporter, error) {
	product := Product{Name: "Lelu", Vendor: "Lelu", Version: version}
	tune, err := tuningFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	allowHTTP := isTrue(getenv("LELU_SIEM_ALLOW_HTTP"))
	client := &http.Client{Timeout: tune.Timeout}
	if isTrue(getenv("LELU_SIEM_INSECURE_SKIP_VERIFY")) {
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // explicit operator opt-in, documented as testing only
	}

	var out []*Exporter

	if raw := strings.TrimSpace(getenv("LELU_SIEM_URL")); raw != "" {
		if err := checkURL("LELU_SIEM_URL", raw, allowHTTP); err != nil {
			return nil, err
		}
		headers, err := parseHeaders(getenv("LELU_SIEM_HEADERS"))
		if err != nil {
			return nil, fmt.Errorf("LELU_SIEM_HEADERS: %w", err)
		}
		format := strings.ToLower(strings.TrimSpace(getenv("LELU_SIEM_FORMAT")))
		if format == "" {
			format = FormatOCSF
		}
		token := strings.TrimSpace(getenv("LELU_SIEM_TOKEN"))
		cfg := tune
		cfg.Name = format
		cfg.URL = raw
		cfg.Client = client
		switch format {
		case FormatOCSF:
			cfg.Encoder = OCSFEncoder{Product: product}
			if token != "" {
				headers["Authorization"] = "Bearer " + token
			}
		case FormatSplunkHEC:
			cfg.Encoder = SplunkHECEncoder{
				Product:    product,
				Sourcetype: strings.TrimSpace(getenv("LELU_SIEM_SPLUNK_SOURCETYPE")),
				Index:      strings.TrimSpace(getenv("LELU_SIEM_SPLUNK_INDEX")),
			}
			if token != "" {
				headers["Authorization"] = "Splunk " + token
			}
		case FormatElastic:
			cfg.Encoder = ElasticBulkEncoder{Product: product, Index: strings.TrimSpace(getenv("LELU_SIEM_ELASTIC_INDEX"))}
			cfg.CheckResponse = elasticBulkCheck
			if token != "" {
				headers["Authorization"] = "ApiKey " + token
			}
		default:
			return nil, fmt.Errorf("LELU_SIEM_FORMAT: unknown format %q (want ocsf, splunk_hec or elastic)", format)
		}
		cfg.Headers = headers
		out = append(out, NewExporter(cfg))
	}

	if raw := strings.TrimSpace(getenv("LELU_OTLP_LOGS_ENDPOINT")); raw != "" {
		if err := checkURL("LELU_OTLP_LOGS_ENDPOINT", raw, allowHTTP); err != nil {
			closeAll(out)
			return nil, err
		}
		hdr := getenv("OTEL_EXPORTER_OTLP_LOGS_HEADERS")
		if strings.TrimSpace(hdr) == "" {
			hdr = getenv("OTEL_EXPORTER_OTLP_HEADERS")
		}
		headers, err := parseHeaders(hdr)
		if err != nil {
			closeAll(out)
			return nil, fmt.Errorf("OTLP headers: %w", err)
		}
		cfg := tune
		cfg.Name = "otlp"
		cfg.URL = otlpLogsURL(raw)
		cfg.Client = client
		cfg.Headers = headers
		cfg.Encoder = OTLPLogsEncoder{Product: product}
		out = append(out, NewExporter(cfg))
	}
	return out, nil
}

func closeAll(es []*Exporter) {
	for _, e := range es {
		e.Close(time.Second)
	}
}

func tuningFromEnv(getenv func(string) string) (Config, error) {
	var c Config
	var err error
	if c.BatchSize, err = intEnv(getenv, "LELU_SIEM_BATCH_SIZE", 100); err != nil {
		return c, err
	}
	if c.QueueDepth, err = intEnv(getenv, "LELU_SIEM_QUEUE_DEPTH", 10000); err != nil {
		return c, err
	}
	if c.MaxRetries, err = intEnv(getenv, "LELU_SIEM_MAX_RETRIES", 5); err != nil {
		return c, err
	}
	if c.FlushEvery, err = durEnv(getenv, "LELU_SIEM_FLUSH_INTERVAL", 2*time.Second); err != nil {
		return c, err
	}
	if c.Timeout, err = durEnv(getenv, "LELU_SIEM_TIMEOUT", 10*time.Second); err != nil {
		return c, err
	}
	return c, nil
}

func intEnv(getenv func(string) string, key string, def int) (int, error) {
	v := strings.TrimSpace(getenv(key))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || (n == 0 && key != "LELU_SIEM_MAX_RETRIES") {
		return 0, fmt.Errorf("%s: want a positive integer, got %q", key, v)
	}
	return n, nil
}

func durEnv(getenv func(string) string, key string, def time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(getenv(key))
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s: want a positive duration such as 2s, got %q", key, v)
	}
	return d, nil
}

func isTrue(v string) bool { return strings.EqualFold(strings.TrimSpace(v), "true") }

// checkURL requires https, except to a loopback host or with
// LELU_SIEM_ALLOW_HTTP, so a token is not sent in clear text by accident.
// The error never repeats the URL's userinfo or query.
func checkURL(key, raw string, allowHTTP bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s: not a valid absolute URL", key)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if allowHTTP || host == "localhost" {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		return fmt.Errorf("%s: http:// to %s would send audit events (and any token) unencrypted; use https, or set LELU_SIEM_ALLOW_HTTP=true", key, host)
	default:
		return fmt.Errorf("%s: scheme must be https or http", key)
	}
}

// otlpLogsURL appends the OTLP logs path when the endpoint has none, like
// OTEL_EXPORTER_OTLP_ENDPOINT; a URL with a path is used as given, like
// OTEL_EXPORTER_OTLP_LOGS_ENDPOINT.
func otlpLogsURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/logs"
	}
	return u.String()
}

// parseHeaders reads the OTEL_EXPORTER_OTLP_HEADERS form: comma-separated
// key=value pairs with URL-encoded values.
func parseHeaders(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			// Say which entry by position only: the value may be a secret.
			return nil, fmt.Errorf("an entry is not key=value")
		}
		dv, err := url.QueryUnescape(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("header %q has a badly encoded value", k)
		}
		out[k] = dv
	}
	return out, nil
}
