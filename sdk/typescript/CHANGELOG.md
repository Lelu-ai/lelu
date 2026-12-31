# Changelog

## Unreleased

### Breaking

* **`allowed` is `false` on a compute decision.** The engine sends `allowed: true` with `compute: true`, and the SDK passed it through, so code that checked `allowed` first ran the original tool when the engine had redirected it to a safe one. `allowed` is now `true` only when `decision === "allow"`, as in the Python SDK; a compute decision still has `computed: true`, `decision: "compute"`, `safeTool` and `safeArgs`. `safeTool` and `safeArgs` are set only on a compute decision.
* **A compute decision without a safe tool is a deny.** When the engine answers `compute` with no (or an empty) `safe_tool`, `authorize()` returns `decision: "deny"` with the reason `compute decision without a safe tool`, rather than a redirect to nothing.

### Fixes

* **`agentAuthorize()` sends `resource` and `args`.** It dropped `resource` from the request body; it is now sent as the engine's `resource` map (and is part of the payload an approval is bound to). `authorize()` takes `resource` too. `context` is optional in `agentAuthorize()`, as it is for the engine.
* **Clear errors for non-JSON and 404/501 responses.** A server that does not serve an endpoint (the hosted cloud does not serve the review queue) answered with an HTML page, which surfaced as `Unexpected token '<', "<!DOCTYPE "... is not valid JSON`. `AuthEngineError` now says `<METHOD> <path> returned HTTP <status> with a non-JSON body (<content-type>)`, and a JSON 404/501 names the request and status with the server's `error` message. The error has new `method`, `path`, `contentType` and `bodyPreview` (at most 100 characters) fields.
* **LangChain imports no longer require `openai`** (#105). `SemanticPolicyGenerator` loads the optional peer on its first generation call and explains how to install it when unavailable.
* **`waitAndRedeem()` and `waitForApproval()` no longer throw when the wait times out.** The engine answers a wait that ends while the review is still pending with HTTP 408, and the client treated that as an error, so a short `timeoutMs` threw `AuthEngineError`. A timed-out wait now returns the pending item, and `waitAndRedeem()` returns `allowed: false` with `still pending after <timeoutMs>ms`, as documented and as the Python SDK does.
* The React `useAgentPermission` hook reports `decision: "compute"` (with `canExecute: false`) for a compute decision.

## [0.3.10](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.3.9...typescript-sdk-v0.3.10) (2026-12-31)


### Features

* generate the default policies from one source, and close the review gaps in the SDKs ([#572](https://github.com/Lelu-ai/lelu/issues/572)) ([e8decb3](https://github.com/Lelu-ai/lelu/commit/e8decb3408b48e1b71bb47691f067bfb76a986a7))
* **mcp:** report a machine's MCP servers and Skills to the engine, and add a Playwright recipe ([#576](https://github.com/Lelu-ai/lelu/issues/576)) ([e22bd12](https://github.com/Lelu-ai/lelu/commit/e22bd128b2db651487046ee5dfd7a445b90876a0)), closes [#475](https://github.com/Lelu-ai/lelu/issues/475)

## [0.3.9](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.3.8...typescript-sdk-v0.3.9) (2026-12-31)


### Features

* tell agents what to do after a deny, and flag risky tool combinations ([#566](https://github.com/Lelu-ai/lelu/issues/566)) ([8049468](https://github.com/Lelu-ai/lelu/commit/8049468fe78e00419786b50479b6ef834a171d3e))

## [0.3.8](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.3.7...typescript-sdk-v0.3.8) (2026-12-29)


### Bug Fixes

* **mcp:** show a held call's arguments in lelu-mcp approve, and correct SDK examples ([c24d486](https://github.com/Lelu-ai/lelu/commit/c24d486cd76832ff12646a3f49e424f5900b5d7c))


### Documentation

* **sdk:** name an actor in every authorize example ([3cf8730](https://github.com/Lelu-ai/lelu/commit/3cf873042f683c0f8c40c8adb6cf58ea9a685aba))

## [0.3.7](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.3.6...typescript-sdk-v0.3.7) (2026-12-22)


### Features

* hosted review queue, MCP gateway, verified agent and user identity, task-aligned auto-approve ([#464](https://github.com/Lelu-ai/lelu/issues/464)) ([e03cc40](https://github.com/Lelu-ai/lelu/commit/e03cc408745e7796cefa1af95eb4357153d08106))
* signed hosted audit log, Teams approvals, Cedar policies, consistency confidence and injection scoring ([#462](https://github.com/Lelu-ai/lelu/issues/462)) ([52a7e27](https://github.com/Lelu-ai/lelu/commit/52a7e27faec488616328f3201927dc78b3fd4d37))

## [0.3.6](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.3.5...typescript-sdk-v0.3.6) (2026-12-16)


### Bug Fixes

* **mcp:** answer the client while the engine downloads, and recover when it dies ([#424](https://github.com/Lelu-ai/lelu/issues/424)) ([bfb2552](https://github.com/Lelu-ai/lelu/commit/bfb25527c10dd7438a8a7011e73a91c9c2307242))
* resource values, starter policy gaps and hosted feature claims from the test report ([#432](https://github.com/Lelu-ai/lelu/issues/432)) ([f5b3322](https://github.com/Lelu-ai/lelu/commit/f5b3322b9714b00d016b73b7a05471d5eee7e76b))

## [0.3.5](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.3.4...typescript-sdk-v0.3.5) (2026-12-13)


### Features

* **sdk:** expose provider signal, review why and deadlines in the TypeScript and Python SDKs ([#389](https://github.com/Lelu-ai/lelu/issues/389)) ([527fb1b](https://github.com/Lelu-ai/lelu/commit/527fb1b5d23d6036a41260f7cc7658f288788836))


### Bug Fixes

* **security:** resolve five CodeQL code scanning alerts ([#339](https://github.com/Lelu-ai/lelu/issues/339)) ([67e038e](https://github.com/Lelu-ai/lelu/commit/67e038e0f5286dd3fae7ac632b476808169df677))


### Miscellaneous

* **deps-dev:** bump typescript from 5.9.3 to 7.0.2 in /sdk/typescript ([#368](https://github.com/Lelu-ai/lelu/issues/368)) ([8115cf0](https://github.com/Lelu-ai/lelu/commit/8115cf0938b31b15dccf66b14ac705bef6504294))
* **deps:** bump the npm-minor-and-patch group across 2 directories with 14 updates ([#369](https://github.com/Lelu-ai/lelu/issues/369)) ([b2af541](https://github.com/Lelu-ai/lelu/commit/b2af541e55de75bc343bb1a5bf013e3617573c27))

## [0.3.4](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.3.3...typescript-sdk-v0.3.4) (2026-12-11)


### Miscellaneous

* **deps-dev:** bump @types/node in /sdk/typescript ([#330](https://github.com/Lelu-ai/lelu/issues/330)) ([80b40cc](https://github.com/Lelu-ai/lelu/commit/80b40cc0dd3801be1d394b08008fd443f697aea3))

## [0.3.3](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.3.2...typescript-sdk-v0.3.3) (2026-12-09)


### ⚠ BREAKING CHANGES

* **sdk:** Python and Go clients no longer default to the cloud when only an API key is given. Pass base_url / BaseURL (or set LELU_BASE_URL) explicitly.

### Bug Fixes

* **sdk:** an API key alone no longer selects the cloud; add a compatibility page ([#136](https://github.com/Lelu-ai/lelu/issues/136)) ([241ae90](https://github.com/Lelu-ai/lelu/commit/241ae906ac641b8bed6798574abacf9015e08541))
* ten open issues: OAuth redirect audit, Go SDK engine route and discovery, plugin path rules, fuzz tests, CI hardening, and docs ([#289](https://github.com/Lelu-ai/lelu/issues/289)) ([7a3cb9f](https://github.com/Lelu-ai/lelu/commit/7a3cb9ff31919c3d02ca6733d24e64622e79d5d2))

## [0.3.2](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.3.1...typescript-sdk-v0.3.2) (2026-12-07)


### Bug Fixes

* **sdk-typescript:** load optional OpenAI peer lazily ([65f689f](https://github.com/Lelu-ai/lelu/commit/65f689f5e53f27b878b157be203d4bcd7a8e1647))
* **sdk:** send resource on authorize and explain non-JSON engine responses ([6966aed](https://github.com/Lelu-ai/lelu/commit/6966aed0773d82b1fcd4cd6fdc743315277c1204))


### Documentation

* **platform:** update SSO and self-hosting guidance ([71e26e6](https://github.com/Lelu-ai/lelu/commit/71e26e6ebbb9fbdd9641229340118b16eb0b855a))
* **sdk:** say what the hosted cloud serves in the TypeScript client comments ([f2c2f2f](https://github.com/Lelu-ai/lelu/commit/f2c2f2f5d9b6d51aa37d7f85892302e836a7797a))

## [0.3.1](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.3.0...typescript-sdk-v0.3.1) (2026-12-05)


### Features

* **engine:** standing grants, multi-reviewer quorum, escalation and execution receipts ([af69a86](https://github.com/Lelu-ai/lelu/commit/af69a8602ce6ea26c3288e20b4f5a637de92a85b))
* session taint rules, review egress after a sensitive read ([#151](https://github.com/Lelu-ai/lelu/issues/151)) ([2351b1f](https://github.com/Lelu-ai/lelu/commit/2351b1fbc9a5a503040050dbb01d93a7dde286a6))


### Bug Fixes

* **engine:** show reviewers the arguments an approval is bound to ([022955b](https://github.com/Lelu-ai/lelu/commit/022955ba4357ed90787caff7bf32fae43b4e7fcc))

## [0.3.0](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.2.1...typescript-sdk-v0.3.0) (2026-12-01)


### ⚠ BREAKING CHANGES

* **engine:** allowed is false for compute redirects and for read_only downgrades of non-read actions. Set LELU_LEGACY_COMPUTE=true on the engine for the old compute behaviour.

### Bug Fixes

* **engine:** return allowed:false for read-only writes and compute redirects ([6ca2aa1](https://github.com/Lelu-ai/lelu/commit/6ca2aa149bec958d7efc037c552a245ffdc43409)), closes [#114](https://github.com/Lelu-ai/lelu/issues/114) [#115](https://github.com/Lelu-ai/lelu/issues/115)

## [0.2.1](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.2.0...typescript-sdk-v0.2.1) (2026-11-28)


### Miscellaneous

* **npm:** repository URLs that match npm provenance ([0fd12e1](https://github.com/Lelu-ai/lelu/commit/0fd12e17127a36b1bfa537439d9089430d7d4d67))

## [0.2.0](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.1.2...typescript-sdk-v0.2.0) (2026-11-28)


### ⚠ BREAKING CHANGES

* **sdk-typescript:** AuthDecision.allowed is false for a compute decision (it was true, copied from the engine), and a compute decision without a safe tool is returned as a deny. Branch on `decision` (or `computed`) to run safeTool with safeArgs.

### Bug Fixes

* install.sh finds the engine release and verifies it; changelog cleanup ([b6bf7c6](https://github.com/Lelu-ai/lelu/commit/b6bf7c6a63eb8ddea8babc13d70223f64747ccf2))
* **sdk-typescript:** report allowed: false on a compute decision ([ed8954f](https://github.com/Lelu-ai/lelu/commit/ed8954f3768e0a1a52e64c289d9c29c421593d2c))
* **sdk-typescript:** return pending instead of throwing when a review wait times out ([70bbb26](https://github.com/Lelu-ai/lelu/commit/70bbb265abeb4b879636a6fc04e06b95c9ca40dd))
* **sdk:** compute is not allowed; timed-out waits return pending; docs examples branch on the decision ([1908045](https://github.com/Lelu-ai/lelu/commit/19080452e316b40717a8b98942f4c47311926f16))


### Documentation

* **changelog:** file shipped notes under their releases and drop doubled entries ([89ce782](https://github.com/Lelu-ai/lelu/commit/89ce782c00fce3661c11c8b5a999a3764868fb2c))


### Miscellaneous

* release main ([eb34e88](https://github.com/Lelu-ai/lelu/commit/eb34e88db06535f4d6ba4ded83e87913fe928e58))

## [0.1.2](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.1.1...typescript-sdk-v0.1.2) (2026-11-28)


### Bug Fixes

* **sdk-typescript:** report real latencyMs and rule in authorize() ([492f235](https://github.com/Lelu-ai/lelu/commit/492f235b8a0b6c5dc94ace67bd2c48316de54e24))

## [0.1.1](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.1.0...typescript-sdk-v0.1.1) (2026-11-21)


### Bug Fixes

* **sdk-typescript:** redeemReview returns refusal result on 403 ([8f00af5](https://github.com/Lelu-ai/lelu/commit/8f00af5ce045b250861334767eaefb57736784ac))
* **`redeemReview()` maps the engine's `review_id` and `trace_id`** to `reviewId` and `traceId` (#106), on the allowed and the refusal path. They were returned as snake_case, so `result.reviewId` was `undefined`. ([376f081](https://github.com/Lelu-ai/lelu/commit/376f081a9b27a67bc7fe3f2307178f9a93bcf634))


### Documentation

* fix the pages Nauro round 2 found still out of date ([3769938](https://github.com/Lelu-ai/lelu/commit/376993891651fcacf2e7a819461de387599113b5))

## [0.1.0](https://github.com/Lelu-ai/lelu/compare/typescript-sdk-v0.0.36...typescript-sdk-v0.1.0) (2026-11-12)


**Requires engine 0.3.0 or later.** The agent registry methods map the engine's snake_case fields (#77); against engine 0.2.1, `registerAgent()` returns an object with every field `undefined`.


### ⚠ BREAKING CHANGES

* **`auth.handler` requires an `authenticate` option.** It served authorize, the review queue, approve and deny to any caller, with this instance's engine credentials, and took the resolver from the request body's `resolvedBy`. Now every route except `GET /ok` answers 403 until you pass `authenticate(request)`, which returns the caller (or `null` for 401). Listing, approving and denying need `caller.reviewer`, which is recorded as the resolver; `resolvedBy` in the body is ignored. A new `reviewerKey` option sends one of the engine's `LELU_REVIEWER_KEYS` secrets when resolving.


### Fixes

* **Agent registry responses are mapped to the camelCase types** (#77): `registerAgent()`, `getAgent()` and `listAgents()` returned `undefined` for `id`, `tenantId` and the other fields.
* **`LELU_API_KEY` is read from the environment**, as the Python SDK does. With `LELU_BASE_URL` set and the key only in `LELU_API_KEY`, no key was sent. A discovered local engine still uses its own recorded key.
* `approveQueueItem()` and `denyQueueItem()` take an optional `{ reviewerKey }`.
* `waitForApproval()`'s parameter is named `reviewId`, and the examples pass `decision.reviewId` — passing `requestId` (the trace id) gets a 404.


### Features

* add 'lelu studio' command for visual UI management ([e36c016](https://github.com/Lelu-ai/lelu/commit/e36c01667a47ba9b5f41463bdd033cebaab3d92b))
* Add anonymous rate limiting, dashboard, and API key management ([4842938](https://github.com/Lelu-ai/lelu/commit/4842938dc95676effc4ea78a69c42f6282914c70))
* **confidence:** add Amazon Bedrock confidence provider ([93921c8](https://github.com/Lelu-ai/lelu/commit/93921c8c7c172b975656a0ab6907a15b32811e64))
* **engine:** add durable agent identity registry and MCP OAuth 2.1 server ([9f9f3c0](https://github.com/Lelu-ai/lelu/commit/9f9f3c0404b99bec05c5f5d2e3ce040ff6292a37))
* **engine:** add NHI discovery and ISPM posture layer (Feature 3) ([9088a07](https://github.com/Lelu-ai/lelu/commit/9088a07e9b7d6ef0c97d3aaf7100b9bf8aac81d2))
* **engine:** OAuth Token Vault — Feature 1 complete ([b73f4f8](https://github.com/Lelu-ai/lelu/commit/b73f4f8c4323d26e2506d379034bf6cecd3c3f7e))
* fix SDK tab link and remove Go SDK from UI ([b57bbc4](https://github.com/Lelu-ai/lelu/commit/b57bbc47353b4d0111e185ee64ce54677d174f1b))
* implement Prisma-like simple flow for lelu studio ([f8633fd](https://github.com/Lelu-ai/lelu/commit/f8633fd74ff3145d5620bd78da3112c220aa4221))
* release TypeScript SDK v0.2.7 with hosted engine integration ([34cac33](https://github.com/Lelu-ai/lelu/commit/34cac33eaa78abdf9ff5226a046784fdb4069ac1))
* **sdk-ts:** lelu() factory, mountable handler, zero-config local engine discovery ([5acd082](https://github.com/Lelu-ai/lelu/commit/5acd08291a1ba81dca1bae203b4dccbef140dde4))
* **sdk/ts:** add COMPUTE decision — safe alternative routing (v0.0.17) ([619f540](https://github.com/Lelu-ai/lelu/commit/619f540ad8097ece21a6bb1f80653cc2713b5e72))
* **sdk/ts:** bump to v0.0.18 — engine algorithm upgrades ([8200108](https://github.com/Lelu-ai/lelu/commit/8200108049cdf6abbf7a116bc542dd5058437568))
* **sdk/ts:** bump to v0.0.19 — forensic hash/digest fields aligned with engine ([6331f1b](https://github.com/Lelu-ai/lelu/commit/6331f1b19bc76521b7447e4bef349eb55ac324d0))
* **sdk/typescript:** 0.0.26 — fix paths, add queue/shadow/simulator methods ([703b52d](https://github.com/Lelu-ai/lelu/commit/703b52df905b68b31355faab800e3980bcac0f1c))
* **sdk:** add Strands Agents integration for Python and TypeScript ([23f3dcb](https://github.com/Lelu-ai/lelu/commit/23f3dcb0f3a3988a7926235e644b720be35cb122))
* **sdk:** bump TS to v0.0.20, Python to v0.3.64 — OAuth Token Vault ([1efed34](https://github.com/Lelu-ai/lelu/commit/1efed3421f1333066ce50776161827f8a6534b2d))
* **sdk:** close TS/Python SDK parity gaps + backfill changelogs ([ae42b0e](https://github.com/Lelu-ai/lelu/commit/ae42b0ee9664a0d7626b2c99d14403b1a395bb24))


### Bug Fixes

* close 4 post-review gaps in HITL, confidence defaults, and engine errors ([e3fbaba](https://github.com/Lelu-ai/lelu/commit/e3fbaba6b0e0c351f54c14569dc5387d6aea45e0))
* include README.md and LICENSE in npm package (v0.0.13) ([7fec473](https://github.com/Lelu-ai/lelu/commit/7fec473be50a9c6df9bb9ec0791f62ec63329354))
* make agent registry responses match the SDKs ([6431bec](https://github.com/Lelu-ai/lelu/commit/6431becd8b6c8036626a130a44ef258a6e60e00c))
* **platform:** align all layers with engine compute/hash/digest features ([77b548b](https://github.com/Lelu-ai/lelu/commit/77b548b020335165f451d8675d05b44f34b56265))
* **sdk-ts:** bin paths were silently dropped from every npm publish ([b8506e1](https://github.com/Lelu-ai/lelu/commit/b8506e13442c11c77f1a5112fddc4f93de25db50))
* **sdk-ts:** lazy-load better-sqlite3 so plain import doesn't crash ([6e0f820](https://github.com/Lelu-ai/lelu/commit/6e0f820eb43a78b2ffc924e021db9f9a6b6d2519))
* **sdk-typescript:** require app authentication in auth.handler ([6532b88](https://github.com/Lelu-ai/lelu/commit/6532b88a06e58ceca87ea6e20bf4791fc2616169))
* **sdk,platform:** verified confidence signals, honest default URL, API-key policy routes ([eb3a417](https://github.com/Lelu-ai/lelu/commit/eb3a41721df65a59fe474f8d46ce44423968a7e4))
* **sdk/ts:** fix 12 of 14 npm audit vulnerabilities, pin vitest to v3 ([0eca407](https://github.com/Lelu-ai/lelu/commit/0eca4073e14fcd47c668360e7150e124d8ef53e8))
* **sdk/ts:** update tests to match new API shapes ([7462dc2](https://github.com/Lelu-ai/lelu/commit/7462dc225d203323cd16bf8aa1c87b5852583391))
* **sdk/typescript:** sync package-lock.json to lelu-agent-auth@0.0.20 ([e60c7bc](https://github.com/Lelu-ai/lelu/commit/e60c7bc7b90432b79e725f53f16df9a1676e2ae6))
* **sdk:** align all layers with engine vault — 6 issues resolved ([d29ff2d](https://github.com/Lelu-ai/lelu/commit/d29ff2d0fe5c8b1848c53d7a991989148a565217))
* **sdk:** align authorize() with engine API + bump to 0.0.28 ([a927a42](https://github.com/Lelu-ai/lelu/commit/a927a424b14332a444677a322616c4cf182a9e70))
* **sdk:** correct SimulatorDecision.outcome literal to match the engine ([a85360a](https://github.com/Lelu-ai/lelu/commit/a85360a133373d9a1e8dd72f03c4c4e493fdfab9))
* **sdk:** forward actor to the engine (TS 0.0.29, Python 0.3.67) ([5108f96](https://github.com/Lelu-ai/lelu/commit/5108f963ee2e29757bcebd316fd392857704ebb1))
* **sdk:** give the TypeScript SDK the redemption path, and verify both sides ([03c9a33](https://github.com/Lelu-ai/lelu/commit/03c9a33a45207cb61c1d033abd91443ba7ccbe2a))
* **sdk:** make both CI gates pass — mypy on the Strands module, tsc on openai ([bbd9cdf](https://github.com/Lelu-ai/lelu/commit/bbd9cdfc8af81fa0e1d66315e0430da7d6eba94f))
* **sdk:** rewrite the Strands integration against the real intervention API ([6c0c590](https://github.com/Lelu-ai/lelu/commit/6c0c590e3aee6a27e6725daa53f15e14f51415e2))
* **sdk:** route to GCP cloud engine by default when API key is provided ([55d872c](https://github.com/Lelu-ai/lelu/commit/55d872c23dd6e71e433967c3895098d5a8ba3707))
* **sdk:** update exports to use .js for both import/require (v0.0.15) ([a920008](https://github.com/Lelu-ai/lelu/commit/a920008adca498a2cc90534f2bdca83c13617e51))
* **security:** address 5 implementation gaps from design review ([43d5350](https://github.com/Lelu-ai/lelu/commit/43d5350a250bb769aa8041e25c8a5c8804c26620))
* **security:** correct four confidence/enforcement bugs across engine and SDKs ([73498cb](https://github.com/Lelu-ai/lelu/commit/73498cb0c7896f9b12fafab9dbfc4d38c1833f3a))


### Documentation

* fix first-use docs and examples from the Nauro pilot (round 1) ([3e1906f](https://github.com/Lelu-ai/lelu/commit/3e1906fc68a20c9ef12335b772c511a83531ae95))
* **sdk-ts:** quick start leads with zero-config, key moved to optional section ([b27e8c0](https://github.com/Lelu-ai/lelu/commit/b27e8c0ccbec3bc43771583f4515dcdf205b573a))
* **sdk:** correct the changelogs to the API that actually ships ([ff945d0](https://github.com/Lelu-ai/lelu/commit/ff945d0114eccce98831fc61982faa3221c36850))


### Miscellaneous

* bump TypeScript SDK to 0.0.25, drop unshipped SDK rows from README ([eec01fd](https://github.com/Lelu-ai/lelu/commit/eec01fd76ddad5bb0ab2480f60ef1b7f2c93ee54))
* bump TypeScript SDK to v0.2.71-beta and add contributor info ([a1b533f](https://github.com/Lelu-ai/lelu/commit/a1b533feb0dcb685b6b2f7c490436deddb94dd8d))
* bump version to 0.0.5 and add author information ([2aa4d09](https://github.com/Lelu-ai/lelu/commit/2aa4d09e1848f2d22c46611f8cd1cb9c313328bf))
* fix diligence inconsistencies — versions, package names, CI codename ([1dfe479](https://github.com/Lelu-ai/lelu/commit/1dfe47982be09eb94137a72056c71c8103c8d593))
* improve npm discoverability and create deprecation package ([4605ce7](https://github.com/Lelu-ai/lelu/commit/4605ce77b42f13d6d2a9551bef58ccbedb5e9f1d))
* migrate repo references from lelu-auth to lelu-ai ([2b8a524](https://github.com/Lelu-ai/lelu/commit/2b8a524613376750e89df272597176fde9930fc1))
* prepare v0.0.14 release with improved README and API key fixes ([f5c6f25](https://github.com/Lelu-ai/lelu/commit/f5c6f2520e386aec9e4972519641a4bab08b1346))
* release main ([f2a4977](https://github.com/Lelu-ai/lelu/commit/f2a4977604033c428c6a223d8e0d1328383a2826))
* remove dead files and committed engine binary ([ae2b4f4](https://github.com/Lelu-ai/lelu/commit/ae2b4f443c7b319a5a80d44c9a8bddc8483d291c))
* remove Docker Hub deployment and references ([2cbf98a](https://github.com/Lelu-ai/lelu/commit/2cbf98a2f5bf495074699a73e69bd8c8eebc79c3))
* rename npm package to lelu-agent-auth and update all references ([eaec587](https://github.com/Lelu-ai/lelu/commit/eaec5879fd556af8ea852a039b129e27de03cf2e))
* replace all old engine URLs with lelu-ai.com ([09cc1db](https://github.com/Lelu-ai/lelu/commit/09cc1dbed11e5f1abf84ce414bee21e7d1e270bc))
* **sdk-ts:** bump to 0.0.33 — republish with corrected README ([743fe04](https://github.com/Lelu-ai/lelu/commit/743fe04969fa29a2b4c170b881a5c8baede05715))
* **sdk:** release python 0.4.41 and typescript 0.0.36 ([5e7dfe1](https://github.com/Lelu-ai/lelu/commit/5e7dfe19e5d5c2d4fc4efb646aefd4968d15de88))
* update to v0.0.12 with corrected package name in all docs and smaller logo ([57fdda4](https://github.com/Lelu-ai/lelu/commit/57fdda466a137e1292deb2fba54e5e43098699dc))

## [0.0.36] (2026-09-04)

**Requires engine ≥ 0.2.0** for the redemption endpoint. Against an earlier engine `waitAndRedeem()` will 404.

### Features

* **Redemption, finally.** `redeemReview()` and `waitAndRedeem()` bring this SDK to parity with the Python one. Until now a `human_review` decision could be *waited on* but never *redeemed* — and waiting alone only tells you a reviewer said yes to something; it does not bind that yes to what you then execute. These re-check your request against the one actually approved, so a payload altered in between is refused rather than riding a valid approval. `allowed` is false for timeout, denial and mismatch alike, so there is one thing to check rather than three.
* Both accept the `AuthDecision` from `authorize()` as well as a raw review id. Prefer the decision: it carries both `requestId` (trace) and `reviewId` (queue key), and reaching for "the request's id" gets the wrong one with no symptom until redemption fails. A decision with no `reviewId` now throws with an explanation instead of building a broken URL.
* **Strands Agents integration** (`lelu-agent-auth/strands`). `LeluIntervention`
  extends `InterventionHandler` — pass it to `new Agent({ interventions: [...] })`
  and every tool call is authorized before it runs. `allow` returns `Proceed`,
  `deny` returns `Deny` so the model is told why, `compute` returns `Transform`
  re-pointing the call at the safe tool, and `human_review` returns `Confirm`,
  pausing for a human through Strands' own interrupt system. Set
  `onReview: "deny"` if approval lives in Lelu's review queue instead, and resume
  with `guard.redeem()`.
* `onError` defaults to `"deny"` rather than Strands' `"throw"`: a broken
  authorization check should block a tool call, not surface as an unhandled error.
* `@strands-agents/sdk` is an **optional peer dependency**, so it costs nothing to
  anyone not using Strands.

### Compatibility

* **`zod` widened to `^3.23.0 || ^4.0.0`.** Strands requires zod 4, and this
  package pinned 3. The only blocker was three single-argument `z.record()` calls,
  which v4 removed; the two-argument form is valid in both, so the change carries
  no compatibility cost. The test suite runs on zod 4.5.4.

### Internal

* `authorize()` and `redeemReview()` now share one request-body builder. The engine fingerprints the effect-determining fields of that body to bind an approval to a payload; two call sites building it even slightly differently would make an unmodified request fail redemption with no visible cause. This mirrors the Python client, deliberately.

## [0.0.35] (2026-08-01)

### Security Fixes

* **Enforcement inversion on scope downgrade / compute redirect.** The primary `authorize()` method never surfaced `downgradedScope`/`effectiveScope` from the engine response at all, and the legacy `agentAuthorize()` explicitly discarded `downgradedScope`. As a result, every wrapper — `SecureTool`, `secureNode`, the Vercel AI SDK `secureTool`, and the Express `authorize()` middleware — branched only on `allowed`, which the engine also sets to `true` for a `read_only` downgrade or a `compute` redirect. All four ran the wrapped tool/node/route at full, unrestricted scope instead of respecting the restriction. `authorize()`/`agentAuthorize()` now correctly surface `downgradedScope`/`effectiveScope`/`computed`, and all four wrappers refuse to execute unless the decision is a clean allow.
* **Unaddressable human-review decisions.** `AuthDecision`/`AgentAuthDecision` now carry `reviewId` (from the engine's new `review_id` field), and `SecureTool`/`secureNode` surface it, so a `human_review` decision can actually be resolved via `getQueueItem()`/`waitForApproval()`/`approveQueueItem()`/`denyQueueItem()` instead of returning an unaddressable string.
* `ConfidenceSignalSchema` no longer accepts `provider: "anthropic"` — Anthropic exposes no token-level log-prob data on any model, so a signal claiming that provenance could never be genuine. This is client-side defense in depth; the fix that actually matters is server-side (see the engine changelog).

Requires engine ≥ 0.1.1 for the confidence-verification and review-ID fixes to take effect. We recommend upgrading promptly if you use `SecureTool`, `secureNode`, the Vercel integration, or the Express middleware against a policy with `read_only` downgrades or `compute` redirects.

## [0.0.34] (2026-07-31)

### Features — parity with the Python SDK

* **Engine policy management** — `getEnginePolicy()` (`GET /v1/policy`), `validatePolicy(yaml)` (`POST /v1/policy/validate`), and `putEnginePolicy(yaml, ifMatch?)` (`PUT /v1/policy`, admin key + optimistic concurrency via `If-Match`). New `EnginePolicyInfo` / `PolicyValidationResult` / `PolicyUpdateResult` types. These target the engine's live policy — distinct from `listPolicies`/`getPolicy`/`upsertPolicy`/`deletePolicy`, which manage the platform's stored policies via `/api/policies`.
* **LangGraph.js integration** (`lelu-agent-auth/langgraph`) — `secureNode()` gates any LangGraph.js node through Lelu's Confidence-Aware Auth before it runs, returning augmented state (`leluDenied`/`leluPendingReview`/`leluReason`) or throwing `LeluDeniedError`. Mirrors the Python SDK's `lelu.langgraph.secure_node`. Framework-agnostic — no dependency on `@langchain/langgraph`.

### Bug Fixes

* **`SimulatorDecision.outcome` corrected to `"allow" | "review" | "deny"`.** It was typed as `"allow" | "human_review" | "deny"`, but the engine's `POST /v1/simulator/replay` has always emitted `"review"` for the human-review outcome (confirmed against `engine/internal/server/server.go`'s `simulatorOutcome()` and the platform's own simulator UI) — `"human_review"` never actually appears on the wire. Found via a live smoke test against a running engine while adding root-level exports for these types.

### Documentation

* `SimulatorReplayRequest` / `SimulatorReplayResponse` are now exported from the package root (previously only reachable via a deep import despite `simulatorReplay()` requiring them).

## [0.0.33] (2026-07-14)

### Miscellaneous

* **Republished with a corrected README.** No functional SDK changes — 0.0.32 shipped with a stale README, 0.0.33 corrects it.

## [0.0.32] (2026-07-14)

### Bug Fixes

* **`LocalStorage` no longer crashes a plain import.** It eagerly imported `better-sqlite3` (an optional peer dependency with native bindings) from the package's main entry point, so `import { lelu } from "lelu-agent-auth"` threw `MODULE_NOT_FOUND` for anyone who hadn't separately installed it — which is everyone on the zero-config path. `better-sqlite3` is now loaded lazily inside the `LocalStorage` constructor; only callers who actually construct it need the dependency.

## [0.0.31] (2026-07-13)

### Features

* **`lelu(options)` shared-instance factory** — `.api` exposes the full `LeluClient`, `.authorize()` fills in a default `actor` when the request omits one, and `.handler` is a fetch-style (`Request → Response`) handler you can mount in any Web-standard framework route (Next.js, Hono, Bun, Deno) to expose `authorize`/`queue`/`approve`/`deny`/`ok` without the browser ever seeing the engine URL or API key.
* **`discoverLocalEngine()`** — connects automatically to the engine `npx lelu-mcp start` runs locally, reading `~/.lelu/engine.json` + `~/.lelu/engine.key` with a PID-liveness check before trusting them.
* **Express adapter accepts a `lelu()` instance** — new `toNodeHandler(auth)` bridges the fetch-style handler onto Express's `(req, res)` signature.

## [0.0.30] (2026-07-03)

### Features

* **Verified confidence signals.** `authorize()` can now send a verified `confidence_signal` (`provider` + `tokenLogProbs`/`tokenProbabilities`/`entropy`) instead of a bare self-reported `confidence` — previously the `confidenceFrom` extractors existed but the client had no way to send the underlying signal, so production engines (which treat unverified `confidence` as untrusted) denied every call. New `LeluClient.signalFrom.{openai,anthropic,bedrock,local}` builders return a `ConfidenceSignal` for `context.signal`; `confidence` remains dev-mode-only (honored when the engine runs with `CONFIDENCE_ALLOW_UNVERIFIED=true`).

### Bug Fixes

* **Honest default `baseUrl`.** The default is now always `http://localhost:8080` — passing an `apiKey` alone no longer silently targets `https://lelu-ai.com`, which serves no `/v1/*` engine endpoints and 404ed on every call. `CLOUD_URL` docs corrected to clarify it only serves the platform's `/api/v1/*` audit API.
* **Missing `@opentelemetry/api` dependency declared** — it's imported by the exported `AgentTracer` but was absent from `package.json`, breaking fresh installs since 0.0.29.

### Platform

* `/api/policies` and `/api/policies/[id]` now accept `Authorization: Bearer lelu_sk_...` API keys (in addition to the session cookie), so SDK policy management actually works — previously every SDK call 401ed.

## [0.0.29] (2026-06-16)

### Bug Fixes

* **`actor` now reaches the engine.** `authorize()` and `agentAuthorize()` never sent the `actor` field, so the engine always saw an empty actor and denied every request with `unknown agent scope ""` — meaning **no `agent_scopes` policy could be matched through the SDK**. `AuthorizeRequest` now carries an optional `actor`, and `agentAuthorize()` forwards it.

### Features

* **`LeluClient.confidenceFrom.bedrock()`** — derive a verified confidence score from an Amazon Bedrock response (Cohere `token_likelihoods`, or a passed-through logprobs array). Returns `null` for models without token log-probs (e.g. Claude on Bedrock) so you omit the signal and let the engine's `MissingSignalMode` decide.

## [0.0.20] (2026-06-03)

### Features

* **OAuth Token Vault** — full vault support: `vaultStore()`, `vaultGetToken()`, `vaultRevoke()`, `vaultList()`, `vaultProviders()`
* New types: `VaultStoreRequest`, `VaultStoreResult`, `VaultTokenResult`, `VaultCredentialSummary` — all exported from package root
* `VaultTokenResult.refreshed` — indicates whether the access token was transparently refreshed before returning
* `VaultCredentialSummary.expired` — boolean flag when the stored token is past its expiry

### Bug Fixes

* `VaultCredentialSummary.expiresAt` typed as `string | undefined` (not optional `?`) for strict TS compatibility
* Engine upsert now returns correct existing `id` after conflict update

## [0.0.19] (2026-06-01)

### Features

* `AuthDecision` extended with forensic fields: `inputHash`, `outputHash`, `policyDigest` — surfaced from engine response for tamper-proof client-side verification
* `AuditEvent.decision` union now includes `"compute"` — aligns with engine's four-decision model
* `AuditEvent` extended with `inputHash`, `outputHash`, `policyDigest` optional fields
* `authorize()` in `LeluClient` extracts and returns all three new fields when present in the engine response

## [0.0.18] (2026-05-30)

### Engine Upgrades

* **injection detector**: 5-layer pipeline (exact → homoglyph → fuzzy → structural → entropy), 45 patterns, unicode normalization, Levenshtein fuzzy match — detection rate raised from ~60% to ~85%+
* **anomaly detector**: replaced z-score baseline with real Extended Isolation Forest in pure Go — random hyperplane splits, multivariate interaction scoring, automatic fallback until forest is trained
* **policy evaluator**: wildcard pattern matching — `*`, `read_*`, `*_prod`, `*_prod_*` all supported; deny-first evaluation with matched pattern reported in audit reason
* **confidence escalator**: isotonic regression calibration via Pool Adjacent Violators (PAV) algorithm; dynamic threshold maximises TPR at FPR ≤ 5%; smooth ≤0.1 threshold shifts per refit cycle

### Bug Fixes

* `compute` decision now correctly included in AuditEvent decision union on the platform
* Audit log and policy editor aligned on all four decisions: `allow`, `deny`, `human_review`, `compute`

## [0.2.7](https://github.com/lelu-ai/lelu/compare/typescript-sdk-v0.2.6...typescript-sdk-v0.2.7) (2026-03-30)


### Features

* add 'lelu studio' command for visual UI management ([481e761](https://github.com/lelu-ai/lelu/commit/481e76171969c5dd41de80ce8d722cf831725127))
* Add anonymous rate limiting, dashboard, and API key management ([b8f24ad](https://github.com/lelu-ai/lelu/commit/b8f24ad55b5f72b3daee88bb18341635036b7fc3))
* Add built-in CLI audit-log command to all SDKs ([0943686](https://github.com/lelu-ai/lelu/commit/094368663337c0f6844b8b159aabfe53ebe79ccf))
* Add comprehensive CLI functionality to all SDKs ([61f292b](https://github.com/lelu-ai/lelu/commit/61f292bd35eb806d3812bb8e593ddebb3dac8db4))
* add HITL UI, Semantic Policy Generator, and Agent Reputation Dashboard ([a5586d4](https://github.com/lelu-ai/lelu/commit/a5586d4c8b709fc611404086d22045c4b7f9d9e7))
* Add SQLite local storage for all SDKs ([e38a67a](https://github.com/lelu-ai/lelu/commit/e38a67afd4e32c8b3b2966e378e918773f404ee3))
* Complete Phase 2 Behavioral Analytics SDK Updates ([0692d0d](https://github.com/lelu-ai/lelu/commit/0692d0dd221fc29c23abdb25f71019e8676f86aa))
* enhance React UI components with better styling and features ([84d7be0](https://github.com/lelu-ai/lelu/commit/84d7be0fd453ab2e2a2e8c6e805e07a7a1ccd6c0))
* implement multi-tenancy and fix SDK compilation ([bdd1e14](https://github.com/lelu-ai/lelu/commit/bdd1e140f5cff660a0cb22a3472307453669822f))
* implement Phase 1 Enhanced Observability & Telemetry for AI Agents ([c3a80f7](https://github.com/lelu-ai/lelu/commit/c3a80f707052e1958021a89333fc54f416bb079a))
* implement Phase 2 behavioral analytics across all SDKs ([c07a71f](https://github.com/lelu-ai/lelu/commit/c07a71f3966b608c6e640f1082b596baec69cb84))
* implement Prisma-like simple flow for lelu studio ([98b1945](https://github.com/lelu-ai/lelu/commit/98b1945b793eb893fd146c5d09b0e5447f07e377))
* implement production readiness features (API Key, Prometheus Metrics, Redis Queue) ([3cd2be0](https://github.com/lelu-ai/lelu/commit/3cd2be03d459c3c1abbfb5417c918e54b4f48096))
* Phase 1 — Go engine, Docker, CI/CD, TS + Python SDKs ([575a5d7](https://github.com/lelu-ai/lelu/commit/575a5d799a712b7dda8f5d2f42a5ec1c4e11489f))
* Phase 2 — Confidence Layer (queue, SecureTool, LangGraph, S3 sink) ([bb271e4](https://github.com/lelu-ai/lelu/commit/bb271e40ab3fc59dab18d5f4f755dc1045c5d8a0))
* Phase 3 — Cloud Platform, Trace Explorer UI, React hook, FastAPI/Express middleware ([b3ea833](https://github.com/lelu-ai/lelu/commit/b3ea83306d2744f7fdeed00d70d7c75966ff6160))
* release TypeScript SDK v0.2.7 with hosted engine integration ([2c84a4b](https://github.com/lelu-ai/lelu/commit/2c84a4b16ebbdc4c0f7f03ee50cd438ca1a1fd4d))
* rename to prizm-engine and overhaul UI landing page ([2b1c0ad](https://github.com/lelu-ai/lelu/commit/2b1c0ad6ed65c1c9be979c2122c297ba8d3db6b2))
* **ts-sdk:** add dashboard bootstrap CLI command ([7f93e69](https://github.com/lelu-ai/lelu/commit/7f93e69d75266975c18399e7d861f0cf8138568a))


### Bug Fixes

* add package-lock.json for npm ci cache in CI ([7228444](https://github.com/lelu-ai/lelu/commit/7228444a5c5e8513ab159e4495d462ccd100e749))
* Bump TypeScript SDK to v0.1.10 and deprecate v0.1.9 ([b0161a5](https://github.com/lelu-ai/lelu/commit/b0161a5fd90735db47379f18f279f7e700b54e94))
* exactOptionalPropertyTypes errors in TS SDK (apiKey, downgradedScope) ([c9639fe](https://github.com/lelu-ai/lelu/commit/c9639fec25059166eb505377500b392f474ae290))
* remove duplicate LeluClient identifiers in TypeScript SDK ([6583a7d](https://github.com/lelu-ai/lelu/commit/6583a7d8943fd2ad1f989350ec24e7b2640d3ed4))
* reorder exports so types comes first in TS SDK ([ef43488](https://github.com/lelu-ai/lelu/commit/ef43488f6740d7b8fd86d7401839d2239eb097c9))
* resolve TypeScript type checking errors in observability ([6206a58](https://github.com/lelu-ai/lelu/commit/6206a5890e17141bd8e9f360893f477cc199e26f))


### Documentation

* Add Docker deployment documentation and update SDK packages ([15d4d15](https://github.com/lelu-ai/lelu/commit/15d4d15db185b2c4a1a97eb5ea6f330a1f40343c))
* add Docker Hub engine usage across READMEs ([f96f7dc](https://github.com/lelu-ai/lelu/commit/f96f7dc93139e720ad00fbbc2d18889eb0cd7473))
* add POSTMAN.md testing guide + fix SecureTool test imports ([14b050c](https://github.com/lelu-ai/lelu/commit/14b050c1150a2fc5e431b5d140bbafe8b32d9ded))
* migrate repository references to lelu-ai ([8b30620](https://github.com/lelu-ai/lelu/commit/8b30620c40828d30a613436530ddcf5db790f6b9))
* **sdk:** add logo and bump @lelu-ai/lelu to 0.1.2 ([5c78d30](https://github.com/lelu-ai/lelu/commit/5c78d3015180b77a75651729dc8310d04f62c8cf))
* update license copyright email ([80dffb6](https://github.com/lelu-ai/lelu/commit/80dffb60105b644caf2d8da9d0a4cd6e7ff61704))


### Miscellaneous

* **branding:** finalize Prism naming across repo ([d33b53c](https://github.com/lelu-ai/lelu/commit/d33b53ca1a5f2d9da5d82b3113f4e927f3168d1f))
* bump TypeScript SDK to v0.1.5 and publish with audit-log CLI ([8d037fa](https://github.com/lelu-ai/lelu/commit/8d037fabad7ae4f1b5e5bf4d90960642292db65c))
* bump version to 0.0.5 and add author information ([0ffd3d8](https://github.com/lelu-ai/lelu/commit/0ffd3d8aaa22bb4fa035f760aa9fb52a2a333f8c))
* release main ([9fb4e99](https://github.com/lelu-ai/lelu/commit/9fb4e992820e42a821988f2c7735d339cadfde48))
* **sdk:** rename npm package references to prism ([5313e3c](https://github.com/lelu-ai/lelu/commit/5313e3c6bca43713848b1ac455f1da16fc19491a))
* **sdk:** update npm logo/docs links and bump to 0.1.3 ([c6d56fc](https://github.com/lelu-ai/lelu/commit/c6d56fca02ed0a62110dccac169c4ae2b7ffe3c6))
* update homepage to Vercel docs site and add gitignore for UI ([d4c51ea](https://github.com/lelu-ai/lelu/commit/d4c51ea931a159bc6b7e49abd17ecdf6475af01e))
* Update package-lock.json for TypeScript SDK ([a24f1eb](https://github.com/lelu-ai/lelu/commit/a24f1eb96fd8f5d6c62ef07bb93b7a61312a9932))
* Update SDK exports and engine dependencies ([9a03031](https://github.com/lelu-ai/lelu/commit/9a030315168a6d74fa4c1a0496cf45990987462a))

## [0.1.1](https://github.com/lelu-ai/lelu/compare/typescript-sdk-v0.1.0...typescript-sdk-v0.1.1) (2026-03-08)


### Features

* add HITL UI, Semantic Policy Generator, and Agent Reputation Dashboard ([a5586d4](https://github.com/lelu-ai/lelu/commit/a5586d4c8b709fc611404086d22045c4b7f9d9e7))
* enhance React UI components with better styling and features ([84d7be0](https://github.com/lelu-ai/lelu/commit/84d7be0fd453ab2e2a2e8c6e805e07a7a1ccd6c0))
* implement multi-tenancy and fix SDK compilation ([bdd1e14](https://github.com/lelu-ai/lelu/commit/bdd1e140f5cff660a0cb22a3472307453669822f))
* implement production readiness features (API Key, Prometheus Metrics, Redis Queue) ([3cd2be0](https://github.com/lelu-ai/lelu/commit/3cd2be03d459c3c1abbfb5417c918e54b4f48096))
* Phase 1 — Go engine, Docker, CI/CD, TS + Python SDKs ([575a5d7](https://github.com/lelu-ai/lelu/commit/575a5d799a712b7dda8f5d2f42a5ec1c4e11489f))
* Phase 2 — Confidence Layer (queue, SecureTool, LangGraph, S3 sink) ([bb271e4](https://github.com/lelu-ai/lelu/commit/bb271e40ab3fc59dab18d5f4f755dc1045c5d8a0))
* Phase 3 — Cloud Platform, Trace Explorer UI, React hook, FastAPI/Express middleware ([b3ea833](https://github.com/lelu-ai/lelu/commit/b3ea83306d2744f7fdeed00d70d7c75966ff6160))
* rename to prizm-engine and overhaul UI landing page ([2b1c0ad](https://github.com/lelu-ai/lelu/commit/2b1c0ad6ed65c1c9be979c2122c297ba8d3db6b2))


### Bug Fixes

* add package-lock.json for npm ci cache in CI ([7228444](https://github.com/lelu-ai/lelu/commit/7228444a5c5e8513ab159e4495d462ccd100e749))
* exactOptionalPropertyTypes errors in TS SDK (apiKey, downgradedScope) ([c9639fe](https://github.com/lelu-ai/lelu/commit/c9639fec25059166eb505377500b392f474ae290))
* remove duplicate LeluClient identifiers in TypeScript SDK ([6583a7d](https://github.com/lelu-ai/lelu/commit/6583a7d8943fd2ad1f989350ec24e7b2640d3ed4))
* reorder exports so types comes first in TS SDK ([ef43488](https://github.com/lelu-ai/lelu/commit/ef43488f6740d7b8fd86d7401839d2239eb097c9))


### Documentation

* add POSTMAN.md testing guide + fix SecureTool test imports ([14b050c](https://github.com/lelu-ai/lelu/commit/14b050c1150a2fc5e431b5d140bbafe8b32d9ded))
* migrate repository references to lelu-ai ([8b30620](https://github.com/lelu-ai/lelu/commit/8b30620c40828d30a613436530ddcf5db790f6b9))
* update license copyright email ([80dffb6](https://github.com/lelu-ai/lelu/commit/80dffb60105b644caf2d8da9d0a4cd6e7ff61704))


### Miscellaneous

* **branding:** finalize Prism naming across repo ([d33b53c](https://github.com/lelu-ai/lelu/commit/d33b53ca1a5f2d9da5d82b3113f4e927f3168d1f))
* **sdk:** rename npm package references to prism ([5313e3c](https://github.com/lelu-ai/lelu/commit/5313e3c6bca43713848b1ac455f1da16fc19491a))
