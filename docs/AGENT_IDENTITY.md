# Verified agent identity: tokens from trusted OIDC issuers

An agent's `actor` in `POST /v1/agent/authorize` is a name the caller chose.
Unless something proves it, a policy keyed on it protects nothing against a
caller that lies. Lelu can prove the actor three ways:

| Proof | How | `agent.method` |
|---|---|---|
| A token from a **trusted OIDC issuer** in `X-Lelu-Agent-Token` (this page, [#230](https://github.com/Lelu-ai/lelu/issues/230)) | The platform the agent runs on signs it: GitHub Actions, Kubernetes, SPIRE, a cloud provider, or an agent identity provider | `oidc` |
| A Lelu agent token in `X-Lelu-Agent-Token` | Minted by the engine's own agent registry (`POST /v1/agents/{id}/token`) | `registry` |
| A named agent key | `LELU_AGENT_KEYS="name:secret"`, and the request's `actor` equals `name` | `agent_key` |

A verified call reports `"actor_verified": true`, and its audit record names
how it was proven (`actor_method`, `actor_issuer`).

## Configure trusted issuers

List the issuers in a YAML (or JSON) document, and point the engine at it:

| Variable | Meaning |
|---|---|
| `LELU_OIDC_ISSUERS_FILE` | Path to the issuer document. |
| `LELU_OIDC_ISSUERS` | The same document inline, for Helm or Compose. If both are set, their issuers are combined. |

The engine refuses to start when the document is invalid: an unknown field,
an issuer without `audiences`, an algorithm outside the allowed list, a
`http://` URL for anything but localhost, or a broken template.

```yaml
issuers:
  - name: github-actions                               # label in errors, logs and policy
    issuer: https://token.actions.githubusercontent.com # must equal the token's iss
    audiences: ["https://lelu.example.com"]             # required; aud must contain one
    # Where the keys come from. Default: {issuer}/.well-known/openid-configuration
    # → jwks_uri. Or set one of:
    # jwks_uri: https://issuer.example/keys
    # jwks_file: /etc/lelu/jwks.json
    # ca_file: /path/ca.pem                 # extra CA for fetching discovery/keys
    # bearer_token_file: /path/token        # bearer token for fetching (Kubernetes)
    algorithms: [RS256]                     # default: RS*, PS*, ES*, EdDSA
    use: [agent]                            # agent (default), user (ON_BEHALF_OF.md), or both
    require:                                # claims that must match (* is a wildcard)
      repository_owner: acme
      ref: ["refs/heads/main", "refs/tags/v*"]
    actor: "github:{repository}"            # actor name; default "{sub}"
    policy_scope: ci_deployer               # agent_scopes name; default: the actor
    tenant: default                         # must equal the request's tenant; default "default"
    clock_skew: 30s                         # leeway for exp/nbf/iat; default 30s, max 5m
    refresh_interval: 1h                    # key cache lifetime; default 1h, min 1m
```

### What is checked

A token in `X-Lelu-Agent-Token` whose `iss` names a configured issuer is
accepted only when all of these hold. Any failure is a `401` (a token that is
present but wrong never falls back to the unverified `actor`):

- **Signature** against the issuer's JWKS, with an algorithm from
  `algorithms`. Only asymmetric algorithms can be configured: `HS*` (which
  would turn the public key into a shared secret, the classic RS256/HS256
  confusion) and `none` are refused, and the key's type and curve must fit the
  algorithm. A JWKS key with its own `alg` is used only for that algorithm.
  RSA keys must be at least 2048 bits.
- **Key selection** by `kid`. A token without a `kid` is accepted only when
  the issuer has exactly one key for its algorithm. A JWK with private key
  material makes the whole set unusable.
- **`iss`** equals `issuer` exactly (trailing slashes count). With
  discovery, the discovery document must name the same issuer.
- **`aud`** contains one of `audiences`.
- **`exp`** is present and in the future; **`nbf`** and **`iat`** are not in
  the future; all within `clock_skew`.
- **`require`** rules hold. A missing claim fails; a list claim matches when
  any element does.
- Tokens with a `crit` header, or larger than 16 KiB, are refused.

Then the **mapping**: `actor`, `policy_scope` and `tenant` are templates with
`{claim}` placeholders. `{a.b}` reads member `b` of the object claim `a`, and
claim names that contain dots work too (`{kubernetes.io.namespace}`). A
placeholder whose claim is missing or empty fails the token, rather than
producing a partial name. If the mapped `tenant` is not the request's tenant,
the call gets `403`.

### Key caching and rotation

Keys are fetched on first use (and once at startup, so a misconfigured issuer
shows up in the log), cached for `refresh_interval`, and fetched again when a
token names a `kid` the cache doesn't have, which is how a rotated-in key is
picked up. That extra fetch happens at most once every 30 seconds per issuer,
so made-up `kid`s cannot turn the engine into a request flood against the
issuer. If a refresh fails, the cached keys keep working.

Fetches use `https` (plain `http` only to localhost), follow at most five
redirects (which must also be `https`), time out after 10 seconds, and read at
most 1 MiB.

### Which verifier handles a token

When both trusted issuers and the engine's own agent registry are set up, a
token whose `iss` is a configured issuer goes to the OIDC verifier, and any
other token to the registry. With trusted issuers and no registry, a token
from any other issuer is a `401`. With neither, the header is ignored, as
before.

## Strict mode: `LELU_REQUIRE_VERIFIED_ACTOR`

| Value | A call whose actor nothing proves |
|---|---|
| unset, `false` (default) | is evaluated as before, with `actor_verified: false` |
| `review` | goes to human review whatever the policy says (a policy `deny` stays a deny). The review's *why* lists `actor_verification`, and a standing grant never covers it |
| `deny` (or `true`, the original spelling) | is refused with `403` |

An agent key used with an `actor` other than its own name counts as
unverified. Any other value stops the engine at startup.

`POST /v1/agent/delegate` proves its `delegator` the same way, and answers
with `delegator_verified`. Two things differ:

- `review` refuses an unverified delegator with `403`, as `deny` does, because
  a delegation can't be held for a reviewer.
- With an agent token, `delegator` must be the token's agent or its policy
  scope. Any other name is refused with `403` in every mode, where
  `/v1/agent/authorize` would use the token's agent instead. The
  `can_delegate` rules used are those of the policy scope, if there is one.

What the token it returns does is in [DELEGATION.md](DELEGATION.md).

## Verified claims in policy: `agent.*`

Every policy language sees the same identity:

| Field | Meaning |
|---|---|
| `verified` | the actor was proven |
| `method` | `oidc`, `registry`, `agent_key`, or `""` |
| `id` | the actor name the decision is made for |
| `issuer`, `issuer_name` | the token's `iss` and the issuer's configured name |
| `subject` | the token's `sub` |
| `tenant` | the identity's tenant |
| `claims` | the verified token's claims (`{}` without a token) |

YAML `when:` (CEL):

```yaml
rules:
  - id: deploy-only-from-main
    match: "deploy*"
    when: 'agent.claims.ref != "refs/heads/main"'
    decision: deny
  - id: unverified-writes-need-review
    match: "write_*"
    when: '!agent.verified'
    decision: human_review
```

Rego reads `input.agent`, Cedar reads `context.agent`:

```rego
allow if {
    input.agent.method == "oidc"
    input.agent.claims.repository == "acme/deploy"
}
```

```cedar
permit (principal, action, resource)
when { context.agent.verified && context.agent.claims.repository == "acme/deploy" };
```

Without a token, `claims` is empty, so `agent.claims.ref` is a missing key.
In a `when:` condition that makes a deny or review rule apply and an allow
rule not apply ([when.go](../engine/internal/evaluator/when.go)); in Cedar it
is an error, and the request is denied. Use `has(agent.claims.ref)` (CEL) or
`context.agent.claims has ref` (Cedar) to test for a claim on purpose.

## Providers

The verifier is generic OpenID Connect: any issuer that signs JWTs with an
asymmetric key and publishes a JWKS works. These are worked examples.

### GitHub Actions

The workflow asks for an ID token with Lelu's audience (it needs
`permissions: id-token: write`):

```yaml
permissions:
  id-token: write
steps:
  - name: Ask Lelu
    run: |
      TOKEN=$(curl -sS -H "Authorization: bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \
        "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=https://lelu.example.com" | jq -r .value)
      curl -sS -X POST "$LELU_URL/v1/agent/authorize" \
        -H "Authorization: Bearer $LELU_AGENT_KEY" \
        -H "X-Lelu-Agent-Token: $TOKEN" \
        -H "Content-Type: application/json" \
        -d '{"action":"deploy","resource":{"env":"prod"},"confidence":0.95}'
```

```yaml
issuers:
  - name: github-actions
    issuer: https://token.actions.githubusercontent.com
    audiences: ["https://lelu.example.com"]
    algorithms: [RS256]
    require:
      repository_owner: acme            # never trust every repository on GitHub
    actor: "github:{repository}:{workflow}"
    policy_scope: ci_deployer
```

Useful claims: `repository`, `repository_owner`, `workflow`, `job_workflow_ref`,
`ref`, `environment`, `actor` (the user who triggered the run), and `sub`
(`repo:acme/deploy:ref:refs/heads/main`). Always constrain
`repository_owner` (or `repository`) with `require`: every public repository
on GitHub can mint a token from this issuer.

### Kubernetes projected service account tokens

Mount a token minted for Lelu's audience:

```yaml
volumes:
  - name: lelu-token
    projected:
      sources:
        - serviceAccountToken:
            path: lelu-token
            audience: https://lelu.example.com
            expirationSeconds: 3600
```

The agent sends the file's content in `X-Lelu-Agent-Token` (re-read it: the
kubelet rotates it).

```yaml
issuers:
  - name: k8s-prod
    issuer: https://kubernetes.default.svc.cluster.local   # the cluster's --service-account-issuer
    audiences: ["https://lelu.example.com"]
    # Inside the cluster, fetch the keys from the API server:
    jwks_uri: https://kubernetes.default.svc/openid/v1/jwks
    ca_file: /var/run/secrets/kubernetes.io/serviceaccount/ca.crt
    bearer_token_file: /var/run/secrets/kubernetes.io/serviceaccount/token
    require:
      sub: "system:serviceaccount:agents:*"
    actor: "{kubernetes.io.namespace}/{kubernetes.io.serviceaccount.name}"
```

The API server only serves `/openid/v1/jwks` to callers bound to the
`system:service-account-issuer-discovery` ClusterRole (by default, all
service accounts). On EKS, GKE and AKS the issuer is a public URL with a
public discovery document, so leave out `jwks_uri`, `ca_file` and
`bearer_token_file`. Outside the cluster, `kubectl get --raw /openid/v1/jwks >
jwks.json` and `jwks_file` also work (refresh the file when the cluster
rotates its key).

### SPIFFE JWT-SVIDs (SPIRE)

The agent fetches a JWT-SVID for Lelu's audience from the Workload API, for
example `spire-agent api fetch jwt -audience https://lelu.example.com`, and
sends it in `X-Lelu-Agent-Token`.

JWT-SVIDs carry an `iss` only when the SPIRE server sets `jwt_issuer`; set it,
and run the [SPIRE OIDC Discovery Provider](https://github.com/spiffe/spire/tree/main/support/oidc-discovery-provider)
so the keys are served:

```yaml
issuers:
  - name: spire
    issuer: https://oidc-discovery.example.org     # SPIRE server jwt_issuer
    audiences: ["https://lelu.example.com"]
    algorithms: [RS256, ES256]
    require:
      sub: "spiffe://example.org/agents/*"         # the trust domain and path you trust
    actor: "{sub}"
```

`jwks_file` also accepts a SPIFFE trust bundle
(`spire-server bundle show -format spiffe`): keys with `use: jwt-svid` are
used, `x509-svid` keys are skipped.

### Other issuers through generic OIDC

There is no per-vendor code: configure the issuer, audience, claims to
require and the mapping. Check the provider's discovery document
(`{issuer}/.well-known/openid-configuration`) for the exact `issuer` string.

| Provider | `issuer` | Notes |
|---|---|---|
| Google Cloud (metadata server ID tokens) | `https://accounts.google.com` | Request with `?audience=https://lelu.example.com`. `require` the `email` of the service account (or `sub`, its numeric ID); `actor: "{email}"`. |
| AWS (EKS service accounts) | `https://oidc.eks.<region>.amazonaws.com/id/<cluster-id>` | Same claims as Kubernetes above. Other AWS-issued OIDC tokens work the same way when their issuer serves discovery. |
| Azure managed identity / workload identity | `https://login.microsoftonline.com/<tenant-id>/v2.0` (v1 tokens: `https://sts.windows.net/<tenant-id>/`) | Request a token for Lelu's app ID URI. `require: {tid: <tenant-id>}`, map `actor: "{oid}"` or `{azp}`. |
| Microsoft Entra Agent ID | Entra's issuer for your tenant, as above | Agent identities are Entra service principals: `require` `tid` and the agent's `appid`/`azp` or `oid`. |
| Auth0 | `https://<your-domain>/` (note the trailing slash) | Client-credentials access tokens for an API whose identifier is Lelu's audience; map `actor: "{azp}"` or `{sub}`. |
| Keycard, Scalekit, other agent identity providers | The issuer from their discovery document | Use the audience you registered for Lelu; map the agent's identifier claim to `actor`. |

Only JWTs are accepted. Opaque access tokens (no `.`-separated JWT) and
tokens that need an introspection call are not.

## Related

- [ON_BEHALF_OF.md](ON_BEHALF_OF.md): user tokens next to the agent's,
  `user.*`, the user/agent intersection and the delegation chain.
- [DEPLOYMENT_SECURITY.md](DEPLOYMENT_SECURITY.md): every security setting.
- [AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md): what the audit record signs.
