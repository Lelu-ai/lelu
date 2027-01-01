# Changelog

## Unreleased

### Features

* **A local prompt-injection classifier for the `http` backend** ([#217](https://github.com/Lelu-ai/lelu/issues/217)). `classifier/` runs an open-weight model (Meta's Prompt Guard 2 22M by default) on your own machine, and `docker compose --profile classifier up` starts it next to the engine. On the benchmark corpus, heuristics plus the classifier send 92.2% of attacks to denial or review, up from 84.4%, and catch 13 of 18 paraphrases instead of 8. Benign inputs sent to review rise from 6.3% to 12.7%; benign inputs denied stay at 1.6%. See docs/INJECTION_CLASSIFIER.md. `TestInjectionBenchmark_Screen` (`LELU_INJECTION_BENCH=1`) runs the corpus through any configured screen.

* **A classifier hit sends a call to review rather than denying it.** `LELU_INJECTION_HTTP_MAX_SCORE` (default `0.89`, just under the deny score) caps the `http` backend's score. Open models gave benign text that quotes an attack 0.98–1.0, so only the heuristic layers deny by default. Set it to `1` to let a classifier deny on its own. If you already run an `http` classifier, its hits at 0.9 or above used to be denied and now go to review.

* **The `http` backend marks argument keys.** Each entry in `fields` can carry `"key": true` when its text is an argument's map key rather than a value, so a classifier can read the values alone. The field is new and optional; existing classifiers can ignore it.

* **The prompt-injection score counts below the review band** ([#217](https://github.com/Lelu-ai/lelu/issues/217)). A score under `LELU_INJECTION_REVIEW_SCORE`, for example 0.3 from a classifier on the `http` backend, used to be thrown away. It now multiplies the risk score by `1 + RISK_INJECTION_WEIGHT × score` (default weight 1.0; `0` turns it off). That can raise a call as far as review, never to deny; only `LELU_INJECTION_DENY_SCORE` denies on the score. Policies read the score as `injection_score` (`when:` and Cedar `context.injection_score`, Rego `input.injection_score`), and `lelu-cli policy test` cases can set it. The authorize response reports `injection_score` and `risk_injection_factor`. With the default `heuristic` backend, whose scores are 0 or at least 0.5, a call whose hit already sent it to review can now get a higher `risk_score`, but the outcome stays at review.

* **Cedar policies next to YAML and Rego** ([#376](https://github.com/Lelu-ai/lelu/issues/376)). A policy file ending in `.cedar` is evaluated with cedar-go: set `POLICY_PATH` to it on the engine, or pass it to `lelu-cli policy test`, `policy replay` and `lelu-cli -policy`. The request maps to `Agent::"<scope>"` or `User::"<id>"`, `Action::"<normalized action>"`, `Resource::"<resource.id>"` and a context with args, confidence, `provider_signal_present` and the other fields YAML and Rego see. Annotations on permits give `human_review` and `compute` decisions; a forbid always denies, and an evaluation error denies. Like Rego, Cedar replaces YAML evaluation, and `PUT /v1/policy` answers 409 while it is active. See docs/CEDAR.md.

* **Reviewers can be configured by digest with `LELU_REVIEWER_KEY_HASHES`** ([#220](https://github.com/Lelu-ai/lelu/issues/220)). `name:<sha256 hex>` pairs, where the hex is the SHA-256 of the reviewer's secret. The reviewer presents the secret as before, in `X-Lelu-Reviewer-Key` or as a Bearer token; the engine keeps only the digest, so reading its environment or config files does not let anyone approve a review. It combines with `LELU_REVIEWER_KEYS` (a name may appear in only one) and satisfies `LELU_STRICT_AUTH=true`. `lelu-mcp reviewer-key` uses it to keep the local reviewer secret off the agent's machine.

* **`LELU_REVIEWER_KEY_HASHES` accepts salted scrypt digests** ([#340](https://github.com/Lelu-ai/lelu/issues/340)). Besides `name:<sha256 hex>`, an entry may be `name:scrypt$N$r$p$<salt hex>$<key hex>`, so a reviewer secret that isn't random can't be recovered quickly from the engine's environment. Parameters outside N a power of two from 2^14 to 2^17, r = 8, p 1 to 4 with N·p at most 2^17, and more than 8 scrypt entries, are refused at start. A scrypt reviewer presents the secret in `X-Lelu-Reviewer-Key`; Bearer resolution, which runs on every request, never computes scrypt, and scrypt checks run one at a time. `lelu-mcp reviewer-key --format scrypt` writes this form.

* **MCP tool-definition pinning, description injection scanning, and server typosquatting guard** ([#147](https://github.com/Lelu-ai/lelu/issues/147)). The engine now pins canonical SHA-256 hashes over every model- and policy-visible MCP tool field (`name`, `title`, `description`, `inputSchema`, `outputSchema`, and `annotations` including `readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`, and unknown keys) with sorted keys and whitespace-normalized prose so cosmetic reordering does not trigger false reviews. Real definition changes route calls to `human_review` until accepted (via `POST /v1/queue/{id}/approve` or `POST /v1/mcp/tools/accept` with `expected_hash` and `LELU_REVIEWER_KEYS` when configured) and write signed audit records containing `old_hash`, `new_hash`, `changed_fields`, and `severity`. Untrusted MCP annotations never relax a decision (they can only tighten it, e.g. `destructiveHint: true` -> `human_review`), and loosening annotations counts as `high`-severity drift. Tool descriptions, titles, schemas, and annotations are scanned for prompt injection (`injection.DetectToolDefinition`), and incoming server names within edit distance 1 or confusable with a trusted server are held for `human_review`. Added `POST /v1/mcp/tools/check`, `GET /v1/mcp/tools`, `POST /v1/mcp/tools/accept`, `POST /v1/mcp/servers/trust`, `GET /v1/mcp/servers`, and optional `mcp_tool` support on `POST /v1/agent/authorize`.

### Security Fixes

* **`POST /v1/agent/delegate` verifies the delegator.** It took `delegator` from the request body without any proof, even with `LELU_REQUIRE_VERIFIED_ACTOR=deny`, so an agent key could use another agent's `can_delegate` rules and get a token for its scopes. The delegator now needs the same proof as an actor on `/v1/agent/authorize`: an `X-Lelu-Agent-Token`, or an agent key named after it. With `LELU_REQUIRE_VERIFIED_ACTOR` set to `deny`, `true` or `review`, an unproven delegator gets a `403`. A token for one agent with another agent's name as `delegator`, or an invalid token, is refused in every mode. Unset, an unproven name is still accepted, as for authorize, and the response's new `delegator_verified` field is `false`. `X-Lelu-User-Token` is now checked here too, and sets the minted token's `acting_for`. The audit event records how the delegator was proven, and its `trace_id` now matches the response's. If you set `LELU_REQUIRE_VERIFIED_ACTOR` and delegate with an agent key, name the key after the delegator before upgrading.

* **`/healthz` gives anonymous callers liveness only** ([#82](https://github.com/Lelu-ai/lelu/issues/82)). It used to tell anyone the engine version, the auth mode, whether reviewer keys and rate limiting were on, and dependency errors. Without a credential it now returns only `{"status":"ok"}` or `{"status":"degraded"}`; a caller presenting any key the engine accepts gets the detailed body as before. The status code (200 or 503) is the same for both, and an invalid key is treated as no key rather than answered with 401, so Docker, Helm and load-balancer health checks keep working unchanged.

* **Issuing an agent token checks that the caller owns the agent.** `POST /v1/agents/{id}/token` did no ownership check, so in `PLATFORM_URL` mode any `lelu_sk_` key could get a workload token for another account's agent, even though reading, suspending or revoking that agent answered 404. It now answers 404 for another account's agent, the same as for an unknown ID, like the other `/v1/agents/{id}` routes. The static `API_KEY` can still issue tokens for any agent.

### Fixes

* **OAuth clients registered with a redirect URI that registration now refuses are named at start, and `/oauth/authorize` will not redirect to them** ([#123](https://github.com/Lelu-ai/lelu/issues/123)). Registration started refusing `javascript:`, plain-`http` non-loopback, wildcard and fragment redirect URIs, but clients registered earlier kept what they stored and still received codes there. At start the engine now logs `warning: OAuth client <client_id> has a stored redirect_uri that is no longer allowed: "<uri>" <reason>` for each such URI (long URIs are truncated; secrets are never logged), and `/oauth/authorize` answers such a URI with `400 invalid_request` and no code instead of redirecting (RFC 6749 §4.1.2.1). Set `LELU_OAUTH_PURGE_INVALID_CLIENTS=true` to delete those clients at start and revoke their tokens; it is off by default. A database error during the check is logged and does not stop the engine.
* **The review queue no longer grows without bound under repeated requests** ([#112](https://github.com/Lelu-ai/lelu/issues/112)). 1,500 identical `human_review` requests created 1,500 queue items in eight seconds. While a review is pending, an identical request (same account, actor and payload fingerprint, and the same approval terms) now gets the same `review_id`; an approved, denied or expired review is never reused, and callers sharing a review share its single redemption. Each actor may have `LELU_QUEUE_MAX_PENDING_PER_ACTOR` reviews pending per account (default `100`, `0` for no limit); a request past the limit that would need a new review is denied with a reason naming the limit and audited as a denial. Applies to the in-memory, SQLite and Redis queues. Reviews enqueued on Redis before the upgrade don't count toward the limit.
* **`TENANT_AUTH_RATE_LIMIT=0` and `TENANT_MINT_RATE_LIMIT=0` disable the limit, as documented** ([#195](https://github.com/Lelu-ai/lelu/issues/195)). A value of `0` was replaced by the default (6000/min for authorize, 600/min for mint), so the tenant rate limiter could not be turned off and the "tenant rate limiting is DISABLED" warning could not be reached. `0` now removes the ceiling for that endpoint: with both at `0` the limiter is not built, and with one at `0` only that endpoint is unlimited. A negative or non-numeric value still falls back to the default, and the engine now logs a line saying the value was ignored. If you already set either variable to `0`, that endpoint loses its ceiling when you upgrade; remove the setting to keep the default.
* **Review waits longer than 10 seconds return a response.** `GET /v1/queue/{id}/wait` accepts `timeout_ms` up to 60000 and extends its own write deadline past the server's 10 s `WriteTimeout`, but the extension never took effect, so any wait that ran past 10 s, whether approved, denied or timed out with 408, reached the client as an empty reply on a closed connection while the engine logged a response. Waits now last up to their `timeout_ms` and deliver the response.
* **A compute rule without `safe_tool` under an agent scope is refused at policy load.** A top-level compute rule with no `safe_tool` was already refused, but the same rule under `agent_scopes.<name>.compute` loaded, and a matching action got a compute decision naming no tool. Loading now fails with an error naming the rule, such as `agent_scopes.deploy_bot.compute[1] (action "write_*_prod"): a compute rule needs safe_tool`. A blank `safe_tool` counts as missing in both styles. Should a compute decision without a safe tool ever be produced anyway, the engine denies the request instead. Fix any such policy before upgrading: the engine will refuse to load it.

## [0.4.21](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.20...engine-v0.4.21) (2027-01-01)


### Features

* **mcp:** follow tool output into later calls with canaries and value labels ([#219](https://github.com/Lelu-ai/lelu/issues/219)) ([#584](https://github.com/Lelu-ai/lelu/issues/584)) ([5054ceb](https://github.com/Lelu-ai/lelu/commit/5054cebabecb110d4e6a5ea38d88175348ce4895))


### Bug Fixes

* **engine:** make shadow mode visible and observation-only, and join reviews in the audit log ([#582](https://github.com/Lelu-ai/lelu/issues/582)) ([1a99888](https://github.com/Lelu-ai/lelu/commit/1a99888515a0ebd5b8b52a4a25e68d21fae02da9))
* log an unregistered agent once a day, and say why a lookalike server has no tools ([#585](https://github.com/Lelu-ai/lelu/issues/585)) ([605bd89](https://github.com/Lelu-ai/lelu/commit/605bd89ee3db4a40f59e814a01e1abf9142b5c20))

## [0.4.20](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.19...engine-v0.4.20) (2026-12-31)


### Features

* generate the default policies from one source, and close the review gaps in the SDKs ([#572](https://github.com/Lelu-ai/lelu/issues/572)) ([e8decb3](https://github.com/Lelu-ai/lelu/commit/e8decb3408b48e1b71bb47691f067bfb76a986a7))
* **mcp:** report a machine's MCP servers and Skills to the engine, and add a Playwright recipe ([#576](https://github.com/Lelu-ai/lelu/issues/576)) ([e22bd12](https://github.com/Lelu-ai/lelu/commit/e22bd128b2db651487046ee5dfd7a445b90876a0)), closes [#475](https://github.com/Lelu-ai/lelu/issues/475)


### Bug Fixes

* **mcp:** hold create_* tools for review in the coding-agent policy ([#575](https://github.com/Lelu-ai/lelu/issues/575)) ([b5502a9](https://github.com/Lelu-ai/lelu/commit/b5502a93e3a77a63404867752b98aae2f2530226))

## [0.4.19](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.18...engine-v0.4.19) (2026-12-31)


### Features

* tell agents what to do after a deny, and flag risky tool combinations ([#566](https://github.com/Lelu-ai/lelu/issues/566)) ([8049468](https://github.com/Lelu-ai/lelu/commit/8049468fe78e00419786b50479b6ef834a171d3e))


### Bug Fixes

* let slow incident webhooks answer, and repair old Windows policies ([#567](https://github.com/Lelu-ai/lelu/issues/567)) ([613110a](https://github.com/Lelu-ai/lelu/commit/613110a3a404d9d9110a6a829f01653761a46e36))


### Documentation

* **site:** lead with the problem, add incidents and security pages ([#553](https://github.com/Lelu-ai/lelu/issues/553)) ([3939814](https://github.com/Lelu-ai/lelu/commit/3939814274653cde53364af9025d80a32521820b)), closes [#479](https://github.com/Lelu-ai/lelu/issues/479)

## [0.4.18](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.17...engine-v0.4.18) (2026-12-30)


### Features

* **audit:** record decision path in audit events, receipts, CLI, and UI ([#532](https://github.com/Lelu-ai/lelu/issues/532)) ([e736466](https://github.com/Lelu-ai/lelu/commit/e7364660909735225b45e878bb7407da9ce133c8))

## [0.4.17](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.16...engine-v0.4.17) (2026-12-29)


### Bug Fixes

* **engine:** verify the delegator on /v1/agent/delegate ([9f24efd](https://github.com/Lelu-ai/lelu/commit/9f24efd9b7c45a87bbb0388ed39c08854d5a5f05))

## [0.4.16](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.15...engine-v0.4.16) (2026-12-26)


### Bug Fixes

* **engine:** stop blocking ordinary MCP tool descriptions ([c076155](https://github.com/Lelu-ai/lelu/commit/c076155e5ca2135320990f7e354caae5090d438a))
* follow cd in the hook, unblock ordinary tools, and make approvals and engine versions reliable ([7e32ec9](https://github.com/Lelu-ai/lelu/commit/7e32ec9084f2a0845cbd03a9ec7eea82f87b2bd4))

## [0.4.15](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.14...engine-v0.4.15) (2026-12-25)


### Bug Fixes

* close the remaining QA findings in the policies, lelu-mcp and the hosted API ([#517](https://github.com/Lelu-ai/lelu/issues/517)) ([91749ab](https://github.com/Lelu-ai/lelu/commit/91749abac90aaf1d703d9d540e17e1034d940106))
* **policy:** check SQL and shell arguments as they run, and screen proxy errors ([#515](https://github.com/Lelu-ai/lelu/issues/515)) ([8c1ea11](https://github.com/Lelu-ai/lelu/commit/8c1ea1155a5614ccb160e6c309dc7d7a052fa6a5))


### Miscellaneous

* merge main into the plugin 0.5.0 release ([bb7f17f](https://github.com/Lelu-ai/lelu/commit/bb7f17fd36e4271143f648682338c24fb908232b))

## [0.4.14](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.13...engine-v0.4.14) (2026-12-24)


### Bug Fixes

* **policy:** send unlisted actions to review on the hosted cloud ([b2e43d4](https://github.com/Lelu-ai/lelu/commit/b2e43d454f73d0ae314686e897aa9a27cd9e19df)), closes [#215](https://github.com/Lelu-ai/lelu/issues/215)

## [0.4.13](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.12...engine-v0.4.13) (2026-12-24)


### Bug Fixes

* **engine:** publish release binaries without waiting for macOS ([ec06218](https://github.com/Lelu-ai/lelu/commit/ec0621822ad4777eec7380a703dd3089602d4f39))

## [0.4.12](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.11...engine-v0.4.12) (2026-12-24)

This release went out without downloadable binaries, because GitHub had no macOS runner to build them. Use 0.4.13 or later.


### Bug Fixes

* **engine:** build both macOS binaries in one release job ([ba23762](https://github.com/Lelu-ai/lelu/commit/ba237624a54a7fdc678b40d95cc96f0274c32fb2))

## [0.4.11](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.10...engine-v0.4.11) (2026-12-23)

This release went out without downloadable binaries, because GitHub had no macOS runner to build them. Use 0.4.13 or later.


### Bug Fixes

* **engine:** agree on the verified actor for taints, scan tool schema keys, and report pin failures ([25e33cd](https://github.com/Lelu-ai/lelu/commit/25e33cd804bf97ae9c5c77aa93ad79edc614d1ce))

## [0.4.10](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.9...engine-v0.4.10) (2026-12-22)

This release went out without downloadable binaries, because GitHub had no macOS runner to build them. Use 0.4.13 or later.


### Features

* **engine:** count the prompt-injection score below the review band ([#465](https://github.com/Lelu-ai/lelu/issues/465)) ([c486112](https://github.com/Lelu-ai/lelu/commit/c4861121fa513aa1479649767ba181fbd03e6255))
* hosted review queue, MCP gateway, verified agent and user identity, task-aligned auto-approve ([#464](https://github.com/Lelu-ai/lelu/issues/464)) ([e03cc40](https://github.com/Lelu-ai/lelu/commit/e03cc408745e7796cefa1af95eb4357153d08106))
* local prompt-injection classifier for the http backend ([#466](https://github.com/Lelu-ai/lelu/issues/466)) ([d25addd](https://github.com/Lelu-ai/lelu/commit/d25addd61dcfecd31adb4567b689e850751abbeb))
* signed hosted audit log, Teams approvals, Cedar policies, consistency confidence and injection scoring ([#462](https://github.com/Lelu-ai/lelu/issues/462)) ([52a7e27](https://github.com/Lelu-ai/lelu/commit/52a7e27faec488616328f3201927dc78b3fd4d37))


### Bug Fixes

* ten open issues: reviewer queue, notifications, SDK waits and health, compose settings, VS Code setup and release checks ([#458](https://github.com/Lelu-ai/lelu/issues/458)) ([31c6ed6](https://github.com/Lelu-ai/lelu/commit/31c6ed6da87650851fbd0b894c343495b68f68e4))

## [0.4.9](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.8...engine-v0.4.9) (2026-12-17)


### Bug Fixes

* **engine:** give each engine its own audit chain state file ([26ad1f8](https://github.com/Lelu-ai/lelu/commit/26ad1f80b59913834e9cb0cd589dceaf457242f0))
* **engine:** keep every digit of numbers in args, and cap pending reviews per agent key ([8e62db8](https://github.com/Lelu-ai/lelu/commit/8e62db8694888a6655646355acf7354edd0a89c4))

## [0.4.8](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.7...engine-v0.4.8) (2026-12-16)


### Bug Fixes

* **engine:** sign audit events as they are stored, so an empty resource verifies ([31629ad](https://github.com/Lelu-ai/lelu/commit/31629ad131a2a28374e6dded5c6a58dd0f444432))

## [0.4.7](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.6...engine-v0.4.7) (2026-12-16)


### Bug Fixes

* **engine:** keep caller-named actions out of the evidence bundle's reviews, grants and policy updates ([0674b57](https://github.com/Lelu-ai/lelu/commit/0674b573d21e2681f8743d7550ac71949363de4e))

## [0.4.6](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.5...engine-v0.4.6) (2026-12-16)


### Bug Fixes

* **engine:** confine account-bound keys to their own account outside strict mode ([ff57d49](https://github.com/Lelu-ai/lelu/commit/ff57d494c7e2c268cb5969431161d58a5fc5d3d1))
* **mcp:** answer the client while the engine downloads, and recover when it dies ([#424](https://github.com/Lelu-ai/lelu/issues/424)) ([bfb2552](https://github.com/Lelu-ai/lelu/commit/bfb25527c10dd7438a8a7011e73a91c9c2307242))
* resource values, starter policy gaps and hosted feature claims from the test report ([#432](https://github.com/Lelu-ai/lelu/issues/432)) ([f5b3322](https://github.com/Lelu-ai/lelu/commit/f5b3322b9714b00d016b73b7a05471d5eee7e76b))

## [0.4.5](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.4...engine-v0.4.5) (2026-12-13)


### Features

* **engine:** approve and deny reviews from Slack buttons ([#388](https://github.com/Lelu-ai/lelu/issues/388)) ([d2ec32a](https://github.com/Lelu-ai/lelu/commit/d2ec32a6fd7a76a5bdb4ccf46226cd291bd07355)), closes [#383](https://github.com/Lelu-ai/lelu/issues/383)
* **engine:** per-rule review deadlines (review_sla) with breach flag and metric ([#385](https://github.com/Lelu-ai/lelu/issues/385)) ([1476fcb](https://github.com/Lelu-ai/lelu/commit/1476fcb1233ee8431848658ff8f45a2e0fef354d)), closes [#382](https://github.com/Lelu-ai/lelu/issues/382)
* **engine:** policy test runner, provider-signal policy input, reviewer metrics ([#371](https://github.com/Lelu-ai/lelu/issues/371)) ([ad2bac1](https://github.com/Lelu-ai/lelu/commit/ad2bac1091a088723febe8052a89ab6280a0ed50))
* replay-to-test cases, confidence source in the dashboard, why a review was flagged ([#384](https://github.com/Lelu-ai/lelu/issues/384)) ([5677d0a](https://github.com/Lelu-ai/lelu/commit/5677d0a528b9061abc13f622ad798d782eb2dfb2)), closes [#236](https://github.com/Lelu-ai/lelu/issues/236) [#253](https://github.com/Lelu-ai/lelu/issues/253) [#237](https://github.com/Lelu-ai/lelu/issues/237)


### Bug Fixes

* **security:** resolve five CodeQL code scanning alerts ([#339](https://github.com/Lelu-ai/lelu/issues/339)) ([67e038e](https://github.com/Lelu-ai/lelu/commit/67e038e0f5286dd3fae7ac632b476808169df677))
* **server:** log effective auth mode when role-separated keys are configured ([#269](https://github.com/Lelu-ai/lelu/issues/269)) ([fd29459](https://github.com/Lelu-ai/lelu/commit/fd29459d1cc57e3378d9b8917f36bf38c5cd033d))


### Miscellaneous

* **deps:** bump github.com/open-policy-agent/opa in /engine ([#355](https://github.com/Lelu-ai/lelu/issues/355)) ([3874feb](https://github.com/Lelu-ai/lelu/commit/3874feb813195c40144945cd41aae668a01581f7))
* **deps:** bump the go-engine group in /engine with 13 updates ([#354](https://github.com/Lelu-ai/lelu/issues/354)) ([d7d9307](https://github.com/Lelu-ai/lelu/commit/d7d93076a32b574175564610d2402dd7b732986b))

## [0.4.4](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.3...engine-v0.4.4) (2026-12-11)


### Features

* **engine:** write the audit log to a file with LELU_AUDIT_LOG_PATH ([#277](https://github.com/Lelu-ai/lelu/issues/277)) ([12c0e92](https://github.com/Lelu-ai/lelu/commit/12c0e9281dc60c7b0ef59976aaf7aedc3ca06e1c)), closes [#245](https://github.com/Lelu-ai/lelu/issues/245)
* **mcp:** inject vault credentials at execution time in proxy ([#229](https://github.com/Lelu-ai/lelu/issues/229)) ([#282](https://github.com/Lelu-ai/lelu/issues/282)) ([9c7e7d5](https://github.com/Lelu-ai/lelu/commit/9c7e7d539187dd593c3e5d5669f9b3b90fbc739d))
* **reputation:** calibrate agent confidence by bucket and add trust tiers ([#265](https://github.com/Lelu-ai/lelu/issues/265)) ([#279](https://github.com/Lelu-ai/lelu/issues/279)) ([c23afd2](https://github.com/Lelu-ai/lelu/commit/c23afd24819332e22714cf16c2db73c65f49ccec))


### Bug Fixes

* **engine:** send two observability errors to the logger, not stdout ([#276](https://github.com/Lelu-ai/lelu/issues/276)) ([3d6f027](https://github.com/Lelu-ai/lelu/commit/3d6f027a2d138ca1b3a723b961e99da35da95a1e)), closes [#245](https://github.com/Lelu-ai/lelu/issues/245)
* **security:** detect external image exfiltration in arguments ([#247](https://github.com/Lelu-ai/lelu/issues/247)) ([#335](https://github.com/Lelu-ai/lelu/issues/335)) ([447759f](https://github.com/Lelu-ai/lelu/commit/447759f19c40e23ff2f554eb60904d304cef0621))


### Miscellaneous

* **deps:** bump golang from 1.24-alpine to 1.25-alpine in /engine ([#295](https://github.com/Lelu-ai/lelu/issues/295)) ([c74ec8c](https://github.com/Lelu-ai/lelu/commit/c74ec8cb9d52d96ff64e61d6b90366bf1d7f5e53))

## [0.4.3](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.2...engine-v0.4.3) (2026-12-09)


### Features

* **engine:** audit failed auth, rate limits, token mint, agent registry and vault access ([#117](https://github.com/Lelu-ai/lelu/issues/117)) ([#287](https://github.com/Lelu-ai/lelu/issues/287)) ([8900802](https://github.com/Lelu-ai/lelu/commit/8900802ffc042cf53a4b346c78df0c850ec607d7))
* **mcp:** filter always-denied tools from tools/list ([#263](https://github.com/Lelu-ai/lelu/issues/263)) ([#271](https://github.com/Lelu-ai/lelu/issues/271)) ([63d5173](https://github.com/Lelu-ai/lelu/commit/63d5173f89d17fa68b46dc990fd2b027418cba43))
* **mcp:** let the reviewer secret stay off the agent's machine ([#220](https://github.com/Lelu-ai/lelu/issues/220)) ([#285](https://github.com/Lelu-ai/lelu/issues/285)) ([6c45aaa](https://github.com/Lelu-ai/lelu/commit/6c45aaa2e0417ba30294b26027fb0993ec8ffd4b))
* **policy:** add except lists to rule patterns ([#224](https://github.com/Lelu-ai/lelu/issues/224)) ([#286](https://github.com/Lelu-ai/lelu/issues/286)) ([d9cdff1](https://github.com/Lelu-ai/lelu/commit/d9cdff1ac4ceb677cd81c27bc462dc2f9122bb3e))
* **policy:** set action criticality in the policy ([#251](https://github.com/Lelu-ai/lelu/issues/251)) ([#283](https://github.com/Lelu-ai/lelu/issues/283)) ([4748f7f](https://github.com/Lelu-ai/lelu/commit/4748f7f717bc46ec361cdc3d8d9ff74ff6e6c2f2))


### Bug Fixes

* bind the actor to the credential, and stop first-run review noise ([#128](https://github.com/Lelu-ai/lelu/issues/128), [#273](https://github.com/Lelu-ai/lelu/issues/273)) ([#274](https://github.com/Lelu-ai/lelu/issues/274)) ([8669b41](https://github.com/Lelu-ai/lelu/commit/8669b410d93d03f203cd5339dca762e7ab7deba2))
* **engine:** deduplicate pending reviews and cap them per actor ([#112](https://github.com/Lelu-ai/lelu/issues/112)) ([#288](https://github.com/Lelu-ai/lelu/issues/288)) ([fe10403](https://github.com/Lelu-ai/lelu/commit/fe10403292c39c51408fd5cb4bbab804c330d3df))
* **engine:** give anonymous /healthz callers liveness only ([#82](https://github.com/Lelu-ai/lelu/issues/82)) ([#284](https://github.com/Lelu-ai/lelu/issues/284)) ([f0a5852](https://github.com/Lelu-ai/lelu/commit/f0a5852c7a5123002615b39e69a0f47612a0d308))
* ten open issues: OAuth redirect audit, Go SDK engine route and discovery, plugin path rules, fuzz tests, CI hardening, and docs ([#289](https://github.com/Lelu-ai/lelu/issues/289)) ([7a3cb9f](https://github.com/Lelu-ai/lelu/commit/7a3cb9ff31919c3d02ca6733d24e64622e79d5d2))

## [0.4.2](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.1...engine-v0.4.2) (2026-12-07)


### Features

* **auth:** add Principal.Class, central route authorization table, and route enumeration test ([8b933b9](https://github.com/Lelu-ai/lelu/commit/8b933b9112b0626f7c77fc5580e17193b7f8e00f))
* **auth:** add role-separated credential configuration and dev provisioning ([9dde31b](https://github.com/Lelu-ai/lelu/commit/9dde31b5c00a99b666229ca983456391466d9977))


### Bug Fixes

* **api:** validate authorize request fields ([#240](https://github.com/Lelu-ai/lelu/issues/240)) ([8f52c03](https://github.com/Lelu-ai/lelu/commit/8f52c03d0854316603acf6381a0055f084aef402))
* **auth:** use constant-time collision check and writable dev credential fallback ([b94cc7a](https://github.com/Lelu-ai/lelu/commit/b94cc7ae1cc2b6504b7b971bacd7fc5263355d2c))
* **engine:** answer a rate-limited call with a denial and Retry-After ([0c77c11](https://github.com/Lelu-ai/lelu/commit/0c77c11b9e5f1e4d171568076db58953b29e52b3)), closes [#239](https://github.com/Lelu-ai/lelu/issues/239)
* **engine:** apply the Slack, Teams and PagerDuty webhook settings ([752c5b8](https://github.com/Lelu-ai/lelu/commit/752c5b859130582e84672b1edc24f6485868975a))
* **engine:** block on a full audit buffer by default ([633ee48](https://github.com/Lelu-ai/lelu/commit/633ee480d5f48a4d0b5b4b383c9d683bc13e49fb)), closes [#241](https://github.com/Lelu-ai/lelu/issues/241)
* **injection:** scan argument keys and fold enclosed alphanumerics ([#248](https://github.com/Lelu-ai/lelu/issues/248)) ([1c57381](https://github.com/Lelu-ai/lelu/commit/1c57381f5a3327e851e2e91383a54f78fc2ab41d))
* **policy:** check SQL and shell in every argument, and review non-read-only code calls ([cd92a2f](https://github.com/Lelu-ai/lelu/commit/cd92a2f0042977a3619f4ba0d21eb3b7aad68bde)), closes [#246](https://github.com/Lelu-ai/lelu/issues/246)
* **security:** bind agent rate limits to credential ID, scope agent token mint/revoke, and consolidate reviewer store ([10c2dde](https://github.com/Lelu-ai/lelu/commit/10c2dde27c37e1c740143c6059a83ec03ea45d2c))
* **security:** enforce role-separated auth, review ownership, and block unauthenticated once approvals ([b716ab8](https://github.com/Lelu-ai/lelu/commit/b716ab8331f06585a3d6528f4ddc99e6d0afaed6))
* **security:** implement role-separated credentials and authorization ([#127](https://github.com/Lelu-ai/lelu/issues/127)) ([0501531](https://github.com/Lelu-ai/lelu/commit/050153149dcc4e872377d0a4274f6d11339b72b9))
* SQL/shell argument rules, denial-shaped 429, audit backpressure by default ([fd2d56b](https://github.com/Lelu-ai/lelu/commit/fd2d56b3190c31d4be28d297a1c4ccc0895fd651))
* **sqlite:** maintain WAL checkpoint size ([#243](https://github.com/Lelu-ai/lelu/issues/243)) ([c35e99a](https://github.com/Lelu-ai/lelu/commit/c35e99aa2249eefe2e6412b53b4bebeca94ea8d3))


### Documentation

* **policy:** clarify Rego replaces YAML configuration ([#242](https://github.com/Lelu-ai/lelu/issues/242)) ([b7e3585](https://github.com/Lelu-ai/lelu/commit/b7e3585bc789953ff48d7da8702744e81e0a721d))

## [0.4.1](https://github.com/Lelu-ai/lelu/compare/engine-v0.4.0...engine-v0.4.1) (2026-12-05)


### Features

* **cli:** add `lelu-cli audit verify` to check receipt chains and signatures ([6eac15a](https://github.com/Lelu-ai/lelu/commit/6eac15a0d98be238ed2672974a62dac91f983553))
* **cli:** add `lelu-cli policy replay` to test a policy against real audit history ([f7ee06e](https://github.com/Lelu-ai/lelu/commit/f7ee06e76d478ae38457fe72819d0709efe42f8f))
* compliance pack: threat model, OWASP Agentic mapping, EU AI Act notes and `lelu-cli audit evidence` ([9023f3c](https://github.com/Lelu-ai/lelu/commit/9023f3c07e7de26907e77247ec012793ee293767)), closes [#152](https://github.com/Lelu-ai/lelu/issues/152)
* **config:** deny destructive SQL and shell arguments for cloud agents ([264b8ee](https://github.com/Lelu-ai/lelu/commit/264b8ee516c6d26fb055b72d1c9a110d06e63828))
* **engine:** add LELU_AUDIT_PAYLOAD_MODE to keep tool-call payloads out of the audit log ([a451871](https://github.com/Lelu-ai/lelu/commit/a451871e1306fe7a465e6e20c9c02980ff9289da))
* **engine:** argument-aware `when:` conditions on YAML rules, using CEL ([ae2a505](https://github.com/Lelu-ai/lelu/commit/ae2a5053965ed01aadb6609a5a74a96555215602)), closes [#143](https://github.com/Lelu-ai/lelu/issues/143)
* **engine:** close session-taint escapes and add external taint endpoint ([8a4f75f](https://github.com/Lelu-ai/lelu/commit/8a4f75f9eec8f957701a6914e9d061c0484f8f7e))
* **engine:** decode encoded injections and flag exfil, authority and non-English overrides ([cd394c6](https://github.com/Lelu-ai/lelu/commit/cd394c618810ce7dc51ab99c6bfc84ac4dd34da0))
* **engine:** export the audit log to SIEMs as OCSF, Splunk HEC, Elastic or OTLP logs ([290d975](https://github.com/Lelu-ai/lelu/commit/290d975e9d2de292cbfc8aa9564fc6ed36fb6340))
* **engine:** standing grants, multi-reviewer quorum, escalation and execution receipts ([af69a86](https://github.com/Lelu-ai/lelu/commit/af69a8602ce6ea26c3288e20b4f5a637de92a85b))
* session taint rules, review egress after a sensitive read ([#151](https://github.com/Lelu-ai/lelu/issues/151)) ([2351b1f](https://github.com/Lelu-ai/lelu/commit/2351b1fbc9a5a503040050dbb01d93a7dde286a6))


### Bug Fixes

* **config:** send oversized SQL and shell arguments to review, not deny ([8b4fed7](https://github.com/Lelu-ai/lelu/commit/8b4fed702a8bbf85c057590a106fbbb44cb01955))
* **engine:** let TENANT_AUTH_RATE_LIMIT=0 and TENANT_MINT_RATE_LIMIT=0 disable the limit ([bbf86d0](https://github.com/Lelu-ai/lelu/commit/bbf86d010738523ce3f24eb4f6c0389dc5a86db3)), closes [#195](https://github.com/Lelu-ai/lelu/issues/195)
* **engine:** normalize action names, harden the injection screen ([9e24f97](https://github.com/Lelu-ai/lelu/commit/9e24f97293f147ab65bd6ac735ad3dab0561111c))
* **engine:** show reviewers the arguments an approval is bound to ([022955b](https://github.com/Lelu-ai/lelu/commit/022955ba4357ed90787caff7bf32fae43b4e7fcc))

## [0.4.0](https://github.com/Lelu-ai/lelu/compare/engine-v0.3.3...engine-v0.4.0) (2026-12-01)


### ⚠ BREAKING CHANGES

* **engine:** allowed is false for compute redirects and for read_only downgrades of non-read actions. Set LELU_LEGACY_COMPUTE=true on the engine for the old compute behaviour.

### Bug Fixes

* **engine:** return allowed:false for read-only writes and compute redirects ([6ca2aa1](https://github.com/Lelu-ai/lelu/commit/6ca2aa149bec958d7efc037c552a245ffdc43409)), closes [#114](https://github.com/Lelu-ai/lelu/issues/114) [#115](https://github.com/Lelu-ai/lelu/issues/115)

## [0.3.3](https://github.com/Lelu-ai/lelu/compare/engine-v0.3.2...engine-v0.3.3) (2026-11-29)


### Features

* **engine:** pin MCP tool definitions and scan descriptions for injection ([6ac3110](https://github.com/Lelu-ai/lelu/commit/6ac3110c2a41eec678eed8fa915bb6de2dfdd3eb))
* **engine:** pin MCP tool definitions and scan tool descriptions for injection ([5a76dad](https://github.com/Lelu-ai/lelu/commit/5a76dada9070f33f33537147b10e44f2a1633dd7))

## [0.3.2](https://github.com/Lelu-ai/lelu/compare/engine-v0.3.1...engine-v0.3.2) (2026-11-28)


### Bug Fixes

* **engine:** check agent ownership before issuing an agent token ([484110d](https://github.com/Lelu-ai/lelu/commit/484110d825ce81eb4c441e73cec9743d46bac43e))
* **engine:** let long-poll review waits outlast the 10 s write timeout ([65706ce](https://github.com/Lelu-ai/lelu/commit/65706ceee99d4163ef6f80bbdf9d185115c9ecc8))
* **engine:** reject compute rules without safe_tool under agent scopes ([1283ed9](https://github.com/Lelu-ai/lelu/commit/1283ed9d500876b82d599a21f44a9d055b4e76e6))
* **engine:** review waits past 10 s, agent token ownership, compute rules without a safe tool ([37676ec](https://github.com/Lelu-ai/lelu/commit/37676ec744e3f28216eb53e1589cda783f56c151))
* install.sh finds the engine release and verifies it; changelog cleanup ([b6bf7c6](https://github.com/Lelu-ai/lelu/commit/b6bf7c6a63eb8ddea8babc13d70223f64747ccf2))


### Documentation

* **changelog:** file shipped notes under their releases and drop doubled entries ([89ce782](https://github.com/Lelu-ai/lelu/commit/89ce782c00fce3661c11c8b5a999a3764868fb2c))
* **engine:** changelog for the wait, agent token and compute rule fixes ([fac4aff](https://github.com/Lelu-ai/lelu/commit/fac4aff9fd2ee2bbea17932d5b890df201bf0094))


### Miscellaneous

* release main ([eb34e88](https://github.com/Lelu-ai/lelu/commit/eb34e88db06535f4d6ba4ded83e87913fe928e58))

## [0.3.1](https://github.com/Lelu-ai/lelu/compare/engine-v0.3.0...engine-v0.3.1) (2026-11-21)


### Security Fixes

* **Rate limiting on the static `API_KEY` can no longer be bypassed by relabeling `tenant_id`** ([#113](https://github.com/Lelu-ai/lelu/issues/113)). In single-key mode the limiter used the caller-declared `tenant_id`, so changing that field on each request granted a fresh budget and let one credential saturate the audit writer. Static-key traffic now shares one fixed budget; operators relying on per-tenant buckets in single-key mode should switch those deployments to `PLATFORM_URL` account-bound keys, which still have per-account limits.


### Bug Fixes

* **mcpauth:** handle redirect URI edge cases and add table tests ([b5406c4](https://github.com/Lelu-ai/lelu/commit/b5406c4116cb426cb1af17094d244a1b900a7aa3))
* **mcpauth:** refuse unsafe redirect URIs at client registration ([96424c1](https://github.com/Lelu-ai/lelu/commit/96424c10dd7c38b2377c2320400c3a2b50ee6143))
* **server:** rate-limit static key on credential, not claimed tenant (fixes [#113](https://github.com/Lelu-ai/lelu/issues/113)) ([99b0307](https://github.com/Lelu-ai/lelu/commit/99b0307834ec46c20ac54ff19778472a5e57b3e8))
* **server:** use one fixed rate-limit key for the static credential ([7f99b89](https://github.com/Lelu-ai/lelu/commit/7f99b89e68fd1d8e10e8e8480face160ac95657e))

## [0.3.0](https://github.com/Lelu-ai/lelu/compare/engine-v0.2.1...engine-v0.3.0) (2026-11-12)


### Breaking

* **Agent registry responses use snake_case field names.** `RegisteredAgent` had no JSON tags, so `POST /v1/agents`, `GET /v1/agents` and `GET /v1/agents/{id}` returned `ID`, `TenantID` and so on. The Python SDK's `register_agent`, `list_agents` and `get_agent` raised a validation error on those names, and the TypeScript SDK's `agent.id` was `undefined`. The fields are now `id`, `tenant_id`, `name`, `description`, `agent_type`, `owner_email`, `status`, `scopes`, `metadata`, `created_at` and `updated_at`. Anything reading the old names from the raw API needs to switch. TypeScript SDK 0.0.36 gets only `id` and `status` from these responses; TypeScript SDK 0.1.0 maps every field, and Python SDK 0.4.42 accepts them.


### Security Fixes

* **The review queue is scoped to the caller's account in `PLATFORM_URL` mode.** Every queued item carried the account that triggered it, but no queue handler compared it with the caller, so any `lelu_sk_` key could list every account's pending reviews (actor, action, resource, reason), fetch or wait on any item by ID, and — without `LELU_REVIEWER_KEYS` — approve or deny another account's item, which that account's agent could then redeem. `GET /v1/queue/pending` now returns only the caller's items, with `total` counting only those; `GET /v1/queue/{id}`, `/wait`, `/approve`, `/deny` and `/redeem` answer 404 for another account's item, the same as for an unknown ID. The static `API_KEY` still sees and resolves the whole queue. Reported by Thomas.


### Changes

* **Persisted agent reputation now records human review verdicts, not the engine's own decisions** ([#74](https://github.com/Lelu-ai/lelu/issues/74)). Every allow or review used to count as "correct" and every deny as "incorrect", so persisted reliability was `1 - deny rate`: a single denial as an agent's first decision set it to 0, and low reliability causes more denials. Now, when a reviewer resolves a `human_review` item, approve counts as correct and deny as incorrect — but only when the agent was verified by a workload token, the reviewer authenticated with `LELU_REVIEWER_KEYS`, and the review was raised by the confidence or risk gate rather than a policy rule that reviews the action every time. Persisted reliability replaces the in-memory value only once an agent has 10 verdicts (`MinDecisionsForScore`). Verdicts are stored in a new `agent_review_reputation` table; an existing `agent_reputation` table is left in place but no longer read, so `/v1/analytics/reputation` starts empty. Queued items carry `reputation_actor`, the agent ID a verdict counts toward. The in-memory reliability used without a database (and before 10 verdicts) is unchanged. Proposed by sronix.


### Fixes

* **The default issuer is right for an explicit listen host.** With `LISTEN_ADDR=127.0.0.1:18960` and no `LELU_ISSUER`, discovery metadata advertised `http://localhost127.0.0.1:18960`. It now uses the host given (`http://127.0.0.1:18960`), and `localhost` for `:8080`, `0.0.0.0` and `::`.
* **OpenTelemetry reports the engine's real version** as `service.version`, instead of a hard-coded `0.1.0`.
* **Engine releases publish a container image again.** Images were only built on plain `v*.*.*` tags, which engine releases stopped using after `v0.0.14`, so no `engine-v*` release had one. `engine-release.yml` now pushes `ghcr.io/lelu-ai/lelu-engine:<version>` (and `latest` for non-prerelease tags) for `linux/amd64` and `linux/arm64`. The Dockerfile no longer forces `GOARCH=amd64`, which put an amd64 binary in the arm64 image, and stamps the version so `/healthz` and `--version` report it.
* **Redeeming an approval works for account-bound keys.** The payload fingerprint taken at enqueue includes `tenant_id` after the engine replaces it with the verified account, but redeem fingerprinted the body as sent, so an agent that didn't send its own account ID as `tenant_id` never matched its own approval. Redeem now applies the same replacement. The redeem audit event also records the item's account rather than the body's `tenant_id`.


### Features

* **engine:** use human review verdicts as the reputation outcome signal ([c1bf0e2](https://github.com/Lelu-ai/lelu/commit/c1bf0e2cb35060ce9595609d07203e5614b8f4ff))


### Bug Fixes

* act on round-1 security audit findings ([5f680c7](https://github.com/Lelu-ai/lelu/commit/5f680c76c7407bd98f8b0abcc822c022a88529b1))
* **engine:** correct default issuer for an explicit listen host ([a83c442](https://github.com/Lelu-ai/lelu/commit/a83c442748f77b11e4a4ec3ac1d6f8f9e02859df))
* **engine:** key reputation on verified agent identity ([cd49051](https://github.com/Lelu-ai/lelu/commit/cd4905151ed2db995f5fcf830e1abbf980b026fd))
* **engine:** publish a container image for every engine release ([c91ca22](https://github.com/Lelu-ai/lelu/commit/c91ca2238a5be1a1f78d3613a87123842654e115))
* **engine:** scope the review queue to the caller's account ([e61be0e](https://github.com/Lelu-ai/lelu/commit/e61be0e0ff5e2067fcebdc06e5c042ab66697f86))
* make agent registry responses match the SDKs ([6431bec](https://github.com/Lelu-ai/lelu/commit/6431becd8b6c8036626a130a44ef258a6e60e00c))
* **mcpauth:** replace a registered code/state instead of appending a second ([ffcd848](https://github.com/Lelu-ai/lelu/commit/ffcd848df5926d82b9295e1dcff09ba640d68ede))
* **mcpauth:** URL-encode state when building the OAuth redirect ([#84](https://github.com/Lelu-ai/lelu/issues/84)) ([21d2db2](https://github.com/Lelu-ai/lelu/commit/21d2db243874a64bf7a035b1467cea46ead29e78))


### Miscellaneous

* remove dead files and committed engine binary ([ae2b4f4](https://github.com/Lelu-ai/lelu/commit/ae2b4f443c7b319a5a80d44c9a8bddc8483d291c))

## [0.2.1] (2026-10-15)

### Security Fixes

* **Omitting `confidence` no longer turns a policy deny into an approvable review.** With `CONFIDENCE_MISSING_MODE=review` (the lelu-mcp default), a request with no confidence signal was routed to `human_review` before the policy was consulted, so `delete_table` — denied by policy — became a pending review the caller could get approved and redeem. The policy is now evaluated first: if it denies the action even at full confidence, the request is denied. When the policy itself asks for review, the review now carries the policy's reason.
* **Human-review approvals and denials are written to the signed audit log**, as `review:approve` / `review:deny` by `reviewer:<name>` with the review id, the reviewed actor and action, and whether the reviewer was authenticated. Previously only the later redeem was logged, attributed to the agent.

### Features

* **The review queue persists to the local SQLite database when Redis is not configured** (`DATABASE_PATH`, on by default). Pending reviews, resolutions with their notes, and spent redemptions survive an engine restart, so a later `GET /v1/queue/{id}` works in the zero-config lelu-mcp setup. Single-instance only; set `REDIS_ADDR` to share across replicas. Resolved items are pruned after 30 days.
* **`lelu-engine --version`** prints the version and exits (it used to start a second engine with an empty policy), and `/healthz` now reports `version`. Release builds inject it via `-ldflags`.

### Fixes

* The in-memory-queue startup warning no longer says "when LELU_MODE=enforce" — it applies in every mode — and is not shown when the SQLite queue is in use.
* The missing-confidence reason no longer tells the user to set `CONFIDENCE_MISSING_MODE=review` when that is already the active mode.

## [0.2.0] (2026-09-03)

_Continues from the `engine-v0.1.0` tag (2026-07-04). The entries below (0.1.6 and earlier) predate the Lelu rename and the versioning restart that came with it — kept for history, but not a continuous sequence with this one._

_A `0.1.1` was drafted but never tagged; everything it covered is included here. If you were waiting on `engine-v0.1.1` for `review_id`, this is that release._

Minor bump rather than a patch because this carries breaking changes — see below. Pre-1.0, so breaking changes ride a minor bump.

### Breaking

* **`confidence_verified` is now `provider_signal_present` in the authorize response and audit events.** The old name claimed more than the check establishes: it was true whenever a well-formed `confidence_signal` was submitted for a provider that *can* expose log-probs, not when Lelu confirmed the numbers came from a real API response — which it never does. `token_logprobs: [0,0,0]` was reported as "verified". Renamed rather than repaired: actually verifying a provider signal means a trusted adapter per provider, which is separate work. Update any caller reading `confidence_verified`.
* **`/oauth/clients` and `/oauth/authorize` now require a credential.** They were exempted from auth entirely, so anyone with network access could register an OAuth client, get an authorization code with no resource-owner consent, and exchange it for an RS256 JWT signed by the engine's identity key with arbitrary scope. Lelu never accepted those tokens itself, but any MCP resource server trusting Lelu as an issuer via `/.well-known/jwks.json` would. `/oauth/token` remains unauthenticated — it's protected by the client's own PKCE verifier, secret, or refresh token.
* **`PUT /v1/policy` now enforces the admin credential in every auth mode.** The check only ran when a static `API_KEY` was configured, so in `PLATFORM_URL` mode it silently did nothing and any account-bound key could overwrite the global policy for every tenant.

### Security Fixes

* **Authentication resolved an identity and then discarded it.** In `PLATFORM_URL` mode the key verifier resolved a `userID` and the middleware threw it away, after which every handler read `tenant_id`/`actor` from the request body. With any valid `lelu_sk_` key that meant: reading decrypted vault tokens for any agent/user/provider triple, listing and suspending/revoking agents across tenants, rate limits keyed on a caller-chosen string, and audit records attributing to whatever was claimed. A `Principal` is now bound to the request context after authentication, and the vault, agent-registry, rate-limit and audit paths all derive identity from it.
* **An agent could approve its own `human_review` item.** `POST /v1/queue/{id}/approve` accepted the same API key the flagged agent already held, with `resolved_by` as free text. Resolving an item under the same actor name it was raised against is now refused. This closes the named case; a fully separate reviewer credential is still the right long-term answer.
* **Unused `internal/apikeys` and `internal/middleware` deleted.** Unimported but compiled and tested, and carrying real bugs: raw-secret Redis storage, `Sprintf`/substring metadata parsing that let a crafted name inject fields, a `BindIPToKey` path that resurrected revoked keys on IP change, and `X-Forwarded-For` trusted from any source.

* **Anthropic confidence signals could bypass verification.** `resolveConfidence` marked any `confidence_signal` as verified solely because the field was present, with no provider-capability check, and `ExtractScore` routed `provider: "anthropic"` through the same log-prob path as OpenAI — even though Anthropic exposes no token-level log-prob data on any model. A caller could attach a fabricated log-prob array tagged `"provider": "anthropic"` and have it accepted as a verified signal, bypassing `MissingSignalMode` entirely. Anthropic now always returns an explanatory error, the same pattern already used for Claude on Bedrock, so the signal is correctly treated as missing rather than trusted.
* **Confidence calibrator could return a fully inverted score outside its fitted range.** The isotonic calibrator only ever trains on the review-queue band — scores that auto-allow or auto-deny never reach it — and previously clamped out-of-range inputs to the *terminal fitted value* instead of returning them unchanged. In an ordinary early-deployment state (the first several human reviews all approved), this could calibrate a raw confidence of 0.0 to roughly 1.0 — a full confidence-gate bypass. The calibrator now refuses to fit on a single-class buffer and returns the raw score unchanged for inputs outside its fitted support.
* **`human_review` decisions didn't carry a review ID.** The queue item ID returned by `Enqueue` was discarded, so the response had no way to reference the pending review — `GET /v1/queue/{id}`, the long-poll `/wait` endpoint, and approve/deny could never be used to resolve it programmatically. The response now includes `review_id` whenever a decision requires human review.

### Features

* **Approvals are bound to a payload, and revalidated before execution.** Previously an approval bound to a review ID and nothing else — an agent could get one payload approved and execute a different one under the same ID, with the approval and the ID both still valid. Enqueue now fingerprints the effect-determining fields (action, resource, args, acting_for, scope), and a new `POST /v1/queue/{id}/redeem` re-checks that fingerprint against the payload the caller is about to run. Approvals also expire (15 minutes) so they can't be banked and spent against circumstances the reviewer never saw. Confidence is deliberately outside the fingerprint: a reviewer approves an effect, not the model's confidence in it. Requires Python SDK ≥ 0.4.4 to use from the client (`wait_and_redeem`).
* **Agent identity can now be cryptographically verified.** The identity registry (agent registration, RS256 workload tokens, JWKS) already existed but was never wired into authorization — `actor` was a free-text claim. `/v1/agent/authorize` now accepts an optional `X-Lelu-Agent-Token`; when present and valid it replaces the self-reported actor, and the response and audit event carry `actor_verified`. A token that's present but invalid fails closed rather than falling back to the claim.
* **Audit events can be signed and hash-chained into tamper-evident receipts.** Each event carries `prev_hash`, `signature` and `kid`; the chain makes deletion and reordering detectable, which signatures alone cannot catch. Verification is a standalone function over `(events, public key)` so it never depends on the process that produced the log. Off unless a signer is configured, in which case the same RSA key already published at `/.well-known/jwks.json` verifies receipts.

### Fixed

* **Risk band thresholds could collapse an outcome.** Config validation required only `gap > 0` between adjacent thresholds while `evaluate()` applies an epsilon tolerance at each boundary, so a sub-epsilon gap passed validation and then made the middle outcome unreachable at runtime. Validation now requires the gap to exceed `riskScoreEpsilon`. Thanks to @wdwd200 (#53).
* A scope downgrade (`read_only`) and a `compute` redirect were both represented as `allowed: true` on the wire, same as a clean allow. This was always correct at the engine/API level, but existing SDK wrappers that branched only on `allowed` would run the original action at full, unrestricted scope in both cases — requires SDK ≥ TS 0.0.35 / Python 0.4.3 to take effect.

We recommend upgrading promptly, especially if you run with `CONFIDENCE_ALLOW_UNVERIFIED=true`, accept `confidence_signal` from untrusted callers, or run in `PLATFORM_URL` mode.

Most of the security work in this release came from an external trust-boundary review by Nate Howard, and the payload-binding design from Ayla Croft.

## [0.1.6](https://github.com/lelu-ai/lelu/compare/engine-v0.1.5...engine-v0.1.6) (2026-03-30)


### Features

* Add anonymous rate limiting, dashboard, and API key management ([b8f24ad](https://github.com/lelu-ai/lelu/commit/b8f24ad55b5f72b3daee88bb18341635036b7fc3))
* add extensibility for OSS contributors and YC alignment ([daa7177](https://github.com/lelu-ai/lelu/commit/daa7177fe67a26ff26e0c16e0981af14a84c407e))
* Complete Phase 2 Behavioral Analytics SDK Updates ([0692d0d](https://github.com/lelu-ai/lelu/commit/0692d0dd221fc29c23abdb25f71019e8676f86aa))
* implement multi-tenancy and fix SDK compilation ([bdd1e14](https://github.com/lelu-ai/lelu/commit/bdd1e140f5cff660a0cb22a3472307453669822f))
* implement Phase 1 Enhanced Observability & Telemetry for AI Agents ([c3a80f7](https://github.com/lelu-ai/lelu/commit/c3a80f707052e1958021a89333fc54f416bb079a))
* implement Phase 2 behavioral analytics across all SDKs ([c07a71f](https://github.com/lelu-ai/lelu/commit/c07a71f3966b608c6e640f1082b596baec69cb84))
* implement Phase 3 Real-time Intelligence for AI agent observability ([903dc2c](https://github.com/lelu-ai/lelu/commit/903dc2ce525d6d8cb8ce1663486e68585c3f1030))
* implement production readiness features (API Key, Prometheus Metrics, Redis Queue) ([3cd2be0](https://github.com/lelu-ai/lelu/commit/3cd2be03d459c3c1abbfb5417c918e54b4f48096))
* improve docs UI and Docker publishing ([3ddc10f](https://github.com/lelu-ai/lelu/commit/3ddc10fd05949b308c410c19555a99f6d7ae6b08))
* Phase 1 — Go engine, Docker, CI/CD, TS + Python SDKs ([575a5d7](https://github.com/lelu-ai/lelu/commit/575a5d799a712b7dda8f5d2f42a5ec1c4e11489f))
* Phase 2 — Confidence Layer (queue, SecureTool, LangGraph, S3 sink) ([bb271e4](https://github.com/lelu-ai/lelu/commit/bb271e40ab3fc59dab18d5f4f755dc1045c5d8a0))
* Phase 4 scaffold — Helm chart, Rego compatibility, AutoGPT plugin, OIDC SSO, OSS release workflow ([14a9ebd](https://github.com/lelu-ai/lelu/commit/14a9ebd277f439c954b37de5d4cc6cec8c017c9e))
* rename to prizm-engine and overhaul UI landing page ([2b1c0ad](https://github.com/lelu-ai/lelu/commit/2b1c0ad6ed65c1c9be979c2122c297ba8d3db6b2))


### Bug Fixes

* add go.sum (generated via go mod tidy) ([451aa16](https://github.com/lelu-ai/lelu/commit/451aa164784f709563c678e0a2d9994162a0ea66))
* add GOPROXY + go.sum copy to Dockerfiles; use postgres:15 (locally cached) ([6e3c8ea](https://github.com/lelu-ai/lelu/commit/6e3c8eaf5e2cbe04725dd1383d2f10add0a5dec0))
* Add missing log import and remove duplicate function declarations in apikeys ([c1685b0](https://github.com/lelu-ai/lelu/commit/c1685b0a3b8187fe21c328740d229434944278e9))
* add missing opa dependency to engine go.mod ([119b05d](https://github.com/lelu-ai/lelu/commit/119b05d337684fbec92d9f41ab2eac66cddd7bb9))
* adjust confidence signal for read-only test to be more conservative ([7af8160](https://github.com/lelu-ai/lelu/commit/7af81605f80e9f11a8e70a27f37232e1c40d39cb))
* align map keys and reorder imports in server.go ([99c3af1](https://github.com/lelu-ai/lelu/commit/99c3af14f86a60bf079a45e6085d66b0ae5aaa59))
* align ModelUpdateInterval value with other fields in DefaultPredictiveConfig ([64c4b70](https://github.com/lelu-ai/lelu/commit/64c4b7081fa456393a4748eefbea5693dc3c469d))
* align PolicyOptimizationSuggestion struct fields for gofmt compliance ([57510b0](https://github.com/lelu-ai/lelu/commit/57510b0b845778b44e2c06c99382db0164968054))
* align PolicyStats struct fields for gofmt compliance ([de30409](https://github.com/lelu-ai/lelu/commit/de304099f9749f971f7a0bfe893a7e39b6632c83))
* align PolicyStats struct literal fields for gofmt compliance ([bfb0def](https://github.com/lelu-ai/lelu/commit/bfb0def4e5f0f80a57b9ff82e0fd77a243b7e68c))
* align struct field types in simulatorReplayRequest ([6ec68d0](https://github.com/lelu-ai/lelu/commit/6ec68d08b9ff46d9f5b8a55b23d06923767dcfe0))
* align struct field types in simulatorTraceItem ([716de60](https://github.com/lelu-ai/lelu/commit/716de60fc29b98305b1413ba3e71a0036fe94f54))
* align struct fields and imports formatting ([3bd05a5](https://github.com/lelu-ai/lelu/commit/3bd05a5161ea02ede7ba1c2981040ff49d56d863))
* align struct fields in ConfidencePrediction and HumanReviewPrediction ([8c6908d](https://github.com/lelu-ai/lelu/commit/8c6908d2d59498fb79ed9b0d345f0c148abefb3b))
* bump golang-jwt/jwt/v5 to v5.2.2 (CVE-2025-30204) ([a9f3c4c](https://github.com/lelu-ai/lelu/commit/a9f3c4c469630795e8c7b5755a2a8981ab7d9527))
* change GOPROXY to proxy.golang.org to fix build errors ([86040b3](https://github.com/lelu-ai/lelu/commit/86040b3fdef696048f245e765f6c87eb374ed2d7))
* correct confidence signal in TestAgentAuthorize_ReadOnlyIsExecutableMode ([ea628e8](https://github.com/lelu-ai/lelu/commit/ea628e801051839741729dd74230e324e56d3312))
* Dockerfile + server build fixes ([94b8bcd](https://github.com/lelu-ai/lelu/commit/94b8bcdd86dd74185f10f820f9d1cd73b585afac))
* final gofmt alignment corrections ([58a2e31](https://github.com/lelu-ai/lelu/commit/58a2e31090b6bc75c93e37ddc2c02827b10e67de))
* final gofmt/goimports formatting fixes ([747b562](https://github.com/lelu-ai/lelu/commit/747b5625c946f81ec0f9102f31ba8022dd336f79))
* Format code and check error return value for golangci-lint ([e03a627](https://github.com/lelu-ai/lelu/commit/e03a62727b74358bc798c85beb9f49847461ddad))
* format test files with goimports ([e486a14](https://github.com/lelu-ai/lelu/commit/e486a14b60a3cddee30392d08ba24840509946c5))
* gofmt alignment in tokens.go and main.go ([c460cc4](https://github.com/lelu-ai/lelu/commit/c460cc49e19c584452dd00ded432cbdb32654c84))
* Loosen IP binding for anonymous keys and add keepalive workflow ([1a38859](https://github.com/lelu-ai/lelu/commit/1a38859d759aac91d46f519d6565504e01b66ac2))
* Remove all trailing whitespace and align struct fields for gofmt ([46985a2](https://github.com/lelu-ai/lelu/commit/46985a2267f6cd188f734dec5881652d1d32ec71))
* Remove all trailing whitespace from Go files for gofmt compliance ([9b164c1](https://github.com/lelu-ai/lelu/commit/9b164c1ffbda8c179aa0c0241b93b26d30fe2531))
* Remove extra blank line in auth.go for gofmt compliance ([170c85c](https://github.com/lelu-ai/lelu/commit/170c85c3f46825f70fe69bb02828040c97457fc2))
* Remove extra blank line in ratelimit.go for gofmt compliance ([13ec76c](https://github.com/lelu-ai/lelu/commit/13ec76ca40ae35e313d92d40a6421dcef1a0c830))
* remove extra space before comment in DefaultPredictiveConfig ([2b0a995](https://github.com/lelu-ai/lelu/commit/2b0a995a649b297ec74278f93c67f8e30452f206))
* remove trailing whitespace and fix import order ([14d90a0](https://github.com/lelu-ai/lelu/commit/14d90a0361ede9aba96d33e39a3d22b9310cae7f))
* remove trailing whitespace in logging function ([ff08061](https://github.com/lelu-ai/lelu/commit/ff08061cf064af0f13a37ca689f56b6dfec22820))
* remove unused database/sql import from predictive_test.go ([76f2646](https://github.com/lelu-ai/lelu/commit/76f2646de9ee46b7e8107eb2284a3eec6325f686))
* remove unused sync import from alerting.go ([28e2efe](https://github.com/lelu-ai/lelu/commit/28e2efea771cb7feaa225b2285b0e7973e8b27d3))
* rename confidence and latency parameters to _ in UpdateBaseline ([aea43c1](https://github.com/lelu-ai/lelu/commit/aea43c1a27e0ad7ea3d77769cc6e19e37322ecbf))
* rename outcome parameter to _ in UpdateBaseline ([c835fb1](https://github.com/lelu-ai/lelu/commit/c835fb15b4e6e8cfe41a57a273e9ae77107630f3))
* resolve all golangci-lint errors ([b075153](https://github.com/lelu-ai/lelu/commit/b075153afed6481e8224287e7d48320630868cac))
* resolve behavioral analytics test failures ([6a72425](https://github.com/lelu-ai/lelu/commit/6a72425e21985cba3442407364e13cffc9d3bade))
* resolve DecisionMetrics compilation error in example_integration.go ([2ca6b20](https://github.com/lelu-ai/lelu/commit/2ca6b20b41e602e9fd16576e24aeddafa7974ce1))
* resolve final golangci-lint errors ([61ec21a](https://github.com/lelu-ai/lelu/commit/61ec21a8bcea70d7af89ce3346755300c925c3d3))
* Resolve Go compilation errors in Phase 2 observability components ([9604410](https://github.com/lelu-ai/lelu/commit/960441055ec6e5ba42402686c99b92fcf5e5f1b0))
* resolve golangci-lint errors ([d5ea924](https://github.com/lelu-ai/lelu/commit/d5ea924bf025e04ea4a288c983c7dbf2bfa45c6a))
* resolve golangci-lint errors (errcheck, revive, gofmt, gosimple) ([f245a60](https://github.com/lelu-ai/lelu/commit/f245a60b999409a9b4a4a9b2db09ce72d405cede))
* resolve golangci-lint formatting issues ([59d439c](https://github.com/lelu-ai/lelu/commit/59d439cd3619b2f64f7999690ecd22d942c40bbc))
* resolve golangci-lint issues in Go backend observability ([5fdac1e](https://github.com/lelu-ai/lelu/commit/5fdac1eaafbfb5df0b4a9afc38dde8c1d6fa9a9b))
* resolve remaining gofmt/goimports issues ([f11390b](https://github.com/lelu-ai/lelu/commit/f11390ba1dc385ace0105e9dc369d1b9f32c5c89))
* resolve remaining golangci-lint errors ([d45a6cb](https://github.com/lelu-ai/lelu/commit/d45a6cbd7cfaff6c02cb47f144a099b8c94a8b6d))
* resolve remaining golangci-lint issues ([ebdc48f](https://github.com/lelu-ai/lelu/commit/ebdc48f84a5da6654ad4c1e7ea03678da3b4faf7))
* resolve test compilation errors in predictive_test.go ([9014388](https://github.com/lelu-ai/lelu/commit/90143881552c4d2a4c97252226a3a21545d394fb))
* skip integration test to avoid Prometheus metrics conflicts ([a1e7ba6](https://github.com/lelu-ai/lelu/commit/a1e7ba60ad399a863ed10584b51878afc04014eb))
* skip predictive tests to avoid Prometheus metrics conflicts ([a4e2ccb](https://github.com/lelu-ai/lelu/commit/a4e2ccb30425d1994a52f7a5bd4be22ed84f16a1))
* update OPA import to use v1 package to resolve deprecation warning ([71b2825](https://github.com/lelu-ai/lelu/commit/71b2825012d2dbb587fa75c19d279d4dee35b843))
* update OPA import to v0 API and regenerate go.sum ([6baf5e5](https://github.com/lelu-ai/lelu/commit/6baf5e5a058c36e6e6b4d9f1b66474f40d19ccbe))
* Update server tests for Phase 2 server.New signature ([56ad009](https://github.com/lelu-ai/lelu/commit/56ad0091710d42008e435611621c0f9940b89bb9))
* use even lower confidence (0.10) for read-only test ([6a36efe](https://github.com/lelu-ai/lelu/commit/6a36efe920f0a72b0c74513556f63bb1609ba95a))
* use policy-based downgrade instead of risk-based for read-only test ([809dbdb](https://github.com/lelu-ai/lelu/commit/809dbdbd477bc01d25503f699b3e55be77e294e8))
* use space alignment for PolicyStats struct literal fields ([a3e7fa3](https://github.com/lelu-ai/lelu/commit/a3e7fa321ea03706a81110a29aaf562585361b75))
* use tabs for PolicyStats struct literal field alignment ([47f939f](https://github.com/lelu-ai/lelu/commit/47f939f8320951572584b10c404c9ded9517301e))


### Miscellaneous

* **branding:** finalize Prism naming across repo ([d33b53c](https://github.com/lelu-ai/lelu/commit/d33b53ca1a5f2d9da5d82b3113f4e927f3168d1f))
* release main ([9fb4e99](https://github.com/lelu-ai/lelu/commit/9fb4e992820e42a821988f2c7735d339cadfde48))
* Update SDK exports and engine dependencies ([9a03031](https://github.com/lelu-ai/lelu/commit/9a030315168a6d74fa4c1a0496cf45990987462a))
* upgrade Go to 1.23 and gRPC to v1.69.4 to fix CVE-2026-33186 ([7197c58](https://github.com/lelu-ai/lelu/commit/7197c5827a1bc3635444b3ee8012e5e1d0bb89e5))

## [0.1.1](https://github.com/lelu-ai/lelu/compare/engine-v0.1.0...engine-v0.1.1) (2026-03-08)


### Features

* add extensibility for OSS contributors and YC alignment ([daa7177](https://github.com/lelu-ai/lelu/commit/daa7177fe67a26ff26e0c16e0981af14a84c407e))
* implement multi-tenancy and fix SDK compilation ([bdd1e14](https://github.com/lelu-ai/lelu/commit/bdd1e140f5cff660a0cb22a3472307453669822f))
* implement production readiness features (API Key, Prometheus Metrics, Redis Queue) ([3cd2be0](https://github.com/lelu-ai/lelu/commit/3cd2be03d459c3c1abbfb5417c918e54b4f48096))
* Phase 1 — Go engine, Docker, CI/CD, TS + Python SDKs ([575a5d7](https://github.com/lelu-ai/lelu/commit/575a5d799a712b7dda8f5d2f42a5ec1c4e11489f))
* Phase 2 — Confidence Layer (queue, SecureTool, LangGraph, S3 sink) ([bb271e4](https://github.com/lelu-ai/lelu/commit/bb271e40ab3fc59dab18d5f4f755dc1045c5d8a0))
* Phase 4 scaffold — Helm chart, Rego compatibility, AutoGPT plugin, OIDC SSO, OSS release workflow ([14a9ebd](https://github.com/lelu-ai/lelu/commit/14a9ebd277f439c954b37de5d4cc6cec8c017c9e))
* rename to prizm-engine and overhaul UI landing page ([2b1c0ad](https://github.com/lelu-ai/lelu/commit/2b1c0ad6ed65c1c9be979c2122c297ba8d3db6b2))


### Bug Fixes

* add go.sum (generated via go mod tidy) ([451aa16](https://github.com/lelu-ai/lelu/commit/451aa164784f709563c678e0a2d9994162a0ea66))
* add GOPROXY + go.sum copy to Dockerfiles; use postgres:15 (locally cached) ([6e3c8ea](https://github.com/lelu-ai/lelu/commit/6e3c8eaf5e2cbe04725dd1383d2f10add0a5dec0))
* add missing opa dependency to engine go.mod ([119b05d](https://github.com/lelu-ai/lelu/commit/119b05d337684fbec92d9f41ab2eac66cddd7bb9))
* adjust confidence signal for read-only test to be more conservative ([7af8160](https://github.com/lelu-ai/lelu/commit/7af81605f80e9f11a8e70a27f37232e1c40d39cb))
* align map keys and reorder imports in server.go ([99c3af1](https://github.com/lelu-ai/lelu/commit/99c3af14f86a60bf079a45e6085d66b0ae5aaa59))
* align struct field types in simulatorReplayRequest ([6ec68d0](https://github.com/lelu-ai/lelu/commit/6ec68d08b9ff46d9f5b8a55b23d06923767dcfe0))
* align struct field types in simulatorTraceItem ([716de60](https://github.com/lelu-ai/lelu/commit/716de60fc29b98305b1413ba3e71a0036fe94f54))
* align struct fields and imports formatting ([3bd05a5](https://github.com/lelu-ai/lelu/commit/3bd05a5161ea02ede7ba1c2981040ff49d56d863))
* bump golang-jwt/jwt/v5 to v5.2.2 (CVE-2025-30204) ([a9f3c4c](https://github.com/lelu-ai/lelu/commit/a9f3c4c469630795e8c7b5755a2a8981ab7d9527))
* change GOPROXY to proxy.golang.org to fix build errors ([86040b3](https://github.com/lelu-ai/lelu/commit/86040b3fdef696048f245e765f6c87eb374ed2d7))
* correct confidence signal in TestAgentAuthorize_ReadOnlyIsExecutableMode ([ea628e8](https://github.com/lelu-ai/lelu/commit/ea628e801051839741729dd74230e324e56d3312))
* Dockerfile + server build fixes ([94b8bcd](https://github.com/lelu-ai/lelu/commit/94b8bcdd86dd74185f10f820f9d1cd73b585afac))
* final gofmt/goimports formatting fixes ([747b562](https://github.com/lelu-ai/lelu/commit/747b5625c946f81ec0f9102f31ba8022dd336f79))
* format test files with goimports ([e486a14](https://github.com/lelu-ai/lelu/commit/e486a14b60a3cddee30392d08ba24840509946c5))
* gofmt alignment in tokens.go and main.go ([c460cc4](https://github.com/lelu-ai/lelu/commit/c460cc49e19c584452dd00ded432cbdb32654c84))
* remove trailing whitespace and fix import order ([14d90a0](https://github.com/lelu-ai/lelu/commit/14d90a0361ede9aba96d33e39a3d22b9310cae7f))
* remove trailing whitespace in logging function ([ff08061](https://github.com/lelu-ai/lelu/commit/ff08061cf064af0f13a37ca689f56b6dfec22820))
* resolve golangci-lint errors ([d5ea924](https://github.com/lelu-ai/lelu/commit/d5ea924bf025e04ea4a288c983c7dbf2bfa45c6a))
* resolve golangci-lint errors (errcheck, revive, gofmt, gosimple) ([f245a60](https://github.com/lelu-ai/lelu/commit/f245a60b999409a9b4a4a9b2db09ce72d405cede))
* resolve remaining gofmt/goimports issues ([f11390b](https://github.com/lelu-ai/lelu/commit/f11390ba1dc385ace0105e9dc369d1b9f32c5c89))
* update OPA import to use v1 package to resolve deprecation warning ([71b2825](https://github.com/lelu-ai/lelu/commit/71b2825012d2dbb587fa75c19d279d4dee35b843))
* use even lower confidence (0.10) for read-only test ([6a36efe](https://github.com/lelu-ai/lelu/commit/6a36efe920f0a72b0c74513556f63bb1609ba95a))
* use policy-based downgrade instead of risk-based for read-only test ([809dbdb](https://github.com/lelu-ai/lelu/commit/809dbdbd477bc01d25503f699b3e55be77e294e8))


### Miscellaneous

* **branding:** finalize Prism naming across repo ([d33b53c](https://github.com/lelu-ai/lelu/commit/d33b53ca1a5f2d9da5d82b3113f4e927f3168d1f))
