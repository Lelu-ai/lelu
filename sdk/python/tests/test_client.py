"""Tests for the Python SDK — LeluClient."""

from __future__ import annotations

from types import SimpleNamespace

import pytest
import httpx
from pytest_httpx import HTTPXMock

from lelu import (
    AuthDecision,
    AgentAuthRequest,
    AgentContext,
    AuthEngineError,
    AuthorizeRequest,
    DelegateScopeRequest,
    LeluClient,
    MintTokenRequest,
    RedeemResult,
    RegisterAgentRequest,
    ReviewItem,
)


# ─── Fixtures ─────────────────────────────────────────────────────────────────


@pytest.fixture
def client() -> LeluClient:
    return LeluClient(base_url="http://localhost:8080")


def _authorize_response(decision: str = "allow", reason: str = "ok", req_id: str = "req-1") -> dict:
    """Build the engine's /v1/agent/authorize response shape from a decision string."""
    return {
        # The engine sends allowed: true with compute: true.
        "allowed": decision in ("allow", "compute"),
        "requires_human_review": decision == "human_review",
        "compute": decision == "compute",
        "reason": reason,
        "trace_id": req_id,
        "confidence_used": 0,
    }


# ─── POST /v1/agent/authorize ─────────────────────────────────────────────────


@pytest.mark.asyncio
async def test_authorize_allowed(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=_authorize_response(decision="allow", req_id="t1"),
    )
    dec = await client.authorize(AuthorizeRequest(tool="approve_refunds"))
    assert dec.allowed is True
    assert dec.request_id == "t1"


@pytest.mark.asyncio
async def test_authorize_denied(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=_authorize_response(decision="deny", reason="denied", req_id="t2"),
    )
    dec = await client.authorize(AuthorizeRequest(tool="delete_invoices"))
    assert dec.allowed is False
    assert dec.requires_human_review is False


@pytest.mark.asyncio
async def test_authorize_human_review(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=_authorize_response(decision="human_review", reason="needs approval", req_id="t3"),
    )
    dec = await client.authorize(AuthorizeRequest(tool="wire_transfer"))
    assert dec.allowed is False
    assert dec.requires_human_review is True


@pytest.mark.asyncio
async def test_authorize_compute(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    response = _authorize_response(decision="compute", reason="Redirected to sandbox", req_id="t-compute")
    response["safe_tool"] = "write_file"
    response["safe_args"] = {"path": "/tmp/sandbox/config.yaml", "sandboxed": True}
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=response,
    )
    dec = await client.authorize(AuthorizeRequest(tool="write_file", args={"path": "/prod/config.yaml"}))
    assert dec.decision == "compute"
    assert dec.computed is True
    assert dec.allowed is False
    assert dec.requires_human_review is False
    assert dec.safe_tool == "write_file"
    assert dec.safe_args == {"path": "/tmp/sandbox/config.yaml", "sandboxed": True}


@pytest.mark.asyncio
async def test_authorize_reads_redirect_sent_with_allowed_false(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    # #115: current engines send redirect with allowed: false. The older
    # fields still arrive for one release; the redirect wins.
    response = _authorize_response(decision="deny", reason="redirected", req_id="t-redirect")
    response["redirect"] = {"tool": "refund_sandbox", "args": {"amount": 0}}
    response["compute"] = True
    response["safe_tool"] = "stale_tool"
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=response,
    )
    dec = await client.authorize(AuthorizeRequest(tool="refund"))
    assert dec.decision == "compute"
    assert dec.computed is True
    assert dec.allowed is False
    assert dec.safe_tool == "refund_sandbox"
    assert dec.safe_args == {"amount": 0}


@pytest.mark.asyncio
async def test_authorize_downgraded_write_is_deny(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    # #114: a read_only downgrade of a write comes back as allowed: false.
    response = _authorize_response(decision="deny", reason="read_only", req_id="t-ro")
    response["downgraded_scope"] = "read_only"
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=response,
    )
    dec = await client.authorize(AuthorizeRequest(tool="send_email"))
    assert dec.decision == "deny"
    assert dec.allowed is False
    assert dec.downgraded_scope == "read_only"


@pytest.mark.asyncio
@pytest.mark.parametrize("safe_tool", [None, "", "   "])
async def test_authorize_compute_without_safe_tool_is_deny(
    client: LeluClient, httpx_mock: HTTPXMock, safe_tool: str | None
) -> None:
    response = _authorize_response(decision="compute", reason="redirect rule matched", req_id="t-nosafe")
    if safe_tool is not None:
        response["safe_tool"] = safe_tool
    response["safe_args"] = {"amount": 0}
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=response,
    )
    dec = await client.authorize(AuthorizeRequest(tool="refund"))
    assert dec.decision == "deny"
    assert dec.allowed is False
    assert dec.computed is False
    assert "compute decision without a safe tool" in dec.reason
    assert "redirect rule matched" in dec.reason
    assert dec.safe_tool is None
    assert dec.safe_args is None


@pytest.mark.asyncio
async def test_authorize_deny_drops_echoed_safe_tool(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    response = _authorize_response(decision="deny", reason="denied", req_id="t-deny")
    response["safe_tool"] = "refund_sandbox"
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=response,
    )
    dec = await client.authorize(AuthorizeRequest(tool="refund"))
    assert dec.decision == "deny"
    assert dec.safe_tool is None


@pytest.mark.asyncio
async def test_authorize_http_error(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(status_code=500, json={"error": "internal server error"})
    with pytest.raises(AuthEngineError) as exc_info:
        await client.authorize(AuthorizeRequest(tool="some_tool"))
    assert exc_info.value.status == 500


# ─── agent_authorize (wrapper around /v1/agent/authorize) ─────────────────────


@pytest.mark.asyncio
async def test_agent_authorize_full_confidence(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=_authorize_response(decision="allow", req_id="t4"),
    )
    dec = await client.agent_authorize(
        AgentAuthRequest(
            actor="invoice_bot",
            action="approve_refunds",
            context=AgentContext(confidence=0.95, acting_for="user_123"),
        )
    )
    assert dec.allowed is True
    assert dec.requires_human_review is False
    assert dec.confidence_used == pytest.approx(0.95)


@pytest.mark.asyncio
async def test_authorize_forwards_session_id(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    import json

    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=_authorize_response(decision="allow", req_id="t-session"),
    )
    await client.authorize(AuthorizeRequest(tool="http_post", context=AgentContext(session_id="run-42")))
    body = json.loads(httpx_mock.get_requests()[0].content)
    assert body["session_id"] == "run-42"


@pytest.mark.asyncio
async def test_agent_authorize_forwards_actor(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    import json

    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=_authorize_response(decision="allow", req_id="t-actor"),
    )
    await client.agent_authorize(
        AgentAuthRequest(
            actor="invoice_bot",
            action="approve_refunds",
            context=AgentContext(confidence=0.95),
        )
    )
    body = json.loads(httpx_mock.get_requests()[0].content)
    assert body["actor"] == "invoice_bot"
    assert body["action"] == "approve_refunds"


@pytest.mark.asyncio
async def test_agent_authorize_human_review(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=_authorize_response(decision="human_review", reason="requires human approval", req_id="t5"),
    )
    dec = await client.agent_authorize(
        AgentAuthRequest(
            actor="invoice_bot",
            action="approve_refunds",
            context=AgentContext(confidence=0.80),
        )
    )
    assert dec.requires_human_review is True
    assert dec.allowed is False


@pytest.mark.asyncio
async def test_agent_authorize_denied(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=_authorize_response(decision="deny", reason="denied by policy", req_id="t6"),
    )
    dec = await client.agent_authorize(
        AgentAuthRequest(
            actor="invoice_bot",
            action="approve_refunds",
            context=AgentContext(confidence=0.65),
        )
    )
    assert dec.allowed is False
    assert dec.requires_human_review is False


def test_agent_context_validates_confidence_range() -> None:
    with pytest.raises(Exception):
        AgentContext(confidence=1.5)


# ─── POST /v1/tokens/mint ─────────────────────────────────────────────────────


@pytest.mark.asyncio
async def test_mint_token(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    import time
    expires_at = int(time.time()) + 60
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/tokens/mint",
        json={"token": "jwt.token.here", "token_id": "tid1", "expires_at": expires_at},
    )
    result = await client.mint_token(MintTokenRequest(scope="invoice_bot", acting_for="user_123"))
    assert result.token == "jwt.token.here"
    assert result.token_id == "tid1"


# ─── DELETE /v1/tokens/{id} ───────────────────────────────────────────────────


@pytest.mark.asyncio
async def test_revoke_token(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="DELETE",
        url="http://localhost:8080/v1/tokens/tid1",
        json={"success": True},
    )
    result = await client.revoke_token("tid1")
    assert result.success is True


# ─── GET /healthz ─────────────────────────────────────────────────────────────


@pytest.mark.asyncio
async def test_is_healthy_true(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        url="http://localhost:8080/healthz",
        json={"status": "ok"},
    )
    assert await client.is_healthy() is True


@pytest.mark.asyncio
async def test_is_healthy_false_on_error(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_exception(httpx.ConnectError("refused"))
    assert await client.is_healthy() is False


# ─── Context manager ──────────────────────────────────────────────────────────


@pytest.mark.asyncio
async def test_context_manager(httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        url="http://localhost:8080/healthz",
        json={"status": "ok"},
    )
    # Explicit base_url so zero-config discovery of a real local engine
    # can never redirect this test away from the mock.
    async with LeluClient(base_url="http://localhost:8080") as lelu:
        assert await lelu.is_healthy() is True


# ─── POST /v1/agent/delegate ─────────────────────────────────────────────────


@pytest.mark.asyncio
async def test_delegate_scope(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    import time

    expires_at = int(time.time()) + 120
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/delegate",
        json={
            "token": "child.jwt.token",
            "token_id": "dtid1",
            "expires_at": expires_at,
            "delegator": "orchestrator_agent",
            "delegatee": "research_agent",
            "granted_scopes": ["research"],
            "trace_id": "td1",
        },
    )
    result = await client.delegate_scope(
        DelegateScopeRequest(
            delegator="orchestrator_agent",
            delegatee="research_agent",
            scoped_to=["research"],
            confidence=0.92,
        )
    )
    assert result.token == "child.jwt.token"
    assert result.token_id == "dtid1"
    assert result.delegator == "orchestrator_agent"
    assert result.delegatee == "research_agent"
    assert result.granted_scopes == ["research"]
    assert result.trace_id == "td1"


@pytest.mark.asyncio
async def test_delegate_scope_http_error(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/delegate",
        status_code=403,
        json={"error": "delegation denied by policy"},
    )
    with pytest.raises(AuthEngineError) as exc_info:
        await client.delegate_scope(
            DelegateScopeRequest(
                delegator="orchestrator_agent",
                delegatee="research_agent",
            )
        )
    assert exc_info.value.status == 403


def test_delegate_scope_validates_confidence_range() -> None:
    with pytest.raises(Exception):
        DelegateScopeRequest(
            delegator="orch",
            delegatee="bot",
            confidence=1.5,
        )


# ─── Approval redemption (POST /v1/queue/{id}/redeem) ─────────────────────────
#
# Waiting for "approved" only tells you a reviewer said yes to something.
# Redemption is what binds that yes to the request you then execute.


@pytest.mark.asyncio
async def test_redeem_review_allowed(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/queue/rev-1/redeem",
        json={"allowed": True, "reason": "payload matches the approved request",
              "review_id": "rev-1", "trace_id": "tr-1"},
    )
    res = await client.redeem_review("rev-1", AuthorizeRequest(tool="approve_refunds"))
    assert res.allowed is True
    assert res.review_id == "rev-1"


@pytest.mark.asyncio
async def test_redeem_review_refusal_is_a_result_not_an_exception(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    # The engine answers a mismatched payload with 403 and a reason. That's an
    # answer, not a transport failure — the caller shouldn't have to catch an
    # exception to learn their payload changed.
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/queue/rev-1/redeem",
        status_code=403,
        json={"allowed": False, "reason": "payload does not match what was approved",
              "review_id": "rev-1", "trace_id": "tr-2"},
    )
    res = await client.redeem_review("rev-1", AuthorizeRequest(tool="approve_refunds"))
    assert res.allowed is False
    assert "does not match" in res.reason


@pytest.mark.asyncio
async def test_redeem_sends_the_same_body_as_authorize(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    # The engine fingerprints this body to bind the approval. If authorize and
    # redeem serialised it differently, an untouched request would fail
    # redemption for reasons invisible to the caller — so they must match.
    req = AuthorizeRequest(
        tool="approve_refunds",
        actor="invoice_bot",
        args={"amount_usd": 100},
        resource={"invoice": "INV-1"},
    )
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        json=_authorize_response(decision="human_review", req_id="rev-9"),
    )
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/queue/rev-9/redeem",
        json={"allowed": True, "reason": "ok", "review_id": "rev-9", "trace_id": "t"},
    )

    await client.authorize(req)
    await client.redeem_review("rev-9", req)

    requests = httpx_mock.get_requests()
    authorize_body = requests[0].read()
    redeem_body = requests[1].read()
    assert authorize_body == redeem_body


@pytest.mark.asyncio
async def test_wait_and_redeem_approved(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="GET",
        url="http://localhost:8080/v1/queue/rev-2/wait?timeout_ms=30000",
        json={"id": "rev-2", "status": "approved", "actor": "invoice_bot"},
    )
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/queue/rev-2/redeem",
        json={"allowed": True, "reason": "ok", "review_id": "rev-2", "trace_id": "t"},
    )
    res = await client.wait_and_redeem("rev-2", AuthorizeRequest(tool="approve_refunds"))
    assert res.allowed is True


@pytest.mark.asyncio
async def test_wait_and_redeem_still_pending_does_not_redeem(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    # Only the wait is mocked. If wait_and_redeem tried to redeem an
    # unresolved review, the missing mock would surface it.
    httpx_mock.add_response(
        method="GET",
        url="http://localhost:8080/v1/queue/rev-3/wait?timeout_ms=1",
        status_code=408,
        json={"id": "rev-3", "status": "pending", "actor": "invoice_bot"},
    )
    res = await client.wait_and_redeem(
        "rev-3", AuthorizeRequest(tool="approve_refunds"), timeout_ms=0
    )
    assert res.allowed is False
    assert "pending" in res.reason


@pytest.mark.asyncio
async def test_wait_and_redeem_denied_does_not_redeem(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    httpx_mock.add_response(
        method="GET",
        url="http://localhost:8080/v1/queue/rev-4/wait?timeout_ms=30000",
        json={"id": "rev-4", "status": "denied", "actor": "invoice_bot"},
    )
    res = await client.wait_and_redeem("rev-4", AuthorizeRequest(tool="approve_refunds"))
    assert res.allowed is False
    assert "denied" in res.reason


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("resolves_on_poll", "polls", "allowed"),
    [(3, [30_000, 30_000, 30_000], True), (None, [30_000, 30_000, 30_000, 5_000], False)],
)
async def test_wait_and_redeem_polls_until_the_callers_deadline(
    client: LeluClient,
    monkeypatch: pytest.MonkeyPatch,
    resolves_on_poll: int | None,
    polls: list[int],
    allowed: bool,
) -> None:
    # The engine caps one wait at 60s, so a longer timeout_ms needs several.
    clock = 1000.0
    seen: list[int] = []

    async def fake_wait(review_id: str, timeout_ms: int = 30_000) -> ReviewItem:
        nonlocal clock
        seen.append(timeout_ms)
        clock += timeout_ms / 1000
        status = "approved" if len(seen) == resolves_on_poll else "pending"
        return ReviewItem(id=review_id, status=status, actor="invoice_bot")

    async def fake_redeem(review_id: str, req: AuthorizeRequest) -> RedeemResult:
        return RedeemResult(allowed=True, reason="ok", review_id=review_id)

    monkeypatch.setattr("auth_pe.client.time", SimpleNamespace(monotonic=lambda: clock))
    monkeypatch.setattr(client, "wait_review", fake_wait)
    monkeypatch.setattr(client, "redeem_review", fake_redeem)

    res = await client.wait_and_redeem(
        "rev-5", AuthorizeRequest(tool="approve_refunds"), timeout_ms=95_000
    )
    assert seen == polls
    assert res.allowed is allowed
    if not allowed:
        assert res.reason == "still pending after 95000ms"


# ─── Review handle resolution ─────────────────────────────────────────────────
#
# A decision carries request_id (trace) and review_id (queue key). Reaching for
# "the request's ID" gets the wrong one, and the only symptom is a redemption
# that mysteriously fails. Accepting the decision object removes the choice.


def _human_review_decision(review_id: str | None = "rev-1") -> AuthDecision:
    return AuthDecision(
        request_id="trace-not-a-review-handle",
        tool="approve_refunds",
        decision="human_review",
        reason="queued",
        rule="r",
        latency_ms=1.0,
        mode="live",
        timestamp="2026-01-01T00:00:00Z",
        review_id=review_id,
    )


@pytest.mark.asyncio
async def test_redeem_accepts_the_decision_object(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    # The URL asserts it used review_id, not request_id: a mock registered for
    # /rev-1/redeem simply won't match if the trace ID leaked through.
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/queue/rev-1/redeem",
        json={"allowed": True, "reason": "ok", "review_id": "rev-1", "trace_id": "t"},
    )
    res = await client.redeem_review(
        _human_review_decision(), AuthorizeRequest(tool="approve_refunds")
    )
    assert res.allowed is True


@pytest.mark.asyncio
async def test_redeem_still_accepts_a_raw_review_id(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/queue/rev-7/redeem",
        json={"allowed": True, "reason": "ok", "review_id": "rev-7", "trace_id": "t"},
    )
    res = await client.redeem_review("rev-7", AuthorizeRequest(tool="approve_refunds"))
    assert res.allowed is True


@pytest.mark.asyncio
async def test_redeem_rejects_a_decision_with_no_review_id() -> None:
    # An "allow" decision was never queued, so there's nothing to redeem.
    # Failing here beats sending an empty path segment to the engine.
    client = LeluClient(base_url="http://localhost:8080")
    with pytest.raises(ValueError, match="no review_id"):
        await client.redeem_review(
            _human_review_decision(review_id=None), AuthorizeRequest(tool="x")
        )
    await client.aclose()


def _engine_agent() -> dict:
    """Mirrors RegisteredAgent in engine/internal/identity/registry.go."""
    return {
        "id": "agent-1",
        "tenant_id": "default",
        "name": "invoice_bot",
        "description": "Processes invoices",
        "agent_type": "autonomous",
        "owner_email": "owner@example.com",
        "status": "active",
        "scopes": ["read:invoices"],
        "metadata": {"team": "billing"},
        "created_at": "2026-11-04T01:00:00Z",
        "updated_at": "2026-11-04T02:00:00Z",
    }


def _assert_is_engine_agent(agent) -> None:
    assert agent.id == "agent-1"
    assert agent.tenant_id == "default"
    assert agent.agent_type == "autonomous"
    assert agent.owner_email == "owner@example.com"
    assert agent.status == "active"
    assert agent.scopes == ["read:invoices"]
    assert agent.metadata == {"team": "billing"}
    assert agent.created_at.year == 2026


@pytest.mark.asyncio
async def test_register_agent_parses_engine_response(httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        url="http://localhost:8080/v1/agents", method="POST", json=_engine_agent(), status_code=201
    )
    async with LeluClient(base_url="http://localhost:8080") as client:
        agent = await client.register_agent(RegisterAgentRequest(name="invoice_bot"))
    _assert_is_engine_agent(agent)


@pytest.mark.asyncio
async def test_get_agent_parses_engine_response(httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(url="http://localhost:8080/v1/agents/agent-1", json=_engine_agent())
    async with LeluClient(base_url="http://localhost:8080") as client:
        agent = await client.get_agent("agent-1")
    _assert_is_engine_agent(agent)


@pytest.mark.asyncio
async def test_list_agents_parses_engine_response(httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        url="http://localhost:8080/v1/agents", json={"agents": [_engine_agent()], "count": 1}
    )
    async with LeluClient(base_url="http://localhost:8080") as client:
        agents = await client.list_agents()
    assert len(agents) == 1
    _assert_is_engine_agent(agents[0])
