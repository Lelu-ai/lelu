"""Shared decision conformance cases (conformance/cases, #150).

The engine runs each case for real (engine/internal/server/conformance_test.go)
and checks that ``engine_response`` is what it sends. Here that response is fed
through the SDK's mapping, so both ends agree on what each decision means.
"""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest
from pytest_httpx import HTTPXMock

from lelu import AgentContext, AuthorizeRequest, LeluClient

CASES_DIR = Path(__file__).resolve().parents[3] / "conformance" / "cases"


def _load_cases() -> list[tuple[str, dict[str, Any]]]:
    return [
        (d.name, json.loads((d / "case.json").read_text(encoding="utf-8")))
        for d in sorted(CASES_DIR.iterdir())
        if d.is_dir()
    ]


CASES = _load_cases()


def test_cases_found() -> None:
    assert CASES, f"no conformance cases in {CASES_DIR}"


@pytest.mark.asyncio
@pytest.mark.parametrize(("name", "case"), CASES, ids=[n for n, _ in CASES])
async def test_conformance_case(name: str, case: dict[str, Any], httpx_mock: HTTPXMock) -> None:
    request = case["request"]
    expect = case["expect"]
    httpx_mock.add_response(
        method="POST",
        url="http://engine.test/v1/agent/authorize",
        json=case["engine_response"],
    )

    client = LeluClient(base_url="http://engine.test")
    context = AgentContext(confidence=request["confidence"]) if "confidence" in request else None
    dec = await client.authorize(
        AuthorizeRequest(tool=request["action"], actor=request.get("actor"), context=context)
    )

    # The SDK sends the case's request.
    sent = httpx_mock.get_requests()[0]
    assert json.loads(sent.content) == request

    assert dec.decision == expect["decision"]
    assert dec.allowed is expect["allowed"]
    assert expect["reason_contains"] in dec.reason
    assert dec.downgraded_scope == expect.get("downgraded_scope")
    redirect = expect.get("redirect")
    if redirect is not None:
        assert dec.computed is True
        assert dec.safe_tool == redirect["tool"]
        assert dec.safe_args == redirect.get("args")
    else:
        assert dec.computed is False
        assert dec.safe_tool is None
