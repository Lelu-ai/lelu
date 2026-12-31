# Lelu Go SDK

Go client for [Lelu](https://github.com/lelu-ai/lelu) — confidence-aware authorization for AI agents.

**Author:** Abenezer Getachew

## Install

```bash
go get github.com/lelu-ai/lelu/sdk/go
```

## Quick Start

### Zero config with lelu-mcp

With no `BaseURL`, `NewClient` connects to the engine `npx lelu-mcp start` is
running on this machine. It reads `engine.json` (the engine's URL and PID) and
`engine.key` from `LELU_HOME` (default `~/.lelu`) and uses the engine only if
its process is still running; otherwise the default is `http://localhost:8080`.

```go
client := lelu.NewClient(lelu.ClientConfig{}) // the local lelu-mcp engine
```

An explicit `BaseURL` always wins. An explicit `APIKey` is kept; the engine's
recorded key is used only when `APIKey` is empty. The Go SDK reads no
`LELU_BASE_URL` or `LELU_API_KEY`, and never selects the cloud on its own.
`DiscoverLocalEngine()` returns what was found.

### Run against a local engine

`Authorize` calls the engine's `POST /v1/agent/authorize`. Start an engine
with Docker from the repo root (`docker compose up -d`, published on host port
`8083`) or build `engine/cmd/engine` yourself, then:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	lelu "github.com/lelu-ai/lelu/sdk/go"
)

func main() {
	ctx := context.Background()
	client := lelu.NewClient(lelu.ClientConfig{
		BaseURL: "http://localhost:8083", // engine port published by docker compose
		APIKey:  "lelu-dev-key",          // compose default; use your agent key if set
	})

	req := lelu.AuthorizeRequest{
		Tool:     "read_invoices",
		Actor:    "invoice_bot",
		Resource: map[string]string{"tenant": "acme"},
		Args:     map[string]interface{}{"invoice_id": "INV-1001"},
		// Raw confidence data from your LLM provider. The engine derives the
		// score from it. (Confidence, a self-reported score, is honored only
		// by engines run with CONFIDENCE_ALLOW_UNVERIFIED=true.)
		Signal: &lelu.ConfidenceSignal{Provider: "openai", TokenLogProbs: []float64{-0.02, -0.11}},
	}
	decision, err := client.Authorize(ctx, req)
	if err != nil {
		log.Fatal(err)
	}

	switch {
	case decision.Allowed():
		// run the tool
	case decision.Computed():
		fmt.Println("run instead:", *decision.SafeTool, decision.SafeArgs)
	case decision.RequiresHumanReview():
		// Wait for a reviewer, then check the approval against this exact
		// request. Run the tool only if res.Allowed.
		res, err := client.WaitAndRedeem(ctx, decision.ReviewID, req, 5*time.Minute)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("approved:", res.Allowed, res.Reason)
	default:
		fmt.Println("denied:", decision.Reason)
	}
}
```

### Hosted cloud

The cloud serves `POST /v1/agent/authorize` (a confidence `Signal` is required)
but not the review queue. An API key alone never selects it: pass its URL.

```go
client := lelu.NewClient(lelu.ClientConfig{
	BaseURL: lelu.LeluCloudURL,         // https://lelu-ai.com
	APIKey:  os.Getenv("LELU_API_KEY"), // key from lelu-ai.com/api-key
})
```

## API

- `Authorize(ctx, req)` — ask whether an agent may call a tool, via `POST /v1/agent/authorize`. Sends `Tool` as the action, plus `Actor`, `Resource`, `Args`, `Signal` (`confidence_signal`), `Confidence`, `ActingFor`, `Scope`, `SessionID` and `TenantID` when set. `Decision` is `allow`, `deny`, `human_review` (with `ReviewID`) or `compute` (with `SafeTool`/`SafeArgs`); `RequestID`/`TraceID` is the engine's trace ID.
- `WaitForReview(ctx, reviewID, timeout)` — long-poll `GET /v1/queue/{id}/wait` until a reviewer decides or the timeout passes; returns the `ReviewItem` either way (`Pending()`, `Approved()`).
- `RedeemReview(ctx, reviewID, req)` — check an approval against the request about to run (`POST /v1/queue/{id}/redeem`). Pass the same `AuthorizeRequest`; a request that differs from the approved one, or a second redemption, is refused with `Allowed: false`, not an error.
- `WaitAndRedeem(ctx, reviewID, req, timeout)` — both of the above; the call to make after a `human_review` decision.
- `GetReview(ctx, reviewID)` — fetch a review item.
- `ReportExecution(ctx, reviewID, report)` — after running a redeemed call, record whether it succeeded or failed (`POST /v1/queue/{id}/executed`). Once per review.
- `DiscoverLocalEngine()` — the running `lelu-mcp` engine recorded in `LELU_HOME`, if any.
- `AgentAuthorize(ctx, req)` — deprecated wrapper around `Authorize`.
- `MintToken(ctx, req)` — mint JIT tokens via `/v1/tokens/mint`
- `RevokeToken(ctx, tokenID)` — revoke token via `DELETE /v1/tokens/{tokenID}`
- `IsHealthy(ctx)` — reachability check via the engine's `GET /healthz`, falling back to the hosted platform's `GET /api/config-check` when `/healthz` is not found

### For the reviewer's side

These are for the program a reviewer uses, not for the agent. Never give an
agent a reviewer key: the engine refuses these calls for an agent's own API
key, so that an agent cannot approve its own actions.

- `ListPendingReviews(ctx)` — the newest pending reviews, and the total. Needs a client whose `APIKey` is a reviewer or admin key.
- `ApproveReview(ctx, reviewID, ApproveOptions{...})` — approve. `ReviewerKey` is one of the engine's `LELU_REVIEWER_KEYS` secrets; leave it empty when the client's `APIKey` already is one. `Scope` (`ApproveSameCall` or `ApproveAction`) with `TTL` also creates a standing grant, returned as `Grant`.
- `DenyReview(ctx, reviewID, ResolveOptions{...})` — deny.
- `ListGrants(ctx, activeOnly)` / `RevokeGrant(ctx, grantID)` — standing grants. Reviewer or admin key, as for `ListPendingReviews`.

## Tests

`go test ./...` includes tests against a real engine, built from
`../../engine/cmd/engine` on first use (skipped with `-short`, or when it
cannot be built; set `LELU_ENGINE_BINARY` to use a built engine).

## License

MIT
