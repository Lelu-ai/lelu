"""Shared decision conformance suite runner for the Python SDK."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest
from pytest_httpx import HTTPXMock

from lelu import (
    AgentContext,
    AuthEngineError,
    AuthorizeRequest,
    ConfidenceSignal,
    LeluClient,
)

CONFORMANCE_DIR = Path(__file__).resolve().parents[3] / "conformance" / "decisions"


def _load_cases() -> list[tuple[str, dict[str, Any]]]:
    files = sorted(
        p for p in CONFORMANCE_DIR.glob("*.json") if p.name != "schema.json"
    )
    assert files, f"no conformance suite files found in {CONFORMANCE_DIR}"
    out: list[tuple[str, dict[str, Any]]] = []
    for path in files:
        suite = json.loads(path.read_text(encoding="utf-8"))
        suite_name = suite["suite"]
        for case in suite["cases"]:
            out.append((f"{suite_name}/{case['id']}", case))
    return out


def _build_request(raw: dict[str, Any] | None) -> AuthorizeRequest:
    if not raw:
        return AuthorizeRequest(tool="conformance_action")

    action = raw.get("action")
    tool = action if isinstance(action, str) and action.strip() else "conformance_action"

    ctx_kwargs: dict[str, Any] = {}
    if isinstance(raw.get("confidence"), (int, float)):
        ctx_kwargs["confidence"] = float(raw["confidence"])
    if isinstance(raw.get("acting_for"), str):
        ctx_kwargs["acting_for"] = raw["acting_for"]
    if isinstance(raw.get("scope"), str):
        ctx_kwargs["scope"] = raw["scope"]
    if isinstance(raw.get("session_id"), str):
        ctx_kwargs["session_id"] = raw["session_id"]
    if isinstance(raw.get("confidence_signal"), dict):
        ctx_kwargs["signal"] = ConfidenceSignal(**raw["confidence_signal"])

    req_kwargs: dict[str, Any] = {"tool": tool}
    if isinstance(raw.get("actor"), str):
        req_kwargs["actor"] = raw["actor"]
    if isinstance(raw.get("resource"), dict):
        req_kwargs["resource"] = raw["resource"]
    if isinstance(raw.get("args"), dict):
        req_kwargs["args"] = raw["args"]
    if ctx_kwargs:
        req_kwargs["context"] = AgentContext(**ctx_kwargs)

    return AuthorizeRequest(**req_kwargs)


_CASES = _load_cases()


@pytest.mark.asyncio
@pytest.mark.parametrize("case_name,case", _CASES, ids=[name for name, _ in _CASES])
async def test_decision_conformance(
    case_name: str,
    case: dict[str, Any],
    httpx_mock: HTTPXMock,
) -> None:
    expected = case["expected"]
    status = expected["http_status"]

    httpx_mock.add_response(
        method="POST",
        url="http://localhost:8080/v1/agent/authorize",
        status_code=status,
        json=case["engine_response"],
    )

    client = LeluClient(base_url="http://localhost:8080")
    req = _build_request(case.get("request"))

    if status >= 400:
        with pytest.raises(AuthEngineError) as exc_info:
            await client.authorize(req)
        assert exc_info.value.status == status
        if expected.get("error_contains"):
            assert expected["error_contains"] in str(exc_info.value)
        return

    dec = await client.authorize(req)
    assert dec.decision == expected["decision"]
    if "allowed" in expected:
        assert dec.allowed is expected["allowed"]
    if "requires_human_review" in expected:
        assert dec.requires_human_review is expected["requires_human_review"]
    if "computed" in expected:
        assert dec.computed is expected["computed"]

    want_downgrade = expected.get("downgraded_scope") or None
    assert dec.downgraded_scope == want_downgrade

    if "review_id_present" in expected:
        if expected["review_id_present"]:
            assert dec.review_id
        else:
            assert not dec.review_id

    redirect = expected.get("redirect")
    if redirect:
        assert dec.safe_tool == redirect["tool"]
        if "args" in redirect:
            assert dec.safe_args == redirect["args"]
    else:
        assert dec.safe_tool is None

    if expected.get("reason_contains"):
        assert expected["reason_contains"] in dec.reason
