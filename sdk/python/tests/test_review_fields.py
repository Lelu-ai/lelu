"""Fields the engine added for reviewers and policy (#253, #237, #382)."""

from __future__ import annotations

from datetime import datetime, timezone

import pytest
from pytest_httpx import HTTPXMock

from lelu import AuthorizeRequest, LeluClient, ReviewCheck, ReviewWhy

BASE = "http://localhost:8080"


@pytest.fixture
def client() -> LeluClient:
    return LeluClient(base_url=BASE)


def _decision(**extra: object) -> dict:
    return {"allowed": True, "reason": "ok", "trace_id": "t1", "requires_human_review": False, **extra}


@pytest.mark.asyncio
async def test_authorize_reports_provider_signal(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(method="POST", url=f"{BASE}/v1/agent/authorize", json=_decision(provider_signal_present=True))
    assert (await client.authorize(AuthorizeRequest(tool="read"))).provider_signal_present is True

    httpx_mock.add_response(method="POST", url=f"{BASE}/v1/agent/authorize", json=_decision(provider_signal_present=False))
    assert (await client.authorize(AuthorizeRequest(tool="read"))).provider_signal_present is False

    # An older engine that doesn't send it: None, not False.
    httpx_mock.add_response(method="POST", url=f"{BASE}/v1/agent/authorize", json=_decision())
    assert (await client.authorize(AuthorizeRequest(tool="read"))).provider_signal_present is None


@pytest.mark.asyncio
async def test_get_review_parses_why_and_deadline(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="GET",
        url=f"{BASE}/v1/queue/rv-1",
        json={
            "id": "rv-1",
            "actor": "mailer",
            "action": "send_email",
            "status": "pending",
            "due_at": "2026-12-01T10:30:00Z",
            "sla_breached": True,
            "why": {
                "checks": [
                    {"check": "policy", "outcome": "review", "reason": "needs a person"},
                    {"check": "session_taint", "outcome": "review", "reason": "egress after a sensitive read"},
                ],
                "confidence": 0.9,
                "provider_signal_present": False,
                "risk_score": 0.4,
                "recent_denials": 2,
            },
        },
    )
    item = await client.get_review("rv-1")
    assert item.sla_breached is True
    assert item.due_at == datetime(2026, 12, 1, 10, 30, tzinfo=timezone.utc)
    assert isinstance(item.why, ReviewWhy)
    assert [c.check for c in item.why.checks] == ["policy", "session_taint"]
    assert isinstance(item.why.checks[0], ReviewCheck)
    assert item.why.provider_signal_present is False
    assert item.why.recent_denials == 2


@pytest.mark.asyncio
async def test_get_review_without_new_fields(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(method="GET", url=f"{BASE}/v1/queue/rv-2", json={"id": "rv-2", "status": "pending"})
    item = await client.get_review("rv-2")
    assert item.why is None
    assert item.due_at is None
    assert item.sla_breached is False


@pytest.mark.asyncio
async def test_list_pending_reviews_total(client: LeluClient, httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="GET", url=f"{BASE}/v1/queue/pending", json={"items": [{"id": "a"}], "count": 1, "total": 9}
    )
    res = await client.list_pending_reviews()
    assert res.count == 1
    assert res.total == 9
