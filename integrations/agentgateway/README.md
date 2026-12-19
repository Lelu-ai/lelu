# Lelu for agentgateway: the `lelu-extmcp` processor

`lelu-extmcp` connects [agentgateway](https://agentgateway.dev) to the Lelu engine through agentgateway's MCP guardrail processors ([docs](https://agentgateway.dev/docs/)). agentgateway sends it each tool call with its arguments, each tool result and each tool list. `lelu-extmcp` asks the Lelu engine about each one and tells the gateway to pass it, change it or reject it. It speaks agentgateway's [ExtMCP gRPC protocol](https://github.com/agentgateway/agentgateway/blob/main/crates/protos/proto/ext_mcp.proto).

```
MCP client ──▶ agentgateway ──ExtMCP (gRPC)──▶ lelu-extmcp ──HTTP──▶ Lelu engine
                    │                              pass / change / reject
                    ▼
               MCP servers
```

The [ext_authz adapter](../../examples/agentgateway) sees only HTTP headers. `lelu-extmcp` also sees the tool name, the arguments and the tool's response. So argument rules (Rego, CEL `when:` conditions), tool pinning and session taint all work at the gateway.

## What it does

| MCP traffic | Lelu's decision | What the client gets |
|---|---|---|
| `tools/call` request | `allow` | The call goes through. |
| | `deny` | A tool result with `isError` and Lelu's reason. |
| | `human_review` | The call is held for up to `--review-hold`. If nobody decides in time, it is rejected with "waiting for human review `<id>`". Once a reviewer approves, **repeating the same call** goes through: the approval is redeemed against that exact call, so changed arguments need a new review. |
| | `compute` | The call is rejected, and the reason names the safer tool. The processor doesn't rewrite the call (see [Limits](#limits)). |
| | engine unreachable | Rejected (fails closed). |
| `tools/call` response | prompt injection found | The flagged text is wrapped in `<untrusted_tool_output>` with a warning; flagged `structuredContent` is removed. The session is marked tainted, so the engine's session rules apply to its later calls. |
| `tools/list` response | tool poisoned, drifted or a typosquat | The tool is removed from the list. Tools the engine can't check are removed too. |

Allowed calls carry `extMcp.lelu_decision` and `extMcp.lelu_trace_id`, which later gateway policies and access logs can read.

## Run it

### 1. Start a Lelu engine

Use `npx -y lelu-mcp start`, or one of the self-hosting options in [examples/quickstart](../../examples/quickstart). On a server, read [What Lelu does not do](../../README.md#what-lelu-does-not-do) first.

### 2. Start the processor

```bash
cd integrations/agentgateway
LELU_API_KEY=<engine key> go run ./cmd/lelu-extmcp --engine-url http://localhost:8080
```

Or build the image from the repository root:

```bash
docker build -f integrations/agentgateway/Dockerfile -t lelu-extmcp .
docker run -p 9001:9001 -e LELU_API_KEY=<engine key> lelu-extmcp --engine-url http://host.docker.internal:8080
```

### 3. Point agentgateway at it

Add a remote processor to the MCP backend's policies. Here is a complete standalone config: [examples/agentgateway.yaml](examples/agentgateway.yaml).

```yaml
mcpGuardrails:
  processors:
  - kind: remote
    host: "localhost:9001"
    failureMode: failClosed
    metadata:
      tool: "mcp.tool.name"
      session: "mcp.sessionId"
      # actor: "jwt.sub"     # with mcpAuthentication or jwtAuth
    requestHeaders:
      allowed: ["mcp-session-id", "x-lelu-agent-token"]
    methods:
      tools/call: full       # authorize the call, then scan its result
      tools/list: response   # hide poisoned or drifted tools
```

That config is checked against agentgateway v1.8.1's published config schema. It hasn't been run against a live gateway yet.

## Who is calling: actor, session and token

| | Where `lelu-extmcp` reads it, first match wins |
|---|---|
| Actor | `actor` metadata (`jwt.sub` from a verified token is best) → the `--actor-header` header, if you set one → `--default-actor` |
| Session | `session` metadata → the `mcp-session-id` header |
| Workload token | The `x-lelu-agent-token` header, forwarded to the engine. When the engine verifies it, the actor comes from the token. |

An actor taken from a header is self-asserted, so it is off unless you set `--actor-header`.

## Settings

Each flag can also be set with an environment variable.

| Flag | Environment variable | Default | |
|---|---|---|---|
| `--listen` | `LELU_EXTMCP_LISTEN` | `:9001` | gRPC address. It also serves the standard gRPC health check. |
| `--engine-url` | `LELU_ENGINE_URL` | `http://localhost:8080` | |
| | `LELU_API_KEY` | | The engine API key. |
| `--engine-timeout` | `LELU_ENGINE_TIMEOUT` | `3s` | Per engine request. |
| `--review-hold` | `LELU_EXTMCP_REVIEW_HOLD` | `5s` | How long a call is held for review before it's rejected as pending. agentgateway waits about 10 seconds for a processor, and the hold is cut short to fit the gateway's deadline. |
| `--confidence` | `LELU_EXTMCP_CONFIDENCE` | `1` | Sent with every call, as `lelu-mcp proxy` does: the gateway has no model signal. `none` sends nothing, and the engine's `CONFIDENCE_MISSING_MODE` decides. |
| `--default-actor` | `LELU_EXTMCP_DEFAULT_ACTOR` | `agentgateway` | |
| `--actor-header` | `LELU_EXTMCP_ACTOR_HEADER` | off | |
| `--scan-outputs` | `LELU_SCAN_OUTPUT` | `true` | |
| `--wrap-all-outputs` | `LELU_EXTMCP_WRAP_ALL` | `false` | Wrap every tool result, not only flagged ones, as `lelu-mcp proxy` does. |
| `--screen-tools` | `LELU_EXTMCP_SCREEN_TOOLS` | `true` | |

## Limits

- **Run one replica.** A held call is remembered in memory for its retry, so a retry that reaches a different replica opens a new review. The engine is single-process too.
- **`compute` isn't rewritten.** agentgateway doesn't re-resolve or re-authorize a tool name that a processor changes, so the processor rejects the call and names the safer tool instead of switching to it.
- **Only tools are screened.** `prompts/get` and `resources/read` pass unchanged. `lelu-mcp proxy` screens them too.
- **Images in tool output aren't stripped**, unlike `lelu-mcp proxy`.
- **Multiplexed names.** With several targets, tool names in `tools/list` are split on `<target>_`, the gateway's default prefix. A different `prefixMode` can pin a tool under the wrong name. Set `prefixMode: never` to avoid this.

## Develop

```bash
go test -race ./...   # unit tests and a gRPC round trip
scripts/e2e.sh        # builds the engine and runs the processor against it
go generate ./...     # regenerates internal/extmcppb from proto/ext_mcp.proto
                      # (needs protoc, protoc-gen-go and protoc-gen-go-grpc)
```

`proto/ext_mcp.proto` is copied from agentgateway, Apache-2.0. Its header gives the source commit.
