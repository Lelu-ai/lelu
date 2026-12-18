package oidcverify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Identity is what a verified token proves.
type Identity struct {
	// IssuerName is the configured name of the issuer; Issuer is its iss.
	IssuerName string
	Issuer     string
	// Subject is the token's sub claim (may be empty for issuers that omit
	// it; the mapping templates decide what is required).
	Subject string
	// ID is the mapped identity: the actor name for UseAgent, the user ID
	// for UseUser.
	ID string
	// PolicyScope is the mapped agent_scopes name (UseAgent only), or "".
	PolicyScope string
	// Tenant is the mapped tenant.
	Tenant string
	// Claims are the token's verified claims.
	Claims map[string]any
	// Act is the RFC 8693 delegation chain from the token's act claim,
	// ordered from the first delegate to the current actor.
	Act []Actor
	// ExpiresAt is the token's exp.
	ExpiresAt time.Time
}

// Verifier checks tokens against the configured issuers. It is safe for
// concurrent use.
type Verifier struct {
	issuers map[string]*issuer
	now     func() time.Time
}

type issuer struct {
	cfg  IssuerConfig
	keys *keySource
	tpl  struct{ actor, user, tenant, policyScope template }
}

// Option configures a Verifier.
type Option func(*options)

type options struct {
	client     *http.Client
	now        func() time.Time
	minRefetch time.Duration
}

// WithHTTPClient sets the client used to fetch discovery documents and
// keys, for issuers that set neither ca_file nor bearer_token_file. Tests
// use it to reach a fake issuer.
func WithHTTPClient(c *http.Client) Option { return func(o *options) { o.client = c } }

// WithClock sets the time source for token and cache expiry.
func WithClock(now func() time.Time) Option { return func(o *options) { o.now = now } }

// WithMinKeyRefetch sets how soon an unknown kid may fetch the keys again.
func WithMinKeyRefetch(d time.Duration) Option { return func(o *options) { o.minRefetch = d } }

// New builds a Verifier. It does not fetch anything; keys are fetched on
// first use (or by Warm).
func New(cfg Config, opts ...Option) (*Verifier, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	o := options{now: time.Now, minRefetch: DefaultMinKeyRefetch}
	for _, opt := range opts {
		opt(&o)
	}
	v := &Verifier{issuers: map[string]*issuer{}, now: o.now}
	for _, ic := range cfg.Issuers {
		client, err := httpClientFor(ic, o.client)
		if err != nil {
			return nil, fmt.Errorf("issuer %s: %w", ic.Name, err)
		}
		is := &issuer{cfg: ic}
		is.keys = &keySource{cfg: &is.cfg, client: client, now: o.now, minRefetch: o.minRefetch}
		// Validated in normalize, so these cannot fail.
		is.tpl.actor, _ = parseTemplate(ic.Actor)
		is.tpl.user, _ = parseTemplate(ic.User)
		is.tpl.tenant, _ = parseTemplate(ic.Tenant)
		is.tpl.policyScope, _ = parseTemplate(ic.PolicyScope)
		v.issuers[ic.Issuer] = is
	}
	return v, nil
}

// httpClientFor builds the fetch client for an issuer. Redirects must stay
// on https (or loopback http), like the configured URLs themselves.
func httpClientFor(ic IssuerConfig, base *http.Client) (*http.Client, error) {
	var c http.Client
	if base != nil {
		c = *base
	} else {
		c.Timeout = 10 * time.Second
	}
	if ic.CAFile != "" {
		pem, err := os.ReadFile(ic.CAFile)
		if err != nil {
			return nil, fmt.Errorf("ca_file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("ca_file %s: no PEM certificates", ic.CAFile)
		}
		c.Transport = &http.Transport{
			Proxy:           http.ProxyFromEnvironment,
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		}
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return checkFetchURL(req.URL.String())
	}
	return &c, nil
}

// Issuers lists the configured issuers' names, sorted.
func (v *Verifier) Issuers() []string {
	out := make([]string, 0, len(v.issuers))
	for _, is := range v.issuers {
		out = append(out, is.cfg.Name+" ("+is.cfg.Issuer+")")
	}
	sort.Strings(out)
	return out
}

// Warm fetches every issuer's keys once, so the first request does not pay
// for it and a misconfigured issuer shows up at startup. It returns the
// errors per issuer name; a failure is not fatal, keys are fetched again on
// use.
func (v *Verifier) Warm(ctx context.Context) map[string]error {
	errs := map[string]error{}
	for _, is := range v.issuers {
		if err := is.keys.warm(ctx); err != nil {
			errs[is.cfg.Name] = err
		}
	}
	return errs
}

// peekIssuer reads iss from an unverified token.
func peekIssuer(raw string) (string, error) {
	var claims jwt.MapClaims
	if _, _, err := jwt.NewParser().ParseUnverified(raw, &claims); err != nil {
		return "", err
	}
	iss, _ := claims["iss"].(string)
	return iss, nil
}

// Handles reports whether the token claims to come from a configured
// issuer. It verifies nothing: it tells the caller which verifier to use.
func (v *Verifier) Handles(raw string) bool {
	if v == nil || len(raw) > MaxTokenBytes {
		return false
	}
	iss, err := peekIssuer(raw)
	if err != nil {
		return false
	}
	_, ok := v.issuers[iss]
	return ok
}

// ErrUntrustedIssuer is returned for a token whose iss is not configured.
var ErrUntrustedIssuer = errors.New("token issuer is not a trusted issuer")

// Verify checks raw and maps its claims to an Identity for use.
func (v *Verifier) Verify(ctx context.Context, raw string, use Use) (*Identity, error) {
	if v == nil {
		return nil, ErrUntrustedIssuer
	}
	if len(raw) > MaxTokenBytes {
		return nil, fmt.Errorf("token is larger than %d bytes", MaxTokenBytes)
	}
	iss, err := peekIssuer(raw)
	if err != nil {
		return nil, fmt.Errorf("malformed token: %w", err)
	}
	is, ok := v.issuers[iss]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUntrustedIssuer, iss)
	}
	if !is.cfg.allows(use) {
		return nil, fmt.Errorf("issuer %s is not trusted for %s tokens (its use: %s)", is.cfg.Name, use, strings.Join(is.cfg.Use, ", "))
	}

	var claims jwt.MapClaims
	parser := jwt.NewParser(
		jwt.WithValidMethods(is.cfg.Algorithms),
		jwt.WithIssuer(is.cfg.Issuer),
		jwt.WithAudience(is.cfg.Audiences...),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(is.cfg.ClockSkew),
		jwt.WithTimeFunc(v.now),
	)
	_, err = parser.ParseWithClaims(raw, &claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Header["crit"]; ok {
			return nil, errors.New("tokens with a crit header are not accepted")
		}
		alg := t.Method.Alg()
		kid, _ := t.Header["kid"].(string)
		keys, err := is.keys.lookup(ctx, kid, alg)
		if err != nil {
			return nil, err
		}
		if len(keys) > 1 {
			if kid == "" {
				return nil, fmt.Errorf("token has no kid and issuer %s has %d %s keys", is.cfg.Name, len(keys), alg)
			}
			// Several keys share a kid: try each, as jwt.VerificationKeySet.
			set := jwt.VerificationKeySet{}
			for _, k := range keys {
				set.Keys = append(set.Keys, k.pub)
			}
			return set, nil
		}
		return keys[0].pub, nil
	})
	if err != nil {
		return nil, fmt.Errorf("issuer %s: %w", is.cfg.Name, err)
	}
	m := map[string]any(claims)

	if err := checkRequire(is.cfg.Require, m); err != nil {
		return nil, fmt.Errorf("issuer %s: %w", is.cfg.Name, err)
	}
	id := &Identity{IssuerName: is.cfg.Name, Issuer: is.cfg.Issuer, Claims: m}
	id.Subject, _ = m["sub"].(string)
	if exp, err := claims.GetExpirationTime(); err == nil && exp != nil {
		id.ExpiresAt = exp.Time
	}
	idTpl := is.tpl.actor
	if use == UseUser {
		idTpl = is.tpl.user
	}
	if id.ID, err = idTpl.render(m); err != nil {
		return nil, fmt.Errorf("issuer %s: %s mapping: %w", is.cfg.Name, use, err)
	}
	if id.Tenant, err = is.tpl.tenant.render(m); err != nil {
		return nil, fmt.Errorf("issuer %s: tenant mapping: %w", is.cfg.Name, err)
	}
	if use == UseAgent && len(is.tpl.policyScope) > 0 {
		if id.PolicyScope, err = is.tpl.policyScope.render(m); err != nil {
			return nil, fmt.Errorf("issuer %s: policy_scope mapping: %w", is.cfg.Name, err)
		}
	}
	if id.Act, err = actChain(m); err != nil {
		return nil, fmt.Errorf("issuer %s: %w", is.cfg.Name, err)
	}
	return id, nil
}
