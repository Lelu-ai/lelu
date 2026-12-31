# lelu-agent-auth

The TypeScript SDK for [Lelu](https://lelu-ai.com) — the confidence-aware authorization engine for autonomous AI agents.

Lelu lets you gate every agent action against a policy, route low-confidence calls to a human reviewer, and keep an immutable audit trail — without running any infrastructure yourself.

## Install

```bash
npm install lelu-agent-auth
```

Which engine and SDK versions go together: [docs/COMPATIBILITY.md](../../docs/COMPATIBILITY.md).

## Quick start

No account, no API key, no Docker. Run the local engine once:

```bash
npx -y lelu-mcp start
```

Then create one shared instance and import it everywhere — `lelu()` with no
arguments discovers that engine automatically:

```ts
// lib/lelu.ts
import { lelu } from "lelu-agent-auth";

export const auth = lelu({
  actor: "billing-agent",   // optional default actor
});
```

```ts
// anywhere on the server
import { auth } from "./lib/lelu";

const decision = await auth.authorize({
  tool: "refund:process",
  args: { orderId: "ord_123" },
  context: { confidence: 0.85 },
});

if (decision.decision === "allow") {
  // proceed
} else if (decision.decision === "human_review") {
  // agent pauses — action queued for human approval. The queue item is
  // decision.reviewId (decision.requestId is the trace ID and won't resolve).
  // See auth.waitAndRedeem below to resume once approved.
} else if (decision.decision === "compute") {
  // run decision.safeTool with decision.safeArgs instead — never the original
  // tool (allowed is false here; check decision before allowed)
} else {
  // blocked by policy
  console.error(decision.reason);
}
```

The instance gives you three things:

- **`auth.authorize(...)`** — authorize a tool call, with the default `actor` filled in.
- **`auth.api.*`** — the full engine API (`mintToken`, `listQueue`, `listAuditEvents`, policies, vault, …).
- **`auth.handler`** — a fetch-style `Request → Response` handler you can mount as an API route (see below).

> `createClient(...)` from earlier versions still works and returns the same client as `auth.api` — no breaking changes.

## Optional: hosted cloud or a remote self-hosted engine

Skip this if you're running locally — it's only needed to point `lelu()` at
an engine that *isn't* on your machine.

Sign in at **[lelu-ai.com](https://lelu-ai.com)** and create a key from the **[/api-key dashboard](https://lelu-ai.com/api-key)**. Key creation requires an authenticated dashboard session; an API key cannot create another API key. Keys belong to your account (`lelu_sk_…`), are shown once at creation, and can be revoked anytime.

```ts
import { lelu, LeluClient } from "lelu-agent-auth";

export const auth = lelu({
  baseUrl: "https://lelu-ai.com",   // required: an API key alone does not select the cloud
  apiKey: process.env.LELU_API_KEY, // key from lelu-ai.com/api-key
  actor: "billing-agent",
});

// The cloud denies calls without a verified confidence signal. Build one from
// your LLM response (OpenAI shown; request it with logprobs: true).
const signal = LeluClient.signalFrom.openai(resp);
const decision = await auth.authorize({
  tool: "refund:create",
  context: signal ? { signal } : undefined,
});
```

For a self-hosted engine on another machine, set `baseUrl` to its URL (or set
`LELU_BASE_URL` and leave `baseUrl` out).

Create and manage hosted API keys from the dashboard while signed in. The key-management API does not accept an API key for creating keys; use the dashboard session instead.

## Mount the handler (optional)

`auth.handler` exposes authorize / review-queue / health endpoints from **your** server, so browser code (like an approval UI) never sees the engine URL or your API key.

The handler calls the engine with your API key, so it only serves callers your app has authenticated. Pass `authenticate`: it gets each request and returns the caller, or `null` to refuse with 401. Without it, every route except `GET /ok` answers 403. Callers with a `reviewer` may list the queue and approve or deny, and that name is recorded as the resolver; the request body can't set it.

```ts
// lib/lelu.ts
import { lelu } from "lelu-agent-auth";
import { getSession } from "./session"; // your app's auth

export const auth = lelu({
  baseUrl: process.env.LELU_BASE_URL,
  apiKey: process.env.LELU_API_KEY,
  authenticate: async (request) => {
    const session = await getSession(request);
    if (!session) return null;
    return session.user.canReviewAgents ? { reviewer: session.user.email } : {};
  },
  // When the engine sets LELU_REVIEWER_KEYS, one of those secrets:
  reviewerKey: process.env.LELU_REVIEWER_KEY,
});
```

With `LELU_REVIEWER_KEYS` set on the engine, approvals and denials need `reviewerKey`, and the engine records the reviewer that key names rather than `reviewer`. Without reviewer keys the engine takes the name the handler sends, so `authenticate` is what stands between your users and the queue.

```ts
// app/api/lelu/[...all]/route.ts (Next.js App Router)
import { auth } from "@/lib/lelu";

export const GET = auth.handler;
export const POST = auth.handler;
```

```ts
// Express
import { toNodeHandler } from "lelu-agent-auth/express";
import { auth } from "./lib/lelu";

app.all("/api/lelu/*", toNodeHandler(auth));
```

Routes served under `basePath` (default `/api/lelu`, configurable via `lelu({ basePath })`):

| Route | Purpose | Who may call it |
|---|---|---|
| `POST /authorize` | Authorize a tool call | Any authenticated caller |
| `GET /queue` | List pending human-review items | A caller with `reviewer` |
| `POST /queue/:id/approve` | Approve a queued action (body: `{ note? }`) | A caller with `reviewer` |
| `POST /queue/:id/deny` | Deny a queued action (body: `{ note? }`) | A caller with `reviewer` |
| `GET /ok` | Engine health check | Anyone |

## How URL resolution works

| Situation | Engine used |
|---|---|
| `baseUrl` passed to `lelu()` / `createClient` | That URL |
| `LELU_BASE_URL` env var set | That URL |
| Nothing configured, `npx lelu-mcp start` is running | Its local engine — discovered via `~/.lelu/engine.json`, authenticated with `~/.lelu/engine.key` automatically |
| Nothing configured, no local engine | `http://localhost:8080` (self-hosted dev) |

The third row is the zero-config path: run `npx -y lelu-mcp start` once and every `lelu()` / `createClient()` call on the machine finds that engine on its own — same policy file, same audit trail, no account and no keys to manage.

## Framework integrations

### Vercel AI SDK

```ts
import { secureTool } from "lelu-agent-auth";
import { tool } from "ai";
import { z } from "zod";
import { auth } from "./lib/lelu";

const processRefund = secureTool({
  client: auth.api,
  actor: "billing-agent",
  action: "refund:process",
  confidence: 0.9,
  tool: tool({
    description: "Process a customer refund",
    parameters: z.object({ orderId: z.string(), amount: z.number() }),
    execute: async ({ orderId, amount }) => {
      // only runs when Lelu allows it
      return { success: true };
    },
  }),
});
```

### Express middleware

```ts
import { authorize } from "lelu-agent-auth/express";
import { auth } from "./lib/lelu";

app.post(
  "/api/refund",
  authorize("refund:process", { client: auth, confidence: 0.9 }),
  (req, res) => res.json({ ok: true }),
);
```

### LangChain

`SecureTool` does not require the optional `openai` package. To use
`SemanticPolicyGenerator`, install it with `npm install openai`; the client is
loaded when `generateRegoPolicy()` is first called.

```ts
import { SecureTool } from "lelu-agent-auth/langchain";
import { auth } from "./lib/lelu";

const safeTool = new SecureTool({
  name: "web_search",
  description: "Search the web",
  actor: "research-agent",
  requiredPermission: "web:search",
  client: auth.api,
  confidence: 0.8,
  func: async (query) => myLangChainTool.invoke(query), // only runs when Lelu allows it
});
```

### LangGraph.js

```ts
import { secureNode } from "lelu-agent-auth/langgraph";
import { auth } from "./lib/lelu";

const approveInvoice = secureNode(
  { client: auth.api, actor: "invoice_bot", action: "invoice:approve" },
  async (state) => ({ ...state, approved: true }), // only runs when Lelu allows it
);

graph.addNode("approve", approveInvoice);
```

## All methods

`auth.authorize`, `auth.waitAndRedeem` and `auth.redeemReview` fill in the instance's
default `actor`. Everything else lives on `auth.api` (a `LeluClient`), which does not:

```ts
// Authorization
auth.authorize({ tool, actor?, args?, context? })   // instance-level, default actor applied
auth.api.agentAuthorize({ actor, action, resource?, context })

// Token management (scoped, time-limited JWTs)
auth.api.mintToken({ scope, actingFor?, ttlSeconds? })
auth.api.revokeToken(tokenId)

// Multi-agent delegation
auth.api.delegateScope({ delegator, delegatee, scopedTo?, ttlSeconds?, confidence? })

// Human review queue — ids are decision.reviewId, not decision.requestId (the trace ID)
auth.waitAndRedeem(decision, req, { timeoutMs? })  // wait, then redeem against the same request; default actor applied
auth.redeemReview(decision, req)                   // redeem without waiting
auth.api.getQueueItem(reviewId)
auth.api.listQueue()
auth.api.approveQueueItem(id, resolvedBy, note?)
auth.api.denyQueueItem(id, resolvedBy, note?)

// Audit trail
auth.api.listAuditEvents({ actor?, action?, decision?, from?, to?, limit?, cursor? })

// Behavioral analytics
auth.api.getAgentReputation(agentId)
auth.api.getAgentAnomalies(agentId, since?)
auth.api.getAgentBaseline(agentId)
auth.api.getAlerts(agentId?)

// Health
auth.api.isHealthy()  // → boolean
```

## Environment variables

Neither is required for local zero-config use — only set these to target a
remote engine instead of auto-discovering the local one.

| Variable | Description |
|---|---|
| `LELU_API_KEY` | API key for a hosted or self-hosted engine that requires one |
| `LELU_BASE_URL` | Engine URL to use instead of local discovery (e.g. cloud or self-hosted) |

## Self-hosting

If you run your own Lelu engine (Docker / Kubernetes / Cloud Run), pass the URL directly:

```ts
export const auth = lelu({
  baseUrl: "https://your-engine.example.com",
  apiKey: process.env.LELU_API_KEY,
});
```

Or via environment variable — no code change needed:

```bash
LELU_BASE_URL=https://your-engine.example.com
LELU_API_KEY=your-key
```

See the [self-hosting guide](https://lelu-ai.com/docs/guides/production) for Docker Compose and Kubernetes manifests.

## Links

- [Documentation](https://lelu-ai.com/docs)
- [Get API key](https://lelu-ai.com/api-key)
- [GitHub](https://github.com/lelu-ai/lelu)
- [Issues](https://github.com/lelu-ai/lelu/issues)

## License

MIT
