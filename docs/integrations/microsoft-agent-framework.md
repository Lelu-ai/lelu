# Lelu for Microsoft Agent Framework (Python)

`LeluMiddleware` is a function middleware for
[Microsoft Agent Framework](https://github.com/microsoft/agent-framework). It
checks each tool call's name and arguments with Lelu before the tool runs, and
can hold a call until a person approves it. Every decision goes to Lelu's
signed, hash-chained audit log.

- Package: `pip install "lelu-agent-auth-sdk[agent-framework]"` (Python 3.11+)
- Runnable example: [examples/agent-framework](../../examples/agent-framework)
- Issues: https://github.com/Lelu-ai/lelu/issues/new/choose

## Quick start

Run the engine locally. No account or configuration needed:

```bash
npx -y lelu-mcp start
```

Add the middleware to your agent:

```python
from agent_framework import Agent
from lelu import LeluClient
from lelu.agent_framework import LeluMiddleware

agent = Agent(
    client=chat_client,
    tools=[get_invoice, issue_refund],
    middleware=[LeluMiddleware(LeluClient(), actor="billing_agent")],
)
```

`LeluClient()` finds the local engine. Its policy is `~/.lelu/policy.yaml`; add
your agent and tool names there. To use another engine, pass
`base_url` and `api_key`, or set `LELU_BASE_URL` and `LELU_API_KEY`.

**Put `LeluMiddleware` last in the list.** Function middleware runs in order,
so anything after it could change the arguments Lelu authorized. If that
happens, the integration logs an error, but the tool has already run.

## What each decision does

| Lelu decision | Effect |
|---|---|
| `allow` | The tool runs. |
| `deny` | The tool doesn't run. The model gets the reason as the tool result, so it can explain or try something else. |
| `human_review` | The run waits for a reviewer. After approval, Lelu checks that this is the exact call that was approved, then the tool runs. |
| `compute` | The tool doesn't run. The model is told which safer tool to use, and that call is checked too. |

## Human review

By default the run waits up to 300 seconds. If nobody decides, the call is
blocked.

```python
LeluMiddleware(client, actor="billing_agent", review_timeout=60)     # wait up to a minute
LeluMiddleware(client, actor="billing_agent", on_review="deny")      # block now, don't wait
```

With `on_review="deny"` the model gets the review ID. A later attempt at the
same call starts a new review.

Set `LELU_REVIEWER_KEYS` on the engine so that only a reviewer can approve.
Without it, the agent's own key can.

This is separate from Agent Framework's own tool approval. A tool with
`approval_mode="always_require"` asks through the framework first, and Lelu
checks the call after that. Use `"never_require"` on tools where Lelu should
decide whether a person is needed.

## Options

| Option | Default | Meaning |
|---|---|---|
| `action_for` | tool name | `(tool_name, arguments)` → the action your policy checks |
| `confidence_for` | none | `(tool_name, arguments)` → the model's confidence, 0.0 to 1.0 |
| `acting_for` | none | The user the agent is acting for |
| `on_review` | `"wait"` | `"wait"` or `"deny"` |
| `review_timeout` | `300` | Seconds to wait for a reviewer |
| `fail_open` | `False` | Run the call if the engine can't be reached for the first check |

Without `confidence_for`, no confidence is sent. What happens then depends on
the engine:

- `npx -y lelu-mcp start` goes by your policy, and sends high-risk actions and
  anything the policy doesn't name to review.
- An engine you deploy yourself **denies the call** unless you set
  `CONFIDENCE_MISSING_MODE` to `review` or `read_only`.

A plain number is only a claim by the caller, so a deployed engine ignores it
unless `CONFIDENCE_ALLOW_UNVERIFIED=true`.

## When something fails

The call is blocked if the engine can't be reached, the approval can't be
checked, a callback raises, or the arguments can't be shown as JSON.
`fail_open=True` changes only the first case.

## Limits

- It covers tools Agent Framework runs in your process: function tools and
  local MCP tools. Tools the model provider runs on its side never reach
  function middleware.
- Waiting for review holds the run open. For approvals that take hours, use
  `on_review="deny"`.
- Python only. There is no .NET package.
