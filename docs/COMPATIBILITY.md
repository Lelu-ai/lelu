# Which engine and SDK versions work together

The engine, the TypeScript SDK, the Python SDK and the Go SDK are released
together but versioned separately, and a build from `main` can report the same
version number as a published package while containing different code. Use this
page to pick versions that match.

**Rule of thumb: use SDKs from the same release wave as the engine.** If you
upgrade the engine, upgrade the SDKs with it. Upgrading only the engine does not
repair an old SDK.

## Current release set

| Component | Version | Where |
|---|---|---|
| Engine | 0.4.2 | tag `engine-v0.4.2` |
| MCP server (`lelu-mcp`) | 0.1.2 | npm (downloads the latest engine release) |
| TypeScript SDK (`lelu-agent-auth`) | 0.3.2 | npm |
| Python SDK (`lelu-agent-auth-sdk`) | 0.5.2 | PyPI |
| Go SDK | 0.1.10 | tags `go-sdk-v0.1.10` and `sdk/go/v0.1.10` (the Go module proxy serves the second) |

Engine 0.3.0 and 0.3.1 were checked on 2026-11-27 with Python 0.4.42 and
TypeScript 0.1.0 and 0.1.1 on the published release binaries: all six agent
registry calls passed, and review, compute and queue lookup by review ID matched
the docs. The table below is what has been observed so far.

## What has been observed

From the Nauro Agents pilot (round 1), run against engine `0.2.1` and against
source at `main@a75d52ec`. "Main" means source, not a published release.

| Engine | SDK | Result |
|---|---|---|
| 0.2.1 | Python 0.4.41 (published or main) | **Fails.** `register`, `list` and `get` on the agent registry raise `ValidationError`. Token, suspend and revoke work if given the agent ID separately. |
| 0.2.1 | TypeScript 0.0.36 (published or main) | **Fails.** Fields such as `agent.id` are `undefined`; passing that to `issueAgentToken` returns 404. |
| main | Python 0.4.41 | Passes the registry calls tested. |
| main | TypeScript 0.0.36 | **Partial.** `id` works, but renamed properties such as `tenantId` are `undefined`. |
| main | Python and TypeScript from main | Passes the calls tested (Python: register, list, get, token, suspend, revoke; TypeScript: register, list, get, token). |

The cause is the agent-registry response change in #77: the engine now returns
the field names the SDKs read, and an older engine returns the old names. So an
engine from before that change does not work with these SDK versions, and a
newer engine does not work fully with TypeScript 0.0.36.

**In practice:** engine 0.3.0 was released with TypeScript 0.1.0 and Python
0.4.42, so use those or later. Avoid mixing engine 0.2.x with the SDK versions
above, and avoid engine 0.3.0 with TypeScript 0.0.x.

## Other changes that depend on the version

| Change | Affects | Detail |
|---|---|---|
| `auth.handler` needs `authenticate` | TypeScript 0.1.0 and later | The mounted handler refuses every route except `GET /ok` until you pass an `authenticate` option, and ignores `resolvedBy` in the request body. Code written for 0.0.x that mounts the handler without it stops working. |
| An API key alone no longer selects the cloud | TypeScript (0.1.0), Python and Go (the first release after Python 0.5.2 / Go 0.1.10) | Set `base_url` / `baseUrl` / `BaseURL` (or `LELU_BASE_URL`) to the engine you want. With nothing set, the SDK uses a running local `lelu-mcp` engine, else `http://localhost:8080` (Go: local-engine discovery from the release after 0.1.10; Go reads no `LELU_BASE_URL` / `LELU_API_KEY`). |
| Go `Authorize` calls the engine | Go SDK after 0.1.10 | `Authorize` and `AgentAuthorize` call `POST /v1/agent/authorize` instead of the hosted platform's `/api/v1/authorize`, so they work against a self-hosted or local engine; the cloud serves the same route and requires a confidence `Signal`. `Decision` is derived from the engine's answer as in TypeScript and Python. `WaitForReview`, `RedeemReview` and `WaitAndRedeem` are new and need engine 0.2.0 or later. |
| Redeem returns a refusal as a result | TypeScript SDK after 0.1.0 | `redeemReview()` returns `{ allowed: false, reason }` on a refused redemption instead of throwing; `reviewId` and `traceId` are mapped to camelCase. |

## Runtime requirements

| Component | Requires |
|---|---|
| TypeScript SDK | Node 18 or later |
| Python SDK | Python 3.11 or later |
| Go SDK | Go 1.22 or later |

## Checking what you are running

```bash
lelu-engine --version                  # engine binary
curl http://localhost:8080/healthz     # the response includes "version"
npm ls lelu-agent-auth                 # TypeScript SDK
pip show lelu-agent-auth-sdk           # Python SDK
```

## Maintainers: keep this page current

Update it in the same change that cuts a release:

1. Replace the "Current release set" table with the versions just released.
2. Add a row under "What has been observed" for any pairing you actually ran,
   and say which artifacts (published or source) it used.
3. Add a row under "Other changes that depend on the version" for every breaking
   change in the generated changelogs.
