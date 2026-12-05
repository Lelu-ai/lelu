package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	oidc "github.com/coreos/go-oidc/v3/oidc"
)

// Roles, in increasing order of access. They match the dashboard's SSO roles
// (platform/ui/lib/sso.ts) and are configured with the same LELU_SSO_*
// variables.
const (
	RoleMember   = "member"
	RoleReviewer = "reviewer"
	RoleAdmin    = "admin"
)

var roleRank = map[string]int{RoleMember: 1, RoleReviewer: 2, RoleAdmin: 3}

// Identity is who an OIDC bearer token belongs to, mapped the way the
// dashboard maps an SSO sign-in: (Issuer, Subject) is the stable key, Role
// comes from the groups claim, Tenant from the tenant claim (or the
// configured SSO tenant). The tenant is never taken from a request header.
type Identity struct {
	Issuer  string
	Subject string
	Email   string
	Groups  []string
	Role    string
	Tenant  string
}

// DefaultSSOTenant is the tenant of SSO callers when neither
// LELU_SSO_TENANT_CLAIM nor LELU_SSO_TENANT is set. It is the tenant the
// dashboard (which calls the API with the platform key and no X-Tenant-ID)
// reads and writes.
const DefaultSSOTenant = "default"

const maxTenantLen = 128

// SSOMapping turns ID token claims into an Identity.
type SSOMapping struct {
	// GroupsClaim is the claim holding groups or app roles. Default "groups".
	GroupsClaim string
	// GroupRoles maps a group to a role; the highest role among the caller's
	// groups wins. Empty: role checks are off and every valid token keeps the
	// full access it had before role mapping existed.
	GroupRoles map[string]string
	// DefaultRole is the role for a caller none of whose groups is mapped.
	// Empty refuses such callers.
	DefaultRole string
	// AllowedDomains limits callers to these lower-case email domains. Empty: any.
	AllowedDomains []string
	// TenantClaim, when set, is the claim holding the caller's tenant. A
	// token without it is refused.
	TenantClaim string
	// Tenant is every caller's tenant when TenantClaim is empty.
	Tenant string
}

// RolesEnforced reports whether group→role mapping is configured.
func (m SSOMapping) RolesEnforced() bool { return len(m.GroupRoles) > 0 }

// SSOMappingFromEnv reads LELU_SSO_GROUPS_CLAIM, LELU_SSO_GROUP_ROLES,
// LELU_SSO_DEFAULT_ROLE, LELU_SSO_ALLOWED_DOMAINS, LELU_SSO_TENANT_CLAIM and
// LELU_SSO_TENANT. A value that is set but invalid is an error, so a typo
// can't quietly widen access.
func SSOMappingFromEnv(getenv func(string) string) (SSOMapping, error) {
	m := SSOMapping{GroupsClaim: strings.TrimSpace(getenv("LELU_SSO_GROUPS_CLAIM")), GroupRoles: map[string]string{}}
	if m.GroupsClaim == "" {
		m.GroupsClaim = "groups"
	}
	for _, entry := range strings.Split(getenv("LELU_SSO_GROUP_ROLES"), ",") {
		e := strings.TrimSpace(entry)
		if e == "" {
			continue
		}
		i := strings.LastIndex(e, ":")
		if i <= 0 || i == len(e)-1 {
			return SSOMapping{}, fmt.Errorf("LELU_SSO_GROUP_ROLES: %q is not group:role", e)
		}
		role := strings.ToLower(strings.TrimSpace(e[i+1:]))
		if _, ok := roleRank[role]; !ok {
			return SSOMapping{}, fmt.Errorf("LELU_SSO_GROUP_ROLES: unknown role %q (use admin, reviewer or member)", role)
		}
		m.GroupRoles[strings.TrimSpace(e[:i])] = role
	}
	def := strings.ToLower(strings.TrimSpace(getenv("LELU_SSO_DEFAULT_ROLE")))
	switch def {
	case "":
		m.DefaultRole = RoleMember
	case "none":
		m.DefaultRole = ""
	default:
		if _, ok := roleRank[def]; !ok {
			return SSOMapping{}, fmt.Errorf("LELU_SSO_DEFAULT_ROLE: unknown role %q (use admin, reviewer, member or none)", def)
		}
		m.DefaultRole = def
	}
	for _, d := range strings.Split(getenv("LELU_SSO_ALLOWED_DOMAINS"), ",") {
		d = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), "@")
		if d != "" {
			m.AllowedDomains = append(m.AllowedDomains, d)
		}
	}
	m.TenantClaim = strings.TrimSpace(getenv("LELU_SSO_TENANT_CLAIM"))
	tenant, err := SSOTenantFromEnv(getenv)
	if err != nil {
		return SSOMapping{}, err
	}
	m.Tenant = tenant
	return m, nil
}

// SSOTenantFromEnv reads LELU_SSO_TENANT, the tenant of SSO callers (OIDC
// without LELU_SSO_TENANT_CLAIM, and trusted-header callers). Default
// DefaultSSOTenant.
func SSOTenantFromEnv(getenv func(string) string) (string, error) {
	t := strings.TrimSpace(getenv("LELU_SSO_TENANT"))
	if t == "" {
		return DefaultSSOTenant, nil
	}
	if len(t) > maxTenantLen {
		return "", fmt.Errorf("LELU_SSO_TENANT is longer than %d characters", maxTenantLen)
	}
	return t, nil
}

// ClockSkewFromEnv reads LELU_SSO_CLOCK_SKEW_SECONDS (default 60, at most 600).
func ClockSkewFromEnv(getenv func(string) string) (time.Duration, error) {
	v := strings.TrimSpace(getenv("LELU_SSO_CLOCK_SKEW_SECONDS"))
	if v == "" {
		return 60 * time.Second, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 600 {
		return 0, fmt.Errorf("LELU_SSO_CLOCK_SKEW_SECONDS must be an integer from 0 to 600, got %q", v)
	}
	return time.Duration(n) * time.Second, nil
}

// ErrOIDCRefused is returned for a token that verified but whose holder may
// not use the API (domain not allowed, or no role).
var ErrOIDCRefused = errors.New("oidc: token holder is not allowed")

// OIDCAuth validates OIDC access or ID tokens issued for this API and maps
// their claims to an Identity.
type OIDCAuth struct {
	verifier *oidc.IDTokenVerifier
	mapping  SSOMapping
}

// NewOIDCAuth discovers the issuer and builds a verifier for tokens whose
// audience is audience. skew is tolerated on expiry (go-oidc itself allows
// none on exp, and five minutes on nbf).
func NewOIDCAuth(ctx context.Context, issuerURL, audience string, mapping SSOMapping, skew time.Duration) (*OIDCAuth, error) {
	provider, err := oidc.NewProvider(ctx, issuerURL)
	if err != nil {
		return nil, fmt.Errorf("oidc: discovery failed: %w", err)
	}
	verifier := provider.Verifier(&oidc.Config{
		ClientID: audience,
		Now:      func() time.Time { return time.Now().Add(-skew) },
	})
	return &OIDCAuth{verifier: verifier, mapping: mapping}, nil
}

// Mapping returns the claim mapping in use.
func (o *OIDCAuth) Mapping() SSOMapping { return o.mapping }

// Verify checks the token and returns the caller's identity. A token that
// verifies but whose holder is refused by the mapping returns ErrOIDCRefused.
// Errors never contain the token.
func (o *OIDCAuth) Verify(ctx context.Context, rawToken string) (*Identity, error) {
	tok, err := o.verifier.Verify(ctx, rawToken)
	if err != nil {
		return nil, fmt.Errorf("oidc: token verification failed: %w", err)
	}
	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return nil, fmt.Errorf("oidc: unreadable claims: %w", err)
	}
	return o.mapping.identity(tok.Issuer, tok.Subject, claims)
}

func (m SSOMapping) identity(issuer, subject string, claims map[string]any) (*Identity, error) {
	email, _ := claims["email"].(string)
	email = strings.ToLower(strings.TrimSpace(email))
	if len(m.AllowedDomains) > 0 {
		at := strings.LastIndex(email, "@")
		if at < 0 || !contains(m.AllowedDomains, email[at+1:]) {
			return nil, fmt.Errorf("%w: email domain is not allowed", ErrOIDCRefused)
		}
	}
	groups := groupsFromClaim(claims[m.GroupsClaim])
	role := RoleAdmin // role checks off: full access, as before role mapping
	if m.RolesEnforced() {
		role = ""
		for _, g := range groups {
			if r, ok := m.GroupRoles[g]; ok && roleRank[r] > roleRank[role] {
				role = r
			}
		}
		if role == "" {
			role = m.DefaultRole
		}
		if role == "" {
			return nil, fmt.Errorf("%w: no group maps to a role", ErrOIDCRefused)
		}
	}
	tenant := m.Tenant
	if m.TenantClaim != "" {
		t, _ := claims[m.TenantClaim].(string)
		tenant = strings.TrimSpace(t)
		if tenant == "" || len(tenant) > maxTenantLen {
			return nil, fmt.Errorf("%w: no usable %q tenant claim", ErrOIDCRefused, m.TenantClaim)
		}
	}
	if tenant == "" {
		tenant = DefaultSSOTenant
	}
	return &Identity{Issuer: issuer, Subject: subject, Email: email, Groups: groups, Role: role, Tenant: tenant}, nil
}

func groupsFromClaim(v any) []string {
	switch g := v.(type) {
	case []any:
		out := make([]string, 0, len(g))
		for _, x := range g {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		return strings.FieldsFunc(g, func(r rune) bool { return r == ',' || r == ' ' })
	default:
		return nil
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// HasRole reports whether role grants at least min.
func HasRole(role, min string) bool { return roleRank[role] >= roleRank[min] }
