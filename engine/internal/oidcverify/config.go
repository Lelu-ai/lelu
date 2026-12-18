// Package oidcverify verifies JSON Web Tokens issued by external OpenID
// Connect issuers: workload identity providers (GitHub Actions, Kubernetes
// projected service account tokens, SPIFFE JWT-SVIDs, cloud workload
// identity) for agents (#230), and identity providers for the users an agent
// acts for (#231).
//
// Each trusted issuer is configured explicitly. A token is accepted only when
// its iss names a configured issuer, its signature verifies against that
// issuer's JWKS with an allowed asymmetric algorithm, its aud names one of
// the issuer's audiences, it has not expired (and is not used before nbf or
// iat), and its claims satisfy the issuer's require: rules. The issuer's
// mapping rules then turn the claims into the identity Lelu uses: an actor
// name for an agent, a user ID for a user, and a tenant.
package oidcverify

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Environment variables read by FromEnv.
const (
	// EnvIssuersFile names a YAML (or JSON) file holding a Config.
	EnvIssuersFile = "LELU_OIDC_ISSUERS_FILE"
	// EnvIssuers holds a Config inline, for deployments that configure the
	// engine only through the environment (Helm, Compose).
	EnvIssuers = "LELU_OIDC_ISSUERS"
)

// Use says what a verified token may stand for.
type Use string

const (
	// UseAgent: the token proves which agent is calling (X-Lelu-Agent-Token).
	UseAgent Use = "agent"
	// UseUser: the token proves which user the agent acts for
	// (X-Lelu-User-Token).
	UseUser Use = "user"
)

// Defaults and limits.
const (
	defaultClockSkew       = 30 * time.Second
	maxClockSkew           = 5 * time.Minute
	defaultRefreshInterval = time.Hour
	minRefreshInterval     = time.Minute
	// DefaultMinKeyRefetch is how long an unknown kid has to wait before it
	// can cause another JWKS fetch, so a stream of tokens with made-up kids
	// cannot turn the engine into a request amplifier against the issuer.
	DefaultMinKeyRefetch = 30 * time.Second
	// MaxTokenBytes caps the size of a token the verifier will parse.
	MaxTokenBytes = 16 << 10
)

// allowedAlgorithms are the JWS algorithms an issuer may list. Only
// asymmetric algorithms: HMAC would make the issuer's public key a shared
// secret (the classic RS256→HS256 confusion), and "none" is no signature.
var allowedAlgorithms = map[string]bool{
	"RS256": true, "RS384": true, "RS512": true,
	"PS256": true, "PS384": true, "PS512": true,
	"ES256": true, "ES384": true, "ES512": true,
	"EdDSA": true,
}

// defaultAlgorithms is used when an issuer lists none.
var defaultAlgorithms = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA"}

// Config is the trusted-issuer document.
//
//	issuers:
//	  - name: github-actions
//	    issuer: https://token.actions.githubusercontent.com
//	    audiences: ["https://lelu.example.com"]
//	    use: [agent]
//	    require:
//	      repository_owner: acme
//	    actor: "github:{repository}:{workflow}"
type Config struct {
	Issuers []IssuerConfig `yaml:"issuers" json:"issuers"`
}

// IssuerConfig is one trusted issuer.
type IssuerConfig struct {
	// Name labels the issuer in errors, logs and policy (agent.issuer_name).
	// Defaults to Issuer.
	Name string `yaml:"name" json:"name"`
	// Issuer must equal the token's iss claim exactly.
	Issuer string `yaml:"issuer" json:"issuer"`
	// JWKSURI fetches the keys from this URL instead of from the issuer's
	// OpenID discovery document ({issuer}/.well-known/openid-configuration).
	JWKSURI string `yaml:"jwks_uri" json:"jwks_uri"`
	// JWKSFile reads the keys from a file (re-read every RefreshInterval),
	// for issuers whose keys are not served over HTTP to the engine.
	JWKSFile string `yaml:"jwks_file" json:"jwks_file"`
	// CAFile adds a PEM CA bundle for fetching discovery and JWKS, such as
	// the Kubernetes API server's CA.
	CAFile string `yaml:"ca_file" json:"ca_file"`
	// BearerTokenFile sends the file's content as a bearer token when
	// fetching discovery and JWKS (the Kubernetes API server requires one).
	BearerTokenFile string `yaml:"bearer_token_file" json:"bearer_token_file"`
	// Audiences: the token's aud must contain at least one. Required.
	Audiences []string `yaml:"audiences" json:"audiences"`
	// Algorithms the issuer signs with. Asymmetric only; defaults to all of
	// RS*, PS*, ES* and EdDSA.
	Algorithms []string `yaml:"algorithms" json:"algorithms"`
	// Use lists what this issuer's tokens may prove: agent, user, or both.
	// Defaults to [agent].
	Use []string `yaml:"use" json:"use"`
	// Require maps a claim to the values it must take: a string or a list,
	// each of which may use * as a wildcard. A list claim (groups, say)
	// matches when any element does. A missing claim fails.
	Require map[string]StringList `yaml:"require" json:"require"`
	// Actor builds the actor name of a verified agent from its claims, with
	// {claim} or {claim.nested} placeholders. Defaults to "{sub}".
	Actor string `yaml:"actor" json:"actor"`
	// User builds the user ID of a verified user. Defaults to "{sub}".
	User string `yaml:"user" json:"user"`
	// PolicyScope, when set, is the agent_scopes name a verified agent is
	// evaluated under (a fixed name or a template). Empty: the actor name.
	PolicyScope string `yaml:"policy_scope" json:"policy_scope"`
	// Tenant is the tenant a verified identity belongs to (a fixed name or
	// a template). It must equal the request's tenant. Defaults to
	// "default", the tenant of self-hosted callers that send none.
	Tenant string `yaml:"tenant" json:"tenant"`
	// ClockSkew is the leeway for exp, nbf and iat. Default 30s, at most 5m.
	ClockSkew time.Duration `yaml:"clock_skew" json:"clock_skew"`
	// RefreshInterval is how long fetched keys are used before they are
	// fetched again. Default 1h, at least 1m. An unknown kid fetches sooner.
	RefreshInterval time.Duration `yaml:"refresh_interval" json:"refresh_interval"`
}

// StringList decodes from a YAML string or a list of strings.
type StringList []string

// UnmarshalYAML accepts a scalar or a sequence.
func (s *StringList) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		*s = StringList{n.Value}
		return nil
	case yaml.SequenceNode:
		var out []string
		if err := n.Decode(&out); err != nil {
			return err
		}
		*s = out
		return nil
	default:
		return fmt.Errorf("must be a string or a list of strings")
	}
}

// FromEnv loads the trusted issuers from LELU_OIDC_ISSUERS_FILE and
// LELU_OIDC_ISSUERS. Both may be set; their issuers are combined. It returns
// a nil Config, and no error, when neither is set.
func FromEnv(getenv func(string) string) (*Config, error) {
	var cfg Config
	found := false
	if path := strings.TrimSpace(getenv(EnvIssuersFile)); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", EnvIssuersFile, err)
		}
		c, err := Parse(data)
		if err != nil {
			return nil, fmt.Errorf("%s (%s): %w", EnvIssuersFile, path, err)
		}
		cfg.Issuers = append(cfg.Issuers, c.Issuers...)
		found = true
	}
	if inline := strings.TrimSpace(getenv(EnvIssuers)); inline != "" {
		c, err := Parse([]byte(inline))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", EnvIssuers, err)
		}
		cfg.Issuers = append(cfg.Issuers, c.Issuers...)
		found = true
	}
	if !found {
		return nil, nil
	}
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Parse decodes and validates a Config from YAML or JSON. Unknown fields
// are rejected, so a misspelt `audience:` fails instead of being ignored.
func Parse(data []byte) (*Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// normalize applies defaults and validates. It is idempotent.
func (c *Config) normalize() error {
	if len(c.Issuers) == 0 {
		return errors.New("no issuers configured")
	}
	seen := map[string]bool{}
	names := map[string]bool{}
	for i := range c.Issuers {
		ic := &c.Issuers[i]
		label := ic.Name
		if label == "" {
			label = ic.Issuer
		}
		if err := ic.normalize(); err != nil {
			return fmt.Errorf("issuers[%d] (%s): %w", i, label, err)
		}
		if seen[ic.Issuer] {
			return fmt.Errorf("issuers[%d]: issuer %q is listed twice", i, ic.Issuer)
		}
		seen[ic.Issuer] = true
		if names[ic.Name] {
			return fmt.Errorf("issuers[%d]: name %q is used twice", i, ic.Name)
		}
		names[ic.Name] = true
	}
	return nil
}

func (ic *IssuerConfig) normalize() error {
	ic.Issuer = strings.TrimSpace(ic.Issuer)
	if ic.Issuer == "" {
		return errors.New("issuer is required")
	}
	if ic.Name == "" {
		ic.Name = ic.Issuer
	}
	if ic.JWKSURI != "" && ic.JWKSFile != "" {
		return errors.New("set jwks_uri or jwks_file, not both")
	}
	switch {
	case ic.JWKSFile != "":
	case ic.JWKSURI != "":
		if err := checkFetchURL(ic.JWKSURI); err != nil {
			return fmt.Errorf("jwks_uri: %w", err)
		}
	default:
		// Keys come from the discovery document under the issuer URL.
		if err := checkFetchURL(ic.Issuer); err != nil {
			return fmt.Errorf("issuer (used for discovery because neither jwks_uri nor jwks_file is set): %w", err)
		}
	}

	var auds []string
	for _, a := range ic.Audiences {
		if a = strings.TrimSpace(a); a != "" {
			auds = append(auds, a)
		}
	}
	if len(auds) == 0 {
		return errors.New("audiences is required: a token minted for another service must not be accepted here")
	}
	ic.Audiences = auds

	if len(ic.Algorithms) == 0 {
		ic.Algorithms = append([]string(nil), defaultAlgorithms...)
	}
	for _, a := range ic.Algorithms {
		if !allowedAlgorithms[a] {
			return fmt.Errorf("algorithm %q is not allowed: use RS256/384/512, PS256/384/512, ES256/384/512 or EdDSA (HMAC and none are refused)", a)
		}
	}

	if len(ic.Use) == 0 {
		ic.Use = []string{string(UseAgent)}
	}
	for _, u := range ic.Use {
		if u != string(UseAgent) && u != string(UseUser) {
			return fmt.Errorf("use %q: must be agent or user", u)
		}
	}

	if ic.Actor == "" {
		ic.Actor = "{sub}"
	}
	if ic.User == "" {
		ic.User = "{sub}"
	}
	if ic.Tenant == "" {
		ic.Tenant = "default"
	}
	for field, tpl := range map[string]string{"actor": ic.Actor, "user": ic.User, "tenant": ic.Tenant, "policy_scope": ic.PolicyScope} {
		if _, err := parseTemplate(tpl); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
	}
	for claim, vals := range ic.Require {
		if strings.TrimSpace(claim) == "" {
			return errors.New("require: empty claim name")
		}
		if len(vals) == 0 {
			return fmt.Errorf("require.%s: list at least one value", claim)
		}
	}

	if ic.ClockSkew == 0 {
		ic.ClockSkew = defaultClockSkew
	}
	if ic.ClockSkew < 0 || ic.ClockSkew > maxClockSkew {
		return fmt.Errorf("clock_skew %s: must be between 0 and %s", ic.ClockSkew, maxClockSkew)
	}
	if ic.RefreshInterval == 0 {
		ic.RefreshInterval = defaultRefreshInterval
	}
	if ic.RefreshInterval < minRefreshInterval {
		return fmt.Errorf("refresh_interval %s: must be at least %s", ic.RefreshInterval, minRefreshInterval)
	}
	return nil
}

// allows reports whether the issuer's tokens may be used for u.
func (ic *IssuerConfig) allows(u Use) bool {
	for _, v := range ic.Use {
		if v == string(u) {
			return true
		}
	}
	return false
}

// checkFetchURL accepts https URLs, and plain http only on a loopback host
// (a local issuer during development). Keys fetched over plain http from
// anywhere else could be swapped in transit.
func checkFetchURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Host == "" {
		return fmt.Errorf("%q is not an absolute URL", raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopback(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("%q: keys must be fetched over https (plain http is accepted only for localhost)", raw)
	default:
		return fmt.Errorf("%q: unsupported scheme %q", raw, u.Scheme)
	}
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
