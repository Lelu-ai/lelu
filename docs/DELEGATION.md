# Delegation between agents

One agent can give another a limited part of its own permissions for a short
time. The engine holds the second agent to that limit on every call made with
the delegation.

> On `main`, not yet in a tagged engine release. Engines before it issue the
> token but do not enforce it.

## Allow it in policy

```yaml
roles:
  finance:
    allow: [read_invoice, read_report]
  reading:
    allow: ["read_*"]

agent_scopes:
  lead:
    inherits: finance
    can_delegate:
      - to: worker
        scoped_to: ["read_invoice"]
        max_ttl_seconds: 300
  worker:
    inherits: reading
```

With no matching `can_delegate` rule the request is refused. `scoped_to` takes
action names or `*` patterns, and a request must name entries exactly as the
rule lists them. A rule that grants no actions is refused.

## Delegate

```bash
curl -X POST "$LELU/v1/agent/delegate" \
  -H "Authorization: Bearer $LEAD_KEY" -H "Content-Type: application/json" \
  -d '{"delegator": "lead", "delegatee": "worker", "scoped_to": ["read_invoice"], "ttl_seconds": 120, "confidence": 0.95}'
```

Give the returned `token` to the sub-agent's process. `DELETE
/v1/tokens/{token_id}` ends the delegation early; the agent key that created it
may do that.

## Use it

The sub-agent authorizes with its own key and sends the token in a header:

```bash
curl -X POST "$LELU/v1/agent/authorize" \
  -H "Authorization: Bearer $WORKER_KEY" \
  -H "X-Lelu-Delegation-Token: $TOKEN" -H "Content-Type: application/json" \
  -d '{"actor": "worker", "action": "read_invoice", "confidence": 0.95}'
```

The call is allowed only when all of these allow it:

1. The sub-agent's own policy, exactly as without the token.
2. The actions granted by every delegation in the chain.
3. The policy of every delegator in the chain, evaluated for this call with its
   arguments. An agent can't lend what it may not do itself.

The strictest answer wins, so a delegation never adds permissions. In the
example, `worker` may read anything by itself, and only invoices under the
delegation.

The delegator's policy is checked on each call and not when the token is
issued, because a rule can depend on the arguments and a policy can change
while the token is live. Three details:

- When the delegator's policy asks for a person, the call goes to review with
  that rule's `approvals_required`. Standing grants and task-aligned
  auto-approve don't cover that review. A rule that holds the call for both
  agents counts once, so grants work as usual.
- When the delegator may only run a `compute` redirect, the call is denied,
  unless the sub-agent's own decision is the same redirect.
- A condition on the delegator's token claims (`agent.claims`) sees no claims.
  Deny and review rules then apply, and allow rules don't.

| Problem with the token | Response |
|---|---|
| Invalid, expired, revoked, or not a delegation token | `401` |
| Issued to another agent or tenant, or for another `acting_for` | `403` |
| Valid, but the action isn't covered | `200` with `allowed: false` and the reason |

## Delegate further

An agent working under a delegation can pass part of it on. It sends its own
`X-Lelu-Delegation-Token` with its delegate request. The new token can't cover
more actions or last longer than the one it was made from, and revoking any
token in the chain ends everything made from it. A chain holds at most five
delegations.

## In the audit log

- `agent:delegate` events carry the `token_id` in `resource`.
- Each delegated call lists the delegators in `delegation_chain`, with
  `source: delegation` and the `token_id`
  ([ON_BEHALF_OF.md](ON_BEHALF_OF.md#the-delegation-chain-in-the-audit-log)).
- When the delegation made a decision stricter, `decision_path.checks` has
  `delegation:deny`, `delegation:review` or `delegation:read_only`.

## Limits

- **A call without the header is an ordinary call.** The engine can't tell that
  it was delegated, so only the agent's own policy limits it. Attach the token
  in the code that calls Lelu, not in something the model controls, and keep
  the sub-agent's own policy narrow.
- **Names must be proven to mean something.** Without
  `LELU_REQUIRE_VERIFIED_ACTOR`, an unproven delegator is accepted and marked
  `verified: false` ([AGENT_IDENTITY.md](AGENT_IDENTITY.md)).
- **Delegating further without the header starts a new chain**, limited by that
  agent's own policy and `can_delegate` rules.
- **An approval outlives the delegation.** A call a person approved can be
  redeemed after the token expires, within the usual approval window.
- **Removing a `can_delegate` rule** stops new delegations. Revoke the tokens
  already issued, or let them expire.
- **Delegations end when the engine restarts**, unless it uses Redis.
- Cedar policies have no `can_delegate`, so with Cedar every delegation is
  refused ([CEDAR.md](CEDAR.md)).
- The SDKs can request a delegation but don't send the header yet.
