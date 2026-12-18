# Lelu with your identity stack

Lelu decides whether an AI agent's action should run right now (`allow`, `deny`,
`human_review`, or `compute`) based on policy, model confidence, prompt-injection
screening, MCP tool pinning, and session taint. It assumes **identity
authentication** and **upstream credential issuance** happen elsewhere in your
stack.

This page sets out three reference architectures for running Lelu alongside an
enterprise Identity Provider (IdP), workload identity and secret brokers, and
external policy engines (OPA/Rego, AWS Cedar), followed by how pre-deploy CI
supply-chain checks hand off to Lelu at runtime. For the deployment flags these
setups depend on, see [DEPLOYMENT_SECURITY.md](DEPLOYMENT_SECURITY.md) and
[THREAT_MODEL.md](THREAT_MODEL.md).

## Division of responsibilities at a glance

| Concern | Owned by | Not owned by Lelu (and tracking issues) |
|---|---|---|
| Human login, MFA, directory lifecycle, OAuth consent | IdP (`Okta`, `Microsoft Entra ID`, `Auth0`, `Scalekit`, `Keycloak`) | No SAML/SCIM directory sync ([SSO.md](SSO.md)); no login or consent; it verifies the user's token sent in `X-Lelu-User-Token` and allows only what user and agent may both do ([ON_BEHALF_OF.md](ON_BEHALF_OF.md), [#231](https://github.com/Lelu-ai/lelu/issues/231)) |
| Workload attestation & short-lived upstream credentials | `SPIFFE/SPIRE`, Kubernetes projected tokens, cloud workload identity (`AWS`, `GCP`, `Azure`), secret brokers (`Aembit`, `Vault`) | Does not attest pods/VMs or issue cloud IAM tokens; it verifies the tokens they issue ([AGENT_IDENTITY.md](AGENT_IDENTITY.md), [#230](https://github.com/Lelu-ai/lelu/issues/230)); `lelu-mcp proxy` does not inject vault tokens into upstream calls yet ([#229](https://github.com/Lelu-ai/lelu/issues/229)) |
| Binding Lelu's `actor` to the caller's Lelu credential | `lelu-engine` with `LELU_REQUIRE_VERIFIED_ACTOR=deny` (or `review`), named `LELU_AGENT_KEYS`, or `X-Lelu-Agent-Token`: an engine agent token, or an OIDC / SPIFFE JWT-SVID token from a trusted issuer ([#128](https://github.com/Lelu-ai/lelu/issues/128), [#230](https://github.com/Lelu-ai/lelu/issues/230), [AGENT_IDENTITY.md](AGENT_IDENTITY.md)) | Only JWTs: opaque tokens that need introspection, and X.509-SVIDs, are not accepted |
| Coarse static entitlements (RBAC / ABAC / ReBAC) | External `OPA`, `AWS Cedar`, or API/MCP gateway (`agentgateway`, Envoy `ext_authz`) — or embedded Rego (`REGO_POLICY_PATH`) | Does not evaluate Cedar natively or sync external directory graphs; setting `REGO_POLICY_PATH` replaces YAML evaluation rather than layering on it ([#242](https://github.com/Lelu-ai/lelu/issues/242)) |
| Per-call behavioral gate, session taint, human approval, audit receipts | `lelu-engine` + enforcement point (`lelu-mcp proxy`, coding-agent hooks, or gateway PEP) | Lelu advises; an enforcement point outside the model must obey the verdict ([README](../README.md#what-lelu-does-not-do)) |

---

## 1. IdP and OAuth delegated access (Okta, Entra ID, Auth0, Scalekit)

Use this pattern when an agent acts on behalf of a signed-in user (for example,
a support or billing assistant triggered from a web app). Your IdP authenticates
the person and issues delegated OAuth scopes; your backend orchestrator verifies
that JWT, forwards the verified user identifier and scopes to Lelu, and executes
the downstream tool only when Lelu allows (or a human reviewer approves) the
exact call.

Human operators and reviewers sign in to the Lelu dashboard and Platform API
through the separate OIDC SSO flow documented in [SSO.md](SSO.md).

### Flow

```
  Human User ──(1) OIDC / OAuth 2.1 login──► IdP (Okta / Entra ID / Auth0 / Scalekit)
       │                                              │
       │  (2) User JWT (sub, groups, delegated scope) │
       ▼                                              ▼
  App Backend / Agent Orchestrator ◄── JWKS signature & aud/exp verification
       │
       │  (3) POST /v1/agent/authorize
       │      Authorization: Bearer <named LELU_AGENT_KEYS secret>
       │      { actor, acting_for: jwt.sub, scope: jwt.scope,
       │        resource: { idp_groups }, args, session_id, confidence_signal }
       ▼
  lelu-engine ──(human_review)──► Reviewer approves with X-Lelu-Reviewer-Key
       │
       │  (4) allow (or redeemed approval matching effect fingerprint)
       ▼
  Downstream Tool / SaaS API (called with IdP-issued delegated OAuth token)
```

```mermaid
sequenceDiagram
    autonumber
    actor User
    participant IdP as IdP (Okta / Entra / Auth0 / Scalekit)
    participant Orch as Trusted Agent Orchestrator
    participant Lelu as lelu-engine
    actor Reviewer
    participant Tool as Downstream API / MCP Server

    User->>IdP: Authenticate & grant delegated OAuth scopes
    IdP-->>Orch: Signed User JWT (sub, groups, scope)
    Orch->>IdP: Verify JWT against JWKS (iss, aud, exp)
    Orch->>Lelu: POST /v1/agent/authorize (Bearer agent key, acting_for=sub, scope, args, confidence_signal)
    alt Decision = allow
        Lelu-->>Orch: { allowed: true, actor_verified: true }
        Orch->>Tool: Execute call with delegated OAuth token
    else Decision = human_review
        Lelu-->>Orch: { allowed: false, requires_human_review: true, review_id }
        Reviewer->>Lelu: POST /v1/queue/{id}/approve (X-Lelu-Reviewer-Key)
        Orch->>Lelu: POST /v1/queue/{id}/redeem (verifies effect fingerprint)
        Orch->>Tool: Execute approved call
    else Decision = deny
        Lelu-->>Orch: { allowed: false, reason }
    end
```

### What each component owns

| Component | Responsibility |
|---|---|
| **IdP** (`Okta`, `Entra ID`, `Auth0`, `Scalekit`) | Authenticates the user (MFA, passkeys, session lifetime), enforces OAuth consent, issues user/delegated tokens, and signs human operators into the Lelu dashboard (`LELU_SSO_*` / `OIDC_ISSUER_URL`). |
| **Agent Orchestrator / Backend** | Verifies the user's JWT against the IdP's JWKS, extracts trusted claims (`sub`, `scope`, `groups`), authenticates itself to `lelu-engine` with its per-agent credential, and blocks or redeems tool execution based on Lelu's response. |
| **`lelu-engine`** | Verifies the agent's own credential (`actor_verified: true` via [`actor_binding.go`](../engine/internal/server/actor_binding.go)), evaluates argument-aware rules (`when:` CEL or Rego), enforces confidence and session-taint floors, binds `human_review` approvals to the call's effect fingerprint, and emits an RS256 hash-chained audit receipt naming both `actor` and `acting_for`. |
| **Downstream Tool / API** | Validates the delegated OAuth access token for the target resource. |

### Working configuration

Engine and dashboard environment (`.env`):

```bash
# Engine: strict role separation + verified actor binding (#128)
LELU_STRICT_AUTH=true
LELU_REQUIRE_VERIFIED_ACTOR=true
LELU_AGENT_KEYS=support_bot:<random-16+-char-agent-secret>
# SHA-256 hex of a random secret, or 'scrypt$N$r$p$<salt>$<key>' for one that
# may be guessable (see DEPLOYMENT_SECURITY.md)
LELU_REVIEWER_KEY_HASHES=alice:<sha256-hex-of-reviewer-secret>
LELU_ADMIN_KEY=<random-16+-char-admin-secret>
JWT_SIGNING_KEY=<random-32-byte-secret>
VAULT_KEY=<random-32-byte-hex>
POLICY_PATH=/etc/lelu/auth.yaml

# Dashboard & Platform API: OIDC SSO for human admins and reviewers (docs/SSO.md)
LELU_SSO_ISSUER=https://acme.okta.com
LELU_SSO_CLIENT_ID=0oa1exampleclient
LELU_SSO_CLIENT_SECRET=<idp-client-secret>
LELU_SSO_SCOPES="openid email profile groups"
LELU_SSO_GROUPS_CLAIM=groups
LELU_SSO_GROUP_ROLES=lelu-admins:admin,lelu-reviewers:reviewer
LELU_SSO_DEFAULT_ROLE=none
OIDC_ISSUER_URL=https://acme.okta.com
OIDC_AUDIENCE=0oa1exampleclient
```

Argument- and delegation-aware policy (`/etc/lelu/auth.yaml`, using CEL `when:`
conditions on `main`; see [`engine/internal/evaluator/when.go`](../engine/internal/evaluator/when.go)):

```yaml
version: "1.0"

rules:
  # Background runs with no end-user token present go to human review.
  - id: review-absent-user
    actor: support_bot
    match: "issue_refund"
    when: 'context.acting_for == ""'
    decision: human_review
    reason: "Refund requested without a signed-in user context"

  # Deny if the orchestrator's verified IdP token lacks the delegated scope.
  - id: require-delegated-refund-scope
    actor: support_bot
    match: "issue_refund"
    when: '!context.scope.matches(r"(^|\s)billing:refund(\s|$)")'
    decision: deny
    reason: "Delegated user token lacks billing:refund scope"

  # High-value refunds require a human reviewer even when OAuth scope allows it.
  - id: review-high-value-refund
    actor: support_bot
    match: "issue_refund"
    when: "has(args.amount_usd) && args.amount_usd > 500"
    decision: human_review
    reason: "Refunds above $500 require reviewer approval"

roles:
  support_role:
    allow: [read_customer, issue_refund]

agent_scopes:
  support_bot:
    inherits: support_role
    constraints:
      - require_human_approval_if_confidence_below: 0.85
      - hard_deny_if_confidence_below: 0.50

session_rules:
  sensitive_read: ["read_customer*"]
  egress: ["send_*", "http_*", "webhook_*"]
```

Authorize request sent by the backend after verifying the user's IdP JWT:

```bash
curl -sS -X POST http://127.0.0.1:8080/v1/agent/authorize \
  -H "Authorization: Bearer $SUPPORT_BOT_AGENT_SECRET" \
  -H "Content-Type: application/json" \
  -d '{
    "actor": "support_bot",
    "acting_for": "okta|00u85a9xyz",
    "scope": "billing:read billing:refund",
    "session_id": "conv-8841",
    "action": "issue_refund",
    "resource": { "customer_id": "cus_42", "idp_issuer": "https://acme.okta.com" },
    "args": { "amount_usd": 750, "currency": "USD" },
    "confidence_signal": {
      "provider": "openai",
      "token_logprobs": [-0.04, -0.08, -0.03]
    }
  }'
```

### What Lelu does not do here

- **No user identity lifecycle or directory sync.** Lelu does not manage
  passwords, MFA, SAML assertions, or SCIM deprovisioning ([SSO.md](SSO.md)).
- **`acting_for` is only a label unless you send the user's token.** In the
  flow above, `acting_for` and `scope` are strings your trusted orchestrator
  populates after validating the IdP token; an untrusted caller holding the
  agent key can set any `acting_for`. Send the user's token in
  `X-Lelu-User-Token` instead (an IdP token, or one from RFC 8693 token
  exchange) and Lelu verifies it, sets `acting_for` from it, exposes `user.*`
  to CEL, Rego and Cedar, applies `user_permissions` so the call needs both the
  agent's and the user's permission, and records the delegation chain
  ([ON_BEHALF_OF.md](ON_BEHALF_OF.md), [#231](https://github.com/Lelu-ai/lelu/issues/231)).
- **Agent tokens from your IdP are accepted through generic OIDC.** Besides a
  named key in `LELU_AGENT_KEYS` or a token minted by Lelu's own agent registry
  ([#128](https://github.com/Lelu-ai/lelu/issues/128)), `X-Lelu-Agent-Token`
  accepts JWTs from issuers listed in `LELU_OIDC_ISSUERS_FILE`, including
  Scalekit, Auth0, Entra Agent ID and Keycard
  ([AGENT_IDENTITY.md](AGENT_IDENTITY.md), [#230](https://github.com/Lelu-ai/lelu/issues/230)).

---

## 2. Workload identity and secretless access (SPIFFE/SPIRE, cloud workload identity, credential brokers)

Use this pattern for autonomous or background agents running in Kubernetes, VMs,
or serverless containers where static API keys must not sit inside the model's
prompt or container image. Workload identity proves **which workload** is
running; a credential broker holds **upstream API secrets**; `lelu-mcp proxy`
and `lelu-engine` decide **per tool call** whether execution may proceed.

### Flow

```
  SPIRE Agent / Cloud Metadata (AWS, GCP, Azure, K8s Projected SA)
       │  (1) X.509-SVID / JWT-SVID workload attestation
       ▼
  Credential Broker / Init Sidecar (Aembit / Vault Agent / Envoy)
       │  ├── Provisions per-agent Lelu token (X-Lelu-Agent-Token) to proxy env
       │  └── Holds or injects short-lived upstream SaaS/DB token outside model
       ▼
  Agent Process ──(stdio / MCP)──► lelu-mcp proxy
                                       │
                                       ├──(2) POST /v1/mcp/tools/check (pin & scan)
                                       ├──(3) POST /v1/agent/authorize
                                       │      X-Lelu-Agent-Token: <RS256 registry JWT>
                                       ▼
                                  lelu-engine (LELU_REQUIRE_VERIFIED_ACTOR=true)
                                       │
                                       │  (4) allow -> proxy forwards call; broker/proxy
                                       ▼      attaches short-lived upstream credential
                                  Upstream MCP / Resource Server
```

```mermaid
flowchart LR
    WI["SPIFFE / Cloud Workload Identity"] -->|"1. Attest workload (SVID / OIDC)"| Broker["Credential Broker (Aembit / Vault / Envoy)"]
    Agent["AI Agent (no upstream secrets)"] -->|"2. tools/call"| Proxy["lelu-mcp proxy"]
    Proxy -->|"3. Authorize + X-Lelu-Agent-Token"| Engine["lelu-engine"]
    Engine -->|"4. allow / human_review / deny"| Proxy
    Proxy -->|"5. Forward approved call"| Broker
    Broker -->|"6. Inject short-lived upstream token"| Upstream["Upstream MCP / API"]
```

### What each component owns

| Component | Responsibility |
|---|---|
| **Workload Identity** (`SPIFFE/SPIRE`, K8s projected tokens, AWS/GCP/Azure workload identity) | Cryptographically attests the workload's binary/pod/service-account identity and rotates short-lived SVIDs or OIDC tokens automatically. |
| **Credential Broker** (`Aembit`, `HashiCorp Vault`, Envoy egress proxy) | Exchanges the workload SVID for short-lived upstream API credentials and injects them on outbound TLS requests so the agent process and LLM context never read raw upstream tokens. |
| **`lelu-mcp proxy`** | Intercepts every MCP `tools/list`, `tools/call` and `resources/read` outside the model, strips `LELU_*` variables from child server environments, pins tool schemas against rug-pull drift ([`engine/internal/mcptools`](../engine/internal/mcptools)), and blocks calls unless `lelu-engine` allows them. |
| **`lelu-engine`** | Verifies `X-Lelu-Agent-Token` against [`identity.Registry`](../engine/internal/identity/registry.go) (`LELU_REQUIRE_VERIFIED_ACTOR=deny`), or an OIDC token from a trusted issuer ([AGENT_IDENTITY.md](AGENT_IDENTITY.md)),, maps the agent UUID's `metadata.policy_scope` to an `agent_scopes` policy entry ([#128](https://github.com/Lelu-ai/lelu/issues/128)), tracks session taint across sensitive reads and egress ([SESSION_TAINT.md](SESSION_TAINT.md)), and signs the audit chain. |

### Working configuration

1. **Provision a durable agent identity and workload token** from your deployment
   bootstrap or broker sidecar (requires `LELU_ADMIN_KEY`; [`route_auth.go`](../engine/internal/server/route_auth.go)):

```bash
# Register the workload once and bind its UUID to the "ops_triage_scope" policy scope (#128)
AGENT_ID=$(curl -sS -X POST http://127.0.0.1:8080/v1/agents \
  -H "Authorization: Bearer $LELU_ADMIN_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "spiffe://prod.acme.internal/ns/agents/sa/triage-worker",
    "agent_type": "autonomous",
    "owner_email": "platform-sec@acme.com",
    "scopes": ["incidents:read", "PagerDuty:ack"],
    "metadata": { "policy_scope": "ops_triage_scope" }
  }' | jq -r '.id')

# Mint a short-lived RS256 workload token (verifiable via /.well-known/jwks.json)
LELU_WORKLOAD_JWT=$(curl -sS -X POST "http://127.0.0.1:8080/v1/agents/$AGENT_ID/token" \
  -H "Authorization: Bearer $LELU_ADMIN_KEY" | jq -r '.token')
```

2. **Enforce per-call authorization at the MCP boundary** with `lelu-mcp proxy`,
   passing a broker-minted short-lived upstream token via `${VAR}` expansion
   (values are read from the proxy's environment and never logged; see
   [`sdk/mcp/README.md`](../sdk/mcp/README.md#remote-servers---url)):

```json
{
  "mcpServers": {
    "incident-tools": {
      "command": "npx",
      "args": [
        "-y",
        "lelu-mcp",
        "proxy",
        "--engine-url",
        "http://127.0.0.1:8080",
        "--server-name",
        "incident-tools",
        "--actor",
        "triage_worker",
        "--url",
        "https://mcp-gateway.internal.acme.com/mcp",
        "--header",
        "Authorization: Bearer ${BROKER_SHORT_LIVED_TOKEN}"
      ],
      "env": {
        "LELU_API_KEY": "${LELU_TRIAGE_AGENT_KEY}",
        "BROKER_SHORT_LIVED_TOKEN": "${BROKER_SHORT_LIVED_TOKEN}"
      }
    }
  }
}
```

When calling `POST /v1/agent/authorize` directly from Go, Python, or TypeScript
services instead of `lelu-mcp proxy`, attach `X-Lelu-Agent-Token: $LELU_WORKLOAD_JWT`;
`lelu-engine` overrides `req.Actor` with the verified `AgentID`, resolves
`req.policyScope` to `ops_triage_scope`, and sets `"actor_verified": true`.

### What Lelu does not do here

- **No workload attestation, and no X.509-SVIDs.** Lelu does not attest
  workloads itself. It verifies the JWTs your workload identity system issues:
  SPIFFE JWT-SVIDs, Kubernetes projected service account tokens and
  AWS/GCP/Azure workload OIDC tokens can be sent directly in
  `X-Lelu-Agent-Token` once their issuer is trusted, with no exchange for a
  Lelu token ([AGENT_IDENTITY.md](AGENT_IDENTITY.md), [#230](https://github.com/Lelu-ai/lelu/issues/230)).
  X.509-SVIDs (mTLS client certificates) are not verified.
- **No execution-time secret injection in `lelu-mcp proxy` yet.** Lelu's
  `/v1/vault/*` endpoints store encrypted OAuth credentials (`ClassAdmin` only),
  and `GET /v1/vault/token` returns the decrypted token to its caller rather
  than injecting it inside the proxy after an `allow`. Until
  [#229](https://github.com/Lelu-ai/lelu/issues/229) ships, keep upstream
  credentials in an external secretless broker (Aembit, Envoy egress filter) or
  run `lelu-mcp proxy` in a separate OS user/container trust domain from the
  agent.

---

## 3. Policy engines (OPA/Rego and AWS Cedar)

Teams that already maintain organization-wide authorization policies in **Open
Policy Agent (OPA)** or **AWS Cedar** should not duplicate their static
entitlement matrices in Lelu. Static policy engines answer *"Does this principal
hold permission for this resource?"*; Lelu answers *"Is this specific AI-driven
invocation safe to execute right now, or has prompt injection, low model
confidence, tool drift, or session taint made it risky?"*

You can compose them in two ways:

- **External gateway PEP + Cedar / OPA + Lelu (layered PDPs):** An API or MCP
  gateway (`agentgateway`, Envoy `ext_authz`, or an application middleware
  running Cedar / remote OPA) evaluates static RBAC/ABAC/ReBAC entitlements
  first. Only calls that pass static authorization are forwarded to `lelu-engine`
  for behavioral, confidence, session-taint, and human-review checks.
- **Embedded OPA/Rego inside `lelu-engine`:** Point `REGO_POLICY_PATH` at your
  `.rego` file or directory (`REGO_POLICY_QUERY=data.lelu.authz`,
  [`engine/internal/evaluator/rego.go`](../engine/internal/evaluator/rego.go)).
  `lelu-engine` compiles and evaluates the Rego policy in-process and still runs
  its prompt-injection screen, confidence gate, risk floor, session taint, human
  review queue, and RS256 receipt chain around the Rego verdict.

> **Important (`REGO_POLICY_PATH` replaces YAML):** Setting `REGO_POLICY_PATH`
> replaces `POLICY_PATH` YAML evaluation rather than layering on top of it
> ([#242](https://github.com/Lelu-ai/lelu/issues/242)). The engine logs a startup
> warning naming the ignored YAML file when both variables are set.

### Flow

```
  Agent / MCP Client
       │
       ▼
  Gateway PEP (agentgateway / Envoy / App Middleware)
       │
       ├──(1) Static Entitlement Check ──► Cedar Authorizer / External OPA
       │      ("May principal P ever invoke action A on resource R?")
       │      ── deny ──► 403 Forbidden (stops immediately)
       │
       ├──(2) Runtime Behavioral Check ──► lelu-engine (POST /v1/agent/authorize)
       │      ├── Prompt-injection & MCP tool-drift screen
       │      ├── Embedded Rego / YAML + CEL argument rules
       │      ├── Confidence gate & risk score: criticality × (1−conf) × reliability × anomaly
       │      ├── Session taint (prior sensitive read -> egress routed to review)
       │      └── Effect-fingerprinted human_review + signed RS256 receipt
       │
       ▼  (3) Forwarded only when both static entitlement AND Lelu allow
  Upstream Tool / Data Plane
```

```mermaid
flowchart TD
    Req["Agent Tool Call"] --> PEP["Gateway / App PEP (agentgateway / Envoy)"]
    PEP -->|"1. Static RBAC / ReBAC"| StaticPDP["AWS Cedar or External OPA"]
    StaticPDP -->|"Deny"| Block1["403 Forbidden"]
    StaticPDP -->|"Permit"| Lelu["lelu-engine (/v1/agent/authorize)"]
    Lelu -->|"Injection / Taint / Low Confidence"| ReviewOrDeny["Deny or Human Review Queue"]
    Lelu -->|"Allow (signed audit receipt)"| Upstream["Execute Upstream Tool"]
```

### What each component owns

| Component | Responsibility |
|---|---|
| **AWS Cedar / External OPA** | Deterministic, stateless principal-action-resource entitlements across microservices, group hierarchies, and resource ownership graphs. |
| **Gateway PEP** (`agentgateway`, Envoy `ext_authz`) | Authenticates transport tokens, queries Cedar/OPA for static permissions, calls Lelu via [`examples/agentgateway/lelu-extauthz-adapter.mjs`](../examples/agentgateway/lelu-extauthz-adapter.mjs) (fail-closed `403` on engine outage), and forwards approved traffic. |
| **`lelu-engine`** | Evaluates stateful and probabilistic agent signals that static policy engines do not track: logprob confidence tightening, prompt-injection heuristics, MCP tool schema pinning, cross-call session taint, human approval quorum/standing grants, and replayable audit logs (`lelu-cli policy replay`). |

### Working configuration

Embedded Rego policy (`/etc/lelu/policies/authz.rego`) keying on the verified
`policy_scope` from `#128`, normalized action names (`action_normalized`), call
arguments, and model confidence:

```rego
package lelu

import rego.v1

default authz := {
	"allowed": false,
	"reason": "default deny",
}

# Read-only queries allowed for verified finance agents at normal confidence.
authz := {
	"allowed": true,
	"reason": "verified finance scope read",
} if {
	input.kind == "agent"
	input.policy_scope == "finance_ops"
	startswith(input.action_normalized, "read_")
	input.confidence >= 0.70
}

# Payouts under $1,000 allowed automatically only at >= 0.92 confidence.
authz := {
	"allowed": true,
	"reason": "automated payout within threshold and confidence floor",
} if {
	input.kind == "agent"
	input.policy_scope == "finance_ops"
	input.action_normalized == "execute_payout"
	input.args.amount_usd <= 1000
	input.confidence >= 0.92
}

# Payouts above $1,000 or medium-confidence calls pause for a human reviewer.
authz := {
	"allowed": true,
	"requires_human_review": true,
	"reason": "payout exceeds automated threshold or confidence band",
} if {
	input.kind == "agent"
	input.policy_scope == "finance_ops"
	input.action_normalized == "execute_payout"
	input.confidence >= 0.70
	not auto_payout_eligible
}

auto_payout_eligible if {
	input.args.amount_usd <= 1000
	input.confidence >= 0.92
}
```

Gateway `extAuthz` configuration ([`examples/agentgateway/agentgateway-extauthz.yaml`](../examples/agentgateway/agentgateway-extauthz.yaml))
placing Lelu behind a gateway PEP that has already verified JWT identity and
static Cedar/RBAC route rules:

```yaml
extAuthz:
  host: localhost:9000          # examples/agentgateway/lelu-extauthz-adapter.mjs
  protocol:
    http:
      path: '"/" + request.path'
      includeResponseHeaders:
        - x-lelu-decision
        - x-lelu-reason
        - x-lelu-trace-id
  includeRequestHeaders:
    - x-lelu-actor
    - x-lelu-action
    - x-lelu-confidence
  policies:
    http:
      requestTimeout: "5s"
```

Before promoting a Rego or YAML policy change from `LELU_MODE=shadow` to
`enforce`, replay historical signed audit logs against the candidate policy
([POLICY_REPLAY.md](POLICY_REPLAY.md)):

```bash
lelu-cli policy replay \
  --audit /var/log/lelu/audit.jsonl \
  --policy /etc/lelu/policies/authz.rego \
  --verify --jwks http://127.0.0.1:8080/.well-known/jwks.json \
  --fail-on-new-deny
```

### What Lelu does not do here

- **No native Cedar evaluator or external entity-store sync.** `lelu-engine`
  embeds OPA (`github.com/open-policy-agent/opa/rego`) and CEL (`when:`), not
  Cedar, and does not sync directory or ReBAC entity graphs from external data
  stores. Run Cedar (or data-heavy OPA bundles) at your gateway/service PEP and
  pass resolved attributes in `resource` or `args`.
- **Confidence signals are shape-checked, not provider-attested.** `lelu-engine`
  validates logprob structure (and rejects signals claiming `anthropic`, which
  does not expose token logprobs), so confidence can only tighten a policy
  decision, never loosen a deny. Populate `x-lelu-confidence` from a trusted LLM
  gateway rather than untrusted agent code where possible.
- **Related identity & credential roadmap:** [#128](https://github.com/Lelu-ai/lelu/issues/128)
  (actor-to-credential binding, on `main`), [#229](https://github.com/Lelu-ai/lelu/issues/229)
  (proxy vault credential injection), [#230](https://github.com/Lelu-ai/lelu/issues/230)
  (external workload identity federation, [AGENT_IDENTITY.md](AGENT_IDENTITY.md)), and [#231](https://github.com/Lelu-ai/lelu/issues/231)
  (on-behalf-of user intersection, [ON_BEHALF_OF.md](ON_BEHALF_OF.md)).

---

## 4. Pre-deploy supply-chain verification vs. runtime enforcement

Static CI gates and Lelu solve complementary halves of agent security:

- **Pre-deploy (CI / build time)** checks static artifacts before an agent ships:
  Rego/YAML policy unit tests (`opa test`, `conftest`, `lelu-cli policy replay`),
  MCP client configurations (`mcp.json` audited for hardcoded secrets or
  unpinned `@latest` server packages), signed agent metadata
  (`/.well-known/agent-card.json` JWS verification), and binary/container
  provenance (`cosign` / GitHub artifact attestations; see
  [SECURITY_ROADMAP.md](SECURITY_ROADMAP.md#4-supply-chain)).
- **Runtime (execution time)** governs what static checks cannot see: untrusted
  live prompts, indirect prompt injection inside tool outputs, multi-step
  sensitive-read-to-egress chains ([SESSION_TAINT.md](SESSION_TAINT.md)), live
  tool-definition drift (`POST /v1/mcp/tools/check`), and per-call human
  approvals via `lelu-mcp proxy` and `lelu-engine`.

```
  CI / Pre-Deploy (Static Artifacts)                 Runtime (Every Tool Call)
  ──────────────────────────────────                 ─────────────────────────
  • opa test / conftest on *.rego                    • lelu-mcp proxy / gateway PEP
  • argonmesh-gate on mcp.json & agent-card.json ──► • lelu-engine (/v1/agent/authorize)
  • cosign / SLSA provenance on images               • Session taint + human_review + receipts
```

Reference GitHub Actions pre-deploy job pairing policy tests, static MCP /
agent-card auditing, and `lelu-cli policy replay` before rolling out a runtime
configuration:

```yaml
name: agent-predeploy-checks
on:
  pull_request:
    paths:
      - "policies/**"
      - ".mcp.json"
      - ".well-known/agent-card.json"

permissions:
  contents: read

jobs:
  verify-static-and-policy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      # 1. Validate Rego policy rules and unit tests (OPA / Conftest)
      - name: Run OPA policy unit tests
        run: |
          docker run --rm -v "$PWD/policies:/policies:ro" \
            openpolicyagent/opa:latest test /policies -v

      # 2. Audit mcp.json (no hardcoded secrets or unpinned @latest packages)
      #    and verify JWS signatures on .well-known/agent-card.json
      - name: Audit MCP config and signed AgentCard
        uses: argonmesh/argonmesh-gate@v1
        with:
          target: "."
          mode: "scan-repo"
          strict-v1: "true"
          min-score: "85"

      # 3. Verify container / binary signature provenance (Sigstore Cosign)
      - name: Verify engine image attestation
        if: env.ENGINE_IMAGE_DIGEST != ''
        run: |
          cosign verify "$ENGINE_IMAGE_DIGEST" \
            --certificate-oidc-issuer https://token.actions.githubusercontent.com \
            --certificate-identity-regexp "https://github.com/Lelu-ai/lelu/.*"
```

Passing CI proves the shipped `mcp.json`, policy files, and container digest are
clean and signed at deploy time; `lelu-mcp proxy` and `lelu-engine` (with
`LELU_STRICT_AUTH=true` and `LELU_REQUIRE_VERIFIED_ACTOR=true`) then enforce
per-call authorization, tool pinning, taint tracking, and human review on every
invocation in production.
