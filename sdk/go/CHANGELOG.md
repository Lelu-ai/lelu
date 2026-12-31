# Changelog

## [0.2.5](https://github.com/Lelu-ai/lelu/compare/go-sdk-v0.2.4...go-sdk-v0.2.5) (2026-12-31)


### Features

* generate the default policies from one source, and close the review gaps in the SDKs ([#572](https://github.com/Lelu-ai/lelu/issues/572)) ([e8decb3](https://github.com/Lelu-ai/lelu/commit/e8decb3408b48e1b71bb47691f067bfb76a986a7))

## [0.2.4](https://github.com/Lelu-ai/lelu/compare/go-sdk-v0.2.3...go-sdk-v0.2.4) (2026-12-22)


### Features

* hosted review queue, MCP gateway, verified agent and user identity, task-aligned auto-approve ([#464](https://github.com/Lelu-ai/lelu/issues/464)) ([e03cc40](https://github.com/Lelu-ai/lelu/commit/e03cc408745e7796cefa1af95eb4357153d08106))
* signed hosted audit log, Teams approvals, Cedar policies, consistency confidence and injection scoring ([#462](https://github.com/Lelu-ai/lelu/issues/462)) ([52a7e27](https://github.com/Lelu-ai/lelu/commit/52a7e27faec488616328f3201927dc78b3fd4d37))


### Bug Fixes

* ten open issues: reviewer queue, notifications, SDK waits and health, compose settings, VS Code setup and release checks ([#458](https://github.com/Lelu-ai/lelu/issues/458)) ([31c6ed6](https://github.com/Lelu-ai/lelu/commit/31c6ed6da87650851fbd0b894c343495b68f68e4))

## [0.2.3](https://github.com/Lelu-ai/lelu/compare/go-sdk-v0.2.2...go-sdk-v0.2.3) (2026-12-17)


### Documentation

* align docs and examples with current engine/SDK behavior ([#419](https://github.com/Lelu-ai/lelu/issues/419)) ([#420](https://github.com/Lelu-ai/lelu/issues/420)) ([f7c9295](https://github.com/Lelu-ai/lelu/commit/f7c92959691fd58b67644d161ca5a83c17ef0dc2))

## [0.2.2](https://github.com/Lelu-ai/lelu/compare/go-sdk-v0.2.1...go-sdk-v0.2.2) (2026-12-13)


### Bug Fixes

* **security:** resolve five CodeQL code scanning alerts ([#339](https://github.com/Lelu-ai/lelu/issues/339)) ([67e038e](https://github.com/Lelu-ai/lelu/commit/67e038e0f5286dd3fae7ac632b476808169df677))

## [0.2.1](https://github.com/Lelu-ai/lelu/compare/go-sdk-v0.2.0...go-sdk-v0.2.1) (2026-12-11)


### Miscellaneous

* **deps:** bump the go group across 1 directory with 3 updates ([#293](https://github.com/Lelu-ai/lelu/issues/293)) ([d0e0d62](https://github.com/Lelu-ai/lelu/commit/d0e0d621096435df37a8ec5ca29a601e9490e47a))

## [0.2.0](https://github.com/Lelu-ai/lelu/compare/go-sdk-v0.1.10...go-sdk-v0.2.0) (2026-12-09)


### ⚠ BREAKING CHANGES

* **sdk:** Python and Go clients no longer default to the cloud when only an API key is given. Pass base_url / BaseURL (or set LELU_BASE_URL) explicitly.

### Bug Fixes

* **sdk:** an API key alone no longer selects the cloud; add a compatibility page ([#136](https://github.com/Lelu-ai/lelu/issues/136)) ([241ae90](https://github.com/Lelu-ai/lelu/commit/241ae906ac641b8bed6798574abacf9015e08541))
* ten open issues: OAuth redirect audit, Go SDK engine route and discovery, plugin path rules, fuzz tests, CI hardening, and docs ([#289](https://github.com/Lelu-ai/lelu/issues/289)) ([7a3cb9f](https://github.com/Lelu-ai/lelu/commit/7a3cb9ff31919c3d02ca6733d24e64622e79d5d2))

## [0.1.10](https://github.com/Lelu-ai/lelu/compare/go-sdk-v0.1.9...go-sdk-v0.1.10) (2026-11-28)


### Miscellaneous

* release main ([eb34e88](https://github.com/Lelu-ai/lelu/commit/eb34e88db06535f4d6ba4ded83e87913fe928e58))

## [0.1.9](https://github.com/Lelu-ai/lelu/compare/go-sdk-v0.1.8...go-sdk-v0.1.9) (2026-11-12)


### Features

* Add anonymous rate limiting, dashboard, and API key management ([4842938](https://github.com/Lelu-ai/lelu/commit/4842938dc95676effc4ea78a69c42f6282914c70))
* **sdk/go:** align Go SDK with actual platform API ([abce347](https://github.com/Lelu-ai/lelu/commit/abce34751089efad4e185f763373782188b665cf))


### Bug Fixes

* **platform:** align all layers with engine compute/hash/digest features ([77b548b](https://github.com/Lelu-ai/lelu/commit/77b548b020335165f451d8675d05b44f34b56265))


### Documentation

* fix first-use docs and examples from the Nauro pilot (round 1) ([3e1906f](https://github.com/Lelu-ai/lelu/commit/3e1906fc68a20c9ef12335b772c511a83531ae95))


### Miscellaneous

* bump version to 0.0.5 and add author information ([2aa4d09](https://github.com/Lelu-ai/lelu/commit/2aa4d09e1848f2d22c46611f8cd1cb9c313328bf))
* migrate repo references from lelu-auth to lelu-ai ([2b8a524](https://github.com/Lelu-ai/lelu/commit/2b8a524613376750e89df272597176fde9930fc1))
* release main ([f2a4977](https://github.com/Lelu-ai/lelu/commit/f2a4977604033c428c6a223d8e0d1328383a2826))
* remove Docker Hub deployment and references ([2cbf98a](https://github.com/Lelu-ai/lelu/commit/2cbf98a2f5bf495074699a73e69bd8c8eebc79c3))
* replace all old engine URLs with lelu-ai.com ([09cc1db](https://github.com/Lelu-ai/lelu/commit/09cc1dbed11e5f1abf84ce414bee21e7d1e270bc))

## [0.1.8](https://github.com/lelu-ai/lelu/compare/go-sdk-v0.1.7...go-sdk-v0.1.8) (2026-03-30)


### Features

* Add anonymous rate limiting, dashboard, and API key management ([b8f24ad](https://github.com/lelu-ai/lelu/commit/b8f24ad55b5f72b3daee88bb18341635036b7fc3))
* Add built-in CLI audit-log command to all SDKs ([0943686](https://github.com/lelu-ai/lelu/commit/094368663337c0f6844b8b159aabfe53ebe79ccf))
* Add comprehensive CLI functionality to all SDKs ([61f292b](https://github.com/lelu-ai/lelu/commit/61f292bd35eb806d3812bb8e593ddebb3dac8db4))
* Add SQLite local storage for all SDKs ([e38a67a](https://github.com/lelu-ai/lelu/commit/e38a67afd4e32c8b3b2966e378e918773f404ee3))
* Complete Phase 2 Behavioral Analytics SDK Updates ([0692d0d](https://github.com/lelu-ai/lelu/commit/0692d0dd221fc29c23abdb25f71019e8676f86aa))
* implement Phase 1 Enhanced Observability & Telemetry for AI Agents ([c3a80f7](https://github.com/lelu-ai/lelu/commit/c3a80f707052e1958021a89333fc54f416bb079a))


### Documentation

* add Docker Hub engine usage across READMEs ([f96f7dc](https://github.com/lelu-ai/lelu/commit/f96f7dc93139e720ad00fbbc2d18889eb0cd7473))
* migrate repository references to lelu-ai ([8b30620](https://github.com/lelu-ai/lelu/commit/8b30620c40828d30a613436530ddcf5db790f6b9))


### Miscellaneous

* bump version to 0.0.5 and add author information ([0ffd3d8](https://github.com/lelu-ai/lelu/commit/0ffd3d8aaa22bb4fa035f760aa9fb52a2a333f8c))
* release main ([9fb4e99](https://github.com/lelu-ai/lelu/commit/9fb4e992820e42a821988f2c7735d339cadfde48))
* upgrade Go to 1.23 and gRPC to v1.69.4 to fix CVE-2026-33186 ([7197c58](https://github.com/lelu-ai/lelu/commit/7197c5827a1bc3635444b3ee8012e5e1d0bb89e5))

## [0.1.1](https://github.com/lelu-ai/lelu/compare/go-sdk-v0.1.0...go-sdk-v0.1.1) (2026-03-08)


### Documentation

* migrate repository references to lelu-ai ([8b30620](https://github.com/lelu-ai/lelu/commit/8b30620c40828d30a613436530ddcf5db790f6b9))
