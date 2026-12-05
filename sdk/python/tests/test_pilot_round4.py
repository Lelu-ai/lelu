"""Pilot round 4 fixes: agent_authorize payload, decision mapping, and clear
errors for non-JSON and missing-endpoint responses."""

from __future__ import annotations

import json

import pytest
from pytest_httpx import HTTPXMock

from lelu import (
    AgentAuthRequest,
    AgentContext,
    AuthEngineError,
    AuthorizeRequest,
    LeluClient,
)

AUTHORIZE_URL = "http://localhost:8080/v1/agent/authorize"
HINT = (
    "This endpoint may not exist on this server; the hosted cloud "
    "(lelu-ai.com) does not serve the review queue yet."
)
HTML = "<!DOCTYPE html><html><head><title>404</title></head><body>" + "x" * 500 + "</body></html>"


@pytest.fixture
def client() -> LeluClient:
    return LeluClient(base_url="http://localhost:8080")


def _engine_allow(trace_id: str = "t1") -> dict:
    return {
        "allowed": True,
        "requires_human_review": False,
        "reason": "ok",
        "trace_id": trace_id,
        "confidence_used": 0.9,
    }


# ─── agent_authorize payload ─────────────────────────────────────────────────


@pytest.mark.asyncio
async def test_agent_authorize_sends_resource_and_args(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    httpx_mock.add_response(method="POST", url=AUTHORIZE_URL, json=_engine_allow())
    await client.agent_authorize(
        AgentAuthRequest(
            actor="invoice_bot",
            action="approve_refunds",
            resource={"invoice_id": "inv-7"},
            args={"amount": 120},
            context=AgentContext(confidence=0.9, acting_for="user_123", scope="billing"),
        )
    )
    body = json.loads(httpx_mock.get_requests()[0].content)
    assert body == {
        "action": "approve_refunds",
        "actor": "invoice_bot",
        "resource": {"invoice_id": "inv-7"},
        "args": {"amount": 120},
        "confidence": 0.9,
        "acting_for": "user_123",
        "scope": "billing",
    }


@pytest.mark.asyncio
async def test_agent_authorize_context_is_optional(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    httpx_mock.add_response(method="POST", url=AUTHORIZE_URL, json=_engine_allow())
    dec = await client.agent_authorize(AgentAuthRequest(actor="bot", action="read_file"))
    body = json.loads(httpx_mock.get_requests()[0].content)
    assert body == {"action": "read_file", "actor": "bot"}
    assert dec.confidence_used == 0.0


# ─── Decision mapping (matches the TypeScript SDK) ───────────────────────────


@pytest.mark.asyncio
async def test_live_decision_reports_rule_and_latency(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    httpx_mock.add_response(method="POST", url=AUTHORIZE_URL, json=_engine_allow("tr-1"))
    dec = await client.authorize(AuthorizeRequest(tool="read_file"))
    assert dec.rule == "engine"
    assert dec.latency_ms > 0.0
    assert dec.mode == "live"
    assert dec.request_id == "tr-1"


@pytest.mark.asyncio
async def test_agent_authorize_carries_rule_and_latency(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    httpx_mock.add_response(method="POST", url=AUTHORIZE_URL, json=_engine_allow("tr-2"))
    dec = await client.agent_authorize(AgentAuthRequest(actor="bot", action="read_file"))
    assert dec.rule == "engine"
    assert dec.latency_ms > 0.0
    assert dec.trace_id == "tr-2"


# ─── Non-JSON and missing-endpoint responses ─────────────────────────────────


@pytest.mark.asyncio
async def test_html_404_is_a_clear_error(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        status_code=404, text=HTML, headers={"content-type": "text/html; charset=utf-8"}
    )
    with pytest.raises(AuthEngineError) as exc_info:
        await client.get_review("rv-1")
    err = exc_info.value
    assert str(err) == (
        "GET /v1/queue/rv-1 returned HTTP 404 with a non-JSON body "
        f"(text/html; charset=utf-8). {HINT}"
    )
    assert "DOCTYPE" not in str(err)
    assert err.status == 404
    assert err.method == "GET"
    assert err.path == "/v1/queue/rv-1"
    assert err.content_type == "text/html; charset=utf-8"
    assert err.body_preview is not None and len(err.body_preview) == 100
    # The whole page is never kept on the error.
    assert len(err.details) <= 100


@pytest.mark.asyncio
async def test_html_200_is_a_clear_error(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(status_code=200, text=HTML, headers={"content-type": "text/html"})
    with pytest.raises(AuthEngineError) as exc_info:
        await client.list_pending_reviews()
    assert "GET /v1/queue/pending returned HTTP 200 with a non-JSON body (text/html)" in str(
        exc_info.value
    )


@pytest.mark.asyncio
async def test_html_on_an_allowed_status_is_still_an_error(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    # 408 from the long-poll normally carries the pending item as JSON.
    httpx_mock.add_response(status_code=408, text=HTML, headers={"content-type": "text/html"})
    with pytest.raises(AuthEngineError) as exc_info:
        await client.wait_review("rv-2", timeout_ms=10)
    assert str(exc_info.value).startswith("GET /v1/queue/rv-2/wait returned HTTP 408 with a non-JSON body")


@pytest.mark.asyncio
async def test_authorize_html_404(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(status_code=404, text=HTML, headers={"content-type": "text/html"})
    with pytest.raises(AuthEngineError) as exc_info:
        await client.authorize(AuthorizeRequest(tool="read_file"))
    assert str(exc_info.value).startswith(
        "POST /v1/agent/authorize returned HTTP 404 with a non-JSON body (text/html)."
    )


@pytest.mark.asyncio
async def test_json_404_surfaces_the_error_field(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    httpx_mock.add_response(status_code=404, json={"error": "review item not found"})
    with pytest.raises(AuthEngineError) as exc_info:
        await client.get_review("rv-9")
    assert str(exc_info.value) == "GET /v1/queue/rv-9 returned HTTP 404: review item not found"
    assert exc_info.value.status == 404


@pytest.mark.asyncio
async def test_json_501_surfaces_the_error_field(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    httpx_mock.add_response(status_code=501, json={"error": "not implemented"})
    with pytest.raises(AuthEngineError) as exc_info:
        await client.authorize(AuthorizeRequest(tool="read_file"))
    assert str(exc_info.value) == "POST /v1/agent/authorize returned HTTP 501: not implemented"


@pytest.mark.asyncio
async def test_empty_404_names_the_endpoint(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(status_code=404)
    with pytest.raises(AuthEngineError) as exc_info:
        await client.get_review("rv-3")
    assert str(exc_info.value) == f"GET /v1/queue/rv-3 returned HTTP 404. {HINT}"


@pytest.mark.asyncio
async def test_other_json_errors_keep_the_engine_message(
    client: LeluClient, httpx_mock: HTTPXMock
) -> None:
    httpx_mock.add_response(status_code=403, json={"error": "forbidden"})
    with pytest.raises(AuthEngineError) as exc_info:
        await client.list_pending_reviews()
    assert str(exc_info.value) == "forbidden"
    assert exc_info.value.status == 403
