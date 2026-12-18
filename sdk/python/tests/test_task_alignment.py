"""Tests for task-aligned auto-approve fields (#380)."""

from __future__ import annotations

import json

import pytest
from pytest_httpx import HTTPXMock

from lelu import AgentContext, AuthorizeRequest, LeluClient, TaskAlignment

BASE = "http://localhost:8080"


@pytest.mark.asyncio
async def test_sends_original_request_and_reads_task_alignment(httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url=f"{BASE}/v1/agent/authorize",
        json={
            "allowed": True,
            "requires_human_review": False,
            "reason": "auto-approved: task-aligned",
            "trace_id": "t1",
            "auto_approved": True,
            "task_alignment": {
                "mode": "task_aligned",
                "rule": "issue-reads",
                "auto_approved": True,
                "original_request_bytes": 20,
                "judgment": {
                    "judge": "lexical-v1",
                    "aligned": True,
                    "reason": "ok",
                    "fields": [{"field": "action", "grounded": True, "how": "word"}],
                },
            },
        },
    )
    client = LeluClient(base_url=BASE)
    got = await client.authorize(
        AuthorizeRequest(tool="list_issues", context=AgentContext(original_request="list the open issues"))
    )
    body = json.loads(httpx_mock.get_requests()[0].content)
    assert body["original_request"] == "list the open issues"
    assert got.decision == "allow"
    assert got.auto_approved is True
    assert isinstance(got.task_alignment, TaskAlignment)
    assert got.task_alignment.rule == "issue-reads"
    assert got.task_alignment.judgment is not None and got.task_alignment.judgment.aligned
    assert got.task_alignment.judgment.fields[0].field == "action"


@pytest.mark.asyncio
async def test_fields_absent_when_unused(httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url=f"{BASE}/v1/agent/authorize",
        json={"allowed": True, "requires_human_review": False, "reason": "ok", "trace_id": "t2"},
    )
    client = LeluClient(base_url=BASE)
    got = await client.authorize(AuthorizeRequest(tool="read"))
    body = json.loads(httpx_mock.get_requests()[0].content)
    assert "original_request" not in body
    assert got.auto_approved is False
    assert got.task_alignment is None
