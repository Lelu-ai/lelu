# Secure CrewAI agents with Lelu

[CrewAI](https://github.com/crewAIInc/crewAI) agents take real actions through
**Tools** — issue refunds, send emails, run code. The problem: a CrewAI agent
that's been prompt-injected or is simply unsure will still call those tools with
total conviction.

`LeluTool` is a drop-in CrewAI `BaseTool` that **gates every call through Lelu
before it runs**: policy, confidence and risk. The call is allowed, denied, or held
for a person. When it isn't allowed, the tool never runs and the agent receives
the reason as text.

## Usage

```python
from lelu import LeluClient
from lelu.crewai import LeluTool

class RefundTool(LeluTool):
    name: str = "process_refund"
    description: str = "Issue a customer refund."
    actor: str = "invoice_bot"        # matches an agent_scope in your policy
    action: str = "approve_refunds"
    confidence: float = 0.95          # only honored by a local/dev engine, see below

    def _execute(self, invoice_id: str) -> str:
        return f"Refund issued for invoice {invoice_id}."   # only runs if Lelu allows

agent = Agent(role="Finance Assistant", tools=[RefundTool(lelu_client=LeluClient())], ...)
```

You subclass `LeluTool` and implement **`_execute()`** instead of `_run()`.
CrewAI calls `_run()`, which Lelu intercepts.

## What the agent gets back

The gating logic is covered by [`tests/test_crewai.py`](../../sdk/python/tests/test_crewai.py):

| Lelu decision | `LeluTool` returns | Effect on the crew |
|---|---|---|
| **allow** | the real `_execute()` result | the action happens |
| **deny** | `"[Lelu] Action '…' was denied … Reason: …"` | tool never runs; the LLM sees the reason and self-corrects |
| **human_review** | `"[Lelu] Action '…' is queued for human review …"` | tool never runs; the agent is told a person must approve |
| (set `throw_on_deny=True`) | raises `PermissionDeniedError` | hard stop |

With the quickstart policy, the refund above goes to **human review** even at
`confidence=0.95`: refunds are high-criticality, and the engine never lets those
run without a person by default. At `confidence=0.30` it is denied
(`"confidence 30% is below hard-deny threshold (50%)"`). A low-risk action such as
`read_invoices` at `0.95` is allowed.

### Limits

- **`LeluTool` does not run the refund after a person approves it.** It returns the
  "queued for human review" text and stops there. To wait for the answer and then run
  the exact call that was approved, call `authorize()` and `wait_and_redeem()` from
  the SDK inside your own `BaseTool`.
- **`LeluTool` does not send the tool's arguments to the engine**, so rules on
  arguments (such as a refund amount) and the prompt-injection screen don't see them.
  Calling `authorize()` with `args=` does send them.
- **A plain `confidence` number is ignored by a production engine**, which then denies
  the call by default. The quickstart engine accepts it
  (`CONFIDENCE_ALLOW_UNVERIFIED=true`).

## Run it

```bash
pip install crewai lelu-agent-auth-sdk
# start a Lelu engine on :8088 (see ../quickstart) and set an LLM key:
export OPENAI_API_KEY=...
python secure_refund_agent.py
```

As written, the refund is held for human review. To watch it be denied, lower
`confidence` below 0.50.

## Policy

The `actor` / `action` map to your Lelu policy (see
[../quickstart/policy.yaml](../quickstart/policy.yaml)): `invoice_bot` has
`approve_refunds`, but the engine sends high-criticality actions to human review
whatever the confidence, unless it runs with `RISK_HIGH_CRITICALITY_FLOOR=allow`.
Below 0.50 confidence they are denied. Tune the thresholds in that file.
