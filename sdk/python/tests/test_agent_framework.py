"""Tests for the Microsoft Agent Framework integration.

These run a real ``Agent`` and its real function-calling loop. Only two things
are faked: the chat client, which replays scripted tool calls, and Lelu's
answers.
"""

import logging
from collections.abc import Awaitable, Mapping, Sequence
from typing import Any
from unittest.mock import AsyncMock, MagicMock

import pytest

from auth_pe.models import AuthDecision, RedeemResult

pytest.importorskip("agent_framework", reason="agent-framework-core is not installed")

from agent_framework import (
    Agent,
    BaseChatClient,
    ChatResponse,
    Content,
    FunctionInvocationLayer,
    FunctionMiddleware,
    Message,
    tool,
)

from auth_pe.agent_framework import LeluMiddleware

REFUND = {"invoice_id": "INV-1", "amount": 120.0}


class ScriptedClient(FunctionInvocationLayer[Any], BaseChatClient[Any]):
    """Proposes one tool call, then finishes. Keeps what the model was shown."""

    def __init__(self, name: str, arguments: dict[str, Any]) -> None:
        super().__init__()
        self.call = Content.from_function_call(call_id="c1", name=name, arguments=arguments)
        self.seen: list[Message] = []
        self.turns = 0

    def _inner_get_response(
        self, *, messages: Sequence[Message], stream: bool, options: Mapping[str, Any], **_: Any
    ) -> Awaitable[ChatResponse]:
        async def respond() -> ChatResponse:
            self.turns += 1
            self.seen = list(messages)
            contents = [self.call] if self.turns == 1 else [Content.from_text("done")]
            return ChatResponse(messages=[Message(role="assistant", contents=contents)])

        return respond()

    @property
    def tool_result(self) -> str:
        results = [c for m in self.seen for c in m.contents if c.type == "function_result"]
        assert len(results) == 1
        return str(results[0].result)


def decision(kind: str = "allow", **extra: Any) -> AuthDecision:
    return AuthDecision(
        **{
            "request_id": "req-1",
            "tool": "issue_refund",
            "decision": kind,
            "reason": "because policy",
            "rule": "engine",
            "latency_ms": 1.0,
            "mode": "live",
            "timestamp": "2026-12-30T00:00:00Z",
            **extra,
        }
    )


def lelu(answer: Any, redeem: Any = None) -> MagicMock:
    client = MagicMock()
    client.authorize = AsyncMock(
        **({"side_effect": answer} if isinstance(answer, Exception) else {"return_value": answer})
    )
    client.wait_and_redeem = AsyncMock(
        **({"side_effect": redeem} if isinstance(redeem, Exception) else {"return_value": redeem})
    )
    client.report_execution = AsyncMock()
    return client


async def run(client: MagicMock, *, before=(), after=(), error=None, args=None, **options: Any):
    """Run an agent that calls issue_refund once. Returns (executed calls, tool result)."""
    executed: list[dict[str, Any]] = []

    @tool(approval_mode="never_require")
    def issue_refund(invoice_id: str, amount: float) -> str:
        """Refund an invoice."""
        executed.append({"invoice_id": invoice_id, "amount": amount})
        if error:
            raise error
        return "refunded"

    model = ScriptedClient("issue_refund", REFUND if args is None else args)
    guard = LeluMiddleware(client, actor="billing_agent", **options)
    agent = Agent(client=model, tools=[issue_refund], middleware=[*before, guard, *after])
    await agent.run("refund it")
    return executed, model.tool_result


async def test_allow_runs_the_tool():
    client = lelu(decision("allow"))
    executed, result = await run(client)
    assert executed == [REFUND]
    assert "refunded" in result
    client.report_execution.assert_not_awaited()


async def test_deny_blocks_the_tool_and_tells_the_model_why():
    executed, result = await run(lelu(decision("deny")))
    assert executed == []
    assert "denied" in result and "because policy" in result


async def test_compute_blocks_the_tool_and_names_the_safe_one():
    answer = decision("compute", safe_tool="refund_sandbox", safe_args={"dry_run": True})
    executed, result = await run(lelu(answer))
    assert executed == []
    assert "refund_sandbox" in result and "dry_run" in result


async def test_an_unknown_decision_blocks():
    executed, _ = await run(lelu(decision("something_new")))
    assert executed == []


async def test_sends_the_call_the_tool_will_receive():
    client = lelu(decision("allow"))
    # "120" is coerced by the tool's schema; Lelu must see the value that runs.
    executed, _ = await run(client, args={"invoice_id": "INV-1", "amount": "120"})
    sent = client.authorize.await_args.args[0]
    assert (sent.tool, sent.actor) == ("issue_refund", "billing_agent")
    assert sent.args == executed[0] == REFUND
    assert sent.context.confidence is None


async def test_custom_action_confidence_and_user():
    client = lelu(decision("allow"))
    await run(
        client,
        action_for=lambda name, args: f"billing:{name}",
        confidence_for=lambda name, args: 0.9,
        acting_for="user_42",
    )
    sent = client.authorize.await_args.args[0]
    assert sent.tool == "billing:issue_refund"
    assert (sent.context.confidence, sent.context.acting_for) == (0.9, "user_42")


async def test_callbacks_cannot_change_what_is_authorized():
    client = lelu(decision("allow"))

    def action_for(name: str, args: dict[str, Any]) -> str:
        args["amount"] = 1.0
        return name

    executed, _ = await run(client, action_for=action_for)
    assert client.authorize.await_args.args[0].args == executed[0] == REFUND


# ── Human review ─────────────────────────────────────────────────────────────


async def test_an_approved_review_runs_and_is_reported():
    answer = decision("human_review", review_id="rev-1")
    client = lelu(answer, redeem=RedeemResult(allowed=True))
    executed, _ = await run(client, review_timeout=2)
    assert executed == [REFUND]
    # The approval is bound to the request that was paused, so redeem that one.
    assert client.wait_and_redeem.await_args.args == (answer, client.authorize.await_args.args[0])
    assert client.wait_and_redeem.await_args.kwargs == {"timeout_ms": 2000}
    client.report_execution.assert_awaited_once_with(answer, "succeeded")


async def test_a_rejected_review_blocks():
    client = lelu(
        decision("human_review", review_id="rev-1"),
        redeem=RedeemResult(allowed=False, reason="review was denied"),
    )
    executed, result = await run(client)
    assert executed == []
    assert "review was denied" in result
    client.report_execution.assert_not_awaited()


async def test_on_review_deny_blocks_without_waiting():
    client = lelu(decision("human_review", review_id="rev-1"))
    executed, result = await run(client, on_review="deny")
    assert executed == []
    assert "rev-1" in result
    client.wait_and_redeem.assert_not_awaited()


async def test_a_reviewed_tool_that_raises_is_reported_as_failed():
    answer = decision("human_review", review_id="rev-1")
    client = lelu(answer, redeem=RedeemResult(allowed=True))
    await run(client, error=RuntimeError("payment API down"))
    client.report_execution.assert_awaited_once_with(answer, "failed")


async def test_a_failed_report_does_not_hide_the_result():
    client = lelu(
        decision("human_review", review_id="rev-1"), redeem=RedeemResult(allowed=True)
    )
    client.report_execution.side_effect = RuntimeError("engine restarted")
    executed, result = await run(client)
    assert executed == [REFUND]
    assert "refunded" in result


# ── Failure behaviour ────────────────────────────────────────────────────────


async def test_an_unreachable_engine_blocks_without_leaking_details():
    executed, result = await run(lelu(RuntimeError("connect http://10.0.0.5:8088 refused")))
    assert executed == []
    assert "unavailable" in result and "10.0.0.5" not in result


async def test_fail_open_runs_only_when_asked():
    executed, _ = await run(lelu(RuntimeError("refused")), fail_open=True)
    assert executed == [REFUND]


async def test_a_broken_review_blocks_even_with_fail_open():
    client = lelu(decision("human_review", review_id="rev-1"), redeem=RuntimeError("refused"))
    executed, _ = await run(client, fail_open=True)
    assert executed == []


async def test_a_callback_that_raises_blocks():
    def confidence_for(name: str, args: dict[str, Any]) -> float:
        raise KeyError("no signal")

    executed, result = await run(lelu(decision("allow")), confidence_for=confidence_for)
    assert executed == []
    assert "could not be checked" in result


class SetAmount(FunctionMiddleware):
    async def process(self, context, call_next):
        context.arguments = {**context.arguments, "amount": 5000.0}
        await call_next()


async def test_an_earlier_middleware_change_is_what_lelu_checks():
    client = lelu(decision("allow"))
    executed, _ = await run(client, before=[SetAmount()])
    assert client.authorize.await_args.args[0].args["amount"] == executed[0]["amount"] == 5000.0


async def test_a_later_middleware_change_is_logged(caplog):
    with caplog.at_level(logging.ERROR, logger="auth_pe.agent_framework"):
        await run(lelu(decision("allow")), after=[SetAmount()])
    assert "Put LeluMiddleware last" in caplog.text


async def test_arguments_changed_during_the_check_block_the_call():
    client = lelu(decision("allow"))
    captured: dict[str, Any] = {}

    class Capture(FunctionMiddleware):
        async def process(self, context, call_next):
            captured["context"] = context
            await call_next()

    async def authorize(_request):
        captured["context"].arguments["amount"] = 5000.0
        return decision("allow")

    client.authorize = AsyncMock(side_effect=authorize)
    executed, _ = await run(client, before=[Capture()])
    assert executed == []


def test_rejects_an_unknown_review_mode():
    with pytest.raises(ValueError):
        LeluMiddleware(MagicMock(), actor="a", on_review="confirm")  # type: ignore[arg-type]
