"""Lelu authorization for Microsoft Agent Framework.

A function middleware that asks Lelu before each tool call runs:

    Lelu decision   Effect
    ─────────────   ──────────────────────────────────────────────────────
    allow           the tool runs
    deny            the tool does not run; the model is told why
    compute         the tool does not run; the model is told the safe
                    alternative, and calling that is checked like any call
    human_review    the run waits for a reviewer, then the approval is
                    checked against this exact call before the tool runs

Usage
-----
.. code-block:: python

    from agent_framework import Agent
    from lelu import LeluClient
    from lelu.agent_framework import LeluMiddleware

    agent = Agent(
        client=chat_client,
        tools=[get_invoice, issue_refund],
        middleware=[LeluMiddleware(LeluClient(), actor="billing_agent")],
    )

Put it **last** in ``middleware``. Function middleware runs in list order, so
anything after it could change the arguments Lelu authorized.

It covers tools the framework runs in this process: function tools and local
MCP tools. Tools the model provider runs on its own side never reach function
middleware.
"""

from __future__ import annotations

import copy
import logging
from collections.abc import Awaitable, Callable
from typing import TYPE_CHECKING, Any, Literal

from pydantic import BaseModel
from pydantic_core import to_jsonable_python

from .client import LeluClient
from .models import AgentContext, AuthDecision, AuthorizeRequest

logger = logging.getLogger(__name__)

__all__ = ["LeluMiddleware"]

# Split on TYPE_CHECKING so a type checker always sees the real base class,
# while Lelu stays importable without Agent Framework installed.
if TYPE_CHECKING:
    from agent_framework import FunctionInvocationContext, FunctionMiddleware

    _AGENT_FRAMEWORK_AVAILABLE = True
else:
    try:
        from agent_framework import FunctionMiddleware

        _AGENT_FRAMEWORK_AVAILABLE = True
    except ImportError:  # pragma: no cover - depends on the environment
        FunctionMiddleware = object
        _AGENT_FRAMEWORK_AVAILABLE = False


def _json_arguments(arguments: Any) -> dict[str, Any]:
    """The call's arguments as plain JSON values, detached from the originals.

    Raises when a value has no JSON form: Lelu can't authorize, and a reviewer
    can't read, an argument it was never shown.
    """
    if isinstance(arguments, BaseModel):
        return arguments.model_dump(mode="json")
    result: dict[str, Any] = to_jsonable_python(dict(arguments or {}))
    return result


class LeluMiddleware(FunctionMiddleware):
    """Authorizes every Agent Framework tool call through Lelu before it runs.

    Parameters
    ----------
    client:
        A configured :class:`LeluClient`.
    actor:
        The agent identity Lelu evaluates policy against.
    action_for:
        Maps ``(tool_name, arguments)`` to the action checked in policy.
        Defaults to the tool name.
    confidence_for:
        Returns the model's confidence for ``(tool_name, arguments)``, 0.0 to
        1.0. Without it no confidence is sent and the engine applies its
        ``CONFIDENCE_MISSING_MODE``, which denies by default.
    acting_for:
        The user the agent is acting for, when there is one.
    on_review:
        ``"wait"`` (default) holds the run until a reviewer decides or
        ``review_timeout`` passes. ``"deny"`` blocks straight away and gives
        the model the review ID.
    review_timeout:
        Seconds to wait for a reviewer.
    fail_open:
        What to do when the engine can't be reached for the first check.
        ``False`` (default) blocks the call. ``True`` runs it unauthorized. A
        call that needs review is never failed open.
    """

    def __init__(
        self,
        client: LeluClient,
        actor: str,
        *,
        action_for: Callable[[str, dict[str, Any]], str] | None = None,
        confidence_for: Callable[[str, dict[str, Any]], float | None] | None = None,
        acting_for: str | None = None,
        on_review: Literal["wait", "deny"] = "wait",
        review_timeout: float = 300.0,
        fail_open: bool = False,
    ) -> None:
        if not _AGENT_FRAMEWORK_AVAILABLE:
            raise ImportError(
                "agent-framework-core is not installed. "
                "Install it with: pip install agent-framework-core"
            )
        if on_review not in ("wait", "deny"):
            raise ValueError(f"on_review must be 'wait' or 'deny', not {on_review!r}")
        self.client = client
        self.actor = actor
        self.action_for = action_for
        self.confidence_for = confidence_for
        self.acting_for = acting_for
        self.on_review = on_review
        self.review_timeout = review_timeout
        self.fail_open = fail_open

    async def process(
        self,
        context: FunctionInvocationContext,
        call_next: Callable[[], Awaitable[None]],
    ) -> None:
        """Authorize the pending call, then run it or leave a refusal as its result."""
        name = context.function.name
        try:
            args = _json_arguments(context.arguments)
            request = self._request(context, name, args)
        except Exception:
            logger.exception("lelu: could not build the authorization request for tool=%s", name)
            context.result = f"[Lelu] '{name}' was blocked: the call could not be checked."
            return

        try:
            decision = await self.client.authorize(request)
        except Exception as exc:  # noqa: BLE001
            logger.error("lelu: authorization failed for tool=%s: %s", name, exc)
            if self.fail_open:
                logger.warning("lelu: failing open for tool=%s; the call was NOT authorized", name)
                await call_next()
                return
            context.result = f"[Lelu] '{name}' was blocked: the authorization service is unavailable."
            return

        reviewed = decision.decision == "human_review"
        if reviewed:
            refusal = await self._review(decision, request, name)
        else:
            refusal = self._refusal(decision, name)
        if refusal is None and self._changed(context, args):
            refusal = f"[Lelu] '{name}' was blocked: its arguments changed while it was being checked."
        if refusal is not None:
            context.result = refusal
            return

        try:
            await call_next()
        except Exception:
            if reviewed:
                await self._report(decision, "failed")
            raise
        if self._changed(context, args):
            logger.error(
                "lelu: tool=%s ran with arguments Lelu did not authorize; "
                "a later middleware changed them. Put LeluMiddleware last.",
                name,
            )
        if reviewed:
            await self._report(decision, "succeeded")

    def _request(
        self, context: FunctionInvocationContext, name: str, args: dict[str, Any]
    ) -> AuthorizeRequest:
        # The callbacks get copies, so they can't alter what is authorized.
        return AuthorizeRequest(
            tool=self.action_for(name, copy.deepcopy(args)) if self.action_for else name,
            actor=self.actor,
            args=args or None,
            context=AgentContext(
                confidence=(
                    self.confidence_for(name, copy.deepcopy(args)) if self.confidence_for else None
                ),
                acting_for=self.acting_for,
                session_id=getattr(context.session, "session_id", None),
            ),
        )

    @staticmethod
    def _changed(context: FunctionInvocationContext, args: dict[str, Any]) -> bool:
        try:
            return _json_arguments(context.arguments) != args
        except Exception:  # noqa: BLE001
            return True

    @staticmethod
    def _refusal(decision: AuthDecision, name: str) -> str | None:
        """The text the model gets instead of a result, or None to run the tool."""
        if decision.decision == "allow":
            return None
        if decision.decision == "compute" and decision.safe_tool:
            message = f"[Lelu] '{name}' was not run. Use '{decision.safe_tool}' instead"
            if decision.safe_args:
                message += f" with arguments {decision.safe_args}"
            return f"{message}. Reason: {decision.reason}"
        return f"[Lelu] '{name}' was denied. Reason: {decision.reason}"

    async def _review(
        self, decision: AuthDecision, request: AuthorizeRequest, name: str
    ) -> str | None:
        """Wait for a reviewer. Returns None only for an approval of this exact call."""
        if self.on_review == "deny":
            return (
                f"[Lelu] '{name}' needs human approval and was not run "
                f"(review {decision.review_id}). Reason: {decision.reason}"
            )
        logger.info("lelu: tool=%s is waiting for review %s", name, decision.review_id)
        try:
            outcome = await self.client.wait_and_redeem(
                decision, request, timeout_ms=int(self.review_timeout * 1000)
            )
        except Exception as exc:  # noqa: BLE001
            logger.error("lelu: review failed for tool=%s: %s", name, exc)
            return f"[Lelu] '{name}' was blocked: its approval could not be checked."
        if outcome.allowed:
            return None
        return f"[Lelu] '{name}' was not approved. Reason: {outcome.reason}"

    async def _report(self, decision: AuthDecision, status: str) -> None:
        """Record the outcome on the review. The tool already ran, so never raise."""
        try:
            await self.client.report_execution(decision, status)
        except Exception as exc:  # noqa: BLE001
            logger.warning("lelu: could not report execution of %s: %s", decision.review_id, exc)
