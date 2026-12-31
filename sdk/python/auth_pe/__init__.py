"""
Lelu Python SDK.

Quick start::

    import asyncio
    from lelu import LeluClient, AuthorizeRequest

    async def main():
        async with LeluClient(api_key="lelu_sk_...") as lelu:
            result = await lelu.authorize(AuthorizeRequest(actor="file_bot", tool="delete_file"))
            if result.decision == "deny":
                print(f"Blocked: {result.reason}")

    asyncio.run(main())
"""

from .client import ConfidenceFrom, LeluClient, LELU_CLOUD_URL, SignalFrom
from .instance import HandlerCaller, LeluInstance, lelu
from .local import LocalEngineInfo, discover_local_engine
from .langchain import (
    SecuredTool,
    LangChainPermissionDeniedError,
    create_secured_tool,
)
from .autogpt_plugin import LeluAutoGPTPlugin
from .middleware import AgentMiddleware
from .storage import LocalStorage
from .models import (
    # Primary request type
    AuthorizeRequest,
    ConfidenceProvider,
    ConfidenceSignal,
    ConsistencySignal,
    # Legacy request types (backward compat)
    AuthRequest,
    AgentAuthRequest,
    AgentContext,
    MintTokenRequest,
    DelegateScopeRequest,
    # Decision types
    AuthDecision,
    AgentAuthDecision,
    MintTokenResult,
    DelegateScopeResult,
    RevokeTokenResult,
    # Policy types
    Policy,
    PolicyRule,
    ListPoliciesRequest,
    ListPoliciesResult,
    GetPolicyRequest,
    UpsertPolicyRequest,
    DeletePolicyRequest,
    DeletePolicyResult,
    # Audit types
    AuditEvent,
    ListAuditEventsRequest,
    ListAuditEventsResult,
    # Error
    AuthEngineError,
    # Agent registry types
    RegisterAgentRequest,
    RegisteredAgent,
    AgentWorkloadToken,
    AgentStatusResult,
    # Vault types
    VaultStoreRequest,
    VaultStoreResult,
    VaultTokenResult,
    VaultCredentialSummary,
    # Human review queue
    ReviewCheck,
    ReviewItem,
    ReviewWhy,
    TaskAlignment,
    StandingGrant,
    ApproveResult,
    ExecutionReport,
    ListReviewsResult,
    RedeemResult,
    # Output scanning
    ScanOutputResult,
    # Engine policy
    EnginePolicyInfo,
    PolicyValidationResult,
    PolicyUpdateResult,
    # Policy simulator
    SimulatorTraceItem,
    SimulatorDecision,
    SimulatorReplayDelta,
    SimulatorReplaySummary,
    SimulatorReplayRequest,
    SimulatorReplayResponse,
)

# Enhanced Observability
from .observability import (
    AgentTracer,
    agent_tracer,
    get_agent_tracer,
    AIAgentAttributes,
    AgentTypes,
    DecisionTypes,
    DecisionMetrics,
    LatencyMetrics,
)

# CrewAI integration — requires `pip install crewai`
try:
    from .crewai import LeluTool, PermissionDeniedError as CrewAIPermissionDeniedError  # noqa: F401
except ImportError:
    pass

__all__ = [
    "LeluClient",
    "LELU_CLOUD_URL",
    "SignalFrom",
    "ConfidenceFrom",
    # Shared-instance factory + zero-config local discovery
    "lelu",
    "HandlerCaller",
    "LeluInstance",
    "LocalEngineInfo",
    "discover_local_engine",
    "LeluAutoGPTPlugin",
    "AgentMiddleware",
    "LocalStorage",
    # LangChain
    "SecuredTool",
    "LangChainPermissionDeniedError",
    "create_secured_tool",
    # Primary request
    "AuthorizeRequest",
    "ConfidenceProvider",
    "ConfidenceSignal",
    "ConsistencySignal",
    # Legacy requests
    "AuthRequest",
    "AgentAuthRequest",
    "AgentContext",
    "MintTokenRequest",
    "DelegateScopeRequest",
    # Decisions
    "AuthDecision",
    "AgentAuthDecision",
    "MintTokenResult",
    "DelegateScopeResult",
    "RevokeTokenResult",
    # Policies
    "Policy",
    "PolicyRule",
    "ListPoliciesRequest",
    "ListPoliciesResult",
    "GetPolicyRequest",
    "UpsertPolicyRequest",
    "DeletePolicyRequest",
    "DeletePolicyResult",
    # Audit
    "AuditEvent",
    "ListAuditEventsRequest",
    "ListAuditEventsResult",
    # Error
    "AuthEngineError",
    # Human review queue
    "ReviewCheck",
    "ReviewItem",
    "ReviewWhy",
    "TaskAlignment",
    "StandingGrant",
    "ApproveResult",
    "ExecutionReport",
    "ListReviewsResult",
    "RedeemResult",
    # Output scanning
    "ScanOutputResult",
    # Engine policy
    "EnginePolicyInfo",
    "PolicyValidationResult",
    "PolicyUpdateResult",
    # Policy simulator
    "SimulatorTraceItem",
    "SimulatorDecision",
    "SimulatorReplayDelta",
    "SimulatorReplaySummary",
    "SimulatorReplayRequest",
    "SimulatorReplayResponse",
    # Agent registry
    "RegisterAgentRequest",
    "RegisteredAgent",
    "AgentWorkloadToken",
    "AgentStatusResult",
    # Vault
    "VaultStoreRequest",
    "VaultStoreResult",
    "VaultTokenResult",
    "VaultCredentialSummary",
    # Observability
    "AgentTracer",
    "agent_tracer",
    "get_agent_tracer",
    "AIAgentAttributes",
    "AgentTypes",
    "DecisionTypes",
    "DecisionMetrics",
    "LatencyMetrics",
    # CrewAI
    "LeluTool",
    "CrewAIPermissionDeniedError",
]

# Read from the installed distribution so it can't drift from pyproject.toml
# again (it said 0.4.3 while the package was 0.4.41).
try:
    from importlib.metadata import PackageNotFoundError, version as _dist_version

    __version__ = _dist_version("lelu-agent-auth-sdk")
except PackageNotFoundError:  # running from a source checkout, not installed
    __version__ = "0.0.0+source"
