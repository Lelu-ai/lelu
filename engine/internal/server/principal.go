package server

import (
	"context"

	"github.com/lelu-ai/lelu/engine/internal/mcpauth"
)

// CredentialClass identifies the role-separated credential class of a Principal.
// Each class is mutually exclusive; unknown or empty classes fail closed when
// strict role authorization is active.
type CredentialClass string

const (
	ClassAgent    CredentialClass = "agent"
	ClassReviewer CredentialClass = "reviewer"
	ClassProxy    CredentialClass = "proxy"
	ClassAdmin    CredentialClass = "admin"
)

// Valid reports whether c is one of the known credential classes.
func (c CredentialClass) Valid() bool {
	switch c {
	case ClassAgent, ClassReviewer, ClassProxy, ClassAdmin:
		return true
	default:
		return false
	}
}

// Principal is the identity authMiddleware actually resolved for this
// request, set once a credential has verified — so handlers derive
// tenant/user scope from something the request can't just claim in its own
// body. Before this existed, authMiddleware verified a key was valid and
// then discarded who it belonged to; every handler downstream read
// tenant_id/user_id/actor straight from the body instead, so a valid key
// from any account could act as any tenant. See Nate Howard's review.
type Principal struct {
	// Class is the role-separated credential class (agent, reviewer, admin).
	// Empty only on legacy single-key or platform principals.
	Class CredentialClass
	// CredentialName is the non-secret name of the credential (e.g. "alice"
	// for a reviewer key, "billing-bot" for an agent key, or "admin").
	// Safe to record in audit logs; never holds secret material.
	CredentialName string
	// UserID is the account that owns the verified lelu_sk_ key. Empty when
	// IsStaticAdminKey is true — there's no per-account identity to resolve
	// for the single shared operator key.
	UserID string
	// IsStaticAdminKey is true when the request authenticated via the
	// operator-configured static API_KEY (self-hosted, single-tenant mode)
	// or the LELU_DEV_INSECURE bypass, rather than an account-bound
	// lelu_sk_ key. That credential is intentionally the engine's one admin
	// credential in that mode — see handlePolicyPut.
	IsStaticAdminKey bool
	// CredentialID names the credential that authenticated the request
	// without carrying it: a short SHA-256 prefix of the static API key or
	// of the lelu_sk_ key, or "dev-insecure". Session taint keys on it, so a
	// caller that omits or rotates session_id is still tracked. On the
	// hosted cloud every tenant shares one engine key, so it never stands
	// alone in a key: the tenant is always part of it too.
	CredentialID string
}

// EffectiveClass returns the Principal's CredentialClass, mapping legacy
// principals (IsStaticAdminKey -> ClassAdmin, platform UserID -> ClassAgent)
// when Class is not explicitly set. Returns "" if the principal has an unknown
// class or no valid identity.
func (p Principal) EffectiveClass() CredentialClass {
	if p.Class.Valid() {
		return p.Class
	}
	if p.Class != "" {
		return ""
	}
	if p.IsStaticAdminKey {
		return ClassAdmin
	}
	if p.UserID != "" {
		return ClassAgent
	}
	return ""
}

// AuditActor returns a non-secret actor identifier suitable for audit logs.
func (p Principal) AuditActor() string {
	class := p.EffectiveClass()
	if p.CredentialName != "" {
		if class != "" {
			return string(class) + ":" + p.CredentialName
		}
		return p.CredentialName
	}
	if p.UserID != "" {
		return "user:" + p.UserID
	}
	if p.IsStaticAdminKey {
		return "admin:static"
	}
	return "unknown"
}

// credentialID hashes a credential for Principal.CredentialID. The raw key
// never leaves authMiddleware.
func credentialID(kind, secret string) string {
	return kind + ":" + hashKeyForCache(secret)[:16]
}

type principalContextKey struct{}

func withPrincipal(ctx context.Context, p Principal) context.Context {
	ctx = context.WithValue(ctx, principalContextKey{}, p)
	// The MCP OAuth server registers and revokes clients on behalf of
	// whoever is calling, and cannot import this package to ask. Hand it the
	// two facts it needs: an owner to attribute the client to, and whether
	// this caller is the operator.
	owner := p.UserID
	if owner == "" && p.IsStaticAdminKey {
		owner = "static-admin"
	}
	ctx = mcpauth.WithOwner(ctx, owner)
	return mcpauth.WithAdmin(ctx, p.IsStaticAdminKey)
}

// principalFromContext returns the request's resolved Principal. ok is
// false only when authMiddleware didn't run in front of this request (e.g.
// a handler invoked directly in a test, or a path exempted from auth
// entirely) — callers on an authenticated path can treat ok==false as "not
// authorized," not as "assume static-admin."
func principalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}

// principalMayActAs reports whether p is authorized to access or mutate
// resources scoped to userID — either because p IS that user (an
// account-bound key acting for itself), or because p holds the static
// admin credential (self-hosted, single operator, trusted for everything).
// Pulled out as its own function, independent of any handler, specifically
// so this decision has test coverage that doesn't require standing up a
// real vault/DB — see principal_test.go.
func principalMayActAs(p Principal, userID string) bool {
	return p.IsStaticAdminKey || p.UserID == userID
}

// rateLimitKey returns what a rate limiter should key this request on: the
// verified principal's UserID when one exists, since that's something the
// caller can't change from one request to the next — falling back to the
// caller-declared tenantID only when a request has no verified identity
// (a path auth hasn't been wired to). In single-key mode there is exactly
// one static credential, so all static-admin traffic shares a single fixed
// budget; keying on the caller-declared tenantID lets a caller escape its
// limit just by relabeling which tenant it claims to be (issue #113). See
// Nate Howard's review.
func rateLimitKey(ctx context.Context, tenantID string) string {
	if p, ok := principalFromContext(ctx); ok {
		if p.IsStaticAdminKey {
			return "credential:static-admin"
		}
		if p.UserID != "" {
			return p.UserID
		}
		if p.CredentialID != "" {
			return "credential:" + p.CredentialID
		}
	}
	return tenantID
}
