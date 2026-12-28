// Auth Permission Engine — TypeScript SDK
// Public API surface

// ─── Vercel AI SDK integration ────────────────────────────────────────────────
export { secureTool } from "./vercel/index.js";
export type { SecureToolOptions, LeluDeniedResult, VercelTool } from "./vercel/index.js";

// ─── Enhanced Observability ───────────────────────────────────────────────────
export { AgentTracer, agentTracer, AI_AGENT_ATTRIBUTES, AGENT_TYPES, DECISION_TYPES } from "./observability/tracer.js";
export type { AgentSpanOptions, DecisionMetrics, LatencyMetrics } from "./observability/tracer.js";

export { LeluClient } from "./client.js";
export const LELU_CLOUD_URL = "https://lelu-ai.com";
export { LocalStorage } from "./storage.js";

// ─── Shared-instance factory ──────────────────────────────────────────────────
export { lelu } from "./lelu.js";
export type { LeluOptions, LeluInstance, HandlerCaller } from "./lelu.js";

// ─── Zero-config local engine discovery ───────────────────────────────────────
export { discoverLocalEngine } from "./local.js";
export type { LocalEngineInfo } from "./local.js";

export type {
  AuthorizeRequest,
  AuthRequest,
  AgentAuthRequest,
  AgentContext,
  ConfidenceSignal,
  ConsistencySignal,
  MintTokenRequest,
  DelegateScopeRequest,
  AuthDecision,
  AgentAuthDecision,
  MintTokenResult,
  DelegateScopeResult,
  RevokeTokenResult,
  ClientConfig,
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
  RegisterAgentRequest,
  RegisteredAgent,
  ListAgentsResult,
  AgentWorkloadToken,
  AgentStatusResult,
  VaultStoreRequest,
  VaultStoreResult,
  VaultTokenResult,
  VaultCredentialSummary,
  ToolOutputScanResult,
  ReviewQueueItem,
  ReviewCheck,
  ReviewWhy,
  TaskAlignment,
  ApprovalScope,
  ApproveResult,
  StandingGrant,
  ExecutionReport,
  QueueItemStatus,
  EnginePolicyInfo,
  PolicyValidationResult,
  PolicyUpdateResult,
  SimulatorReplayRequest,
  SimulatorReplayResponse,
  AuthEngineErrorInfo,
} from "./types.js";

export {
  AuthEngineError,
  AuthorizeRequestSchema,
  AuthRequestSchema,
  AgentAuthRequestSchema,
  AgentContextSchema,
  ConfidenceSignalSchema,
  ConsistencySignalSchema,
  MintTokenRequestSchema,
  DelegateScopeRequestSchema,
} from "./types.js";

// ─── Convenience factory ──────────────────────────────────────────────────────

import { LeluClient } from "./client.js";
import type { ClientConfig } from "./types.js";

/**
 * Creates a LeluClient with the given configuration.
 *
 * @example
 * ```ts
 * import { createClient } from "lelu-agent-auth";
 *
 * const lelu = createClient({ apiKey: process.env.LELU_API_KEY });
 * const { decision, reason } = await lelu.authorize({ actor: "file-agent", tool: "delete_file" });
 * ```
 */
export function createClient(config?: ClientConfig): LeluClient {
  return new LeluClient(config);
}
