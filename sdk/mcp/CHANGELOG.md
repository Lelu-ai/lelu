# Changelog

## [0.1.27](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.26...lelu-mcp-v0.1.27) (2027-01-02)


### Bug Fixes

* **mcp:** check redirect targets, survive bad session ids, and never forward an inventory report ([5370d68](https://github.com/Lelu-ai/lelu/commit/5370d6827eee3691922351783ee3802843337c29))
* **mcp:** run engine 0.4.21 ([#586](https://github.com/Lelu-ai/lelu/issues/586)) ([7a26580](https://github.com/Lelu-ai/lelu/commit/7a26580e38c7855af5a7cf7db7c56fd2f13ea158))

## [0.1.26](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.25...lelu-mcp-v0.1.26) (2027-01-01)


### Features

* **mcp:** follow tool output into later calls with canaries and value labels ([#219](https://github.com/Lelu-ai/lelu/issues/219)) ([#584](https://github.com/Lelu-ai/lelu/issues/584)) ([5054ceb](https://github.com/Lelu-ai/lelu/commit/5054cebabecb110d4e6a5ea38d88175348ce4895))


### Bug Fixes

* log an unregistered agent once a day, and say why a lookalike server has no tools ([#585](https://github.com/Lelu-ai/lelu/issues/585)) ([605bd89](https://github.com/Lelu-ai/lelu/commit/605bd89ee3db4a40f59e814a01e1abf9142b5c20))

## [0.1.25](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.24...lelu-mcp-v0.1.25) (2026-12-31)


### Bug Fixes

* **mcp:** let release lookups run on engine 0.4.2 too ([#579](https://github.com/Lelu-ai/lelu/issues/579)) ([6c20bce](https://github.com/Lelu-ai/lelu/commit/6c20bceaa332b3f1dd121b4c1e9c7cb531487f26))

## [0.1.24](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.23...lelu-mcp-v0.1.24) (2026-12-31)


### Features

* generate the default policies from one source, and close the review gaps in the SDKs ([#572](https://github.com/Lelu-ai/lelu/issues/572)) ([e8decb3](https://github.com/Lelu-ai/lelu/commit/e8decb3408b48e1b71bb47691f067bfb76a986a7))
* **mcp:** report a machine's MCP servers and Skills to the engine, and add a Playwright recipe ([#576](https://github.com/Lelu-ai/lelu/issues/576)) ([e22bd12](https://github.com/Lelu-ai/lelu/commit/e22bd128b2db651487046ee5dfd7a445b90876a0)), closes [#475](https://github.com/Lelu-ai/lelu/issues/475)


### Bug Fixes

* **mcp:** hold create_* tools for review in the coding-agent policy ([#575](https://github.com/Lelu-ai/lelu/issues/575)) ([b5502a9](https://github.com/Lelu-ai/lelu/commit/b5502a93e3a77a63404867752b98aae2f2530226))

## [0.1.23](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.22...lelu-mcp-v0.1.23) (2026-12-31)


### Features

* **mcp:** add lelu-mcp audit, a read-only report on local agent configs ([#480](https://github.com/Lelu-ai/lelu/issues/480)) ([#552](https://github.com/Lelu-ai/lelu/issues/552)) ([f041277](https://github.com/Lelu-ai/lelu/commit/f041277239681b383a177a63280f1a49767f82f5))
* tell agents what to do after a deny, and flag risky tool combinations ([#566](https://github.com/Lelu-ai/lelu/issues/566)) ([8049468](https://github.com/Lelu-ai/lelu/commit/8049468fe78e00419786b50479b6ef834a171d3e))


### Bug Fixes

* let slow incident webhooks answer, and repair old Windows policies ([#567](https://github.com/Lelu-ai/lelu/issues/567)) ([613110a](https://github.com/Lelu-ai/lelu/commit/613110a3a404d9d9110a6a829f01653761a46e36))

## [0.1.22](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.21...lelu-mcp-v0.1.22) (2026-12-29)


### Bug Fixes

* **mcp:** run engine 0.4.17 ([093c669](https://github.com/Lelu-ai/lelu/commit/093c669938cc5dbf9304f3acbfdb2b110c7a7639))

## [0.1.21](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.20...lelu-mcp-v0.1.21) (2026-12-29)


### Features

* **mcp:** hide secrets and personal data in tool output ([#541](https://github.com/Lelu-ai/lelu/issues/541)) ([9dc193e](https://github.com/Lelu-ai/lelu/commit/9dc193eb2539b7f1bcbdf5fda6564ff0c8cfb30d))

## [0.1.20](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.19...lelu-mcp-v0.1.20) (2026-12-29)


### Bug Fixes

* **mcp:** show a held call's arguments in lelu-mcp approve ([34a126c](https://github.com/Lelu-ai/lelu/commit/34a126c3e479dd2c0dcd7efde48805fa3008fae1))
* **mcp:** show a held call's arguments in lelu-mcp approve, and correct SDK examples ([c24d486](https://github.com/Lelu-ai/lelu/commit/c24d486cd76832ff12646a3f49e424f5900b5d7c))

## [0.1.19](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.18...lelu-mcp-v0.1.19) (2026-12-27)


### Documentation

* **mcp:** shorten the npm README and add search keywords ([#537](https://github.com/Lelu-ai/lelu/issues/537)) ([7dd6b46](https://github.com/Lelu-ai/lelu/commit/7dd6b4653021c52580b66a7374dcaf779781268d))

## [0.1.18](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.17...lelu-mcp-v0.1.18) (2026-12-26)


### Bug Fixes

* **mcp:** run engine 0.4.16 ([#523](https://github.com/Lelu-ai/lelu/issues/523)) ([cea61ee](https://github.com/Lelu-ai/lelu/commit/cea61eeafb9000065c4f7feb6b890859bebad344))

## [0.1.17](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.16...lelu-mcp-v0.1.17) (2026-12-26)


### Bug Fixes

* follow cd in the hook, unblock ordinary tools, and make approvals and engine versions reliable ([7e32ec9](https://github.com/Lelu-ai/lelu/commit/7e32ec9084f2a0845cbd03a9ec7eea82f87b2bd4))
* **mcp:** approve held calls when several engines are running ([dd53452](https://github.com/Lelu-ai/lelu/commit/dd5345255c57416fa2a92bc7b2e8b4cf5a5bd699))
* **mcp:** run the engine release lelu-mcp was tested with ([26b51a8](https://github.com/Lelu-ai/lelu/commit/26b51a80c52209f52740ad33d4a78dafd42ec463))

## [0.1.16](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.15...lelu-mcp-v0.1.16) (2026-12-25)


### Bug Fixes

* **mcp:** update an outdated Claude Code plugin when setup runs again ([7b968d3](https://github.com/Lelu-ai/lelu/commit/7b968d34455077636f4748b0074baac80b294fcd))

## [0.1.15](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.14...lelu-mcp-v0.1.15) (2026-12-25)


### Features

* **mcp:** install plugin 0.5.0's rules for Codex in lelu-mcp setup ([b5afeed](https://github.com/Lelu-ai/lelu/commit/b5afeedbc474bf4e3b394be58de910f5b5343508))


### Bug Fixes

* close the remaining QA findings in the policies, lelu-mcp and the hosted API ([#517](https://github.com/Lelu-ai/lelu/issues/517)) ([91749ab](https://github.com/Lelu-ai/lelu/commit/91749abac90aaf1d703d9d540e17e1034d940106))
* **policy:** check SQL and shell arguments as they run, and screen proxy errors ([#515](https://github.com/Lelu-ai/lelu/issues/515)) ([8c1ea11](https://github.com/Lelu-ai/lelu/commit/8c1ea1155a5614ccb160e6c309dc7d7a052fa6a5))


### Miscellaneous

* merge main into the plugin 0.5.0 release ([bb7f17f](https://github.com/Lelu-ai/lelu/commit/bb7f17fd36e4271143f648682338c24fb908232b))

## [0.1.14](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.13...lelu-mcp-v0.1.14) (2026-12-25)


### Bug Fixes

* **mcp:** report engine errors in the proxy ([#513](https://github.com/Lelu-ai/lelu/issues/513)) ([bbca248](https://github.com/Lelu-ai/lelu/commit/bbca248c07f96ae37472498ed15d85cda33cc2e9))

## [0.1.13](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.12...lelu-mcp-v0.1.13) (2026-12-24)


### Bug Fixes

* **mcp:** require https for a remote engine, and only the boolean true allows ([92e79f6](https://github.com/Lelu-ai/lelu/commit/92e79f6fe86e748eb3374d168b19c3542e146129))


### Documentation

* describe the hosted cloud's updated engine and policy ([2d8f7a0](https://github.com/Lelu-ai/lelu/commit/2d8f7a01e267b929581d002e02e5ee73dfe9e150))

## [0.1.12](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.11...lelu-mcp-v0.1.12) (2026-12-24)


### Bug Fixes

* **mcp:** say what works against the hosted cloud, and refuse what can't ([8475fdb](https://github.com/Lelu-ai/lelu/commit/8475fdb6565f3c1face610e3146fcc8425b507c0))

## [0.1.11](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.10...lelu-mcp-v0.1.11) (2026-12-23)


### Bug Fixes

* **mcp:** tie gateway HTTP sessions to the token, not its name ([bc6c27a](https://github.com/Lelu-ai/lelu/commit/bc6c27a5e4f5dab729f2e72c6b71d244c25adfc9))

## [0.1.10](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.9...lelu-mcp-v0.1.10) (2026-12-22)


### Features

* hosted review queue, MCP gateway, verified agent and user identity, task-aligned auto-approve ([#464](https://github.com/Lelu-ai/lelu/issues/464)) ([e03cc40](https://github.com/Lelu-ai/lelu/commit/e03cc408745e7796cefa1af95eb4357153d08106))
* **mcp:** add a stdio image with a bundled engine for the Docker MCP Catalog ([#473](https://github.com/Lelu-ai/lelu/issues/473)) ([301efa5](https://github.com/Lelu-ai/lelu/commit/301efa513cc45ba9d29c34551d30fd5e22e12c19))
* **mcp:** add lelu-mcp setup for the Claude Code and Codex hooks ([#482](https://github.com/Lelu-ai/lelu/issues/482)) ([b8613f0](https://github.com/Lelu-ai/lelu/commit/b8613f084a5d950563a79451ec0398cae100be9f))
* **mcp:** approve a held call in the chat with --approve-in-chat ([#461](https://github.com/Lelu-ai/lelu/issues/461)) ([c5451b9](https://github.com/Lelu-ai/lelu/commit/c5451b93cd067728366603b4267f3d8c18c985a1))
* **mcp:** list lelu-mcp in Cursor Directory ([165459f](https://github.com/Lelu-ai/lelu/commit/165459f9af997f0062e2007afe41674cdee77bda))
* signed hosted audit log, Teams approvals, Cedar policies, consistency confidence and injection scoring ([#462](https://github.com/Lelu-ai/lelu/issues/462)) ([52a7e27](https://github.com/Lelu-ai/lelu/commit/52a7e27faec488616328f3201927dc78b3fd4d37))


### Bug Fixes

* **mcp:** derive allowed from status in formatAgentDecision ([#372](https://github.com/Lelu-ai/lelu/issues/372)) ([58eca80](https://github.com/Lelu-ai/lelu/commit/58eca80e18f0ae492a6d3c2468fe0be4d6f16436))
* **mcp:** show the held call and its arguments in the first lines of the chat prompt ([#463](https://github.com/Lelu-ai/lelu/issues/463)) ([8249683](https://github.com/Lelu-ai/lelu/commit/82496836bf3bef02bead18948cf2f8121709f80a))
* ten open issues: reviewer queue, notifications, SDK waits and health, compose settings, VS Code setup and release checks ([#458](https://github.com/Lelu-ai/lelu/issues/458)) ([31c6ed6](https://github.com/Lelu-ai/lelu/commit/31c6ed6da87650851fbd0b894c343495b68f68e4))


### Documentation

* add TensorBlock MCP Index badge ([#474](https://github.com/Lelu-ai/lelu/issues/474)) ([41163a2](https://github.com/Lelu-ai/lelu/commit/41163a2450d84532d6b5d223723c1b975643d3a7))

## [0.1.9](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.8...lelu-mcp-v0.1.9) (2026-12-17)


### Bug Fixes

* **mcp:** authorize resources/read before forwarding it ([a643610](https://github.com/Lelu-ai/lelu/commit/a643610e748714d52716b0c9650f1b0c93cf97af))
* **mcp:** escape default-deny reason so Windows paths load ([#455](https://github.com/Lelu-ai/lelu/issues/455)) ([1299dac](https://github.com/Lelu-ai/lelu/commit/1299dac43348b1d5f069aa114b20f494961c0f03)), closes [#454](https://github.com/Lelu-ai/lelu/issues/454)


### Documentation

* align docs and examples with current engine/SDK behavior ([#419](https://github.com/Lelu-ai/lelu/issues/419)) ([#420](https://github.com/Lelu-ai/lelu/issues/420)) ([f7c9295](https://github.com/Lelu-ai/lelu/commit/f7c92959691fd58b67644d161ca5a83c17ef0dc2))
* **mcp:** describe the registry listing by what people search for ([#457](https://github.com/Lelu-ai/lelu/issues/457)) ([e257a72](https://github.com/Lelu-ai/lelu/commit/e257a7259ef9041668f9793b8b6523b3911b5bb0))

## [0.1.8](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.7...lelu-mcp-v0.1.8) (2026-12-17)


### Documentation

* **mcp:** add install buttons and a filesystem approval recipe ([#448](https://github.com/Lelu-ai/lelu/issues/448)) ([6643276](https://github.com/Lelu-ai/lelu/commit/66432760c57f67ecd2302f6ce887d62e214a3d34))

## [0.1.7](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.6...lelu-mcp-v0.1.7) (2026-12-16)


### Bug Fixes

* **mcp:** answer the client while the engine downloads, and recover when it dies ([#424](https://github.com/Lelu-ai/lelu/issues/424)) ([bfb2552](https://github.com/Lelu-ai/lelu/commit/bfb25527c10dd7438a8a7011e73a91c9c2307242))
* resource values, starter policy gaps and hosted feature claims from the test report ([#432](https://github.com/Lelu-ai/lelu/issues/432)) ([f5b3322](https://github.com/Lelu-ai/lelu/commit/f5b3322b9714b00d016b73b7a05471d5eee7e76b))


### Miscellaneous

* **deps-dev:** keep TypeScript 5.9 for lelu-mcp and lelu-openclaw ([#390](https://github.com/Lelu-ai/lelu/issues/390)) ([2360e18](https://github.com/Lelu-ai/lelu/commit/2360e18a829646e99930bebbfea0b9acb458d69e))

## [0.1.6](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.5...lelu-mcp-v0.1.6) (2026-12-13)


### Miscellaneous

* **deps-dev:** bump typescript from 5.9.3 to 7.0.2 in /sdk/mcp ([#366](https://github.com/Lelu-ai/lelu/issues/366)) ([b425df7](https://github.com/Lelu-ai/lelu/commit/b425df7708acc907f5d3d3d1955b5f8075a6a8c9))
* **deps:** bump the npm-minor-and-patch group across 2 directories with 14 updates ([#369](https://github.com/Lelu-ai/lelu/issues/369)) ([b2af541](https://github.com/Lelu-ai/lelu/commit/b2af541e55de75bc343bb1a5bf013e3617573c27))

## [0.1.5](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.4...lelu-mcp-v0.1.5) (2026-12-11)


### Features

* **mcp:** add --audit-file to write the local engine's audit log to a file ([#334](https://github.com/Lelu-ai/lelu/issues/334)) ([7fe9e02](https://github.com/Lelu-ai/lelu/commit/7fe9e02990b2354c1e7ef655be4885ac6b58e673))

## [0.1.4](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.3...lelu-mcp-v0.1.4) (2026-12-11)


### Features

* **mcp:** inject vault credentials at execution time in proxy ([#229](https://github.com/Lelu-ai/lelu/issues/229)) ([#282](https://github.com/Lelu-ai/lelu/issues/282)) ([9c7e7d5](https://github.com/Lelu-ai/lelu/commit/9c7e7d539187dd593c3e5d5669f9b3b90fbc739d))


### Miscellaneous

* **deps-dev:** bump @types/node from 20.19.43 to 26.6.11 in /sdk/mcp ([#328](https://github.com/Lelu-ai/lelu/issues/328)) ([d8dfbd6](https://github.com/Lelu-ai/lelu/commit/d8dfbd6716aadc4254d1bab2d8ad1b848f0b2130))
* **deps:** bump node from 20-alpine to 26-alpine in /sdk/mcp ([#296](https://github.com/Lelu-ai/lelu/issues/296)) ([1da41b1](https://github.com/Lelu-ai/lelu/commit/1da41b10e337912c0737f60adc51a32ffb186b4c))

## [0.1.3](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.2...lelu-mcp-v0.1.3) (2026-12-09)


### Features

* **mcp:** filter always-denied tools from tools/list ([#263](https://github.com/Lelu-ai/lelu/issues/263)) ([#271](https://github.com/Lelu-ai/lelu/issues/271)) ([63d5173](https://github.com/Lelu-ai/lelu/commit/63d5173f89d17fa68b46dc990fd2b027418cba43))
* **mcp:** let the reviewer secret stay off the agent's machine ([#220](https://github.com/Lelu-ai/lelu/issues/220)) ([#285](https://github.com/Lelu-ai/lelu/issues/285)) ([6c45aaa](https://github.com/Lelu-ai/lelu/commit/6c45aaa2e0417ba30294b26027fb0993ec8ffd4b))
* **policy:** add except lists to rule patterns ([#224](https://github.com/Lelu-ai/lelu/issues/224)) ([#286](https://github.com/Lelu-ai/lelu/issues/286)) ([d9cdff1](https://github.com/Lelu-ai/lelu/commit/d9cdff1ac4ceb677cd81c27bc462dc2f9122bb3e))


### Bug Fixes

* bind the actor to the credential, and stop first-run review noise ([#128](https://github.com/Lelu-ai/lelu/issues/128), [#273](https://github.com/Lelu-ai/lelu/issues/273)) ([#274](https://github.com/Lelu-ai/lelu/issues/274)) ([8669b41](https://github.com/Lelu-ai/lelu/commit/8669b410d93d03f203cd5339dca762e7ab7deba2))
* **engine:** give anonymous /healthz callers liveness only ([#82](https://github.com/Lelu-ai/lelu/issues/82)) ([#284](https://github.com/Lelu-ai/lelu/issues/284)) ([f0a5852](https://github.com/Lelu-ai/lelu/commit/f0a5852c7a5123002615b39e69a0f47612a0d308))

## [0.1.2](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.1...lelu-mcp-v0.1.2) (2026-12-07)


### Features

* **mcp:** provision separate admin/reviewer/agent keys and scope MCP to agent credential ([1cf3811](https://github.com/Lelu-ai/lelu/commit/1cf3811d02a842a502ec868923335400f74f2e74))


### Bug Fixes

* **mcp:** use the local engine's key and explain non-JSON engine responses ([f312f53](https://github.com/Lelu-ai/lelu/commit/f312f53e1be0236a38ad61db0db2beebd175bbf8))
* **mcp:** wait for the engine's last audit events before exiting ([8c506e7](https://github.com/Lelu-ai/lelu/commit/8c506e77a8ab2cbeeefdd8b319448c52dbed302d))
* **security:** implement role-separated credentials and authorization ([#127](https://github.com/Lelu-ai/lelu/issues/127)) ([0501531](https://github.com/Lelu-ai/lelu/commit/050153149dcc4e872377d0a4274f6d11339b72b9))

## [0.1.1](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.1.0...lelu-mcp-v0.1.1) (2026-12-05)


### Features

* **mcp:** add `lelu-mcp proxy`, an enforcing proxy in front of any MCP server ([2e06993](https://github.com/Lelu-ai/lelu/commit/2e06993c3aa76c6acfcf41eb192a425c98a96073))
* **mcp:** gzipped engine downloads, proxy support, Node 20 minimum ([bd9f1f4](https://github.com/Lelu-ai/lelu/commit/bd9f1f47bfcb2dfe2f6ad1dac548a62ec3e47cd2))
* **mcp:** proxy remote MCP servers over HTTP (--url) ([5f9a992](https://github.com/Lelu-ai/lelu/commit/5f9a9925b0adfd9ea22a55a44103862932cf52f8))
* **mcp:** report output-scan taint to the engine ([bcdb8dd](https://github.com/Lelu-ai/lelu/commit/bcdb8dd66c9aff2880d8ac35249f1515008f5833)), closes [#216](https://github.com/Lelu-ai/lelu/issues/216)
* **mcp:** retry failed taint reports to the engine ([0b396cf](https://github.com/Lelu-ai/lelu/commit/0b396cf46c3379f1e971146c12d8da24cca11969)), closes [#216](https://github.com/Lelu-ai/lelu/issues/216)


### Bug Fixes

* **deps:** update cross-spawn to 7.1.2 (CVE-2026-137199) ([cfbbf60](https://github.com/Lelu-ai/lelu/commit/cfbbf6041f39b353c306c3007dccdf34201c9397))
* **engine:** show reviewers the arguments an approval is bound to ([022955b](https://github.com/Lelu-ai/lelu/commit/022955ba4357ed90787caff7bf32fae43b4e7fcc))
* **infra:** correct GCP, AWS and Helm deploy configs and docs ([38fd97e](https://github.com/Lelu-ai/lelu/commit/38fd97e9ae453674b5d126019020bdb5b6c6e7b6))
* **mcp:** explain GitHub rate limits and accept GITHUB_TOKEN ([ecaf368](https://github.com/Lelu-ai/lelu/commit/ecaf3682d06efbb132a573eb9784595fdc6ae5c9))
* **mcp:** generate a reviewer key in `lelu-mcp start` and document it ([b1a6267](https://github.com/Lelu-ai/lelu/commit/b1a6267e5d9838659864aa64c76c0e818c7a35a6))
* **mcp:** relay each local engine line whole in lelu-mcp start ([7b41323](https://github.com/Lelu-ai/lelu/commit/7b4132315969c0e8e7d2519e5d1d506b4122f6a9)), closes [#196](https://github.com/Lelu-ai/lelu/issues/196)
* **mcp:** screen tool lists, tool outputs and server instructions in the proxy ([a2be437](https://github.com/Lelu-ai/lelu/commit/a2be4375b264246483fd099cc0c8776bca56e24d))

## [0.1.0](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.0.38...lelu-mcp-v0.1.0) (2026-12-01)


### ⚠ BREAKING CHANGES

* **engine:** allowed is false for compute redirects and for read_only downgrades of non-read actions. Set LELU_LEGACY_COMPUTE=true on the engine for the old compute behaviour.

### Bug Fixes

* **engine:** return allowed:false for read-only writes and compute redirects ([6ca2aa1](https://github.com/Lelu-ai/lelu/commit/6ca2aa149bec958d7efc037c552a245ffdc43409)), closes [#114](https://github.com/Lelu-ai/lelu/issues/114) [#115](https://github.com/Lelu-ai/lelu/issues/115)

## [0.0.38](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.0.37...lelu-mcp-v0.0.38) (2026-11-28)


### Miscellaneous

* **npm:** repository URLs that match npm provenance ([0fd12e1](https://github.com/Lelu-ai/lelu/commit/0fd12e17127a36b1bfa537439d9089430d7d4d67))

## [0.0.37](https://github.com/Lelu-ai/lelu/compare/lelu-mcp-v0.0.36...lelu-mcp-v0.0.37) (2026-11-28)


### Bug Fixes

* install.sh finds the engine release and verifies it; changelog cleanup ([b6bf7c6](https://github.com/Lelu-ai/lelu/commit/b6bf7c6a63eb8ddea8babc13d70223f64747ccf2))
* **mcp:** accept token_id in lelu_revoke_token ([1fadd05](https://github.com/Lelu-ai/lelu/commit/1fadd0569974c5a2e075ac8800b24ecd14352e79))
* **mcp:** exit instead of falling back to localhost:8082 ([43c1e60](https://github.com/Lelu-ai/lelu/commit/43c1e609dd8178117ae245338ec3fa91717add62))
* **mcp:** give the local engine its own signing and vault keys ([e690a6c](https://github.com/Lelu-ai/lelu/commit/e690a6ce0c01018e4cb2a577ac6f29d4ce772bdb))
* **mcp:** make add --cursor / --open-code print a working stdio config ([41f9a75](https://github.com/Lelu-ai/lelu/commit/41f9a759c9c67ec7e5a7e2445a42c4d3fdfb337e))
* **mcp:** shut down when the stdio client closes stdin ([febc4c7](https://github.com/Lelu-ai/lelu/commit/febc4c77194c9f790bc717578f2f80cdbc9efdd0))
* **mcp:** upgrade the cached engine and report which version runs ([34e79cc](https://github.com/Lelu-ai/lelu/commit/34e79cca7eeba1125a96a3ad59bb1b1df43c4809))
* **mcp:** upgrade the cached engine, own signing key, clean shutdown, working add config ([2da8cd4](https://github.com/Lelu-ai/lelu/commit/2da8cd434282efc8da453dccd8a828ef780b4740))


### Documentation

* **changelog:** add changelogs for lelu-mcp and the Claude Code plugin ([7cb92c8](https://github.com/Lelu-ai/lelu/commit/7cb92c805343a77af96cc59d7e357570b67d15e7))


### Miscellaneous

* release main ([eb34e88](https://github.com/Lelu-ai/lelu/commit/eb34e88db06535f4d6ba4ded83e87913fe928e58))

## [0.0.36](https://github.com/Lelu-ai/lelu/releases/tag/lelu-mcp-v0.0.36) (2026-11-22)


### Bug Fixes

* **Install works again and keeps working.** `npx lelu-mcp start` downloads the newest engine release that actually has a binary for your platform and a `SHA256SUMS.txt`, instead of failing on a release whose files are missing (engine-v0.3.0 was published empty). ([cf3faf7](https://github.com/Lelu-ai/lelu/commit/cf3faf7fb5d4fd92dcfb7181f36a3bb60b6e1134))
* **Resumable, patient download.** A dropped or stalled connection resumes where it stopped (HTTP Range), with progress shown in 10% steps and retries that ride out about 1.5 minutes of outage. The binary is still checksum-verified before it is written. ([cf3faf7](https://github.com/Lelu-ai/lelu/commit/cf3faf7fb5d4fd92dcfb7181f36a3bb60b6e1134), [af1e26b](https://github.com/Lelu-ai/lelu/commit/af1e26b59a6c0700a9007135c73a399fb441aae2))
* **No more silent failure.** If no engine can be started and none is running on `localhost:8082`, lelu-mcp exits with the reason instead of serving tools with nothing behind them. ([cf3faf7](https://github.com/Lelu-ai/lelu/commit/cf3faf7fb5d4fd92dcfb7181f36a3bb60b6e1134))
* **`lelu_get_review` takes `review_id`**, the same name `lelu_agent_authorize` returns and its own description uses. It previously required `reviewId`, so passing the value straight back failed. ([af1e26b](https://github.com/Lelu-ai/lelu/commit/af1e26b59a6c0700a9007135c73a399fb441aae2))
* **Dependencies:** zod 4.6.7 and @modelcontextprotocol/sdk 1.32.2. `npm audit --omit=dev` is clean. ([af1e26b](https://github.com/Lelu-ai/lelu/commit/af1e26b59a6c0700a9007135c73a399fb441aae2))

From this release on, lelu-mcp is released and published automatically with release-please.
