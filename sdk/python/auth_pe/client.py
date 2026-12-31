"""Lelu Python SDK — async HTTP client (httpx-backed)."""

from __future__ import annotations

import math
import os
import time
import warnings
from collections.abc import Mapping, Sequence
from datetime import datetime, timezone
from typing import Any, TypeGuard

import httpx

from .models import (
    AgentAuthDecision,
    AgentAuthRequest,
    AuthDecision,
    AuthEngineError,
    AuthorizeRequest,
    ConfidenceProvider,
    ConfidenceSignal,
    ConsistencySignal,
    DelegateScopeRequest,
    DelegateScopeResult,
    MintTokenRequest,
    MintTokenResult,
    RevokeTokenResult,
    AuditEvent,
    ListAuditEventsRequest,
    ListAuditEventsResult,
    Policy,
    PolicyRule,
    ListPoliciesRequest,
    ListPoliciesResult,
    GetPolicyRequest,
    UpsertPolicyRequest,
    DeletePolicyRequest,
    DeletePolicyResult,
    AgentReputation,
    AnomaliesResponse,
    BaselineResponse,
    AlertsResponse,
    ReputationListResponse,
    AcknowledgeAlertRequest,
    VaultStoreRequest,
    VaultStoreResult,
    VaultTokenResult,
    VaultCredentialSummary,
    RegisterAgentRequest,
    RegisteredAgent,
    AgentWorkloadToken,
    AgentStatusResult,
    NHIEntry,
    NHIScanResult,
    NHIStats,
    RegisterOAuthClientRequest,
    OAuthClient,
    ReviewItem,
    StandingGrant,
    ApproveResult,
    ExecutionReport,
    ListReviewsResult,
    RedeemResult,
    ScanOutputResult,
    EnginePolicyInfo,
    PolicyValidationResult,
    PolicyUpdateResult,
    SimulatorReplayRequest,
    SimulatorReplayResponse,
    resource_strings,
)
from .local import discover_local_engine
from .observability import (
    agent_tracer,
    DecisionMetrics,
    LatencyMetrics,
    AgentTypes,
)

LELU_CLOUD_URL = "https://lelu-ai.com"

#: Added to errors for a response that suggests the endpoint isn't served here.
_MISSING_ENDPOINT_HINT = (
    "This endpoint may not exist on this server; the hosted cloud "
    "(lelu-ai.com) does not serve the review queue yet."
)

#: Longest single long-poll in wait_and_redeem. The engine caps a wait at 60s.
_REVIEW_POLL_CAP_MS = 30_000

#: Longest piece of a non-JSON body kept on an error.
_BODY_PREVIEW_CHARS = 100


class _EngineHTTPClient(httpx.AsyncClient):
    """Raises :class:`AuthEngineError` when the engine never answers a request."""

    async def send(self, request: httpx.Request, **kwargs: Any) -> httpx.Response:
        try:
            return await super().send(request, **kwargs)
        except httpx.RequestError as exc:
            method, path = request.method, request.url.path
            why = (
                "the engine did not answer in time"
                if isinstance(exc, httpx.TimeoutException)
                else "could not reach the engine"
            )
            # The message leaves out the engine's URL: the ASGI handler passes
            # messages on to the browser. The original error is __cause__.
            raise AuthEngineError(
                f"{method} {path} failed: {why} ({type(exc).__name__})", method=method, path=path
            ) from exc


def _reviewer_headers(reviewer_key: str | None) -> dict[str, str] | None:
    """The engine's reviewer credential header (see ``LELU_REVIEWER_KEYS``)."""
    return {"X-Lelu-Reviewer-Key": reviewer_key} if reviewer_key else None


_CONFIDENCE_FROM_DEPRECATION = (
    "LeluClient.confidence_from is deprecated; use LeluClient.signal_from "
    "with AgentContext(confidence_signal=...) so the engine extracts the "
    "score directly."
)


def _is_finite_number(value: Any) -> TypeGuard[int | float]:
    return not isinstance(value, bool) and isinstance(value, (int, float)) and math.isfinite(value)


def _extract_openai_logprobs(response: Any) -> list[float] | None:
    if response is None:
        return None
    choices = (
        response.get("choices")
        if isinstance(response, Mapping)
        else getattr(response, "choices", None)
    )
    if not choices or not isinstance(choices, Sequence):
        return None
    first = choices[0]
    if first is None:
        return None
    logprobs_obj = (
        first.get("logprobs")
        if isinstance(first, Mapping)
        else getattr(first, "logprobs", None)
    )
    if logprobs_obj is None:
        return None
    content = (
        logprobs_obj.get("content")
        if isinstance(logprobs_obj, Mapping)
        else getattr(logprobs_obj, "content", None)
    )
    if not content or not isinstance(content, Sequence):
        return None

    extracted: list[float] = []
    for tok in content:
        lp = tok.get("logprob") if isinstance(tok, Mapping) else getattr(tok, "logprob", None)
        if not _is_finite_number(lp):
            return None
        extracted.append(float(lp))
    return extracted or None


def _extract_bedrock_logprobs(response: Any) -> list[float] | None:
    if response is None:
        return None
    raw_logprobs = (
        response.get("logprobs")
        if isinstance(response, Mapping)
        else getattr(response, "logprobs", None)
    )
    if (
        raw_logprobs
        and isinstance(raw_logprobs, Sequence)
        and not isinstance(raw_logprobs, (str, bytes))
    ):
        vals: list[float] = []
        for lp in raw_logprobs:
            if not _is_finite_number(lp):
                return None
            vals.append(float(lp))
        if vals:
            return vals

    generations = (
        response.get("generations")
        if isinstance(response, Mapping)
        else getattr(response, "generations", None)
    )
    if not generations or not isinstance(generations, Sequence):
        return None
    first = generations[0]
    if first is None:
        return None
    likelihoods = (
        first.get("token_likelihoods")
        if isinstance(first, Mapping)
        else getattr(first, "token_likelihoods", None)
    )
    if not likelihoods or not isinstance(likelihoods, Sequence):
        return None

    extracted: list[float] = []
    for tok in likelihoods:
        val = (
            tok.get("likelihood")
            if isinstance(tok, Mapping)
            else getattr(tok, "likelihood", None)
        )
        if not _is_finite_number(val):
            return None
        extracted.append(float(val))
    return extracted or None


def _extract_bedrock_probabilities(response: Any) -> list[float] | None:
    if response is None:
        return None
    raw_probs: Any = None
    if isinstance(response, Mapping):
        raw_probs = response.get("token_probabilities")
        if raw_probs is None:
            raw_probs = response.get("tokenProbabilities")
    else:
        raw_probs = getattr(response, "token_probabilities", None)
        if raw_probs is None:
            raw_probs = getattr(response, "tokenProbabilities", None)
    if not raw_probs or not isinstance(raw_probs, Sequence) or isinstance(raw_probs, (str, bytes)):
        return None

    vals: list[float] = []
    for p in raw_probs:
        if not _is_finite_number(p) or not 0.0 <= float(p) <= 1.0:
            return None
        vals.append(float(p))
    return vals or None


class SignalFrom:
    """Builds a ``ConfidenceSignal`` from an LLM provider response.

    Pass the result as ``AgentContext(confidence_signal=signal)`` in authorize
    calls — the engine extracts the score from the raw token/entropy data
    itself, so it works against strict engines where self-reported
    ``confidence`` is disabled. Mirrors ``LeluClient.signalFrom`` in the
    TypeScript SDK.
    """

    @staticmethod
    def openai(response: Any) -> ConfidenceSignal | None:
        """OpenAI chat completions with ``logprobs=True``. Returns ``None`` without logprobs."""
        logprobs = _extract_openai_logprobs(response)
        if not logprobs:
            return None
        return ConfidenceSignal(provider="openai", token_logprobs=logprobs)

    @staticmethod
    def anthropic(_response: Any) -> None:
        """Anthropic does not expose token-level log-probs — always returns ``None``.

        Send a lower-assurance :meth:`consistency` or :meth:`verifier` signal
        instead, or omit ``confidence_signal`` and let the engine's
        ``MissingSignalMode`` decide.
        """
        return None

    @staticmethod
    def consistency(
        samples: int, agreeing: int, provider: ConfidenceProvider = "anthropic"
    ) -> ConfidenceSignal:
        """Lower-assurance signal for providers without log-probs (e.g. Claude).

        Sample the model ``samples`` times for the next tool call and count how
        many (``agreeing``) proposed the same call. The engine scores it against
        its own, stricter thresholds and reports ``confidence_source ==
        "consistency"``.
        """
        return ConfidenceSignal(
            provider=provider,
            consistency=ConsistencySignal(samples=samples, agreeing=agreeing),
        )

    @staticmethod
    def verifier(score: float, provider: ConfidenceProvider = "anthropic") -> ConfidenceSignal:
        """Lower-assurance signal from a verifier model's score in [0, 1]."""
        return ConfidenceSignal(
            provider=provider,
            consistency=ConsistencySignal(method="verifier", score=score),
        )

    @staticmethod
    def bedrock(response: Any) -> ConfidenceSignal | None:
        """Amazon Bedrock model families that expose token-level data (e.g. Cohere
        ``token_likelihoods``, a raw ``logprobs`` list, or ``token_probabilities``).

        Returns ``None`` when the model exposes none (notably Anthropic Claude on Bedrock).
        """
        logprobs = _extract_bedrock_logprobs(response)
        if logprobs:
            return ConfidenceSignal(provider="bedrock", token_logprobs=logprobs)
        probs = _extract_bedrock_probabilities(response)
        if probs:
            return ConfidenceSignal(provider="bedrock", token_probabilities=probs)
        return None

    @staticmethod
    def local(
        data: Mapping[str, Any] | None = None,
        *,
        token_probabilities: Sequence[float] | None = None,
        entropy: float | None = None,
        entropy_max: float | None = None,
    ) -> ConfidenceSignal | None:
        """Local models: pass ``token_probabilities`` in ``[0, 1]``, or ``entropy`` (+ ``entropy_max``).

        Accepts either keyword arguments or a dict matching the TypeScript SDK
        (``{"tokenProbabilities": [...]}`` / ``{"entropy": ..., "entropyMax": ...}``).
        """
        probs_in: Any = token_probabilities
        ent_in: Any = entropy
        ent_max_in: Any = entropy_max

        if data is not None:
            if not isinstance(data, Mapping):
                return None
            if probs_in is None:
                probs_in = (
                    data.get("token_probabilities")
                    if "token_probabilities" in data
                    else data.get("tokenProbabilities")
                )
            if ent_in is None:
                ent_in = data.get("entropy")
            if ent_max_in is None:
                ent_max_in = (
                    data.get("entropy_max")
                    if "entropy_max" in data
                    else data.get("entropyMax")
                )

        if probs_in is not None:
            if (
                not isinstance(probs_in, Sequence)
                or isinstance(probs_in, (str, bytes))
                or not probs_in
            ):
                return None
            clean_probs: list[float] = []
            for p in probs_in:
                if not _is_finite_number(p) or not 0.0 <= float(p) <= 1.0:
                    return None
                clean_probs.append(float(p))
            return ConfidenceSignal(provider="local", token_probabilities=clean_probs)

        if ent_in is not None:
            if not _is_finite_number(ent_in) or float(ent_in) < 0.0:
                return None
            clean_max: float | None = None
            if ent_max_in is not None:
                if not _is_finite_number(ent_max_in) or float(ent_max_in) <= 0.0:
                    return None
                clean_max = float(ent_max_in)
            return ConfidenceSignal(
                provider="local",
                entropy=float(ent_in),
                entropy_max=clean_max,
            )

        return None


class ConfidenceFrom:
    """Deprecated scalar confidence helper — prefer :class:`SignalFrom` (``LeluClient.signal_from``).

    Self-reported ``context.confidence`` is ignored by engines running with the
    default ``CONFIDENCE_ALLOW_UNVERIFIED=false``. Build a ``ConfidenceSignal``
    with ``LeluClient.signal_from`` and pass ``AgentContext(confidence_signal=...)``
    instead.
    """

    @staticmethod
    def openai(response: Any) -> float | None:
        """Deprecated: use ``LeluClient.signal_from.openai(response)`` instead."""
        warnings.warn(_CONFIDENCE_FROM_DEPRECATION, DeprecationWarning, stacklevel=2)
        try:
            tokens = response.choices[0].logprobs.content
        except (AttributeError, IndexError, TypeError):
            return None
        if not tokens:
            return None
        avg = sum(t.logprob for t in tokens) / len(tokens)
        return max(0.0, min(1.0, math.exp(avg)))

    @staticmethod
    def anthropic(_response: Any) -> None:
        """Deprecated: use ``LeluClient.signal_from.anthropic(response)`` instead."""
        warnings.warn(_CONFIDENCE_FROM_DEPRECATION, DeprecationWarning, stacklevel=2)
        return None

    @staticmethod
    def bedrock(response: Any) -> float | None:
        """Deprecated: use ``LeluClient.signal_from.bedrock(response)`` instead."""
        warnings.warn(_CONFIDENCE_FROM_DEPRECATION, DeprecationWarning, stacklevel=2)
        logprobs: list[float] | None = None
        if isinstance(response, dict):
            logprobs = response.get("logprobs")
            if not logprobs:
                generations = response.get("generations") or []
                first = generations[0] if generations else None
                likelihoods = (first or {}).get("token_likelihoods")
                if likelihoods:
                    logprobs = [t["likelihood"] for t in likelihoods]
        else:
            logprobs = getattr(response, "logprobs", None)
            if not logprobs:
                try:
                    generations = response.generations
                    likelihoods = generations[0].token_likelihoods
                    logprobs = [t.likelihood for t in likelihoods] if likelihoods else None
                except (AttributeError, IndexError, TypeError):
                    logprobs = None
        if not logprobs:
            return None
        avg = sum(logprobs) / len(logprobs)
        return max(0.0, min(1.0, math.exp(avg)))


class LeluClient:
    """
    Async client for the Lelu authorization platform.

    Usage::

        async with LeluClient(api_key=os.environ["LELU_API_KEY"]) as lelu:
            result = await lelu.authorize(AuthorizeRequest(actor="file_bot", tool="delete_file"))
            if result.decision == "deny":
                raise PermissionError(result.reason)

    Or without a context manager::

        lelu = LeluClient(api_key=os.environ["LELU_API_KEY"])
        result = await lelu.authorize(AuthorizeRequest(actor="mail_bot", tool="send_email"))
        await lelu.aclose()
    """

    #: Builds a ``ConfidenceSignal`` from an LLM provider response —
    #: e.g. ``LeluClient.signal_from.openai(response)``.
    signal_from = SignalFrom

    #: Deprecated: use :attr:`signal_from` instead.
    confidence_from = ConfidenceFrom

    def __init__(
        self,
        base_url: str | None = None,
        timeout: float = 5.0,
        api_key: str | None = None,
    ) -> None:
        resolved_url = base_url or os.environ.get("LELU_BASE_URL")
        env_key = os.environ.get("LELU_API_KEY")

        # An API key alone never selects the cloud: sending actions and context
        # to a hosted service just because a key is set would be a silent
        # data-flow decision. To use the cloud, pass ``base_url`` (or set
        # ``LELU_BASE_URL``) explicitly. This matches the TypeScript SDK.
        if resolved_url is None:
            # Zero-config: with no explicit target, connect to the engine
            # `lelu-mcp` is already running here (recorded in ~/.lelu), else
            # the default local address.
            local = discover_local_engine()
            if local.base_url:
                resolved_url = local.base_url
                # Key precedence: an explicit api_key, then the discovered
                # engine's own recorded key, then LELU_API_KEY.
                resolved_key = api_key or local.api_key or env_key
            else:
                resolved_url = "http://localhost:8080"
                resolved_key = api_key or env_key
        else:
            resolved_key = api_key or env_key
        resolved_url = resolved_url.rstrip("/")

        headers: dict[str, str] = {"Content-Type": "application/json"}
        if resolved_key:
            headers["Authorization"] = f"Bearer {resolved_key}"

        self._client = _EngineHTTPClient(
            base_url=resolved_url,
            headers=headers,
            timeout=timeout,
        )

    # ── Context manager ───────────────────────────────────────────────────────

    async def __aenter__(self) -> "LeluClient":
        return self

    async def __aexit__(self, *_: Any) -> None:
        await self.aclose()

    async def aclose(self) -> None:
        await self._client.aclose()

    # ── Authorization ─────────────────────────────────────────────────────────

    @staticmethod
    def _authorize_body(req: AuthorizeRequest) -> dict[str, Any]:
        """
        Build the engine's agent-authorize body. `tool` maps to `action`;
        confidence is sent only when present so the engine's
        MissingSignalMode decides on absence rather than a fabricated
        perfect score.

        Shared by authorize() and redeem_review() on purpose. The engine
        fingerprints the effect-determining fields of this body to bind an
        approval to a payload; if the two call sites built the body even
        slightly differently, an unmodified request would fail redemption
        for no reason the caller could see.
        """
        body: dict[str, Any] = {"action": req.tool}
        if req.actor:
            body["actor"] = req.actor
        ctx = req.context
        if ctx is not None:
            if ctx.confidence_signal is not None:
                body["confidence_signal"] = ctx.confidence_signal.to_wire_dict()
            if ctx.confidence is not None:
                body["confidence"] = ctx.confidence
            if ctx.acting_for:
                body["acting_for"] = ctx.acting_for
            if ctx.scope:
                body["scope"] = ctx.scope
            if ctx.session_id:
                body["session_id"] = ctx.session_id
            if ctx.original_request:
                body["original_request"] = ctx.original_request
        if req.args is not None:
            body["args"] = req.args
        if req.resource:
            body["resource"] = req.resource
        if req.tenant_id:
            body["tenant_id"] = req.tenant_id
        return body

    async def authorize(self, req: AuthorizeRequest) -> AuthDecision:
        """
        Check whether an AI agent is permitted to call a tool.

        Example::

            req = AuthorizeRequest(actor="mail_bot", tool="send_email")
            result = await lelu.authorize(req)
            if result.decision == "allow":
                pass  # proceed
            elif result.decision == "compute":
                call_tool(result.safe_tool, result.safe_args)  # use safe alternative
            elif result.decision == "human_review":
                # Don't just wait for "approved" and then act — an approval
                # is bound to the payload it approved. wait_and_redeem()
                # waits, then re-checks this exact request against it.
                outcome = await lelu.wait_and_redeem(result, req)
                if not outcome.allowed:
                    return f"Not approved for this action: {outcome.reason}"
            else:
                return f"Blocked: {result.reason}"
        """
        started = time.perf_counter()
        data = await self._post("/v1/agent/authorize", self._authorize_body(req))
        # Round trip as the caller saw it, including the network, as the
        # TypeScript SDK reports it.
        latency_ms = (time.perf_counter() - started) * 1000.0

        # Derive the decision from the engine's boolean flags. A compute
        # decision with no safe tool has no safe alternative to run, so it is
        # a deny rather than a redirect to nothing.
        #
        # Current engines send a compute decision as ``redirect: {tool, args}``
        # with ``allowed: false``; older ones send ``compute: true``,
        # ``safe_tool`` and ``safe_args`` with ``allowed: true``. Both mean
        # "do not run the tool you asked for".
        redirect = data.get("redirect")
        if not isinstance(redirect, dict):
            redirect = None
        is_redirect = redirect is not None or bool(data.get("compute"))
        raw_safe_tool = redirect.get("tool") if redirect is not None else data.get("safe_tool")
        raw_safe_args = redirect.get("args") if redirect is not None else data.get("safe_args")
        has_safe_tool = isinstance(raw_safe_tool, str) and raw_safe_tool.strip() != ""
        reason = data.get("reason", "")
        if is_redirect and not has_safe_tool:
            decision = "deny"
            reason = "compute decision without a safe tool" + (f": {reason}" if reason else "")
        elif is_redirect:
            decision = "compute"
        elif data.get("requires_human_review"):
            decision = "human_review"
        elif data.get("allowed"):
            decision = "allow"
        else:
            decision = "deny"
        # Only a compute decision carries a safe tool to run; the engine can
        # echo a rule's safe_tool on a deny or a review, which is not a redirect.
        is_compute = decision == "compute"

        return AuthDecision(
            request_id=data.get("trace_id", ""),
            tool=req.tool,
            decision=decision,
            reason=reason,
            # Every decision here comes from the engine's pipeline; the engine
            # does not return the matching policy rule. Same value the
            # TypeScript SDK and the cloud's audit log use.
            rule="engine",
            policy_name=None,
            latency_ms=latency_ms,
            mode="live",
            key_id=None,
            timestamp=datetime.now(timezone.utc).isoformat(),
            safe_tool=raw_safe_tool if is_compute else None,
            safe_args=raw_safe_args if is_compute else None,
            input_hash=data.get("input_hash"),
            output_hash=data.get("output_hash"),
            policy_digest=data.get("policy_digest"),
            confidence_used=data.get("confidence_used", 0.0),
            effective_scope=data.get("effective_scope"),
            downgraded_scope=data.get("downgraded_scope"),
            review_id=data.get("review_id"),
            risk_score=data.get("risk_score"),
            risk_criticality=data.get("risk_criticality"),
            risk_reliability=data.get("risk_reliability"),
            risk_anomaly_factor=data.get("risk_anomaly_factor"),
            shadow_mode=data.get("shadow_mode", False),
            would_have_allowed=data.get("would_have_allowed"),
            would_have_reason=data.get("would_have_reason"),
            would_have_requires_human_review=data.get("would_have_requires_human_review"),
            provider_signal_present=data.get("provider_signal_present"),
            confidence_source=data.get("confidence_source"),
            auto_approved=data.get("auto_approved", False),
            task_alignment=data.get("task_alignment"),
        )

    async def authorize_tool(self, req: AuthorizeRequest) -> AuthDecision:
        """Alias for :meth:`authorize` kept for tool-wrapper integrations."""
        return await self.authorize(req)

    # ── Agent authorization (backward compat) ─────────────────────────────────

    async def agent_authorize(self, req: AgentAuthRequest) -> AgentAuthDecision:
        """
        Deprecated. Use authorize() instead.
        Kept for backward compatibility — maps AgentAuthRequest to authorize().
        """
        confidence_used = req.context.confidence if req.context.confidence is not None else 0.0
        with agent_tracer.agent_span(
            "ai.agent.authorize",
            req.actor,
            agent_type=AgentTypes.AUTONOMOUS,
            **{
                "ai.request.intent": req.action,
                "ai.request.confidence": confidence_used,
                "ai.request.acting_for": req.context.acting_for or "",
            },
        ) as _span:
            # Pass the full context through — confidence, acting_for and scope
            # must reach the engine, not be dropped on the floor. So must
            # resource and args: they are policy input, and part of the
            # payload an approval is bound to.
            auth_req = AuthorizeRequest(
                tool=req.action,
                actor=req.actor,
                context=req.context,
                resource=req.resource,
                args=req.args,
            )
            decision = await self.authorize(auth_req)
            return AgentAuthDecision(
                request_id=decision.request_id,
                tool=decision.tool,
                decision=decision.decision,
                reason=decision.reason,
                rule=decision.rule,
                policy_name=decision.policy_name,
                latency_ms=decision.latency_ms,
                mode=decision.mode,
                key_id=decision.key_id,
                timestamp=decision.timestamp,
                confidence_used=confidence_used,
                trace_id=decision.request_id,
                downgraded_scope=decision.downgraded_scope,
                safe_tool=decision.safe_tool,
                safe_args=decision.safe_args,
                review_id=decision.review_id,
            )

    # ── Human review queue (engine /v1/queue) ─────────────────────────────────

    async def list_pending_reviews(self) -> ListReviewsResult:
        """List actions currently paused for human review."""
        resp = await self._client.get("/v1/queue/pending")
        await self._raise_for_status(resp)
        data = resp.json()
        items = [ReviewItem(**i) for i in (data.get("items") or [])]
        return ListReviewsResult(items=items, count=data.get("count", len(items)), total=data.get("total"))

    async def get_review(self, review_id: str) -> ReviewItem:
        """Fetch one review item by ID."""
        resp = await self._client.get(f"/v1/queue/{review_id}")
        await self._raise_for_status(resp)
        return ReviewItem(**resp.json())

    async def wait_review(self, review_id: str, timeout_ms: int = 30_000) -> ReviewItem:
        """
        Long-poll until the review is resolved or `timeout_ms` elapses
        (engine caps the wait at 60s per call). Returns the item either way —
        check `.pending` to see whether it resolved.
        """
        resp = await self._client.get(
            f"/v1/queue/{review_id}/wait",
            params={"timeout_ms": str(timeout_ms)},
            timeout=(timeout_ms / 1000) + 10,
        )
        await self._raise_for_status(resp, allow_statuses=(408,))
        return ReviewItem(**resp.json())

    async def approve_review(
        self,
        review_id: str,
        resolved_by: str = "",
        note: str = "",
        *,
        reviewer_key: str | None = None,
        scope: str | None = None,
        ttl_seconds: int | None = None,
    ) -> bool:
        """Approve a paused action; the waiting agent resumes.

        When the engine sets ``LELU_REVIEWER_KEYS``, pass one of those secrets as
        ``reviewer_key``: the engine then records the reviewer that key belongs
        to and ignores ``resolved_by``. Without it the engine refuses with "a
        valid reviewer credential is required".

        ``scope`` is ``"once"`` (the default), ``"same_call"`` or ``"action"``.
        The last two, with ``ttl_seconds``, also create a standing grant: later
        calls with the same payload (``same_call``) or by the same actor to the
        same action with any arguments (``action``) are allowed without a new
        review until it expires. See :meth:`list_grants`.

        For an item that needs several reviewers, this returns True when your
        approval was recorded; the item stays pending until the last one.

        Use :meth:`approve_review_detail` to get the grant this created.
        """
        result = await self.approve_review_detail(
            review_id,
            resolved_by,
            note,
            reviewer_key=reviewer_key,
            scope=scope,
            ttl_seconds=ttl_seconds,
        )
        return result.success

    async def approve_review_detail(
        self,
        review_id: str,
        resolved_by: str = "",
        note: str = "",
        *,
        reviewer_key: str | None = None,
        scope: str | None = None,
        ttl_seconds: int | None = None,
    ) -> ApproveResult:
        """:meth:`approve_review`, returning the engine's whole answer: the
        standing ``grant`` it created, and ``status == "pending"`` while an
        item that needs several reviewers still waits for more."""
        body: dict[str, Any] = {"resolved_by": resolved_by, "note": note}
        if scope is not None:
            body["scope"] = scope
        if ttl_seconds is not None:
            body["ttl_seconds"] = ttl_seconds
        data = await self._post(
            f"/v1/queue/{review_id}/approve",
            body,
            headers=_reviewer_headers(reviewer_key),
        )
        return ApproveResult(**data)

    async def list_grants(self, *, active_only: bool = False) -> list[StandingGrant]:
        """List standing grants. ``active_only`` hides expired and revoked ones."""
        params = {"active": "true"} if active_only else None
        resp = await self._client.get("/v1/grants", params=params)
        await self._raise_for_status(resp)
        return [StandingGrant(**g) for g in (resp.json().get("grants") or [])]

    async def revoke_grant(self, grant_id: str) -> StandingGrant:
        """Revoke a standing grant now."""
        resp = await self._client.delete(f"/v1/grants/{grant_id}")
        await self._raise_for_status(resp)
        return StandingGrant(**resp.json()["grant"])

    async def report_execution(
        self,
        review: str | AuthDecision,
        status: str,
        *,
        output_hash: str | None = None,
        error: str | None = None,
    ) -> ExecutionReport:
        """
        Report what happened when you ran a call you redeemed, so the review's
        record reads proposed → approved → redeemed → executed.

        Call it once, after a successful :meth:`redeem_review` or
        :meth:`wait_and_redeem` and after the action ran. ``status`` is
        ``"succeeded"`` or ``"failed"``. ``output_hash`` is a hash of the result
        you want on record, never the result itself.
        """
        review_id = self._review_id_of(review)
        body: dict[str, Any] = {"status": status}
        if output_hash is not None:
            body["output_hash"] = output_hash
        if error is not None:
            body["error"] = error
        data = await self._post(f"/v1/queue/{review_id}/executed", body)
        return ExecutionReport(**data["execution"])

    async def deny_review(
        self,
        review_id: str,
        resolved_by: str = "",
        note: str = "",
        *,
        reviewer_key: str | None = None,
    ) -> bool:
        """Deny a paused action; the waiting agent receives the denial.
        See :meth:`approve_review` for ``reviewer_key``."""
        data = await self._post(
            f"/v1/queue/{review_id}/deny",
            {"resolved_by": resolved_by, "note": note},
            headers=_reviewer_headers(reviewer_key),
        )
        return bool(data.get("success"))

    @staticmethod
    def _review_id_of(review: str | AuthDecision) -> str:
        """
        Resolve a review handle from either the decision itself or a raw ID.

        Prefer passing the :class:`AuthDecision`. A decision carries two IDs
        — ``request_id`` (trace/correlation) and ``review_id`` (the queue
        key) — and reaching for "the request's ID" gets you the wrong one,
        with no visible symptom until redemption fails. Taking the decision
        object removes the choice.

        A raw string is still accepted for callers that only stored the ID,
        but an ``AuthDecision`` with no ``review_id`` raises here rather
        than sending an empty path segment to the engine.
        """
        if isinstance(review, str):
            return review
        if not review.review_id:
            raise ValueError(
                "this decision has no review_id — only a human_review decision "
                "can be redeemed (this one was: "
                f"{review.decision!r}). Note request_id is the trace ID, not a "
                "review handle."
            )
        return review.review_id

    async def redeem_review(
        self, review: str | AuthDecision, req: AuthorizeRequest
    ) -> RedeemResult:
        """
        Check an approval against the request you are about to execute.

        Pass the :class:`AuthDecision` you got back from :meth:`authorize`
        (or its ``review_id``), plus the same :class:`AuthorizeRequest` you
        passed in. The engine fingerprinted that request's
        effect-determining fields — action, resource, args, acting_for,
        scope — when it paused for review, and compares them again here.
        A request altered in between is refused rather than executing under
        an approval that was granted for something else.

        Confidence is deliberately outside that comparison: a reviewer
        approves an effect, not the model's confidence in it, so an agent
        that recomputed confidence in the meantime still redeems fine.

        Returns a :class:`RedeemResult` rather than raising on refusal —
        "not allowed" is an answer, not an error.

        Requires engine ≥ 0.2.0 — earlier engines have no redeem endpoint
        and will return 404.
        """
        review_id = self._review_id_of(review)
        resp = await self._client.post(
            f"/v1/queue/{review_id}/redeem", json=self._authorize_body(req)
        )
        # 403 is the engine's refusal, and carries the reason in its body.
        # Anything else unexpected is a genuine transport/server fault.
        await self._raise_for_status(resp, allow_statuses=(403,))
        return RedeemResult(**resp.json())

    async def wait_and_redeem(
        self,
        review: str | AuthDecision,
        req: AuthorizeRequest,
        timeout_ms: int = 30_000,
    ) -> RedeemResult:
        """
        Wait for a human decision, then redeem the approval against `req`.

        This is the path you want after a ``human_review`` decision.
        Waiting alone only tells you a reviewer said yes to *something*;
        it doesn't bind that yes to what you then execute. This waits, and
        on approval re-checks this exact request against what was approved.

        Pass the :class:`AuthDecision` itself rather than an ID where you
        can — see :meth:`_review_id_of` for why that's the safer call.

        Returns ``allowed=False`` with a reason when the wait times out
        while still pending, when the review was denied, or when the
        payload no longer matches — the caller has one thing to check
        rather than three.

        ``timeout_ms`` may be longer than the 60s the engine allows for one
        wait: this keeps polling until the deadline.

        Requires engine ≥ 0.2.0 — earlier engines have no redeem endpoint
        and will return 404.
        """
        review_id = self._review_id_of(review)
        deadline = time.monotonic() + timeout_ms / 1000
        remaining_ms = timeout_ms
        while True:
            # At least 1 ms: the engine reads 0 as "use the default".
            poll_ms = max(1, min(remaining_ms, _REVIEW_POLL_CAP_MS))
            item = await self.wait_review(review_id, timeout_ms=poll_ms)
            remaining_ms = int((deadline - time.monotonic()) * 1000)
            if not item.pending or remaining_ms <= 0:
                break
        if item.pending:
            return RedeemResult(
                allowed=False,
                reason=f"still pending after {timeout_ms}ms",
                review_id=review_id,
            )
        if not item.approved:
            return RedeemResult(
                allowed=False,
                reason=f"review was {item.status}",
                review_id=review_id,
            )
        return await self.redeem_review(review_id, req)

    # ── Output scanning (indirect injection defense) ──────────────────────────

    async def scan_output(
        self,
        output: str,
        actor: str | None = None,
        action: str | None = None,
        resource: dict[str, Any] | None = None,
    ) -> ScanOutputResult:
        """Scan a tool output for injected instructions before the agent reads it."""
        body: dict[str, Any] = {"output": output}
        if actor:
            body["actor"] = actor
        if action:
            body["action"] = action
        if resource:
            body["resource"] = resource_strings(resource)
        data = await self._post("/v1/scan/output", body)
        return ScanOutputResult(**data)

    # ── Engine policy (engine /v1/policy) ─────────────────────────────────────

    async def get_engine_policy(self) -> EnginePolicyInfo:
        """Digest and source of the policy currently loaded in the engine."""
        resp = await self._client.get("/v1/policy")
        await self._raise_for_status(resp)
        return EnginePolicyInfo(**resp.json())

    async def validate_policy(self, policy: str | bytes) -> PolicyValidationResult:
        """Validate policy bytes without touching the live policy."""
        content = policy.encode() if isinstance(policy, str) else policy
        resp = await self._client.post(
            "/v1/policy/validate", content=content,
            headers={"Content-Type": "application/x-yaml"},
        )
        await self._raise_for_status(resp)
        return PolicyValidationResult(**resp.json())

    async def put_engine_policy(
        self, policy: str | bytes, if_match: str | None = None
    ) -> PolicyUpdateResult:
        """
        Replace the engine's active policy (requires the admin API key).
        Pass `if_match` (the digest from get_engine_policy) for optimistic
        concurrency — the engine rejects the write if the policy changed.
        """
        content = policy.encode() if isinstance(policy, str) else policy
        headers = {"Content-Type": "application/x-yaml"}
        if if_match:
            headers["If-Match"] = if_match
        resp = await self._client.put("/v1/policy", content=content, headers=headers)
        await self._raise_for_status(resp)
        return PolicyUpdateResult(**resp.json())

    # ── Policy simulator (engine /v1/simulator/replay) ────────────────────────

    async def simulator_replay(self, req: SimulatorReplayRequest) -> SimulatorReplayResponse:
        """Replay historical traces against a proposed policy to preview its
        impact before promoting it live."""
        data = await self._post("/v1/simulator/replay", req.model_dump(exclude_none=True))
        return SimulatorReplayResponse(**data)

    # ── Engine status ──────────────────────────────────────────────────────────

    async def fallback_status(self) -> dict[str, Any]:
        """Status of the engine's fallback layer (returns the raw engine payload)."""
        resp = await self._client.get("/v1/fallback/status")
        await self._raise_for_status(resp)
        return resp.json()  # type: ignore[no-any-return]

    async def shadow_summary(self) -> dict[str, Any]:
        """Shadow-mode evaluation summary (returns the raw engine payload)."""
        resp = await self._client.get("/v1/shadow/summary")
        await self._raise_for_status(resp)
        return resp.json()  # type: ignore[no-any-return]

    # ── JIT token minting ─────────────────────────────────────────────────────

    async def mint_token(self, req: MintTokenRequest) -> MintTokenResult:
        """Mint a scoped JIT token for an agent. Default TTL is 60 seconds."""
        payload = {
            "scope": req.scope,
            "acting_for": req.acting_for,
            "ttl_seconds": req.ttl_seconds or 60,
        }
        data = await self._post("/v1/tokens/mint", payload)
        return MintTokenResult(
            token=data["token"],
            token_id=data["token_id"],
            expires_at=datetime.fromtimestamp(data["expires_at"], tz=timezone.utc),
        )

    # ── Token revocation ──────────────────────────────────────────────────────

    async def revoke_token(self, token_id: str) -> RevokeTokenResult:
        """Immediately revoke a JIT token by its ID."""
        resp = await self._client.delete(f"/v1/tokens/{token_id}")
        await self._raise_for_status(resp)
        return RevokeTokenResult(**resp.json())

    # ── Multi-agent delegation ─────────────────────────────────────────────────

    async def delegate_scope(self, req: DelegateScopeRequest) -> DelegateScopeResult:
        """Delegate a constrained sub-scope from one agent to another."""
        with agent_tracer.agent_span(
            "ai.agent.delegate",
            req.delegator,
            AgentTypes.AUTONOMOUS,
            **{
                "ai.parent.agent": req.delegator,
                "ai.child.agent": req.delegatee,
                "ai.request.confidence": req.confidence or 1.0,
            },
        ) as _span:
            payload = {
                "delegator": req.delegator,
                "delegatee": req.delegatee,
                "scoped_to": req.scoped_to,
                "ttl_seconds": req.ttl_seconds or 60,
                "confidence": req.confidence,
                "acting_for": req.acting_for or "",
                "tenant_id": req.tenant_id or "",
            }
            data = await self._post("/v1/agent/delegate", payload)
            return DelegateScopeResult(
                token=data["token"],
                token_id=data["token_id"],
                expires_at=datetime.fromtimestamp(data["expires_at"], tz=timezone.utc),
                delegator=data["delegator"],
                delegatee=data["delegatee"],
                granted_scopes=data["granted_scopes"],
                trace_id=data["trace_id"],
            )

    # ── Health check ──────────────────────────────────────────────────────────

    async def is_healthy(self) -> bool:
        """Return True if the engine is reachable."""
        try:
            resp = await self._client.get("/healthz")
            return resp.is_success
        except AuthEngineError:
            return False

    # ── Audit log ─────────────────────────────────────────────────────────────

    async def list_audit_events(
        self, req: ListAuditEventsRequest | None = None
    ) -> ListAuditEventsResult:
        """List audit events from the platform."""
        if req is None:
            req = ListAuditEventsRequest()

        params: dict[str, str] = {}
        if req.limit != 20:
            params["limit"] = str(req.limit)
        if req.cursor != 0:
            params["cursor"] = str(req.cursor)
        if req.actor:
            params["actor"] = req.actor
        if req.action:
            params["action"] = req.action
        if req.decision:
            params["decision"] = req.decision
        if req.trace_id:
            params["trace_id"] = req.trace_id
        if req.from_time:
            params["from"] = req.from_time
        if req.to_time:
            params["to"] = req.to_time

        resp = await self._client.get("/api/v1/audit", params=params)
        await self._raise_for_status(resp)
        data = resp.json()

        events_raw = data.get("events", []) or []
        return ListAuditEventsResult(
            events=[AuditEvent(**e) for e in events_raw],
            count=data.get("count", 0),
            limit=data.get("limit", req.limit),
            cursor=data.get("cursor", 0),
            next_cursor=data.get("next_cursor", 0),
        )

    # ── Policy management ─────────────────────────────────────────────────────

    async def list_policies(
        self, _req: ListPoliciesRequest | None = None
    ) -> ListPoliciesResult:
        """List all policies for the authenticated user."""
        resp = await self._client.get("/api/policies")
        await self._raise_for_status(resp)
        data = resp.json()
        policies_raw = data.get("policies", []) or []
        count = len(policies_raw)
        return ListPoliciesResult(
            policies=[Policy(**p) for p in policies_raw],
            count=count,
        )

    async def get_policy(self, req: GetPolicyRequest) -> Policy:
        """Get a specific policy by ID."""
        resp = await self._client.get(f"/api/policies/{req.id}")
        await self._raise_for_status(resp)
        data = resp.json()
        return Policy(**data["policy"])

    async def upsert_policy(self, req: UpsertPolicyRequest) -> Policy:
        """Create or update a policy."""
        payload = {
            "name": req.name,
            "description": req.description,
            "rules": [r.model_dump() for r in req.rules],
            "isActive": req.is_active,
        }
        data = await self._post("/api/policies", payload)
        return Policy(**data["policy"])

    async def delete_policy(self, req: DeletePolicyRequest) -> DeletePolicyResult:
        """Delete a policy by ID."""
        resp = await self._client.delete(f"/api/policies/{req.id}")
        await self._raise_for_status(resp)
        data = resp.json()
        # Backend returns { deleted: true }
        return DeletePolicyResult(deleted=data.get("deleted", data.get("ok", False)))

    # ── Phase 2: Behavioral Analytics ─────────────────────────────────────────

    async def get_agent_reputation(self, agent_id: str) -> AgentReputation:
        resp = await self._client.get(f"/v1/analytics/reputation/{agent_id}")
        await self._raise_for_status(resp)
        return AgentReputation(**resp.json())

    async def list_agent_reputations(
        self,
        sort: str,
        limit: int | None = None,
        threshold: float | None = None,
    ) -> ReputationListResponse:
        params: dict[str, str] = {"sort": sort}
        if limit:
            params["limit"] = str(limit)
        if threshold:
            params["threshold"] = str(threshold)
        resp = await self._client.get("/v1/analytics/reputation", params=params)
        await self._raise_for_status(resp)
        return ReputationListResponse(**resp.json())

    async def get_agent_anomalies(
        self, agent_id: str, since: datetime | None = None
    ) -> AnomaliesResponse:
        params: dict[str, str] = {}
        if since:
            params["since"] = since.isoformat()
        resp = await self._client.get(f"/v1/analytics/anomalies/{agent_id}", params=params)
        await self._raise_for_status(resp)
        return AnomaliesResponse(**resp.json())

    async def get_agent_baseline(self, agent_id: str) -> BaselineResponse:
        resp = await self._client.get(f"/v1/analytics/baseline/{agent_id}")
        await self._raise_for_status(resp)
        return BaselineResponse(**resp.json())

    async def refresh_agent_baseline(self, agent_id: str) -> dict[str, Any]:
        resp = await self._client.post(f"/v1/analytics/baseline/{agent_id}/refresh", json={})
        await self._raise_for_status(resp)
        return resp.json()  # type: ignore[no-any-return]

    async def get_alerts(self, agent_id: str | None = None) -> AlertsResponse:
        params: dict[str, str] = {}
        if agent_id:
            params["agent_id"] = agent_id
        resp = await self._client.get("/v1/analytics/alerts", params=params)
        await self._raise_for_status(resp)
        return AlertsResponse(**resp.json())

    async def acknowledge_alert(
        self, alert_id: str, acknowledged_by: str
    ) -> dict[str, Any]:
        resp = await self._client.post(
            f"/v1/analytics/alerts/{alert_id}/acknowledge",
            json={"acknowledged_by": acknowledged_by},
        )
        await self._raise_for_status(resp)
        return resp.json()  # type: ignore[no-any-return]

    async def resolve_alert(self, alert_id: str) -> dict[str, Any]:
        resp = await self._client.post(f"/v1/analytics/alerts/{alert_id}/resolve", json={})
        await self._raise_for_status(resp)
        return resp.json()  # type: ignore[no-any-return]

    # ── OAuth Token Vault ──────────────────────────────────────────────────────

    async def vault_store(self, req: VaultStoreRequest) -> VaultStoreResult:
        """Store an OAuth credential in the encrypted vault."""
        payload: dict[str, Any] = {
            "agent_id": req.agent_id,
            "user_id": req.user_id,
            "provider": req.provider,
            "access_token": req.access_token,
        }
        if req.refresh_token:
            payload["refresh_token"] = req.refresh_token
        if req.scopes:
            payload["scopes"] = req.scopes
        if req.expires_in:
            payload["expires_in"] = req.expires_in
        data = await self._post("/v1/vault/store", payload)
        return VaultStoreResult(**{
            "id": data["id"],
            "agent_id": data["agent_id"],
            "user_id": data["user_id"],
            "provider": data["provider"],
            "scopes": data.get("scopes") or [],
            "expires_at": data.get("expires_at"),
            "created_at": data["created_at"],
        })

    async def vault_get_token(self, agent_id: str, user_id: str, provider: str) -> VaultTokenResult:
        """Retrieve an access token from the vault (auto-refreshes if expiring)."""
        resp = await self._client.get(
            "/v1/vault/token",
            params={"agent_id": agent_id, "user_id": user_id, "provider": provider},
        )
        await self._raise_for_status(resp)
        data = resp.json()
        return VaultTokenResult(**{
            "agent_id": data["agent_id"],
            "user_id": data["user_id"],
            "provider": data["provider"],
            "access_token": data["access_token"],
            "scopes": data.get("scopes") or [],
            "expires_at": data.get("expires_at"),
            "refreshed": data.get("refreshed", False),
        })

    async def vault_revoke(self, agent_id: str, user_id: str, provider: str) -> bool:
        """Revoke and delete a stored credential."""
        resp = await self._client.delete(
            "/v1/vault/credential",
            params={"agent_id": agent_id, "user_id": user_id, "provider": provider},
        )
        await self._raise_for_status(resp)
        return bool(resp.json().get("success", False))

    async def vault_list(self, agent_id: str) -> list[VaultCredentialSummary]:
        """List stored credential summaries for an agent (no tokens exposed)."""
        resp = await self._client.get("/v1/vault/list", params={"agent_id": agent_id})
        await self._raise_for_status(resp)
        return [VaultCredentialSummary(**c) for c in resp.json().get("credentials") or []]

    async def vault_providers(self) -> list[str]:
        """List available OAuth provider names configured in the engine."""
        resp = await self._client.get("/v1/vault/providers")
        await self._raise_for_status(resp)
        return resp.json().get("providers") or []

    # ── Agent Identity Registry ───────────────────────────────────────────────

    async def register_agent(self, req: RegisterAgentRequest) -> RegisteredAgent:
        """Register a new agent identity with a stable UUID."""
        payload: dict[str, Any] = {"name": req.name}
        if req.description is not None:
            payload["description"] = req.description
        if req.agent_type is not None:
            payload["agent_type"] = req.agent_type
        if req.owner_email is not None:
            payload["owner_email"] = req.owner_email
        if req.scopes is not None:
            payload["scopes"] = req.scopes
        if req.metadata is not None:
            payload["metadata"] = req.metadata
        data = await self._post("/v1/agents", payload)
        return RegisteredAgent(**data)

    async def list_agents(self, tenant_id: str | None = None) -> list[RegisteredAgent]:
        """List all registered agents, optionally filtered by tenant."""
        params = {"tenant_id": tenant_id} if tenant_id else {}
        resp = await self._client.get("/v1/agents", params=params)
        await self._raise_for_status(resp)
        return [RegisteredAgent(**a) for a in resp.json().get("agents") or []]

    async def get_agent(self, agent_id: str) -> RegisteredAgent:
        """Get a single registered agent by its stable ID."""
        resp = await self._client.get(f"/v1/agents/{agent_id}")
        await self._raise_for_status(resp)
        return RegisteredAgent(**resp.json())

    async def revoke_agent(self, agent_id: str) -> AgentStatusResult:
        """Permanently revoke an agent — all future token issuances are rejected."""
        resp = await self._client.delete(f"/v1/agents/{agent_id}")
        await self._raise_for_status(resp)
        d = resp.json()
        return AgentStatusResult(agent_id=d["agent_id"], status=d["status"])

    async def suspend_agent(self, agent_id: str) -> AgentStatusResult:
        """Suspend an agent (reversible). Use revoke_agent for permanent revocation."""
        data = await self._post(f"/v1/agents/{agent_id}/suspend", {})
        return AgentStatusResult(agent_id=data["agent_id"], status=data["status"])

    async def issue_agent_token(self, agent_id: str) -> AgentWorkloadToken:
        """Issue a short-lived OIDC-compatible RS256 JWT for a registered agent."""
        data = await self._post(f"/v1/agents/{agent_id}/token", {})
        return AgentWorkloadToken(
            token=data["token"],
            agent_id=data["agent_id"],
            scopes=data.get("scopes") or [],
            expires_at=data["expires_at"],
            issued_at=data["issued_at"],
        )

    # ── NHI Discovery + ISPM ──────────────────────────────────────────────────

    async def list_nhi(self, tenant_id: str | None = None) -> list[NHIEntry]:
        """List all NHIs (registered agents + shadow agents + credentials) with risk scores."""
        params = {"tenant_id": tenant_id} if tenant_id else {}
        resp = await self._client.get("/v1/nhi/inventory", params=params)
        await self._raise_for_status(resp)
        return [NHIEntry(**e) for e in resp.json().get("nhis") or []]

    async def get_nhi(self, nhi_id: str) -> NHIEntry:
        """Get a single NHI by ID with full OWASP findings and remediation."""
        resp = await self._client.get(f"/v1/nhi/inventory/{nhi_id}")
        await self._raise_for_status(resp)
        return NHIEntry(**resp.json())

    async def get_top_risks(
        self, tenant_id: str | None = None, limit: int = 10
    ) -> list[NHIEntry]:
        """Return the top-N highest-risk NHIs."""
        params: dict[str, Any] = {"limit": limit}
        if tenant_id:
            params["tenant_id"] = tenant_id
        resp = await self._client.get("/v1/nhi/risks", params=params)
        await self._raise_for_status(resp)
        return [NHIEntry(**e) for e in resp.json().get("top_risks") or []]

    async def trigger_nhi_scan(self, tenant_id: str | None = None) -> NHIScanResult:
        """Trigger a full NHI scan and return an aggregate posture summary."""
        params = {"tenant_id": tenant_id} if tenant_id else {}
        resp = await self._client.post("/v1/nhi/scan", params=params)
        await self._raise_for_status(resp)
        return NHIScanResult(**resp.json())

    async def get_nhi_stats(self, tenant_id: str | None = None) -> NHIStats:
        """Return lightweight aggregate NHI counts without running full checks."""
        params = {"tenant_id": tenant_id} if tenant_id else {}
        resp = await self._client.get("/v1/nhi/stats", params=params)
        await self._raise_for_status(resp)
        return NHIStats(**resp.json())

    # ── MCP OAuth 2.1 ────────────────────────────────────────────────────────

    async def register_oauth_client(
        self, req: RegisterOAuthClientRequest
    ) -> OAuthClient:
        """Dynamically register an MCP OAuth 2.1 client (RFC 7591)."""
        payload: dict[str, Any] = {}
        if req.client_name is not None:
            payload["client_name"] = req.client_name
        if req.redirect_uris is not None:
            payload["redirect_uris"] = req.redirect_uris
        if req.grant_types is not None:
            payload["grant_types"] = req.grant_types
        if req.scope is not None:
            payload["scope"] = req.scope
        if req.token_endpoint_auth_method is not None:
            payload["token_endpoint_auth_method"] = req.token_endpoint_auth_method
        data = await self._post("/oauth/clients", payload)
        return OAuthClient(
            client_id=data["client_id"],
            client_secret=data.get("client_secret"),
            client_name=data.get("client_name", ""),
            redirect_uris=data.get("redirect_uris") or [],
            grant_types=data.get("grant_types") or [],
            scope=data.get("scope", ""),
            token_endpoint_auth_method=data.get("token_endpoint_auth_method", ""),
            client_id_issued_at=data.get("client_id_issued_at", 0),
        )

    # ── HTTP helpers ──────────────────────────────────────────────────────────

    async def _post(
        self, path: str, payload: dict[str, Any], headers: dict[str, str] | None = None
    ) -> dict[str, Any]:
        resp = await self._client.post(path, json=payload, headers=headers)
        await self._raise_for_status(resp)
        return resp.json()  # type: ignore[no-any-return]

    @staticmethod
    async def _raise_for_status(
        resp: httpx.Response, allow_statuses: tuple[int, ...] = ()
    ) -> None:
        """Raise :class:`AuthEngineError` unless ``resp`` is a usable JSON answer.

        A body that is not JSON raises whatever the status: a server that
        does not serve the endpoint (the hosted cloud does not serve the
        review queue, for one) often answers with an HTML page, and that
        should read as a clear error rather than a JSON decode failure.
        Statuses in ``allow_statuses`` carry an answer in their body and are
        not errors.
        """
        try:
            method = resp.request.method
            path = resp.request.url.path
        except RuntimeError:  # a Response built without a request
            method, path = "", ""
        where = f"{method} {path}".strip() or "request"
        text = resp.text
        content_type = resp.headers.get("content-type")

        parsed: Any = None
        if text.strip():
            try:
                parsed = resp.json()
            except ValueError:
                preview = text[:_BODY_PREVIEW_CHARS]
                raise AuthEngineError(
                    message=(
                        f"{where} returned HTTP {resp.status_code} with a non-JSON body "
                        f"({content_type or 'no content-type'}). {_MISSING_ENDPOINT_HINT}"
                    ),
                    status=resp.status_code,
                    details=preview,
                    method=method or None,
                    path=path or None,
                    content_type=content_type,
                    body_preview=preview,
                ) from None

        if not resp.is_error or resp.status_code in allow_statuses:
            return

        error = parsed.get("error") if isinstance(parsed, dict) else None
        if resp.status_code in (404, 501):
            message = (
                f"{where} returned HTTP {resp.status_code}: {error}"
                if isinstance(error, str) and error
                else f"{where} returned HTTP {resp.status_code}. {_MISSING_ENDPOINT_HINT}"
            )
        elif error is not None:
            message = str(error)
        else:
            message = text
        raise AuthEngineError(
            message=message,
            status=resp.status_code,
            details=text,
            method=method or None,
            path=path or None,
            content_type=content_type,
        )
