package server

import (
	"net/http"
	"slices"
)

// RoutePolicy defines the authorization requirements for a single registered
// HTTP route pattern (e.g. "POST /v1/agent/authorize").
//
// Default-deny: any route not present in routePolicies is rejected with HTTP 403.
type RoutePolicy struct {
	Public         bool
	AllowedClasses []CredentialClass
	// AccountScoped opens the route to account-bound lelu_sk_ keys outside
	// strict mode, in addition to the routes ClassAgent may call. Set it only
	// when the handler confines such a caller to its own account
	// (Principal.UserID), whatever the request claims: these keys belong to
	// different customers of one engine. TestAccountKeys_RouteAccess lists
	// every route an account key may reach.
	AccountScoped bool
}

// routePolicies is the single authoritative route-to-class permission table.
// Every route registered by Handler.registerRoutesOn (including mcpauth routes)
// must have an entry here. TestAllRegisteredRoutesClassified enforces this
// invariant against the actual mux registrations.
var routePolicies = map[string]RoutePolicy{
	// ── Public / discovery / OAuth client-authenticated endpoints ────────────
	"GET /healthz":                                {Public: true},
	"GET /.well-known/jwks.json":                  {Public: true},
	"GET /.well-known/openid-configuration":       {Public: true},
	"GET /.well-known/oauth-authorization-server": {Public: true},
	"GET /.well-known/oauth-protected-resource":   {Public: true},
	"POST /oauth/token":                           {Public: true},
	"POST /oauth/revoke":                          {Public: true},
	"POST /oauth/introspect":                      {Public: true},
	// Slack approve/deny buttons: no Lelu credential, authenticated by
	// Slack's request signature in the handler, and 404 unless
	// LELU_SLACK_SIGNING_SECRET is set (slack_interactions.go).
	"POST /integrations/slack/interactions": {Public: true},
	// Teams bot (approve/deny cards): no Lelu credential, authenticated by
	// the Bot Framework JWT in the handler, and 404 unless LELU_TEAMS_APP_ID
	// is set (teams_bot.go).
	"POST /integrations/teams/messages": {Public: true},

	// ── Metrics (admin by default; public only when LELU_METRICS_PUBLIC=true) ─
	"GET /metrics": {AllowedClasses: []CredentialClass{ClassAdmin}},

	// ── Agent runtime authorization, taint, output scanning, MCP tool checks ─
	"POST /v1/authorize":                   {AllowedClasses: []CredentialClass{ClassAgent}},
	"POST /v1/agent/authorize":             {AllowedClasses: []CredentialClass{ClassAgent}},
	"POST /v1/agent/delegate":              {AllowedClasses: []CredentialClass{ClassAgent}},
	"POST /v1/sessions/{session_id}/taint": {AllowedClasses: []CredentialClass{ClassAgent, ClassAdmin}},
	"POST /v1/scan/output":                 {AllowedClasses: []CredentialClass{ClassAgent}},
	"POST /v1/mcp/tools/check":             {AllowedClasses: []CredentialClass{ClassAgent, ClassAdmin}},
	"POST /v1/mcp/tools/visible":           {AllowedClasses: []CredentialClass{ClassAgent, ClassAdmin}},

	// ── Human approval queue & standing grants ───────────────────────────────
	"GET /v1/queue/pending":        {AllowedClasses: []CredentialClass{ClassReviewer, ClassAdmin}, AccountScoped: true},
	"GET /v1/queue/{id}":           {AllowedClasses: []CredentialClass{ClassAgent, ClassReviewer, ClassAdmin}},
	"GET /v1/queue/{id}/wait":      {AllowedClasses: []CredentialClass{ClassAgent, ClassReviewer, ClassAdmin}},
	"POST /v1/queue/{id}/redeem":   {AllowedClasses: []CredentialClass{ClassAgent}},
	"POST /v1/queue/{id}/executed": {AllowedClasses: []CredentialClass{ClassAgent}},
	"POST /v1/queue/{id}/approve":  {AllowedClasses: []CredentialClass{ClassReviewer}, AccountScoped: true},
	"POST /v1/queue/{id}/deny":     {AllowedClasses: []CredentialClass{ClassReviewer}, AccountScoped: true},
	"GET /v1/grants":               {AllowedClasses: []CredentialClass{ClassReviewer, ClassAdmin}, AccountScoped: true},
	"DELETE /v1/grants/{id}":       {AllowedClasses: []CredentialClass{ClassReviewer, ClassAdmin}, AccountScoped: true},

	// ── MCP tool pinning & server trust management (admin only) ──────────────
	"GET /v1/mcp/tools":          {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"POST /v1/mcp/tools/accept":  {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"POST /v1/mcp/servers/trust": {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"GET /v1/mcp/servers":        {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},

	// ── Policy management (admin only) ───────────────────────────────────────
	"GET /v1/policy":           {AllowedClasses: []CredentialClass{ClassAdmin}},
	"PUT /v1/policy":           {AllowedClasses: []CredentialClass{ClassAdmin}},
	"POST /v1/policy/validate": {AllowedClasses: []CredentialClass{ClassAdmin}},

	// ── Token minting & revocation (agent for scoped self-tokens, or admin) ──
	"POST /v1/tokens/mint":        {AllowedClasses: []CredentialClass{ClassAgent, ClassAdmin}},
	"DELETE /v1/tokens/{tokenID}": {AllowedClasses: []CredentialClass{ClassAgent, ClassAdmin}},

	// ── OAuth Token Vault (admin only) ───────────────────────────────────────
	"POST /v1/vault/store":        {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"GET /v1/vault/token":         {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"POST /v1/vault/inject":       {AllowedClasses: []CredentialClass{ClassProxy, ClassAdmin}, AccountScoped: true},
	"DELETE /v1/vault/credential": {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"GET /v1/vault/list":          {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"GET /v1/vault/providers":     {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},

	// ── Durable Agent Identity Registry (admin only) ─────────────────────────
	"POST /v1/agents":                   {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"GET /v1/agents":                    {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"GET /v1/agents/{agentID}":          {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"DELETE /v1/agents/{agentID}":       {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"POST /v1/agents/{agentID}/suspend": {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"POST /v1/agents/{agentID}/token":   {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},

	// ── Simulator, Shadow & Fallback (admin only) ────────────────────────────
	"POST /v1/simulator/replay": {AllowedClasses: []CredentialClass{ClassAdmin}},
	"GET /v1/shadow/summary":    {AllowedClasses: []CredentialClass{ClassAdmin}},
	"GET /v1/fallback/status":   {AllowedClasses: []CredentialClass{ClassAdmin}},

	// ── Behavioral Analytics (admin only) ────────────────────────────────────
	"GET /v1/analytics/reputation/{agentID}":          {AllowedClasses: []CredentialClass{ClassAdmin}},
	"GET /v1/analytics/reputation":                    {AllowedClasses: []CredentialClass{ClassAdmin}},
	"GET /v1/analytics/anomalies/{agentID}":           {AllowedClasses: []CredentialClass{ClassAdmin}},
	"GET /v1/analytics/baseline/{agentID}":            {AllowedClasses: []CredentialClass{ClassAdmin}},
	"POST /v1/analytics/baseline/{agentID}/refresh":   {AllowedClasses: []CredentialClass{ClassAdmin}},
	"GET /v1/analytics/alerts":                        {AllowedClasses: []CredentialClass{ClassAdmin}},
	"POST /v1/analytics/alerts/{alertID}/acknowledge": {AllowedClasses: []CredentialClass{ClassAdmin}},
	"POST /v1/analytics/alerts/{alertID}/resolve":     {AllowedClasses: []CredentialClass{ClassAdmin}},

	// ── NHI Discovery + ISPM (admin only) ────────────────────────────────────
	"GET /v1/nhi":                {AllowedClasses: []CredentialClass{ClassAdmin}},
	"GET /v1/nhi/inventory":      {AllowedClasses: []CredentialClass{ClassAdmin}},
	"POST /v1/nhi/inventory":     {AllowedClasses: []CredentialClass{ClassAdmin}},
	"GET /v1/nhi/inventory/{id}": {AllowedClasses: []CredentialClass{ClassAdmin}},
	"GET /v1/nhi/risks":          {AllowedClasses: []CredentialClass{ClassAdmin}},
	"POST /v1/nhi/scan":          {AllowedClasses: []CredentialClass{ClassAdmin}},
	"GET /v1/nhi/stats":          {AllowedClasses: []CredentialClass{ClassAdmin}},

	// ── MCP OAuth 2.1 client registration & authorization (admin only) ───────
	"POST /oauth/clients":        {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"DELETE /oauth/clients/{id}": {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
	"GET /oauth/authorize":       {AllowedClasses: []CredentialClass{ClassAdmin}, AccountScoped: true},
}

// AuthorizeRoute checks whether principal is permitted to invoke the given
// registered route pattern. Default-deny: unclassified routes and unknown
// credential classes are always rejected.
func AuthorizeRoute(pattern string, p Principal, metricsPublic bool) (bool, string) {
	policy, ok := routePolicies[pattern]
	if !ok {
		return false, "forbidden: route is not classified"
	}
	if policy.Public {
		return true, ""
	}
	if pattern == "GET /metrics" && metricsPublic {
		return true, ""
	}
	class := p.EffectiveClass()
	if !class.Valid() {
		return false, "forbidden: unknown or missing credential class"
	}
	if !slices.Contains(policy.AllowedClasses, class) {
		return false, "forbidden: credential class not permitted for this route"
	}
	return true, ""
}

// routeRegistrar abstracts *http.ServeMux so both production registration and
// route-enumeration tests inspect the exact same registration calls.
type routeRegistrar interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
	Handle(pattern string, handler http.Handler)
}

// policyMux wraps an *http.ServeMux and enforces AuthorizeRoute on every
// registered handler. Outside strict mode only the operator's static API_KEY is
// exempt (see requireRouteAccess).
type policyMux struct {
	handler *Handler
	inner   *http.ServeMux
}

func (m *policyMux) HandleFunc(pattern string, fn func(http.ResponseWriter, *http.Request)) {
	m.Handle(pattern, http.HandlerFunc(fn))
}

func (m *policyMux) Handle(pattern string, next http.Handler) {
	m.inner.Handle(pattern, m.handler.requireRouteAccess(pattern, next))
}

func (h *Handler) requireRouteAccess(pattern string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		policy, ok := routePolicies[pattern]
		if !ok {
			writeError(w, http.StatusForbidden, "forbidden: route is not classified")
			return
		}
		if policy.Public || (pattern == "GET /metrics" && h.metricsPublic) {
			next.ServeHTTP(w, r)
			return
		}
		p, hasPrincipal := principalFromContext(r.Context())
		if !hasPrincipal {
			// authMiddleware attaches a principal or rejects the request, so
			// this is a router mounted without it.
			if !h.strictAuth {
				next.ServeHTTP(w, r)
				return
			}
			writeError(w, http.StatusForbidden, "forbidden: missing authenticated principal")
			return
		}
		// Outside strict mode the single operator key may call every route:
		// it is the agent, reviewer and admin credential at once. An
		// account-bound key is not the operator. It also has no explicit
		// Class, so test for the operator key, never for an empty Class.
		if !h.strictAuth && p.Class == "" {
			if p.IsStaticAdminKey || (p.UserID != "" && policy.AccountScoped) {
				next.ServeHTTP(w, r)
				return
			}
		}
		if allowed, reason := AuthorizeRoute(pattern, p, h.metricsPublic); !allowed {
			writeError(w, http.StatusForbidden, reason)
			return
		}
		next.ServeHTTP(w, r)
	})
}
