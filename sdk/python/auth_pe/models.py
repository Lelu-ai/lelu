"""Lelu Python SDK — Pydantic v2 models."""

from __future__ import annotations

from datetime import datetime
from decimal import Decimal
import math
from typing import Annotated, Any, Literal

from pydantic import (
    AliasChoices,
    BaseModel,
    BeforeValidator,
    ConfigDict,
    Field,
    field_validator,
    model_serializer,
    model_validator,
)


# ─── Requests ─────────────────────────────────────────────────────────────────

# "anthropic" is deliberately excluded: Anthropic's API exposes no token-level
# log-probs or probabilities on any model, and the engine rejects it too
# (engine/internal/confidence/extract.go).
ConfidenceProvider = Literal["openai", "anthropic", "bedrock", "local"]
ConfidenceSource = Literal["logprobs", "consistency", "self_reported", "none"]


def resource_strings(value: Any) -> Any:
    """Turns number and boolean resource values into the strings the engine uses.

    100, 100.0 and "100" are the same resource to policy and to an approval.
    Anything else is left for the dict[str, str] check to reject.
    """
    if not isinstance(value, dict):
        return value
    out: dict[Any, Any] = {}
    for k, v in value.items():
        if isinstance(v, bool):
            v = "true" if v else "false"
        elif isinstance(v, int):
            v = str(v)
        elif isinstance(v, float) and math.isfinite(v):
            v = str(int(v)) if v.is_integer() else format(Decimal(repr(v)), "f")
        out[k] = v
    return out


# Accepts str, int, float and bool values; holds strings once validated.
ResourceFields = Annotated[dict[str, str], BeforeValidator(resource_strings)]


def _ensure_finite_float(value: float, field_name: str) -> float:
    if isinstance(value, bool) or not isinstance(value, (int, float)) or not math.isfinite(value):
        raise ValueError(f"{field_name} must be a finite number")
    return float(value)


class ConsistencySignal(BaseModel):
    """Lower-assurance confidence for providers without log-probs, such as Claude.

    ``self_consistency`` (default): ``agreeing`` of ``samples`` samples of the
    next tool call proposed the same call. ``verifier``: a second model rated
    the proposed call ``score`` in [0, 1]. The engine scores it against its own,
    stricter thresholds and reports ``confidence_source == "consistency"``,
    never as a provider signal. Mirrors ``confidence.Consistency`` in
    ``engine/internal/confidence/consistency.go``.
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    method: Literal["self_consistency", "verifier"] = "self_consistency"
    samples: int | None = Field(default=None, ge=1)
    agreeing: int | None = Field(default=None, ge=0)
    score: float | None = Field(default=None)

    @model_validator(mode="after")
    def _validate_method_fields(self) -> "ConsistencySignal":
        if self.method == "self_consistency":
            if self.samples is None or self.agreeing is None:
                raise ValueError("self_consistency requires samples and agreeing")
            if self.agreeing > self.samples:
                raise ValueError("agreeing cannot exceed samples")
            if self.score is not None:
                raise ValueError("score is for method 'verifier'")
        else:
            if self.score is None:
                raise ValueError("verifier requires score")
            fv = _ensure_finite_float(self.score, "score")
            if not 0.0 <= fv <= 1.0:
                raise ValueError("score must be in [0, 1]")
            if self.samples is not None or self.agreeing is not None:
                raise ValueError("samples and agreeing are for method 'self_consistency'")
        return self

    def to_wire_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {"method": self.method}
        if self.method == "self_consistency":
            out["samples"] = self.samples
            out["agreeing"] = self.agreeing
        else:
            out["score"] = self.score
        return out

    def extract_score(self) -> float:
        if self.method == "self_consistency":
            assert self.samples is not None and self.agreeing is not None
            return self.agreeing / self.samples
        assert self.score is not None
        return float(self.score)


class ConfidenceSignal(BaseModel):
    """Raw token-level or entropy confidence data from an LLM provider response.

    Mirrors ``ConfidenceSignalSchema`` in the TypeScript SDK and
    ``confidence.Signal`` in ``engine/internal/confidence/extract.go``. The
    engine extracts the score from these fields directly so callers work
    against strict engines where self-reported ``confidence`` is disabled.
    """

    model_config = ConfigDict(frozen=True, populate_by_name=True, extra="forbid")

    provider: ConfidenceProvider
    token_logprobs: list[float] | None = Field(
        default=None,
        validation_alias=AliasChoices("token_logprobs", "tokenLogProbs"),
        description="Token log-probs (OpenAI or Bedrock log-prob model families).",
    )
    token_probabilities: list[float] | None = Field(
        default=None,
        validation_alias=AliasChoices("token_probabilities", "tokenProbabilities"),
        description="Token probabilities in [0, 1] (Bedrock or local models).",
    )
    entropy: float | None = Field(
        default=None,
        description="Output-distribution entropy >= 0 (local models).",
    )
    entropy_max: float | None = Field(
        default=None,
        validation_alias=AliasChoices("entropy_max", "entropyMax"),
        description="Max entropy > 0 used to normalise entropy (local models).",
    )
    consistency: ConsistencySignal | None = Field(
        default=None,
        description=(
            "Lower-assurance consistency signal for providers without log-probs "
            "(e.g. Anthropic). Not combinable with token data."
        ),
    )

    @field_validator("token_logprobs")
    @classmethod
    def _validate_token_logprobs(cls, v: list[float] | None) -> list[float] | None:
        if v is None:
            return None
        if not v:
            raise ValueError("token_logprobs cannot be empty")
        return [_ensure_finite_float(item, "token_logprobs") for item in v]

    @field_validator("token_probabilities")
    @classmethod
    def _validate_token_probabilities(cls, v: list[float] | None) -> list[float] | None:
        if v is None:
            return None
        if not v:
            raise ValueError("token_probabilities cannot be empty")
        out: list[float] = []
        for item in v:
            fv = _ensure_finite_float(item, "token_probabilities")
            if not 0.0 <= fv <= 1.0:
                raise ValueError("token_probabilities must be in [0, 1]")
            out.append(fv)
        return out

    @field_validator("entropy")
    @classmethod
    def _validate_entropy(cls, v: float | None) -> float | None:
        if v is None:
            return None
        fv = _ensure_finite_float(v, "entropy")
        if fv < 0.0:
            raise ValueError("entropy must be >= 0")
        return fv

    @field_validator("entropy_max")
    @classmethod
    def _validate_entropy_max(cls, v: float | None) -> float | None:
        if v is None:
            return None
        fv = _ensure_finite_float(v, "entropy_max")
        if fv <= 0.0:
            raise ValueError("entropy_max must be > 0")
        return fv

    @model_validator(mode="after")
    def _validate_provider_fields(self) -> "ConfidenceSignal":
        if self.consistency is not None:
            if (
                self.token_logprobs is not None
                or self.token_probabilities is not None
                or self.entropy is not None
                or self.entropy_max is not None
            ):
                raise ValueError(
                    "a confidence signal carries either token data or consistency, not both"
                )
            return self
        if self.provider == "anthropic":
            raise ValueError(
                "provider 'anthropic' exposes no token-level data; send consistency "
                "(LeluClient.signal_from.consistency) or omit the signal"
            )
        if self.provider == "openai":
            if not self.token_logprobs:
                raise ValueError("provider 'openai' requires token_logprobs")
        elif self.provider == "bedrock":
            if not self.token_logprobs and not self.token_probabilities:
                raise ValueError(
                    "provider 'bedrock' requires token_logprobs or token_probabilities"
                )
        elif self.provider == "local":
            if not self.token_probabilities and self.entropy is None:
                raise ValueError(
                    "provider 'local' requires token_probabilities or entropy"
                )
        return self

    def to_wire_dict(self) -> dict[str, Any]:
        """Serialize into the engine's snake_case ``confidence_signal`` JSON shape."""
        payload: dict[str, Any] = {"provider": self.provider}
        if self.token_logprobs is not None:
            payload["token_logprobs"] = list(self.token_logprobs)
        if self.token_probabilities is not None:
            payload["token_probabilities"] = list(self.token_probabilities)
        if self.entropy is not None:
            payload["entropy"] = self.entropy
        if self.entropy_max is not None:
            payload["entropy_max"] = self.entropy_max
        if self.consistency is not None:
            payload["consistency"] = self.consistency.to_wire_dict()
        return payload

    @model_serializer
    def _serialize_model(self) -> dict[str, Any]:
        return self.to_wire_dict()

    def extract_score(self) -> float:
        """Compute the confidence score in [0, 1] matching ``confidence/extract.go``."""
        if self.consistency is not None:
            return self.consistency.extract_score()
        if self.provider == "openai":
            assert self.token_logprobs is not None
            return _score_from_logprobs(self.token_logprobs)
        if self.provider == "bedrock":
            if self.token_logprobs:
                return _score_from_logprobs(self.token_logprobs)
            assert self.token_probabilities is not None
            return sum(self.token_probabilities) / len(self.token_probabilities)
        if self.token_probabilities:
            return sum(self.token_probabilities) / len(self.token_probabilities)
        assert self.entropy is not None
        max_entropy = (
            self.entropy_max if self.entropy_max is not None and self.entropy_max > 0 else 1.0
        )
        return max(0.0, min(1.0, 1.0 - (self.entropy / max_entropy)))


def _score_from_logprobs(values: list[float]) -> float:
    total = sum(max(0.0, min(1.0, math.exp(lp))) for lp in values)
    return total / len(values)


class AgentContext(BaseModel):
    """LLM agent context, including an optional provider ``confidence_signal``.

    Defined above ``AuthorizeRequest`` so the forward reference in
    ``AuthorizeRequest.context`` resolves cleanly under
    ``from __future__ import annotations``.
    """

    model_config = ConfigDict(populate_by_name=True)

    confidence_signal: ConfidenceSignal | None = Field(
        default=None,
        validation_alias=AliasChoices("confidence_signal", "signal"),
        description=(
            "Confidence signal derived from your LLM provider's response via "
            "LeluClient.signal_from. Preferred over confidence: the engine "
            "extracts the score from the raw token/entropy data itself, so it "
            "works when CONFIDENCE_ALLOW_UNVERIFIED is false."
        ),
    )
    confidence: float | None = Field(
        default=None,
        ge=0.0,
        le=1.0,
        description=(
            "Self-reported confidence score (0–1). Dev-mode only: honored when "
            "the engine runs with CONFIDENCE_ALLOW_UNVERIFIED=true; strict "
            "engines ignore it. Prefer confidence_signal. Omit both to let the "
            "engine apply its MissingSignalMode policy (default: deny)."
        ),
    )
    acting_for: str | None = Field(default=None, description="User the agent acts on behalf of")
    scope: str | None = Field(default=None, description="Requested agent scope")
    session_id: str | None = Field(
        default=None,
        max_length=256,
        description=(
            "Groups calls from one agent session. With a session_rules block in "
            "the policy, egress after a sensitive read in the same session goes "
            "to human review. Use one stable id per conversation or run."
        ),
    )
    original_request: str | None = Field(
        default=None,
        description=(
            "The user's request that started this task, as your harness captured it "
            "(for example Claude Code's UserPromptSubmit prompt). Only a policy rule "
            "with auto_approve: task_aligned reads it, to approve a low-risk held call "
            "the request clearly asks for. Not part of the payload an approval is "
            "bound to. See docs/TASK_ALIGNED_AUTO_APPROVE.md."
        ),
    )

    @field_validator("confidence")
    @classmethod
    def validate_confidence(cls, v: float | None) -> float | None:
        if v is not None and (not math.isfinite(v) or not 0.0 <= v <= 1.0):
            raise ValueError(f"confidence must be between 0 and 1, got {v}")
        return v


class AuthorizeRequest(BaseModel):
    """Primary authorization request — used for both human users and AI agents."""

    tool: str = Field(..., min_length=1, max_length=128, description="Tool name to authorize")
    actor: str | None = Field(
        default=None,
        description=(
            "Agent identity — selects the agent_scopes policy. A self-hosted engine "
            "rejects a request without one, unless it carries a verified agent token."
        ),
    )
    context: AgentContext | None = Field(
        default=None,
        description="Structured agent context (confidence, acting_for, scope)",
    )
    args: dict[str, Any] | None = Field(default=None, description="Optional tool arguments")
    resource: ResourceFields | None = Field(
        default=None, description="Target resource attributes forwarded to the policy"
    )
    tenant_id: str | None = Field(default=None, description="Tenant identifier for multi-tenant engines")


class AuthRequest(BaseModel):
    """Legacy human authorization request. Use AuthorizeRequest instead."""

    user_id: str = Field(..., min_length=1, description="Requesting user ID")
    action: str = Field(..., min_length=1, description="Action to authorize")
    resource: ResourceFields | None = Field(default=None, description="Target resource")


class AgentAuthRequest(BaseModel):
    """Legacy agent authorization request. Use AuthorizeRequest instead."""

    actor: str = Field(..., min_length=1, description="Agent identifier")
    action: str = Field(..., min_length=1, description="Action to authorize")
    resource: ResourceFields | None = Field(
        default=None, description="Target resource attributes forwarded to the policy"
    )
    args: dict[str, Any] | None = Field(default=None, description="Optional tool arguments")
    # Optional, as it is for the engine: with no confidence or signal the
    # engine applies its MissingSignalMode policy. Defaults to an empty
    # context so ``req.context.<field>`` keeps working.
    context: AgentContext = Field(default_factory=AgentContext)


class MintTokenRequest(BaseModel):
    """JIT token minting request."""

    scope: str = Field(..., min_length=1)
    acting_for: str | None = None
    ttl_seconds: int | None = Field(default=None, gt=0)


class DelegateScopeRequest(BaseModel):
    """Agent-to-agent delegation request."""

    delegator: str = Field(..., min_length=1, description="Agent delegating the scope")
    delegatee: str = Field(..., min_length=1, description="Agent receiving the scope")
    scoped_to: list[str] = Field(default_factory=list, description="Actions to grant")
    ttl_seconds: int | None = Field(default=None, gt=0, description="Token TTL (capped by policy)")
    confidence: float = Field(default=1.0, ge=0.0, le=1.0)
    acting_for: str | None = None
    tenant_id: str | None = None


# ─── Decisions ────────────────────────────────────────────────────────────────


class AlignmentField(BaseModel):
    """How one part of a call was, or was not, grounded in the user's request."""

    #: "action", "resource.<key>" or "args.<path>"; never the value.
    field: str
    grounded: bool
    how: str = ""


class AlignmentJudgment(BaseModel):
    """A task-alignment judge's verdict."""

    judge: str
    aligned: bool
    reason: str = ""
    fields: list[AlignmentField] = Field(default_factory=list)


class TaskAlignment(BaseModel):
    """The engine's record of a task-aligned auto-approve decision (#380)."""

    mode: str = "task_aligned"
    rule: str | None = None
    auto_approved: bool = False
    #: Causes that ruled auto-approval out, e.g. "session_taint", "injection".
    excluded: list[str] = Field(default_factory=list)
    original_request_sha256: str | None = None
    original_request_bytes: int = 0
    judgment: AlignmentJudgment | None = None


class AuthDecision(BaseModel):
    """Result of an authorization check."""

    request_id: str = Field(
        ...,
        description=(
            "Correlation/trace ID for this decision — for logs and support, "
            "NOT a handle to the review queue. Anything that polls, resolves "
            "or redeems a paused action takes review_id instead; passing this "
            "there looks plausible and fails. See review_id below."
        ),
    )
    tool: str = Field(..., description="Tool name that was evaluated")
    decision: str = Field(..., description="allow | deny | human_review | compute")
    reason: str = Field(..., description="Human-readable explanation")
    rule: str = Field(..., description="Rule that matched")
    policy_name: str | None = Field(default=None, description="Policy that matched, if any")
    latency_ms: float = Field(..., description="Evaluation latency in milliseconds")
    mode: str = Field(..., description="live | sandbox")
    key_id: str | None = Field(default=None, description="API key ID, if authenticated")
    timestamp: str = Field(..., description="ISO 8601 timestamp")
    safe_tool: str | None = Field(default=None, description="Safe alternative tool (present when decision == 'compute')")
    safe_args: dict[str, object] | None = Field(default=None, description="Replacement args for safe_tool (present when decision == 'compute')")
    input_hash: str | None = Field(default=None, description="SHA-256 of the request payload — tamper-proof record of what was asked")
    output_hash: str | None = Field(default=None, description="SHA-256 of the decision response — tamper-proof record of what was decided")
    policy_digest: str | None = Field(default=None, description="SHA-256 of the policy bytes active at evaluation time")
    confidence_used: float = Field(default=0.0, description="Confidence value the engine evaluated with")
    effective_scope: str | None = Field(default=None, description="Scope the engine actually granted")
    downgraded_scope: str | None = Field(default=None, description="Set when the requested scope was downgraded")
    review_id: str | None = Field(
        default=None,
        description=(
            "Queue item ID when decision == 'human_review' — needed to poll "
            "get_review()/wait_review() or resolve via approve_review()/deny_review(). "
            "Without this a human_review decision is unaddressable."
        ),
    )
    risk_score: float | None = Field(default=None, description="Composite risk score, when risk evaluation ran")
    risk_criticality: float | None = Field(default=None)
    risk_reliability: float | None = Field(default=None)
    risk_anomaly_factor: float | None = Field(default=None)
    injection_score: float | None = Field(
        default=None, description="Prompt-injection screen score (0-1), when it found something"
    )
    risk_injection_factor: float | None = Field(
        default=None, description="Multiplier the injection score put on risk_score"
    )
    shadow_mode: bool = Field(default=False, description="True when the engine evaluated in shadow mode")
    would_have_allowed: bool | None = Field(default=None, description="Shadow mode: the decision that would have applied")
    would_have_reason: str | None = Field(default=None)
    would_have_requires_human_review: bool | None = Field(default=None)
    provider_signal_present: bool | None = Field(
        default=None,
        description=(
            "True when the engine's confidence came from the confidence_signal you sent "
            "(provider log-probs), False when it was self-reported or missing; None from "
            "engines that don't report it. Policy can require it "
            "(context.provider_signal_present). It checks the signal's shape, not that a "
            "provider produced it."
        ),
    )
    confidence_source: ConfidenceSource | None = Field(
        default=None,
        description=(
            "Where the engine's confidence came from: 'logprobs', 'consistency' (a "
            "lower-assurance signal scored against its own thresholds), 'self_reported' "
            "or 'none'; None from engines that don't report it. Policy can read it "
            "(context.confidence_source)."
        ),
    )
    auto_approved: bool = Field(
        default=False,
        description="True when a rule with auto_approve: task_aligned allowed the call without a reviewer.",
    )
    task_alignment: TaskAlignment | None = Field(
        default=None,
        description=(
            "Set when the rule that held the call opted into auto-approve: whether it "
            "applied, which causes ruled it out, and the judge's verdict."
        ),
    )

    @property
    def allowed(self) -> bool:
        """Convenience shorthand — True when decision == 'allow'."""
        return self.decision == "allow"

    @property
    def requires_human_review(self) -> bool:
        """Convenience shorthand — True when decision == 'human_review'."""
        return self.decision == "human_review"

    @property
    def computed(self) -> bool:
        """True when decision == 'compute' — agent should use safe_tool/safe_args."""
        return self.decision == "compute"


class AgentAuthDecision(AuthDecision):
    """
    Backward-compatible agent authorization result.
    Extends AuthDecision with legacy fields.
    """

    confidence_used: float = Field(default=0.0, description="Confidence score passed in the request")
    trace_id: str = Field(default="", description="Alias for request_id — kept for backward compat")
    downgraded_scope: str | None = Field(default=None)


class MintTokenResult(BaseModel):
    """JIT token minting result."""

    token: str
    token_id: str
    expires_at: datetime


class DelegateScopeResult(BaseModel):
    """Result of a successful agent-to-agent delegation."""

    token: str
    token_id: str
    expires_at: datetime
    delegator: str
    delegatee: str
    granted_scopes: list[str]
    trace_id: str


class RevokeTokenResult(BaseModel):
    """Token revocation result."""

    success: bool


# ─── Human review queue (engine /v1/queue) ────────────────────────────────────


class ExecutionReport(BaseModel):
    """What happened when the agent ran a redeemed call."""

    status: str  # succeeded | failed
    output_hash: str | None = None
    error: str | None = None
    reported_at: datetime | None = None


class StandingGrant(BaseModel):
    """
    A reviewer's standing approval, created by approving a review with
    ``scope="same_call"`` or ``scope="action"``. Until it expires or is
    revoked, matching calls that would otherwise go to human review are
    allowed. It never overrides a deny.
    """

    id: str
    tenant_id: str | None = None
    actor: str
    actor_verified: bool = False
    action: str
    scope: str  # same_call | action
    fingerprint: str | None = None
    review_id: str
    granted_by: str
    created_at: datetime
    expires_at: datetime
    revoked_at: datetime | None = None
    revoked_by: str | None = None


class ApproveResult(BaseModel):
    """The engine's answer to an approval."""

    success: bool = False
    resolved_by: str | None = None
    reviewer_authenticated: bool = False
    #: "pending" while an item that needs several reviewers waits for more.
    status: str | None = None
    approvals: int | None = None
    approvals_required: int | None = None
    #: The standing grant a ``same_call`` or ``action`` approval created.
    grant: StandingGrant | None = None
    #: Set when the approval succeeded but its grant could not be stored.
    grant_error: str | None = None
    #: Set when the approval succeeded but the MCP tool definition under
    #: review could not be accepted.
    mcp_tool_error: str | None = None


class ReviewCheck(BaseModel):
    """One engine check that asked for something stricter than allow."""

    #: confidence | policy | risk | mcp_tool | session_taint | injection | missing_signal
    check: str
    #: What this check alone asked for: review | read_only | deny.
    outcome: str
    #: The check's explanation. It can quote the call: treat it as untrusted.
    reason: str = ""


class ReviewWhy(BaseModel):
    """Why a review item was held."""

    checks: list[ReviewCheck] = Field(default_factory=list)
    #: The confidence the decision used; 0 when none was sent.
    confidence: float = 0.0
    #: True when that confidence came from a provider signal.
    provider_signal_present: bool = False
    #: "logprobs", "consistency", "self_reported" or "none"; None from older engines.
    confidence_source: ConfidenceSource | None = None
    #: True when the call sent no confidence at all.
    confidence_missing: bool = False
    risk_score: float | None = None
    risk_criticality: float | None = None
    #: The actor's denials in the engine's anomaly window.
    recent_denials: int | None = None
    #: Set when the rule that held the call opted into auto_approve:
    #: task_aligned and the engine still held it.
    task_alignment: TaskAlignment | None = None


class ReviewItem(BaseModel):
    """A human-review queue item, as returned by the engine."""

    id: str
    tenant_id: str | None = None
    actor: str = ""
    action: str = ""
    resource: dict[str, str] | None = None
    confidence_score: float = 0.0
    reason: str = ""
    acting_for: str | None = None
    #: The call arguments ``payload_fingerprint`` was computed over, so a
    #: reviewer sees what an approval binds. Can be a preview
    #: (``args_truncated``), redacted (``args_redacted``, under
    #: LELU_AUDIT_PAYLOAD_MODE=redact or hash) or dropped after resolution
    #: (``args_cleared``); the fingerprint always covers the full args.
    args: dict[str, Any] | None = None
    #: The call's scope, also bound by the fingerprint.
    scope: str | None = None
    #: True when ``args`` is a preview of arguments over 64 KiB of JSON.
    args_truncated: bool = False
    #: Size in bytes of the full arguments' JSON when ``args_truncated``.
    args_bytes: int | None = None
    #: True when values in ``args`` were replaced under a payload privacy mode.
    args_redacted: bool = False
    #: True when ``args`` was dropped after the item resolved (privacy mode).
    args_cleared: bool = False
    #: Hash binding the approval to actor, action, resource, args, acting_for and scope.
    payload_fingerprint: str | None = None
    #: The pinned MCP tool definition the fingerprint also binds: ``{"server", "name", "hash"}``.
    mcp_tool: dict[str, str] | None = None
    enqueued_at: datetime | None = None
    status: str = "pending"
    resolved_at: datetime | None = None
    resolved_by: str | None = None
    resolution_note: str | None = None
    #: Distinct reviewers the item needs (the rule's approvals_required). None means one.
    approvals_required: int | None = None
    #: Approvals recorded so far, one per reviewer: ``{"by", "at", "note"}``.
    approvals: list[dict[str, Any]] | None = None
    #: When a review.escalated event was sent for this item.
    escalated_at: datetime | None = None
    #: What the agent reported after running the redeemed call.
    execution: ExecutionReport | None = None
    #: When the item should be decided by: the rule's ``review_sla``, or the
    #: engine's LELU_REVIEW_ESCALATE_AFTER. None when neither is set.
    due_at: datetime | None = None
    #: True while the item is still pending past ``due_at``.
    sla_breached: bool = False
    #: Why the call was held: every check that fired and the signals used.
    why: ReviewWhy | None = None

    @property
    def pending(self) -> bool:
        return self.status == "pending"

    @property
    def approved(self) -> bool:
        return self.status == "approved"


class ListReviewsResult(BaseModel):
    """Pending review items."""

    items: list[ReviewItem]
    count: int = 0
    #: Every pending item, when the engine reports it; ``items`` is the newest page.
    total: int | None = None


class RedeemResult(BaseModel):
    """
    The engine's answer to "may I execute *this* payload against that
    approval, right now?"

    An approval on its own only says a reviewer said yes to something. It
    doesn't say yes to whatever the agent happens to run next. Redeeming
    re-checks the payload against the one that was actually approved, so a
    request mutated in between fails instead of riding a valid approval.

    ``allowed`` is false for every failure — mismatched payload, still
    pending, denied, expired, or an approval that was never bound to a
    payload at all. ``reason`` says which, without echoing the approved
    payload back (it would otherwise be an oracle for discovering it).
    """

    allowed: bool = False
    reason: str = ""
    review_id: str = ""
    trace_id: str = ""


# ─── Output scanning (engine /v1/scan/output) ─────────────────────────────────


class ScanOutputResult(BaseModel):
    """Indirect prompt-injection scan verdict for a tool output."""

    safe: bool
    detected: bool
    pattern: str | None = None
    source: str | None = None
    method: str | None = None
    score: float = 0.0


# ─── Engine policy (engine /v1/policy) ────────────────────────────────────────


class EnginePolicyInfo(BaseModel):
    """Metadata about the policy currently loaded in the engine."""

    digest: str
    policy_path: str | None = None
    source: str = "engine"


class PolicyValidationResult(BaseModel):
    """Result of validating policy bytes against a throwaway evaluator."""

    valid: bool
    digest: str | None = None


class PolicyUpdateResult(BaseModel):
    """Result of replacing the engine's active policy."""

    digest: str
    previous_digest: str | None = None
    loaded_at: str | None = None


# ─── Policy simulator (engine /v1/simulator/replay) ───────────────────────────


class SimulatorTraceItem(BaseModel):
    """One historical trace replayed against a proposed policy."""

    model_config = ConfigDict(populate_by_name=True)

    id: str | None = None
    kind: Literal["human", "agent"]
    tenant_id: str
    user_id: str | None = None
    actor: str | None = None
    action: str
    resource: dict[str, str] | None = None
    acting_for: str | None = None
    scope: str | None = None
    confidence: float | None = None
    confidence_signal: ConfidenceSignal | None = Field(
        default=None,
        validation_alias=AliasChoices("confidence_signal", "signal"),
    )


class SimulatorDecision(BaseModel):
    """A single before/after decision within a replayed trace."""

    allowed: bool
    requires_human_review: bool
    downgraded_scope: str | None = None
    reason: str
    outcome: Literal["allow", "review", "deny"]
    confidence_used: float | None = None


class SimulatorReplayDelta(BaseModel):
    """Before/after decision pair for one replayed trace."""

    id: str | None = None
    index: int
    kind: str
    action: str
    actor: str | None = None
    user_id: str | None = None
    changed: bool
    before: SimulatorDecision
    after: SimulatorDecision


class SimulatorReplaySummary(BaseModel):
    """Aggregate counts across all replayed traces."""

    total: int
    changed: int
    allow_to_deny: int
    allow_to_review: int
    review_to_deny: int
    deny_to_allow: int
    review_to_allow: int
    deny_to_review: int
    other_changes: int


class SimulatorReplayRequest(BaseModel):
    """Replay historical traces against a proposed policy before promoting it."""

    proposed_policy_yaml: str
    traces: list[SimulatorTraceItem]


class SimulatorReplayResponse(BaseModel):
    """Result of a policy simulator replay."""

    summary: SimulatorReplaySummary
    items: list[SimulatorReplayDelta]


# ─── Audit ────────────────────────────────────────────────────────────────────


class AuditEvent(BaseModel):
    """A single audit event from the platform."""

    id: int
    trace_id: str
    user_id: str | None = None
    key_id: str | None = None
    actor: str
    action: str
    decision: str = Field(..., description="allowed | denied | human_review | compute")
    reason: str
    rule: str
    policy_name: str | None = None
    confidence: float
    latency_ms: float
    mode: str
    input_hash: str | None = None
    output_hash: str | None = None
    policy_digest: str | None = None
    created_at: str


class ListAuditEventsRequest(BaseModel):
    """Request for listing audit events."""

    limit: int = Field(default=20, ge=1, le=500)
    cursor: int = Field(default=0, ge=0)
    actor: str | None = None
    action: str | None = None
    decision: str | None = None
    trace_id: str | None = None
    from_time: str | None = None
    to_time: str | None = None


class ListAuditEventsResult(BaseModel):
    """Result of listing audit events."""

    events: list[AuditEvent]
    count: int
    limit: int
    cursor: int
    next_cursor: int


# ─── Policies ─────────────────────────────────────────────────────────────────


class PolicyRule(BaseModel):
    """A single rule within a policy."""

    id: str
    pattern: str = Field(..., description="Regex matched against the tool name (case-insensitive)")
    decision: str = Field(..., description="allow | deny | human_review")
    reason: str


class Policy(BaseModel):
    """A policy stored in the platform."""

    id: str
    user_id: str
    name: str
    description: str
    rules: list[PolicyRule]
    is_active: bool
    created_at: str
    updated_at: str


class ListPoliciesRequest(BaseModel):
    """Request for listing policies."""

    limit: int | None = None


class ListPoliciesResult(BaseModel):
    """Result of listing policies."""

    policies: list[Policy]
    count: int


class GetPolicyRequest(BaseModel):
    """Request for getting a specific policy."""

    id: str = Field(..., min_length=1, description="Policy ID")


class UpsertPolicyRequest(BaseModel):
    """Request for creating or updating a policy."""

    name: str = Field(..., min_length=1)
    description: str = Field(default="")
    rules: list[PolicyRule]
    is_active: bool = Field(default=True)


class DeletePolicyRequest(BaseModel):
    """Request for deleting a policy."""

    id: str = Field(..., min_length=1, description="Policy ID")


class DeletePolicyResult(BaseModel):
    """Result of deleting a policy."""

    deleted: bool


# ─── Errors ───────────────────────────────────────────────────────────────────


class AuthEngineError(Exception):
    """Raised when the Lelu platform returns an error response, or none.

    ``status`` is None when the engine never answered (unreachable, or timed
    out); ``__cause__`` is then the ``httpx`` error.

    ``method`` and ``path`` name the failed request when known. For a
    response whose body is not JSON (an HTML 404 page from a server that does
    not serve the endpoint, say), ``content_type`` is its Content-Type and
    ``body_preview`` at most its first 100 characters.
    """

    def __init__(
        self,
        message: str,
        status: int | None = None,
        details: Any = None,
        *,
        method: str | None = None,
        path: str | None = None,
        content_type: str | None = None,
        body_preview: str | None = None,
    ) -> None:
        super().__init__(message)
        self.status = status
        self.details = details
        self.method = method
        self.path = path
        self.content_type = content_type
        self.body_preview = body_preview

    def __repr__(self) -> str:
        return f"AuthEngineError(message={str(self)!r}, status={self.status})"


# ─── Phase 2: Behavioral Analytics ───────────────────────────────────────────


class AgentReputation(BaseModel):
    agent_id: str
    reputation_score: float = Field(..., ge=0.0, le=1.0)
    decision_count: int = Field(..., ge=0)
    accuracy_rate: float = Field(..., ge=0.0, le=1.0)
    calibration_score: float = Field(..., ge=0.0, le=1.0)
    last_updated: str
    confidence_sum: float
    correct_decisions: int = Field(..., ge=0)
    high_conf_errors: int = Field(..., ge=0)
    low_conf_correct: int = Field(..., ge=0)


class AnomalyResult(BaseModel):
    agent_id: str
    timestamp: str
    anomaly_score: float = Field(..., ge=0.0, le=1.0)
    is_anomaly: bool
    severity: str
    features: dict[str, float]
    explanation: str
    action: str
    confidence: float
    latency: float
    outcome: str


class BaselineHealth(BaseModel):
    agent_id: str
    overall_health: float = Field(..., ge=0.0, le=1.0)
    sample_count: int = Field(..., ge=0)
    age: float
    last_updated: str
    confidence_variance: float
    latency_variance: float
    action_diversity: int = Field(..., ge=0)
    temporal_coverage: float = Field(..., ge=0.0, le=1.0)
    confidence_drift: float
    latency_drift: float
    pattern_drift: float
    needs_refresh: bool
    recommended_actions: list[str]


class DriftAnalysis(BaseModel):
    agent_id: str
    detected_at: str
    drift_score: float = Field(..., ge=0.0, le=1.0)
    drift_type: str
    severity: str
    baseline_age: float
    recent_samples: int = Field(..., ge=0)
    explanation: str
    recommendations: list[str]


class Alert(BaseModel):
    id: str
    rule_id: str
    agent_id: str
    timestamp: str
    title: str
    description: str
    severity: str
    priority: int = Field(..., ge=1, le=5)
    trigger_data: dict[str, Any]
    context: dict[str, Any]
    status: str
    acked_by: str | None = None
    acked_at: str | None = None
    resolved_at: str | None = None
    group_id: str | None = None
    group_count: int = Field(default=1)
    tags: dict[str, str]
    channels: list[str]


class ReputationListResponse(BaseModel):
    agents: list[AgentReputation]
    total: int
    sort: str
    threshold: float | None = None


class AnomaliesResponse(BaseModel):
    agent_id: str
    anomalies: list[AnomalyResult]
    total: int
    since: str


class BaselineResponse(BaseModel):
    agent_id: str
    health: BaselineHealth
    drift: DriftAnalysis


class AlertsResponse(BaseModel):
    alerts: list[Alert]
    total: int


class AcknowledgeAlertRequest(BaseModel):
    acknowledged_by: str = Field(..., min_length=1)


# ─── Vault ────────────────────────────────────────────────────────────────────


class VaultStoreRequest(BaseModel):
    """Request to store an OAuth credential in the vault."""

    agent_id: str = Field(..., description="Agent identifier")
    user_id: str = Field(..., description="User the credential belongs to")
    provider: str = Field(..., description="OAuth provider name, e.g. 'google', 'github'")
    access_token: str = Field(..., description="OAuth access token")
    refresh_token: str | None = Field(default=None, description="OAuth refresh token")
    scopes: list[str] | None = Field(default=None, description="Granted OAuth scopes")
    expires_in: int | None = Field(default=None, description="Seconds until access token expires; 0 = non-expiring")


class VaultStoreResult(BaseModel):
    """Result of a vault store operation."""

    id: str
    agent_id: str
    user_id: str
    provider: str
    scopes: list[str]
    expires_at: datetime | None = None
    created_at: datetime


class VaultTokenResult(BaseModel):
    """Decrypted access token retrieved from the vault."""

    agent_id: str
    user_id: str
    provider: str
    access_token: str = Field(..., description="Decrypted OAuth access token")
    scopes: list[str]
    expires_at: datetime | None = None
    refreshed: bool = Field(default=False, description="True when token was transparently refreshed")


class VaultCredentialSummary(BaseModel):
    """Redacted credential metadata — no tokens exposed."""

    id: str
    agent_id: str
    user_id: str
    provider: str
    scopes: list[str]
    expires_at: datetime | None = None
    expired: bool = False
    created_at: datetime
    updated_at: datetime


# ── Agent Identity Registry ───────────────────────────────────────────────────

class RegisterAgentRequest(BaseModel):
    """Request to register a new agent identity."""

    name: str = Field(..., description="Human-readable agent name")
    description: str | None = Field(default=None, description="What the agent does")
    agent_type: str | None = Field(default="autonomous", description="autonomous | assistant | workflow")
    owner_email: str | None = Field(default=None, description="Email of the team or person owning this agent")
    scopes: list[str] | None = Field(default=None, description="OAuth-style scopes this agent is permitted")
    metadata: dict[str, Any] | None = Field(default=None, description="Arbitrary key-value metadata")


class RegisteredAgent(BaseModel):
    """A registered agent identity with stable ID."""

    id: str
    tenant_id: str
    name: str
    description: str
    agent_type: str
    owner_email: str
    status: str  # "active" | "suspended" | "revoked"
    scopes: list[str]
    metadata: dict[str, Any] = Field(default_factory=dict)
    created_at: datetime
    updated_at: datetime


class AgentWorkloadToken(BaseModel):
    """Short-lived OIDC-compatible RS256 JWT for a registered agent."""

    token: str
    agent_id: str
    scopes: list[str]
    expires_at: datetime
    issued_at: datetime


class AgentStatusResult(BaseModel):
    """Result of a suspend or revoke operation."""

    agent_id: str
    status: str  # "suspended" | "revoked"


# ── NHI Discovery + ISPM ─────────────────────────────────────────────────────

class OWASPFinding(BaseModel):
    """A single OWASP NHI top-10 risk finding."""

    check_id: str = Field(..., description="OWASP check identifier, e.g. NHI-05")
    title: str
    severity: str  # "critical" | "high" | "medium" | "low"
    description: str
    remediation: str


class NHIEntry(BaseModel):
    """A non-human identity with OWASP risk posture."""

    id: str
    tenant_id: str
    type: str  # "registered_agent" | "shadow_agent" | "credential" | "policy_scope" | "local_tool"
    name: str
    status: str
    scopes: list[str]
    risk_score: float = Field(..., description="0.0 to 1.0")
    risk_level: str  # "critical" | "high" | "medium" | "low" | "none"
    findings: list[OWASPFinding]
    last_seen: datetime | None = None
    created_at: datetime
    agent_type: str | None = None
    owner_email: str | None = None
    provider: str | None = None
    request_count: int | None = None
    expires_at: datetime | None = None
    # local_tool: an MCP server or Skill reported by `lelu-mcp audit --report`
    host: str | None = None
    agent: str | None = None
    kind: str | None = None  # "mcp_server" | "skill"
    source: str | None = None
    launch: str | None = None
    coverage: str | None = None  # "proxy" | "hook" | "hook_shadow" | "lelu" | "none"


class NHIScanResult(BaseModel):
    """Aggregate summary of a full NHI scan."""

    tenant_id: str
    scanned_at: datetime
    total_nhis: int
    by_type: dict[str, int]
    by_status: dict[str, int]
    by_risk_level: dict[str, int]
    top_risks: list[NHIEntry]
    finding_counts: dict[str, int]


class NHIStats(BaseModel):
    """Lightweight aggregate NHI counts."""

    tenant_id: str
    total_nhis: int
    by_type: dict[str, int]
    by_status: dict[str, int]
    by_risk_level: dict[str, int]
    generated_at: datetime


class RegisterOAuthClientRequest(BaseModel):
    """Request to register an MCP OAuth 2.1 client."""

    client_name: str | None = None
    redirect_uris: list[str] | None = None
    grant_types: list[str] | None = None
    scope: str | None = None
    token_endpoint_auth_method: str | None = None


class OAuthClient(BaseModel):
    """A registered MCP OAuth 2.1 client."""

    client_id: str
    client_secret: str | None = None
    client_name: str
    redirect_uris: list[str]
    grant_types: list[str]
    scope: str
    token_endpoint_auth_method: str
    client_id_issued_at: int
