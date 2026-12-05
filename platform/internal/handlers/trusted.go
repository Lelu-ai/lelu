package handlers

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"strings"
)

// TrustedProxySecretHeader carries the shared secret an authenticating proxy
// sends with every request when SSO_TRUSTED_PROXY_SECRET is set.
const TrustedProxySecretHeader = "X-Lelu-Proxy-Secret"

// minTrustedProxySecretLen is the shortest SSO_TRUSTED_PROXY_SECRET accepted.
const minTrustedProxySecretLen = 16

// TrustedProxy is trusted-header SSO: an authenticating reverse proxy
// (oauth2-proxy, an ingress auth hook) puts the signed-in user's email in
// Header. The header alone proves nothing, since any client can send it, so
// it is honored only on requests that also prove they came from the proxy:
// the shared secret in X-Lelu-Proxy-Secret, a peer address inside one of
// CIDRs, or both when both are configured.
type TrustedProxy struct {
	Header string
	Domain string // optional lower-case email domain restriction
	Tenant string // tenant of every trusted-header caller

	secretHash [sha256.Size]byte
	hasSecret  bool
	cidrs      []*net.IPNet
}

// TrustedProxyFromEnv reads SSO_TRUSTED_HEADER, SSO_TRUSTED_EMAIL_DOMAIN,
// SSO_TRUSTED_PROXY_SECRET, SSO_TRUSTED_PROXY_CIDRS and LELU_SSO_TENANT. It
// returns nil when SSO_TRUSTED_HEADER is unset. Setting the header without a
// secret or CIDR list is an error: the header would otherwise be forgeable by
// anyone who can reach the port.
func TrustedProxyFromEnv(getenv func(string) string) (*TrustedProxy, error) {
	header := strings.TrimSpace(getenv("SSO_TRUSTED_HEADER"))
	if header == "" {
		return nil, nil
	}
	switch http.CanonicalHeaderKey(header) {
	case "Authorization", TrustedProxySecretHeader, "X-Tenant-Id", "Cookie", "Host":
		return nil, fmt.Errorf("SSO_TRUSTED_HEADER cannot be %q", header)
	}
	tp := &TrustedProxy{
		Header: header,
		Domain: strings.TrimPrefix(strings.ToLower(strings.TrimSpace(getenv("SSO_TRUSTED_EMAIL_DOMAIN"))), "@"),
	}
	if secret := strings.TrimSpace(getenv("SSO_TRUSTED_PROXY_SECRET")); secret != "" {
		if len(secret) < minTrustedProxySecretLen {
			return nil, fmt.Errorf("SSO_TRUSTED_PROXY_SECRET must be at least %d characters", minTrustedProxySecretLen)
		}
		tp.secretHash = sha256.Sum256([]byte(secret))
		tp.hasSecret = true
	}
	for _, c := range strings.Split(getenv("SSO_TRUSTED_PROXY_CIDRS"), ",") {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !strings.Contains(c, "/") {
			ip := net.ParseIP(c)
			if ip == nil {
				return nil, fmt.Errorf("SSO_TRUSTED_PROXY_CIDRS: %q is not an IP or CIDR", c)
			}
			if ip.To4() != nil {
				c += "/32"
			} else {
				c += "/128"
			}
		}
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			return nil, fmt.Errorf("SSO_TRUSTED_PROXY_CIDRS: %q is not an IP or CIDR", c)
		}
		tp.cidrs = append(tp.cidrs, n)
	}
	if !tp.hasSecret && len(tp.cidrs) == 0 {
		return nil, fmt.Errorf("SSO_TRUSTED_HEADER is set but neither SSO_TRUSTED_PROXY_SECRET nor SSO_TRUSTED_PROXY_CIDRS is: refusing to trust %s from any client", header)
	}
	tenant, err := SSOTenantFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	tp.Tenant = tenant
	return tp, nil
}

// fromProxy reports whether r carries the proxy's proof: the secret and/or a
// peer address in the trusted CIDRs (every configured check must pass). The
// peer is r.RemoteAddr, never X-Forwarded-For, which the client controls.
func (tp *TrustedProxy) fromProxy(r *http.Request) bool {
	if tp.hasSecret {
		got := sha256.Sum256([]byte(r.Header.Get(TrustedProxySecretHeader)))
		if subtle.ConstantTimeCompare(got[:], tp.secretHash[:]) != 1 {
			return false
		}
	}
	if len(tp.cidrs) > 0 {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return false
		}
		for _, n := range tp.cidrs {
			if n.Contains(ip) {
				return true
			}
		}
		return false
	}
	return true
}

// identity returns the email the proxy vouched for, or "" when the header is
// missing or outside the allowed domain.
func (tp *TrustedProxy) identity(r *http.Request) string {
	id := strings.TrimSpace(r.Header.Get(tp.Header))
	if id == "" {
		return ""
	}
	if tp.Domain != "" && !strings.HasSuffix(strings.ToLower(id), "@"+tp.Domain) {
		return ""
	}
	return id
}
