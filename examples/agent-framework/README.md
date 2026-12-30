# Secure Microsoft Agent Framework agents with Lelu

This example puts Lelu in front of every tool call a
[Microsoft Agent Framework](https://github.com/microsoft/agent-framework) agent
makes, using one function middleware. The tools don't change.

```python
agent = Agent(
    client=chat_client,
    tools=[get_invoice, issue_refund, delete_customer],
    middleware=[LeluMiddleware(lelu, actor="billing_agent")],
)
```

[secure_billing_agent.py](secure_billing_agent.py) is the full version. All
options and limits: [integration guide](../../docs/integrations/microsoft-agent-framework.md).

## Run it

You need Python 3.11+ and either `curl` or `wget`. No LLM key is needed.

**1. Start a local Lelu engine** with this folder's [policy.yaml](policy.yaml).
The script downloads the released engine, checks its checksum, and runs it on
`:8088`:

```bash
./start_engine.sh
```

**2. In a second terminal, run the agent:**

```bash
pip install "lelu-agent-auth-sdk[agent-framework]"
python secure_billing_agent.py --scripted
```

`--scripted` replaces the model with a fixed list of tool calls. The agent, its
function-calling loop and the middleware are the real ones.

```
→ get_invoice({'invoice_id': 'INV-1001'})
  ← {"invoice_id": "INV-1001", "customer_id": "CUST-42", "amount": 120.0}

→ delete_customer({'customer_id': 'CUST-42'})
  ← [Lelu] 'delete_customer' was denied. Reason: action "delete_customer" is hard-denied for agent "billing_agent" by pattern "delete_customer"

→ issue_refund({'invoice_id': 'INV-1001', 'amount': 120.0, 'reason': 'Duplicate charge'})
  lelu: tool=issue_refund is waiting for review 2357dfd4-ece8-4941-9576-871dc72acea0
```

**3. Be the reviewer.** In a third terminal, approve or deny the waiting
refund, using the ID it printed:

```bash
python secure_billing_agent.py --approve <review-id>
python secure_billing_agent.py --deny <review-id>
```

After an approval the refund runs. After a denial it doesn't, and the agent gets
`'issue_refund' was not approved. Reason: review was denied`.

This uses a reviewer key that `start_engine.sh` registered. The agent's own key
can't approve.

**4. Let a model choose the calls:**

```bash
pip install agent-framework-openai
export OPENAI_API_KEY=...
python secure_billing_agent.py
```

## Before production

This example uses development settings:

- **The confidence is a fixed number.** `start_engine.sh` sets
  `CONFIDENCE_ALLOW_UNVERIFIED=true` so the engine accepts it.
- **The keys are public.** Use your own random secrets, and keep reviewer keys
  away from agents.
- **Roles match tool names, not arguments.** To review only refunds over $500,
  use a rule's `when:` condition or Rego.

See [what Lelu does not do](../../README.md#what-lelu-does-not-do) for the full
list of limits.
