



<p align="center">
  <img src="https://raw.githubusercontent.com/lelu-ai/lelu/main/platform/ui/public/lelu-mark.svg" alt="Lelu" width="56" />
</p>

<h1 align="center">Lelu</h1>

<p align="center">
  <strong>Check what your coding agent does before it does it</strong><br/>
  Lelu blocks Claude Code and Codex from deleting your home folder, and stops for you on force-pushes,<br/>
  reads of your keys, and data sent out after one. Open source, on your machine, no account.
</p>

<p align="center">
  <code>npx -y lelu-mcp setup</code>
</p>

<p align="center">
  <a href="https://github.com/lelu-ai/lelu/stargazers"><img src="https://img.shields.io/github/stars/lelu-ai/lelu?style=flat-square&color=f5c518" alt="GitHub stars" /></a>
  <a href="https://github.com/lelu-ai/lelu/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/lelu-ai/lelu/ci.yml?branch=main&style=flat-square&label=CI" alt="CI" /></a>
  <a href="https://github.com/lelu-ai/lelu/blob/main/LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue?style=flat-square" alt="MIT" /></a>
  <a href="https://www.npmjs.com/package/lelu-agent-auth"><img src="https://img.shields.io/npm/v/lelu-agent-auth?style=flat-square&label=npm" alt="npm" /></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/Lelu-ai/lelu"><img src="https://api.scorecard.dev/projects/github.com/Lelu-ai/lelu/badge?style=flat-square" alt="OpenSSF Scorecard" /></a>
</p>

<p align="center">
  <a href="#what-it-catches"><b>What it catches</b></a> ·
  <a href="#the-hook-and-the-engine"><b>Hook or engine?</b></a> ·
  <a href="#what-lelu-does-not-do"><b>Limits</b></a> ·
  <a href="https://lelu-ai.com/sandbox?utm_source=github&utm_medium=readme&utm_campaign=nav"><b>Live sandbox</b></a> ·
  <a href="https://github.com/lelu-ai/lelu/discussions"><b>Discussions</b></a>
</p>

---



https://github.com/user-attachments/assets/17e98ca9-93c9-4a16-9a67-fd0d7e6b4ede



## Try it in one command

Guard Claude Code and Codex:

```bash
npx -y lelu-mcp setup
```

It shows what it will change and asks first, and it keeps your own hooks. Linux and macOS. The first run downloads the checker (about 1.5 MB), which can take a minute on a slow connection.

**It starts in shadow mode**: it records what it would have stopped and blocks nothing (only changes to Lelu's own files still ask). When you like what you see, turn blocking on with `/lelu:enforce` in Claude Code, or `echo enforce > ~/.lelu/claude-plugin/mode`. To remove it: `npx -y lelu-mcp setup --uninstall`.

## What it catches

With blocking on, in Claude Code:

| The agent tries | Lelu | Why |
|---|---|---|
| `d=$HOME; rm -rf "$d"` | ⛔ denies | It expands the command as the shell would, so it sees your home folder behind the variable |
| edit `.env` | ⛔ denies | Protected file |
| `git push --force origin main` | 🙋 asks you | Force-push |
| `cat .env`, or read `~/.ssh/id_ed25519` | 🙋 asks you | Credential, key or env file |
| `curl -d @notes.txt https://…` after reading `.env` | 🙋 asks you | Sends data out of a session that has read a secret |
| `curl … \| sh` | 🙋 asks you | Runs whatever the server sends |
| `npm test`, `rm -rf node_modules` | passes | Lelu stays out of the way, and Claude Code's own permissions still apply |

You see the reason with each one:

```text
`curl` sends data off this machine, and earlier in this session Bash read ~/app/.env — routing to human review
```

Every check happens on your machine and is written to a local log you can read. The hook can't see inside script files or programs the agent runs, so treat it as a safety net, not a sandbox. Full rules and limits: [plugin-claude-code](plugin-claude-code).

### Which agents

| Agent | How Lelu connects | Block | Ask you | Log |
|---|---|---|---|---|
| Claude Code | hook (`setup`) | ✅ | ✅ | ✅ |
| Codex CLI | hook (`setup`) | ✅ | blocks instead: Codex hooks can't ask | ✅ |
| OpenClaw | [`lelu-openclaw`](sdk/openclaw) plugin | ✅ | ✅ | see its README |
| Any MCP client | [`lelu-mcp proxy`](sdk/mcp#enforce-on-another-mcp-server-lelu-mcp-proxy) or [`gateway`](sdk/mcp#several-servers-behind-one-endpoint-lelu-mcp-gateway), for the MCP servers behind it | ✅ | ✅ | ✅ |
| Cursor, VS Code, Open Code | MCP tools only (below) | only if the model asks Lelu and obeys | same | what the model asks about |

Running several agents at once? See [guardrails for parallel agents in Paradev](docs/recipes/paradev.md).

## The hook and the engine

Lelu comes in two parts. You can use either one alone.

| | **The hook** | **The engine** |
|---|---|---|
| For | Your own Claude Code or Codex | Agents you build, and MCP servers you want to guard |
| Start | `npx -y lelu-mcp setup` | `npx -y lelu-mcp start` |
| Checks | Shell commands, file paths, web fetches | Any action you send it, against your policy |
| Rules | Built in, plus your own in a JSON file | YAML, OPA/Rego, Cedar, and conditions on arguments |
| Who approves | You, in the Claude Code prompt | A reviewer, in the dashboard, Slack, Teams or PagerDuty |
| Record | Local log file | Signed, hash-chained audit log |

**With the engine, an approval covers one exact call, once**, unless the reviewer chooses to grant more ([docs/APPROVALS.md](docs/APPROVALS.md)). If a person approves a $50 refund, the agent can't use that approval for $500, or for another customer. Before your agent acts, it asks the engine and gets one of four decisions:

- ✅ **`allow`**: the action runs
- ⛔ **`deny`**: blocked, with a reason
- 🙋 **`human_review`**: the agent pauses until a person approves
- 🧪 **`compute`**: redirected to a safer alternative or sandbox

It's one HTTP call from any language or framework. Lelu sits next to your policy engine and identity provider, not in place of them.

## Run the engine for your own agents

No account, no Docker, no config. The real engine runs on your machine:

```bash
npx -y lelu-mcp start
```

### Add Lelu's MCP tools

These let the agent ask Lelu before it acts. **Cursor** and **VS Code**, with the coding-agent preset, in one click:

[![Add to Cursor](https://cursor.com/deeplink/mcp-install-dark.svg)](https://cursor.com/install-mcp?name=lelu&config=eyJjb21tYW5kIjoibnB4IiwiYXJncyI6WyIteSIsImxlbHUtbWNwIiwic3RhcnQiLCItLXRyYW5zcG9ydCIsInN0ZGlvIiwiLS1wcmVzZXQiLCJjb2RpbmctYWdlbnQiXX0%3D)
[![Install in VS Code](https://img.shields.io/badge/VS_Code-Install_Lelu-0098FF?style=flat-square)](https://vscode.dev/redirect?url=vscode%3Amcp%2Finstall%3F%257B%2522name%2522%253A%2522lelu%2522%252C%2522command%2522%253A%2522npx%2522%252C%2522args%2522%253A%255B%2522-y%2522%252C%2522lelu-mcp%2522%252C%2522start%2522%252C%2522--transport%2522%252C%2522stdio%2522%252C%2522--preset%2522%252C%2522coding-agent%2522%255D%257D)

To enforce on another MCP server rather than offer a tool, put the proxy in front of it: `npx -y lelu-mcp proxy -- <server command>`. Recipe: [add approvals to the filesystem MCP server](docs/recipes/filesystem.md). Cursor, Claude Desktop and proxy setup → [sdk/mcp](sdk/mcp)

## Two ways to run Lelu

| | **Self-host** | **Lelu Cloud** |
|---|---|---|
| What you run | The engine, on your machine or servers | Nothing: we host the engine and dashboard |
| Price | Free forever, MIT | Free for 1,000 authorize calls a month, no card needed |
| Best for | Local agents, air-gapped setups, full control | Teams that want a shared dashboard, policy editor and Slack approvals |
| Start | `npx -y lelu-mcp start` | [Create a free account](https://lelu-ai.com/register?utm_source=github&utm_medium=readme&utm_campaign=two-ways) |

Both run the same open-source engine, and every security feature is in both ([GOVERNANCE.md](GOVERNANCE.md#open-source-and-the-hosted-service)). Plans: [lelu-ai.com/pricing](https://lelu-ai.com/pricing?utm_source=github&utm_medium=readme&utm_campaign=two-ways)

## Quickstart (SDK)

```bash
npm install lelu-agent-auth          # TypeScript, or: pip install lelu-agent-auth-sdk
```

```typescript
import { lelu } from "lelu-agent-auth";

// Finds the engine `npx lelu-mcp start` runs on this machine.
// Self-hosted or cloud instead? lelu({ baseUrl, apiKey }).
const auth = lelu();

const decision = await auth.authorize({
  tool: "delete_record",
  context: { confidence: 0.82, actingFor: "user_42" },
});

if (decision.decision === "allow") {
  await deleteRecord(id);
} else if (decision.decision === "human_review") {
  await notifyReviewer(decision.reviewId); // pauses until a person approves
} else if (decision.decision === "compute") {
  await saferAlternative(decision.safeTool, decision.safeArgs);
} else {
  throw new Error(decision.reason); // denied
}
```

Works with OpenAI, Anthropic, LangChain, LangGraph, CrewAI, Strands Agents, Vercel AI SDK and MCP.

---

## How it works

Every action goes through a layered pipeline, and the strictest outcome wins:

- **Prompt-injection screen**: a 0–1 risk score from a pluggable detector (built in: Unicode/encoding normalization, then exact, homoglyph, leetspeak, multilingual, decoded, split-payload, fuzzy, structural and entropy checks; optionally an HTTP classifier). Only scores of 0.9 and up are denied; 0.5 to 0.9 goes to human review (the sandbox's fallback screen, which runs without the engine and can't open a review, denies both bands)
- **Confidence gate**: a caller-supplied signal that can only tighten a decision
- **Policy**: YAML roles and rules, OPA/Rego, Cedar ([docs/CEDAR.md](docs/CEDAR.md)), CEL `when:` conditions on arguments
- **Risk model**: `criticality × (1 − confidence) × reliability × anomaly_factor`
- **Session taint**: after a sensitive read, or a tool output the MCP proxy flags, egress from the same session or agent goes to review ([docs/SESSION_TAINT.md](docs/SESSION_TAINT.md))
- **Human review**: approvals bound to the exact call; standing grants, multi-reviewer quorum and escalation ([docs/APPROVALS.md](docs/APPROVALS.md))

The audit log can be verified, replayed against a new policy, exported as evidence, or streamed to a SIEM (the `lelu-cli` verify, replay and evidence commands are attached to [engine releases](https://github.com/Lelu-ai/lelu/releases) after 0.4.9): [audit receipts](docs/AUDIT_RECEIPTS.md) · [policy replay](docs/POLICY_REPLAY.md) · [evidence](docs/EVIDENCE.md) · [SIEM export](docs/SIEM_EXPORT.md). Set `LELU_AUDIT_PAYLOAD_MODE=redact` or `hash` to keep tool-call payloads out of the log.

**Stack:** Go engine · Next.js dashboard · SQLite for the engine · Postgres for the dashboard

## What Lelu does not do

Read this before you depend on the engine. The hook's limits are in [its README](plugin-claude-code).

- **It advises; it does not enforce on its own.** Something on the agent's side must obey the decision. [`lelu-mcp proxy`](sdk/mcp#enforce-on-another-mcp-server-lelu-mcp-proxy), the coding-agent hooks and a gateway integration put that step outside the model; an MCP tool the model may choose to call does not.
- **Separate your credentials in production.** Configure `LELU_AGENT_KEYS`, `LELU_REVIEWER_KEYS` (16+ character secrets), `LELU_ADMIN_KEY`, and `LELU_STRICT_AUTH=true`. Name each agent key after the actor it acts as, and set `LELU_REQUIRE_VERIFIED_ACTOR=deny` (`true` also works; `review` sends unverified calls to a human instead) so one agent's key can't claim another agent's policy. Human-review approvals always require an authenticated reviewer credential (engines configured with only `API_KEY` refuse approvals with `403`, and admin keys do not implicitly inherit reviewer permissions).
- **Actor names are self-asserted** unless the caller presents a workload token (`X-Lelu-Agent-Token`: an engine agent token, or a GitHub Actions, Kubernetes, SPIFFE or other OIDC token from an issuer you trust, see [docs/AGENT_IDENTITY.md](docs/AGENT_IDENTITY.md)) or an agent key named after the actor.
- **YAML roles and deny lists match action names, not arguments.** Put argument checks in Rego, or in a rule's `when:` condition (CEL, see [config/argument-conditions.yaml](config/argument-conditions.yaml)). Note that setting `REGO_POLICY_PATH` **replaces** YAML policy evaluation rather than layering on top of it; the engine logs a startup warning naming the ignored YAML file when both are present. A Cedar policy (`POLICY_PATH` ending in `.cedar`) replaces YAML the same way; see [docs/CEDAR.md](docs/CEDAR.md).
- **The injection screen is a speed bump**: phrase and heuristic checks behind a normalization pipeline (hidden Unicode, base64/hex/rot13/URL encodings, leetspeak, payloads split across fields), still easy to evade with paraphrase or languages it has no phrases for. Only clear-cut hits are denied; weaker ones go to human review. Don't treat it as a security boundary.
- **Audit writes apply backpressure under load.** Decisions wait for their audit event to be queued rather than go unrecorded. `LELU_AUDIT_BLOCK_ON_FULL=false` trades that for throughput and drops events when the queue is full.
- **Single process.** The engine keeps state in SQLite and memory; don't run more than one replica.
- **Set `JWT_SIGNING_KEY` and `VAULT_KEY`** to random values. The defaults are public.

More: [identity stack](docs/IDENTITY_STACK.md) · [security roadmap](docs/SECURITY_ROADMAP.md) · [threat model](docs/THREAT_MODEL.md) · [OWASP agentic Top 10](docs/OWASP_AGENTIC.md) · [EU AI Act](docs/EU_AI_ACT.md) · [SECURITY.md](SECURITY.md)

---

## Examples

[quickstart](examples/quickstart) · [langchain](examples/langchain) · [crewai](examples/crewai) · [semantic kernel](examples/semantic-kernel) · [strands](docs/integrations/strands.md) · [goose](docs/integrations/goose.md) · [bedrock](examples/bedrock) · [agentgateway](examples/agentgateway)

SDKs: [TypeScript](sdk/typescript) · [Python](sdk/python) · [Go](sdk/go) · [MCP server](sdk/mcp) · [Claude Code and Codex hooks](plugin-claude-code) — which engine and SDK versions go together: [docs/COMPATIBILITY.md](docs/COMPATIBILITY.md)

Self-hosting: `npx -y lelu-mcp start`, or build from source with `go build ./cmd/engine` or `docker build -f engine/Dockerfile .`. Options are in [examples/quickstart](examples/quickstart).

---

## FAQ

<details>
<summary><b>Is it really free?</b></summary>

Yes. The engine, SDKs, MCP server, plugins and dashboard are MIT licensed, and you can self-host all of it. [lelu-ai.com](https://lelu-ai.com/pricing?utm_source=github&utm_medium=readme&utm_campaign=faq) also offers a hosted version; its paid plans pay for hosting, call volume and support, never for security features ([GOVERNANCE.md](GOVERNANCE.md#open-source-and-the-hosted-service)).
</details>

<details>
<summary><b>Can't the agent just lie about its confidence?</b></summary>

Yes, today. The engine can check that a confidence signal is well-formed, not that it came from a real provider response. So confidence can only tighten a decision, never loosen it.
</details>

<details>
<summary><b>What happens when a decision is <code>human_review</code>?</b></summary>

The agent pauses, a reviewer gets pinged (Slack / Teams / PagerDuty), and the action resumes or dies with their verdict. Every decision, including the human's, lands in the audit log. Reviewers can also approve for a while rather than once, and a rule can require more than one reviewer ([docs/APPROVALS.md](docs/APPROVALS.md)).
</details>

---

## Contributing

Contributions of every size are welcome — from a typo fix to a new framework integration. Most wanted right now: 🔌 framework integrations (OpenAI Agents SDK, LlamaIndex, AutoGen), 📜 Rego policy templates (SOC 2, HIPAA, GDPR), and 📚 examples.

Pick up a [`good first issue`](https://github.com/lelu-ai/lelu/labels/good%20first%20issue), grab a [`help wanted`](https://github.com/lelu-ai/lelu/labels/help%20wanted) task, or start a thread in [Discussions](https://github.com/lelu-ai/lelu/discussions). Setup and guidelines → [CONTRIBUTING.md](CONTRIBUTING.md)

**If Lelu is useful to you, [a ⭐ star](https://github.com/lelu-ai/lelu/stargazers) helps more people find it — and tells us to keep going.**

## Contributors

Thanks to everyone who has helped build Lelu. Code, docs, examples, design and security reports all count ([emoji key](https://allcontributors.org/docs/en/emoji-key)). Had a pull request merged and you're not here? Open an issue or mention it in your next PR.

<!-- ALL-CONTRIBUTORS-LIST:START - Do not remove or modify this section -->
<!-- prettier-ignore-start -->
<!-- markdownlint-disable -->
<table>
  <tbody>
    <tr>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/Abenezer0923"><img src="https://avatars.githubusercontent.com/Abenezer0923?s=100" width="100px;" alt="Abenezer Getachew"/><br /><sub><b>Abenezer Getachew</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=Abenezer0923" title="Code">💻</a> <a href="https://github.com/lelu-ai/lelu/commits?author=Abenezer0923" title="Documentation">📖</a> <a href="#infra-Abenezer0923" title="Infrastructure (Hosting, Build-Tools, etc)">🚇</a> <a href="#maintenance-Abenezer0923" title="Maintenance">🚧</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/Akuna444"><img src="https://avatars.githubusercontent.com/u/56131204?s=100" width="100px;" alt="Aklil Solomon"/><br /><sub><b>Aklil Solomon</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=Akuna444" title="Code">💻</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/algattsm"><img src="https://avatars.githubusercontent.com/u/56924086?s=100" width="100px;" alt="algattsm"/><br /><sub><b>algattsm</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/issues?q=author%3Aalgattsm" title="Bug reports">🐛</a> <a href="https://github.com/lelu-ai/lelu/commits?author=algattsm" title="Code">💻</a> <a href="#security-algattsm" title="Security">🛡️</a> <a href="#blog-algattsm" title="Blogposts">📝</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/Amanuelawol"><img src="https://avatars.githubusercontent.com/u/162971910?s=100" width="100px;" alt="Amanuelawol"/><br /><sub><b>Amanuelawol</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=Amanuelawol" title="Code">💻</a> <a href="#security-Amanuelawol" title="Security">🛡️</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/avp9-nexus"><img src="https://avatars.githubusercontent.com/u/282341195?s=100" width="100px;" alt="Avp9"/><br /><sub><b>Avp9</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=avp9-nexus" title="Code">💻</a> <a href="https://github.com/lelu-ai/lelu/commits?author=avp9-nexus" title="Documentation">📖</a> <a href="#security-avp9-nexus" title="Security">🛡️</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/back-y"><img src="https://avatars.githubusercontent.com/u/133120241?s=100" width="100px;" alt="Bereket Gezha"/><br /><sub><b>Bereket Gezha</b></sub></a><br /><a href="#design-back-y" title="Design">🎨</a> <a href="https://github.com/lelu-ai/lelu/commits?author=back-y" title="Code">💻</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/bfs2021"><img src="https://avatars.githubusercontent.com/u/101915083?s=100" width="100px;" alt="zgy"/><br /><sub><b>zgy</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=bfs2021" title="Code">💻</a> <a href="#security-bfs2021" title="Security">🛡️</a></td>
    </tr>
    <tr>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/Emanuel-js"><img src="https://avatars.githubusercontent.com/u/57919304?s=100" width="100px;" alt="Emanuel"/><br /><sub><b>Emanuel</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=Emanuel-js" title="Code">💻</a> <a href="#security-Emanuel-js" title="Security">🛡️</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/Eshetugirma"><img src="https://avatars.githubusercontent.com/u/115847211?s=100" width="100px;" alt="Eshetu Girma"/><br /><sub><b>Eshetu Girma</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=Eshetugirma" title="Documentation">📖</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/khoap1220-hue"><img src="https://avatars.githubusercontent.com/u/233728558?s=100" width="100px;" alt="Khoa Phan"/><br /><sub><b>Khoa Phan</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=khoap1220-hue" title="Code">💻</a> <a href="https://github.com/lelu-ai/lelu/commits?author=khoap1220-hue" title="Tests">⚠️</a> <a href="https://github.com/lelu-ai/lelu/commits?author=khoap1220-hue" title="Documentation">📖</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/KunjMaheshwari"><img src="https://avatars.githubusercontent.com/u/93459418?s=100" width="100px;" alt="Kunj Maheshwari"/><br /><sub><b>Kunj Maheshwari</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=KunjMaheshwari" title="Code">💻</a> <a href="https://github.com/lelu-ai/lelu/commits?author=KunjMaheshwari" title="Tests">⚠️</a> <a href="#security-KunjMaheshwari" title="Security">🛡️</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/leemeo3"><img src="https://avatars.githubusercontent.com/u/117142323?s=100" width="100px;" alt="Lee Sang Hoon"/><br /><sub><b>Lee Sang Hoon</b></sub></a><br /><a href="#example-leemeo3" title="Examples">💡</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/mafujahmedridoy22-commits"><img src="https://avatars.githubusercontent.com/u/314548970?s=100" width="100px;" alt="mafujahmedridoy22-commits"/><br /><sub><b>mafujahmedridoy22-commits</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=mafujahmedridoy22-commits" title="Code">💻</a> <a href="#content-mafujahmedridoy22-commits" title="Content">🖋</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/mahirhir"><img src="https://avatars.githubusercontent.com/u/246701683?s=100" width="100px;" alt="Arne Rei"/><br /><sub><b>Arne Rei</b></sub></a><br /><a href="#example-mahirhir" title="Examples">💡</a></td>
    </tr>
    <tr>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/mir-ashiq"><img src="https://avatars.githubusercontent.com/u/128612922?s=100" width="100px;" alt="Ashiq Hussain Mir"/><br /><sub><b>Ashiq Hussain Mir</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=mir-ashiq" title="Tests">⚠️</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/nischala755"><img src="https://avatars.githubusercontent.com/u/139974840?s=100" width="100px;" alt="Nischala G.S"/><br /><sub><b>Nischala G.S</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=nischala755" title="Code">💻</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/prakharsharma13"><img src="https://avatars.githubusercontent.com/u/115884239?s=100" width="100px;" alt="Prakhar Sharma"/><br /><sub><b>Prakhar Sharma</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=prakharsharma13" title="Code">💻</a> <a href="#security-prakharsharma13" title="Security">🛡️</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/reflectme-source"><img src="https://avatars.githubusercontent.com/u/250825036?s=100" width="100px;" alt="reflectme-source"/><br /><sub><b>reflectme-source</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=reflectme-source" title="Code">💻</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/Ryuto-dev"><img src="https://avatars.githubusercontent.com/u/135297197?s=100" width="100px;" alt="浅沼 琉音"/><br /><sub><b>浅沼 琉音</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=Ryuto-dev" title="Documentation">📖</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/Santoshkumarpuppala"><img src="https://avatars.githubusercontent.com/u/24365101?s=100" width="100px;" alt="Santosh Kumar Puppala"/><br /><sub><b>Santosh Kumar Puppala</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=Santoshkumarpuppala" title="Code">💻</a> <a href="#security-Santoshkumarpuppala" title="Security">🛡️</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/simonether"><img src="https://avatars.githubusercontent.com/u/68971770?s=100" width="100px;" alt="Simon Sudarushkin"/><br /><sub><b>Simon Sudarushkin</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=simonether" title="Code">💻</a></td>
    </tr>
    <tr>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/sronix"><img src="https://avatars.githubusercontent.com/u/22137411?s=100" width="100px;" alt="Thomas Thomsen"/><br /><sub><b>Thomas Thomsen</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=sronix" title="Code">💻</a> <a href="#security-sronix" title="Security">🛡️</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/sundaysebasidian-byte"><img src="https://avatars.githubusercontent.com/u/292981763?s=100" width="100px;" alt="sebasidian sunday"/><br /><sub><b>sebasidian sunday</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=sundaysebasidian-byte" title="Code">💻</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/tyza66"><img src="https://avatars.githubusercontent.com/u/83948628?s=100" width="100px;" alt="孙达明"/><br /><sub><b>孙达明</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=tyza66" title="Code">💻</a> <a href="#security-tyza66" title="Security">🛡️</a> <a href="https://github.com/lelu-ai/lelu/commits?author=tyza66" title="Documentation">📖</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/urumb"><img src="https://avatars.githubusercontent.com/u/174009811?s=100" width="100px;" alt="Noel Jacob Antony"/><br /><sub><b>Noel Jacob Antony</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=urumb" title="Code">💻</a> <a href="#content-urumb" title="Content">🖋</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/Vedikajawaria"><img src="https://avatars.githubusercontent.com/u/144482494?s=100" width="100px;" alt="Vedikajawaria"/><br /><sub><b>Vedikajawaria</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=Vedikajawaria" title="Documentation">📖</a></td>
      <td align="center" valign="top" width="14.29%"><a href="https://github.com/wdwd200"><img src="https://avatars.githubusercontent.com/u/183635770?s=100" width="100px;" alt="wdwd200"/><br /><sub><b>wdwd200</b></sub></a><br /><a href="https://github.com/lelu-ai/lelu/commits?author=wdwd200" title="Code">💻</a> <a href="https://github.com/lelu-ai/lelu/commits?author=wdwd200" title="Tests">⚠️</a> <a href="#security-wdwd200" title="Security">🛡️</a></td>
    </tr>
  </tbody>
</table>

<!-- markdownlint-restore -->
<!-- prettier-ignore-end -->

<!-- ALL-CONTRIBUTORS-LIST:END -->

---

MIT © [Lelu](https://lelu-ai.com?utm_source=github&utm_medium=readme&utm_campaign=footer)
