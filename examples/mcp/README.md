# Real-Time MCP Tool Authorization with Lelu

This example demonstrates how to integrate **Lelu Authorization** directly into a **Model Context Protocol (MCP)** server.

MCP gives AI agents the ability to invoke tools and access external systems. However, standard MCP lacks built-in real-time authorization. By routing every `tools/call` invocation through Lelu before execution, you can enforce least-privilege policies, trigger Human-in-the-Loop (HITL) review gates, and fail closed if unapproved operations are attempted.

---

## 🛡️ How It Works

```mermaid
sequenceDiagram
    autonumber
    actor User
    participant LLM as Claude / AI Agent
    participant MCP as MCP Server
    participant Lelu as Lelu Auth Engine

    User->>LLM: "Refund $1,000 to customer c_123"
    LLM->>MCP: tools/call (issue_refund)
    MCP->>Lelu: POST /v1/agent/authorize { action: "tool:issue_refund" }
    
    alt Policy = ALLOW
        Lelu-->>MCP: { allowed: true }
        MCP->>MCP: Execute business logic
        MCP-->>LLM: Return tool output
    else Policy = HUMAN_REVIEW
        Lelu-->>MCP: { allowed: false, requires_human_review: true, reason: "High value refund" }
        MCP-->>LLM: "⏸️ [HUMAN REVIEW REQUIRED] Approval required for $1,000 refund"
    else Policy = DENY / Offline
        Lelu-->>MCP: { allowed: false, reason: "Forbidden" }
        MCP-->>LLM: "🚫 [ACCESS DENIED] Forbidden operation"
    end
```

### Authorization Decisions Handled
1. **`allow`**: Safe tool execution is allowed immediately (e.g. `read_customer_data`).
2. **`human_review`**: Destructive or high-value operations pause execution and require explicit approval (e.g. `issue_refund`).
3. **`deny`**: Unsafe or forbidden operations are blocked (e.g. `delete_production_database`).
4. **`compute`**: Lelu redirects the call to a safer tool/args (`redirect.tool`/`redirect.args`, also exposed as `safe_tool`/`safe_args`) with `allowed: false` instead of running what was asked for — this example runs the redirected call, never the original. (Only legacy `LELU_LEGACY_COMPUTE=true` sends `allowed: true` here.)
5. **Fail-Closed**: If the Lelu engine is unreachable or offline, tool execution is blocked by default.

---

## 🚀 Quick Start

### 1. Start the Lelu Engine (Local)

Run the Lelu decision engine:

```bash
# From the repository root (Go engine with the example policy)
(cd engine && CONFIDENCE_MISSING_MODE=review CONFIDENCE_ALLOW_UNVERIFIED=true \
  POLICY_PATH=../examples/mcp/policy.yaml go run ./cmd/engine)
# Or build and run via Docker
docker build -t lelu-engine -f engine/Dockerfile .
docker run -p 8080:8080 -v "$PWD/examples/mcp/policy.yaml:/etc/lelu/auth.yaml:ro" -e POLICY_PATH=/etc/lelu/auth.yaml \
  -e CONFIDENCE_MISSING_MODE=review -e CONFIDENCE_ALLOW_UNVERIFIED=true lelu-engine
```

The two `CONFIDENCE_*` settings are for local development only. This example sends
no confidence signal, and by default the engine denies such calls.

The engine listens on `:8080` by default (override with `LISTEN_ADDR`) — that's what `LELU_URL` below points at.

### 2. Run the MCP Server

```bash
cd examples/mcp
node server.mjs
```

### 3. Run the Unit Test Suite

```bash
node test.mjs
```

---

## 🔌 Connecting to Claude Desktop / Cursor / Claude Code

Add the Lelu-authorized MCP server to your `claude_desktop_config.json`:

### macOS
`~/Library/Application Support/Claude/claude_desktop_config.json`

### Windows
`%APPDATA%\Claude\claude_desktop_config.json`

```json
{
  "mcpServers": {
    "lelu-tools": {
      "command": "node",
      "args": ["/absolute/path/to/lelu/examples/mcp/server.mjs"],
      "env": {
        "LELU_URL": "http://localhost:8080",
        "LELU_API_KEY": "${LELU_API_KEY}",
        "LELU_ACTOR_ID": "claude-desktop-user"
      }
    }
  }
}
```

Set `LELU_API_KEY` in the shell environment for MCP hosts that expand `${VAR}` (such as Claude Code `.mcp.json` and Cursor), or substitute a per-agent secret from `LELU_AGENT_KEYS` in local-only client config files that pass `env` strings literally (such as `claude_desktop_config.json`). Do not commit static API keys into repository MCP config files.

---

## 📦 Exposed Example Tools

| Tool Name | Risk Level | Default Lelu Decision |
|---|---|---|
| `read_customer_data` | 🟢 Low | `ALLOW` |
| `issue_refund` | 🟡 Medium/High | `HUMAN_REVIEW` |
| `delete_production_database` | 🔴 Critical | `DENY` |
