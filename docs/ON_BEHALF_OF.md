# On-behalf-of authorization: allow only what the user and the agent may both do

`acting_for` in `POST /v1/agent/authorize` is a label the caller sets. On its
own, it lets an agent do anything its own policy allows, on anyone's behalf.
With a **user token** next to the agent's credential, Lelu verifies who the
user is and allows the call only when both the agent's policy and the user's
permissions allow it ([#231](https://github.com/Lelu-ai/lelu/issues/231)).

## Send the user's token

Send the user's token in `X-Lelu-User-Token`, alongside the agent's
credential (agent key and/or `X-Lelu-Agent-Token`):

```bash
curl -sS -X POST "$LELU_URL/v1/agent/authorize" \
  -H "Authorization: Bearer $SUPPORT_BOT_AGENT_KEY" \
  -H "X-Lelu-User-Token: $USER_JWT" \
  -H "Content-Type: application/json" \
  -d '{"actor":"support_bot","action":"issue_refund","args":{"amount_usd":40},"confidence":0.95}'
```

The token is a JWT from an issuer you trust **for users**: an ID token or a
JWT access token from your IdP (Okta, Entra ID, Auth0, Scalekit, Keycloak), or
a token obtained by [RFC 8693](https://www.rfc-editor.org/rfc/rfc8693) token
exchange, in which the orchestrator trades the user's token for one with Lelu
as its audience (`sub` is the user; `act` names the agent acting for them).
Configure the issuer in the same document as agent issuers
([AGENT_IDENTITY.md](AGENT_IDENTITY.md)), with `use: [user]`:

```yaml
issuers:
  - name: okta
    issuer: https://acme.okta.com/oauth2/default
    audiences: ["api://lelu"]
    use: [user]
    user: "{email}"          # the user ID policy and audit see; default "{sub}"
    require:
      email_verified: "true"
```

The token gets the same checks as an agent token: signature with an
asymmetric algorithm, `iss`, `aud`, `exp`/`nbf`/`iat`, `require`, mapping and
tenant. Then:

- `acting_for` becomes the user's ID. A request whose `acting_for` names
  someone else is refused with `403`.
- The response says `"user_verified": true`.
- Policy sees the user (below), and `user_permissions` apply.
- The audit event records the delegation chain.

A user token that is present but invalid is a `401`, as for agent tokens,
including when no issuer is trusted for users. An issuer configured only for
agents (the default `use: [agent]`) cannot vouch for a user, and the other way
round.

**Without a user token nothing changes**: `acting_for` stays the caller's
label, and `user_permissions.absent_user` defaults to `allow`.

## Users in policy: `user.*`

The verified user has the same fields as `agent.*`
([AGENT_IDENTITY.md](AGENT_IDENTITY.md#verified-claims-in-policy-agent)) plus
`present`:

| Field | Meaning |
|---|---|
| `present` | a verified user token came with the call |
| `verified`, `method` | as for `agent` (`method` is `oidc`) |
| `id` | the mapped user ID (the new `acting_for`) |
| `issuer`, `issuer_name`, `subject`, `tenant` | from the token and the issuer's mapping |
| `claims` | the user token's claims |

The **absent-user flag** is `context.user_absent` in CEL and Cedar and
`input.user_absent` in Rego: true when no verified user came with the call,
for example an agent running in the background. Route it to a human:

```yaml
rules:
  - id: background-refunds-need-review
    match: "issue_refund"
    when: context.user_absent
    decision: human_review
    reason: "refund with no user present"
```

Claims-based rules work the same way:

```yaml
  - id: contractors-cannot-export
    match: "export_*"
    when: 'user.present && has(user.claims.employment) && user.claims.employment == "contractor"'
    decision: deny
```

Rego reads `input.user`, Cedar `context.user`:

```rego
allow if {
    input.user.present
    "billing" in input.user.claims.groups
}
```

```cedar
permit (principal, action, resource)
when { context.user.present && context.user.claims.groups.contains("billing") };
```

## The intersection: `user_permissions`

A YAML policy says what each user may do in a `user_permissions` section. The
user's roles are read from a claim of their token, and each role lists the
actions it allows and denies, with the same patterns as `roles:`:

```yaml
user_permissions:
  roles_claim: groups        # a list claim, or a space-separated string such as scope;
                             # default "roles"
  roles:
    billing-admins:
      allow: ["issue_refund", "read_*"]
    support:
      allow: ["read_*"]
      deny: ["read_ssn"]
  default: deny              # an action none of the user's roles allows: deny
                             # (default) or human_review
  absent_user: allow         # no verified user: allow (default), human_review or deny
```

The agent's decision (from rules, `agent_scopes`, roles and constraints) is
computed first, then combined with the user's; the stricter wins:

| User | Agent allows (or read_only / compute) | Agent needs review | Agent denies |
|---|---|---|---|
| allows | agent's decision | review | deny |
| needs review (`default: human_review`, `absent_user: human_review`) | review | review | deny |
| denies | deny | deny | deny |

- The user **allows** an action when one of their roles allows it and none of
  their roles denies it: a deny in any role wins over an allow in another.
- A role in the token that `user_permissions.roles` does not list grants
  nothing.
- Confidence, risk, session taint and the MCP tool checks still apply after
  this, and can only make the outcome stricter.
- A call with no verified user gets `absent_user`. A self-reported
  `acting_for` does not count as a verified user.
- Without a `user_permissions` section there is no user layer; rules can still
  read `user.*`.

`user_permissions` applies to YAML policies. A Rego or Cedar policy decides
everything itself: write the intersection with `input.user` /
`context.user`.

## The delegation chain in the audit log

Each authorize event for a call that names a user records who it was made for
and through whom, as `delegation_chain`:

```json
"delegation_chain": [
  {"role": "user",      "id": "ann@acme.test",     "issuer": "https://acme.okta.com/oauth2/default", "verified": true, "source": "token"},
  {"role": "agent",     "id": "planner",           "issuer": "https://agents.acme.test",              "verified": true, "source": "act"},
  {"role": "sub_agent", "id": "billing-sub-agent", "issuer": "https://token.actions.githubusercontent.com", "verified": true, "source": "token"}
]
```

- The first link is the user: from the verified user token (`source:
  token`), or the request's `acting_for` (`source: claimed`, `verified:
  false`).
- Then the agents the user token's RFC 8693 `act` claim names, first delegate
  first (`source: act`: asserted by the user token's issuer).
- Then, for a call made with a delegation token, the agents that delegated it,
  first delegator first (`source: delegation`, with the `token_id` each one
  issued); see [DELEGATION.md](DELEGATION.md).
- Last, the calling agent, with how it was proven (`token`, `registry`,
  `agent_key`, or `claimed`). An `act` entry naming the caller itself is
  merged into this link.
- The first agent is `agent`, any later one `sub_agent`.

The chain is part of the signed receipt
([AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md)). It is left out when the call names
no user and isn't delegated, so those events are unchanged.

## Related

- [AGENT_IDENTITY.md](AGENT_IDENTITY.md): trusted issuers and `agent.*`.
- [IDENTITY_STACK.md](IDENTITY_STACK.md): where Lelu sits next to your IdP.
