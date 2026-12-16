package audit

import "strings"

// Values of Event.Origin.
const (
	OriginEngine = "engine"
	OriginCaller = "caller"
)

// reservedActionPrefixes are the namespaces of the engine's own review, grant
// and policy records.
var reservedActionPrefixes = []string{"review:", "grant:", "policy:"}

// IsReservedAction reports whether action is in a namespace only the engine
// may write. The server refuses requests that name one. Case and surrounding
// space are ignored so a lookalike is refused too.
func IsReservedAction(action string) bool {
	a := strings.ToLower(strings.TrimSpace(action))
	for _, p := range reservedActionPrefixes {
		if strings.HasPrefix(a, p) {
			return true
		}
	}
	return false
}

// Actions the engine records for security-relevant events that are not
// authorization decisions (issue #117). They use the same "noun:verb" shape
// as the existing engine events ("policy:update", "review:executed") and are
// carried entirely in the existing Event fields, so the receipt format is
// unchanged and older logs verify exactly as before.
//
// None of these events may carry secret material: no API keys, bearer
// tokens, minted tokens or vault credentials. A credential is identified by a
// short SHA-256 prefix (the same fingerprint Principal.CredentialID uses),
// never by its value or a literal prefix of it.
const (
	// ActionAuthFailed: a request presented no valid credential (HTTP 401).
	// Coalesced per source address; see the server's securityAuditCoalescer.
	ActionAuthFailed = "auth:failed"
	// ActionRateLimited: a request was refused by the rate limiter (HTTP
	// 429). Coalesced per rate-limit key and route.
	ActionRateLimited = "ratelimit:exceeded"

	// ActionTokenMint and ActionTokenRevoke: capability tokens minted or
	// revoked through /v1/tokens.
	ActionTokenMint   = "token:mint"
	ActionTokenRevoke = "token:revoke"

	// Agent identity registry lifecycle.
	ActionAgentRegister   = "agent:register"
	ActionAgentSuspend    = "agent:suspend"
	ActionAgentRevoke     = "agent:revoke"
	ActionAgentTokenIssue = "agent:token_issue"

	// OAuth token vault access.
	ActionVaultStore  = "vault:store"
	ActionVaultRead   = "vault:read"
	ActionVaultRevoke = "vault:revoke"
	ActionVaultList   = "vault:list"
)

// SecurityActions lists every action above. The server's completeness test
// drives each corresponding handler and fails if any of these is not
// emitted, so an action added here without being wired up fails CI, and so
// does a handler that stops emitting one.
var SecurityActions = []string{
	ActionAuthFailed,
	ActionRateLimited,
	ActionTokenMint,
	ActionTokenRevoke,
	ActionAgentRegister,
	ActionAgentSuspend,
	ActionAgentRevoke,
	ActionAgentTokenIssue,
	ActionVaultStore,
	ActionVaultRead,
	ActionVaultRevoke,
	ActionVaultList,
}

// IsSecurityAction reports whether action is one of SecurityActions: a record
// of authentication, rate limiting, credential or registry activity, not an
// authorization decision. Policy replay and evidence bundles use it to keep
// these out of their decision counts.
func IsSecurityAction(action string) bool {
	for _, a := range SecurityActions {
		if a == action {
			return true
		}
	}
	return false
}
