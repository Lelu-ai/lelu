"""Standing grants, quorum approvals and execution receipts."""

from __future__ import annotations

import json

import httpx
import pytest
from pytest_httpx import HTTPXMock

from lelu import AuthEngineError, AuthorizeRequest, LeluClient, StandingGrant

BASE = "http://localhost:8080"

GRANT = {
    "id": "g-1",
    "actor": "bot",
    "actor_verified": False,
    "action": "send_email",
    "scope": "action",
    "review_id": "rv-1",
    "granted_by": "alice",
    "created_at": "2026-12-02T10:00:00Z",
    "expires_at": "2026-12-02T11:00:00Z",
}


@pytest.fixture
def client() -> LeluClient:
    return LeluClient(base_url=BASE)


@pytest.mark.asyncio
async def test_approve_review_sends_scope_and_ttl(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(method="POST", url=f"{BASE}/v1/queue/rv-1/approve", json={"success": True, "grant": GRANT})
    ok = await client.approve_review("rv-1", "alice", "ok", reviewer_key="secret", scope="action", ttl_seconds=600)
    assert ok is True
    req = httpx_mock.get_requests()[-1]
    assert json.loads(req.content) == {"resolved_by": "alice", "note": "ok", "scope": "action", "ttl_seconds": 600}
    assert req.headers["X-Lelu-Reviewer-Key"] == "secret"


@pytest.mark.asyncio
async def test_approve_review_default_body_unchanged(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url=f"{BASE}/v1/queue/rv-1/approve",
        json={"success": True, "status": "pending", "approvals": 1, "approvals_required": 2},
    )
    assert await client.approve_review("rv-1", "alice") is True
    assert json.loads(httpx_mock.get_requests()[-1].content) == {"resolved_by": "alice", "note": ""}


@pytest.mark.asyncio
async def test_list_and_revoke_grants(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(method="GET", url=f"{BASE}/v1/grants?active=true", json={"grants": [GRANT], "count": 1})
    grants = await client.list_grants(active_only=True)
    assert len(grants) == 1 and isinstance(grants[0], StandingGrant)
    assert grants[0].granted_by == "alice"

    revoked = {**GRANT, "revoked_at": "2026-12-02T10:30:00Z", "revoked_by": "api-key"}
    httpx_mock.add_response(method="DELETE", url=f"{BASE}/v1/grants/g-1", json={"grant": revoked})
    g = await client.revoke_grant("g-1")
    assert g.revoked_by == "api-key"


@pytest.mark.asyncio
async def test_report_execution(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url=f"{BASE}/v1/queue/rv-1/executed",
        json={"review_id": "rv-1", "trace_id": "t", "execution": {"status": "succeeded", "output_hash": "h", "reported_at": "2026-12-02T10:00:00Z"}},
    )
    rep = await client.report_execution("rv-1", "succeeded", output_hash="h")
    assert rep.status == "succeeded" and rep.output_hash == "h"
    assert json.loads(httpx_mock.get_requests()[-1].content) == {"status": "succeeded", "output_hash": "h"}


@pytest.mark.asyncio
async def test_review_item_parses_new_fields(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="GET",
        url=f"{BASE}/v1/queue/rv-1",
        json={
            "id": "rv-1",
            "status": "approved",
            "approvals_required": 2,
            "approvals": [{"by": "alice", "at": "2026-12-02T10:00:00Z"}, {"by": "bob", "at": "2026-12-02T10:01:00Z"}],
            "execution": {"status": "failed", "error": "timeout"},
        },
    )
    item = await client.get_review("rv-1")
    assert item.approvals_required == 2 and len(item.approvals or []) == 2
    assert item.execution is not None and item.execution.status == "failed"


@pytest.mark.asyncio
async def test_get_review_exposes_args_and_scope(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="GET",
        url=f"{BASE}/v1/queue/rv-2",
        json={
            "id": "rv-2",
            "actor": "mailer",
            "action": "send_customer_email",
            "status": "pending",
            "args": {"to": "entire-customer-list@example.com", "body": "hi [truncated: 10 of 90000 bytes shown]"},
            "scope": "outbound",
            "args_truncated": True,
            "args_bytes": 90000,
            "payload_fingerprint": "abc",
        },
    )
    item = await client.get_review("rv-2")
    assert item.args == {"to": "entire-customer-list@example.com", "body": "hi [truncated: 10 of 90000 bytes shown]"}
    assert item.scope == "outbound"
    assert item.args_truncated is True and item.args_bytes == 90000
    assert item.args_redacted is False and item.args_cleared is False
    assert item.payload_fingerprint == "abc"


@pytest.mark.asyncio
async def test_get_review_old_item_without_args(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(method="GET", url=f"{BASE}/v1/queue/rv-3", json={"id": "rv-3", "status": "approved"})
    item = await client.get_review("rv-3")
    assert item.args is None and item.scope is None and item.args_truncated is False


@pytest.mark.asyncio
async def test_approve_review_detail_returns_the_grant(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url=f"{BASE}/v1/queue/rv-1/approve",
        json={"success": True, "resolved_by": "alice", "reviewer_authenticated": True,
              "approvals": 1, "approvals_required": 1, "grant": GRANT},
    )
    res = await client.approve_review_detail("rv-1", reviewer_key="secret", scope="action", ttl_seconds=600)
    assert res.success and res.reviewer_authenticated
    assert isinstance(res.grant, StandingGrant)
    assert res.grant.id == "g-1"


@pytest.mark.asyncio
async def test_approve_review_detail_reports_an_unfinished_quorum(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(json={"success": True, "status": "pending", "approvals": 1, "approvals_required": 2})
    res = await client.approve_review_detail("rv-1", "alice")
    assert (res.status, res.approvals, res.approvals_required, res.grant) == ("pending", 1, 2, None)


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("error", "why"),
    [
        (httpx.ConnectError("connect to 10.0.0.1 refused"), "could not reach the engine (ConnectError)"),
        (httpx.ReadTimeout("slow"), "the engine did not answer in time (ReadTimeout)"),
    ],
)
async def test_no_answer_is_an_auth_engine_error(
    client: LeluClient, httpx_mock: HTTPXMock, error: httpx.RequestError, why: str
) -> None:
    httpx_mock.add_exception(error, is_reusable=True)
    for call, where in (
        (client.authorize(AuthorizeRequest(tool="x")), "POST /v1/agent/authorize"),
        (client.list_grants(), "GET /v1/grants"),
        (client.revoke_grant("g-1"), "DELETE /v1/grants/g-1"),
        (client.wait_review("rv-1"), "GET /v1/queue/rv-1/wait"),
    ):
        with pytest.raises(AuthEngineError) as caught:
            await call
        assert str(caught.value) == f"{where} failed: {why}"
        assert caught.value.status is None
        assert caught.value.__cause__ is error
