import { McpServer } from '@modelcontextprotocol/sdk/server/mcp.js';
import { Readable, Writable } from 'stream';

interface LeluMcpConfig {
    /** Lelu Engine base URL. Default: http://localhost:8082 */
    engineUrl?: string;
    /** Lelu Engine API key */
    apiKey?: string;
    /** Request timeout in ms. Default: 10_000 */
    timeoutMs?: number;
}
/** Subset of the engine's /v1/agent/authorize response that the tool surfaces. */
interface EngineAgentDecision {
    allowed: boolean;
    reason: string;
    trace_id: string;
    requires_human_review: boolean;
    confidence_used: number;
    provider_signal_present?: boolean;
    downgraded_scope?: string;
    review_id?: string;
    /** Current engines: the safe alternative, sent with allowed=false. */
    redirect?: {
        tool?: string;
        args?: Record<string, unknown>;
    };
    /** Older engines: compute=true plus safe_tool/safe_args, sent with allowed=true. */
    compute?: boolean;
    safe_tool?: string;
    safe_args?: Record<string, unknown>;
}
type AgentDecisionStatus = "ALLOWED" | "DENIED" | "REQUIRES_HUMAN_REVIEW" | "COMPUTE";
declare function agentDecisionStatus(d: EngineAgentDecision): AgentDecisionStatus;
/** Shapes the engine response for the agent, keeping every field it can act on. */
declare function formatAgentDecision(d: EngineAgentDecision): Record<string, unknown>;
/**
 * Picks the token ID from lelu_revoke_token's arguments. `token_id` is the
 * name lelu_mint_token returns; `tokenId` is the older name, still accepted.
 */
declare function resolveTokenIdArg(args: {
    token_id?: string;
    tokenId?: string;
}): string;
declare function createLeluMcpServer(cfg?: LeluMcpConfig): McpServer;
interface StdioStreams {
    /** Defaults to process.stdin. */
    stdin?: Readable;
    /** Defaults to process.stdout. */
    stdout?: Writable;
}
/**
 * Serves MCP over stdio and resolves once the client closes stdin (end of
 * input), after closing the server.
 *
 * The SDK's stdio transport does not react to end of input on its own, so a
 * client that exited or closed the pipe used to leave this process, and the
 * local engine it spawned, running until something sent SIGTERM. Callers
 * should shut down when this resolves; the CLI stops the engine and exits.
 */
declare function runStdio(cfg?: LeluMcpConfig, streams?: StdioStreams): Promise<void>;
/**
 * Runs the MCP server over HTTP/SSE.
 *
 * This process holds LELU_API_KEY and authenticates to the engine on its
 * caller's behalf, so every tool it exposes — including `lelu_mint_token`,
 * which mints real signed agent tokens — is reachable by whoever can reach
 * this port. Listening without checking a credential therefore made this an
 * unauthenticated proxy onto the authenticated engine API: anyone who could
 * reach the host could list the tools and mint tokens with no credential of
 * their own.
 *
 * MCP_AUTH_TOKEN is required for that reason, and startup fails without it
 * rather than falling back to open. The bind address also defaults to
 * loopback: a deployment that wants this reachable from elsewhere should say
 * so deliberately via MCP_BIND_ADDR.
 *
 * The stdio transport is unaffected — there the peer is the process that
 * spawned this one, which is a different trust situation entirely.
 */
declare function runHttp(cfg?: LeluMcpConfig, port?: number): Promise<void>;

export { type AgentDecisionStatus, type EngineAgentDecision, type LeluMcpConfig, type StdioStreams, agentDecisionStatus, createLeluMcpServer, formatAgentDecision, resolveTokenIdArg, runHttp, runStdio };
