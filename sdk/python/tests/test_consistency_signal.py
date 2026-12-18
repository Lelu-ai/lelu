"""Tests for the lower-assurance consistency confidence signal (#378)."""

from __future__ import annotations

import json

import pytest
from pydantic import ValidationError
from pytest_httpx import HTTPXMock

from lelu import (
    AgentContext,
    AuthorizeRequest,
    ConfidenceSignal,
    ConsistencySignal,
    LeluClient,
)

BASE = "http://localhost:8080"


def test_signal_from_consistency_and_verifier() -> None:
    sig = LeluClient.signal_from.consistency(samples=5, agreeing=4)
    assert sig.provider == "anthropic"
    assert sig.to_wire_dict() == {
        "provider": "anthropic",
        "consistency": {"method": "self_consistency", "samples": 5, "agreeing": 4},
    }
    assert sig.extract_score() == pytest.approx(0.8)

    v = LeluClient.signal_from.verifier(0.9, provider="bedrock")
    assert v.to_wire_dict() == {"provider": "bedrock", "consistency": {"method": "verifier", "score": 0.9}}
    assert v.extract_score() == pytest.approx(0.9)


@pytest.mark.parametrize(
    "kwargs",
    [
        {"samples": 5, "agreeing": 6},
        {"samples": 5},
        {"method": "verifier"},
        {"method": "verifier", "score": 1.5},
        {"method": "verifier", "score": 0.9, "samples": 5},
        {"samples": 5, "agreeing": 5, "score": 1.0},
    ],
)
def test_consistency_validation(kwargs: dict) -> None:
    with pytest.raises(ValidationError):
        ConsistencySignal(**kwargs)


def test_consistency_not_combinable_with_token_data() -> None:
    with pytest.raises(ValidationError):
        ConfidenceSignal(
            provider="openai",
            token_logprobs=[-0.1],
            consistency=ConsistencySignal(samples=5, agreeing=5),
        )


@pytest.mark.asyncio
async def test_authorize_sends_consistency_and_reads_source(httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url=f"{BASE}/v1/agent/authorize",
        json={
            "allowed": False,
            "requires_human_review": True,
            "reason": "lower-assurance consistency signal: confidence 80% requires human approval (threshold 95%)",
            "trace_id": "t1",
            "provider_signal_present": False,
            "confidence_source": "consistency",
        },
    )
    client = LeluClient(base_url=BASE)
    sig = LeluClient.signal_from.consistency(samples=5, agreeing=4)
    got = await client.authorize(AuthorizeRequest(tool="send_email", context=AgentContext(confidence_signal=sig)))

    body = json.loads(httpx_mock.get_requests()[0].content)
    assert body["confidence_signal"] == {
        "provider": "anthropic",
        "consistency": {"method": "self_consistency", "samples": 5, "agreeing": 4},
    }
    assert got.confidence_source == "consistency"
    assert got.provider_signal_present is False


@pytest.mark.asyncio
async def test_confidence_source_absent_from_older_engines(httpx_mock: HTTPXMock) -> None:
    httpx_mock.add_response(
        method="POST",
        url=f"{BASE}/v1/agent/authorize",
        json={"allowed": True, "requires_human_review": False, "reason": "ok", "trace_id": "t2"},
    )
    got = await LeluClient(base_url=BASE).authorize(AuthorizeRequest(tool="read"))
    assert got.confidence_source is None
