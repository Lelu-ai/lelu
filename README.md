

<p align="center">
  <img src="https://raw.githubusercontent.com/lelu-ai/lelu/main/platform/ui/public/lelu-mark.svg" alt="Lelu" width="56" />
</p>

<h1 align="center">Lelu</h1>

<p align="center">
  <strong>Your agents can push code, send email and delete data. Do you know what they did today?</strong>
</p>

<p align="center">
  Check what your coding agent does before it does it.<br/>
  Lelu blocks Claude Code and Codex from deleting your home folder or force-pushing, and stops for you on<br/>
  reads of your keys and data sent out after one. Open source, on your machine, no account.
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
  <a href="docs/INCIDENTS.md"><b>Real incidents</b></a> ·
  <a href="https://lelu-ai.com/security?utm_source=github&utm_medium=readme&utm_campaign=nav"><b>For security teams</b></a> ·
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

Not ready to install anything? See what your agents can reach today, and what nothing checks:

```bash
npx -y lelu-mcp audit
```

It only reads their config files: nothing is changed, started or sent, and secret values are never shown. [What it reports](docs/MCP_SERVER.md#see-what-nothing-checks-lelu-mcp-audit)

## What it catches

With blocking on, in Claude Code:

| The agent tries | Lelu | Why |
|---|---|---|
| `d=$HOME; rm -rf "$d"` | ⛔ denies | It expands the command as the shell would, so it sees your home folder behind the variable |
| edit `.env` | ⛔ denies | Protected file |
| `git push --force origin main` | ⛔ denies | Force-push. It tells the agent to push to a new branch and open a pull request instead |
| `cat .env`, or read `~/.ssh/id_ed25519` | 🙋 asks you | Credential, key or env file |
| `curl -d @notes.txt https://…` after reading `.env` | 🙋 asks you | Sends data out of a session that has read a secret |
| `curl … \| sh` | 🙋 asks you | Runs whatever the server sends |
| `npm test`, `rm -rf node_modules` | passes | Lelu stays out of the way, and Claude Code's own permissions still apply |

You see the reason with each one:

```text
`curl` sends data off this machine, and earlier in this session Bash read ~/app/.env — routing to human review
```

Every check happens on your machine and is written to a local log you can read. The hook can't see inside script files or programs the agent runs, so treat it as a safety net, not a sandbox. Full rules and limits: [plugin-claude-code](plugin-claude-code).

**Did Lelu catch something for you, or do you want to follow along? [Star the repo ⭐](https://github.com/lelu-ai/lelu)**. It helps other people find it.

## Works with

| Agent | How Lelu connects | Block | Ask you | Log |
|---|---|---|---|---|
| Claude Code | hook (`setup`) | ✅ | ✅ | ✅ |
| Codex CLI | hook (`setup`) | ✅ | blocks instead: Codex hooks can't ask | ✅ |
| OpenClaw | [`lelu-openclaw`](sdk/openclaw) plugin | ✅ | ✅ | see its README |
| Any MCP client | [`lelu-mcp proxy`](docs/MCP_SERVER.md#enforce-on-another-mcp-server-lelu-mcp-proxy) or [`gateway`](docs/MCP_SERVER.md#several-servers-behind-one-endpoint-lelu-mcp-gateway), for the MCP servers behind it | ✅ | ✅ | ✅ |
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
- ⛔ **`deny`**: blocked, with a reason and optional actionable `guidance` telling the agent what to do instead
- 🙋 **`human_review`**: the agent pauses until a person approves
- 🧪 **`compute`**: **redirect** to a safer alternative tool or sandbox without running the original action

It's one HTTP call from any language or framework. Lelu sits next to your policy engine and identity provider, not in place of them.

## Run the engine for your own agents

No account, no Docker, no config. The real engine runs on your machine:

```bash
npx -y lelu-mcp start
```

Then ask it before your agent acts:

```bash
npm install lelu-agent-auth          # TypeScript, or: pip install lelu-agent-auth-sdk
```

```typescript
import { lelu } from "lelu-agent-auth";

// Finds the engine `npx lelu-mcp start` runs on this machine.
// Self-hosted or cloud instead? lelu({ baseUrl, apiKey }).
const auth = lelu();

const decision = await auth.authorize({
  actor: "support-agent", // the agent asking; the engine needs a name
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

Works with OpenAI, Anthropic, LangChain, LangGraph, CrewAI, Strands Agents, Microsoft Agent Framework, Vercel AI SDK and MCP.

### Add Lelu's MCP tools

These let the agent ask Lelu before it acts. **Cursor** and **VS Code**, with the coding-agent preset, in one click:

[![Add to Cursor](https://cursor.com/deeplink/mcp-install-dark.svg)](https://cursor.com/install-mcp?name=lelu&config=eyJjb21tYW5kIjoibnB4IiwiYXJncyI6WyIteSIsImxlbHUtbWNwIiwic3RhcnQiLCItLXRyYW5zcG9ydCIsInN0ZGlvIiwiLS1wcmVzZXQiLCJjb2RpbmctYWdlbnQiXX0%3D)
[![Install in VS Code](https://img.shields.io/badge/VS_Code-Install_Lelu-0098FF?style=flat-square)](https://vscode.dev/redirect?url=vscode%3Amcp%2Finstall%3F%257B%2522name%2522%253A%2522lelu%2522%252C%2522command%2522%253A%2522npx%2522%252C%2522args%2522%253A%255B%2522-y%2522%252C%2522lelu-mcp%2522%252C%2522start%2522%252C%2522--transport%2522%252C%2522stdio%2522%252C%2522--preset%2522%252C%2522coding-agent%2522%255D%257D)

To enforce on another MCP server rather than offer a tool, put the proxy in front of it: `npx -y lelu-mcp proxy -- <server command>`. Recipes: add approvals to the [filesystem](docs/recipes/filesystem.md), [GitHub](docs/recipes/github.md) or [Playwright](docs/recipes/playwright.md) MCP server. Cursor, Claude Desktop and proxy setup → [sdk/mcp](sdk/mcp)

### Self-host or cloud

Self-hosting is free forever under MIT. [Lelu Cloud](https://lelu-ai.com/register?utm_source=github&utm_medium=readme&utm_campaign=two-ways) hosts the engine and a shared dashboard for you, free for 1,000 authorize calls a month with no card. Both run the same open-source engine, and every security feature is in both ([GOVERNANCE.md](GOVERNANCE.md#open-source-and-the-hosted-service), [pricing](https://lelu-ai.com/pricing?utm_source=github&utm_medium=readme&utm_campaign=two-ways)).

## What Lelu does not do

Read this before you depend on it. The hook's limits are in [its README](plugin-claude-code). For the engine, the main ones:

- **It advises; it does not enforce on its own.** Something outside the model must obey the decision: the hooks, [`lelu-mcp proxy`](docs/MCP_SERVER.md#enforce-on-another-mcp-server-lelu-mcp-proxy) or a gateway.
- **The injection screen is a speed bump**, not a security boundary.
- **It runs as a single process.** Don't run more than one replica.
- **Production needs its own secrets.** Separate the agent, reviewer and admin keys, and set `JWT_SIGNING_KEY` and `VAULT_KEY`; the defaults are public.

<details>
<summary><b>Every engine limit, in full</b></summary>

- **It advises; it does not enforce on its own.** Something on the agent's side must obey the decision. [`lelu-mcp proxy`](docs/MCP_SERVER.md#enforce-on-another-mcp-server-lelu-mcp-proxy), the coding-agent hooks and a gateway integration put that step outside the model; an MCP tool the model may choose to call does not.
- **Separate your credentials in production.** Configure `LELU_AGENT_KEYS`, `LELU_REVIEWER_KEYS` (16+ character secrets), `LELU_ADMIN_KEY`, and `LELU_STRICT_AUTH=true`. Name each agent key after the actor it acts as, and set `LELU_REQUIRE_VERIFIED_ACTOR=deny` (`true` also works; `review` sends unverified calls to a human instead) so one agent's key can't claim another agent's policy. Human-review approvals always require an authenticated reviewer credential (engines configured with only `API_KEY` refuse approvals with `403`, and admin keys do not implicitly inherit reviewer permissions).
- **Actor names are self-asserted** unless the caller presents a workload token (`X-Lelu-Agent-Token`: an engine agent token, or a GitHub Actions, Kubernetes, SPIFFE or other OIDC token from an issuer you trust, see [docs/AGENT_IDENTITY.md](docs/AGENT_IDENTITY.md)) or an agent key named after the actor.
- **YAML roles and deny lists match action names, not arguments.** Put argument checks in Rego, or in a rule's `when:` condition (CEL, see [config/argument-conditions.yaml](config/argument-conditions.yaml)). Note that setting `REGO_POLICY_PATH` **replaces** YAML policy evaluation rather than layering on top of it; the engine logs a startup warning naming the ignored YAML file when both are present. A Cedar policy (`POLICY_PATH` ending in `.cedar`) replaces YAML the same way; see [docs/CEDAR.md](docs/CEDAR.md).
- **The injection screen is a speed bump**: phrase and heuristic checks behind a normalization pipeline (hidden Unicode, base64/hex/rot13/URL encodings, leetspeak, payloads split across fields), still easy to evade with paraphrase or languages it has no phrases for. Only clear-cut hits are denied; weaker ones go to human review. Don't treat it as a security boundary.
- **Audit writes apply backpressure under load.** Decisions wait for their audit event to be queued rather than go unrecorded. `LELU_AUDIT_BLOCK_ON_FULL=false` trades that for throughput and drops events when the queue is full.
- **Single process.** The engine keeps state in SQLite and memory; don't run more than one replica.
- **Set `JWT_SIGNING_KEY` and `VAULT_KEY`** to random values. The defaults are public.

</details>

<details>
<summary><b>How the engine decides</b></summary>

Every action goes through a layered pipeline, and the strictest outcome wins:

- **Prompt-injection screen**: a 0–1 risk score from a pluggable detector (built in: Unicode/encoding normalization, then exact, homoglyph, leetspeak, multilingual, decoded, split-payload, fuzzy, structural and entropy checks; optionally an HTTP classifier). Only scores of 0.9 and up are denied; 0.5 to 0.9 goes to human review (the sandbox's fallback screen, which runs without the engine and can't open a review, denies both bands)
- **Confidence gate**: a caller-supplied signal that can only tighten a decision
- **Policy**: YAML roles and rules, OPA/Rego, Cedar ([docs/CEDAR.md](docs/CEDAR.md)), CEL `when:` conditions on arguments
- **Risk model**: `criticality × (1 − confidence) × reliability × anomaly_factor`
- **Session taint**: after a sensitive read, or a tool output the MCP proxy flags, egress from the same session or agent goes to review ([docs/SESSION_TAINT.md](docs/SESSION_TAINT.md))
- **Human review**: approvals bound to the exact call; standing grants, multi-reviewer quorum and escalation ([docs/APPROVALS.md](docs/APPROVALS.md))

The audit log can be verified, replayed against a new policy, exported as evidence, or streamed to a SIEM (the `lelu-cli` verify, replay and evidence commands are attached to [engine releases](https://github.com/Lelu-ai/lelu/releases) after 0.4.9): [audit receipts](docs/AUDIT_RECEIPTS.md) · [policy replay](docs/POLICY_REPLAY.md) · [evidence](docs/EVIDENCE.md) · [SIEM export](docs/SIEM_EXPORT.md) · [hosted assistant logs](docs/HOSTED_ASSISTANT_COMPLIANCE.md). Set `LELU_AUDIT_PAYLOAD_MODE=redact` or `hash` to keep tool-call payloads out of the log.

**Stack:** Go engine · Next.js dashboard · SQLite for the engine · Postgres for the dashboard

</details>

## Examples and docs

| | |
|---|---|
| **Examples** | [quickstart](examples/quickstart) · [LangChain](examples/langchain) · [CrewAI](examples/crewai) · [Semantic Kernel](examples/semantic-kernel) · [Strands](docs/integrations/strands.md) · [Agent Framework](docs/integrations/microsoft-agent-framework.md) · [goose](docs/integrations/goose.md) · [Bedrock](examples/bedrock) · [agentgateway](examples/agentgateway) |
| **SDKs** | [TypeScript](sdk/typescript) · [Python](sdk/python) · [Go](sdk/go) · [MCP server](sdk/mcp) · [Claude Code and Codex hooks](plugin-claude-code) · [version compatibility](docs/COMPATIBILITY.md) |
| **Security** | [for security teams](https://lelu-ai.com/security?utm_source=github&utm_medium=readme&utm_campaign=docs) · [policies](docs/POLICIES.md) · [real incidents](docs/INCIDENTS.md) · [threat model](docs/THREAT_MODEL.md) · [identity stack](docs/IDENTITY_STACK.md) · [OWASP agentic Top 10](docs/OWASP_AGENTIC.md) · [EU AI Act](docs/EU_AI_ACT.md) · [roadmap](docs/SECURITY_ROADMAP.md) · [report a vulnerability](SECURITY.md) |
| **Self-hosting** | `npx -y lelu-mcp start`, or build it: `go build ./cmd/engine` in `engine/`, or `docker build -f engine/Dockerfile .` ([options](examples/quickstart)) |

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

## Contributing

Contributions of every size are welcome, from a typo fix to a new framework integration. Most wanted: framework integrations (OpenAI Agents SDK, LlamaIndex, AutoGen), Rego policy templates (SOC 2, HIPAA, GDPR) and examples.

Start with a [`good first issue`](https://github.com/lelu-ai/lelu/labels/good%20first%20issue) or a [`help wanted`](https://github.com/lelu-ai/lelu/labels/help%20wanted) task, ask in [Discussions](https://github.com/lelu-ai/lelu/discussions), and see [CONTRIBUTING.md](CONTRIBUTING.md) for setup.

### Contributors

Thank you to everyone who has helped build Lelu. Had a pull request merged and you're not here? Open an issue.

<!-- ALL-CONTRIBUTORS-LIST:START - Do not remove or modify this section -->
<!-- prettier-ignore-start -->
<!-- markdownlint-disable -->
<table>
  <tbody>
    <tr>
      <td align="center" valign="top" width="10%"><a href="https://github.com/Abenezer0923" title="Abenezer Getachew"><img src="https://avatars.githubusercontent.com/Abenezer0923?size=80" width="40" height="40" alt="Abenezer Getachew"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/Akuna444" title="Aklil Solomon"><img src="https://avatars.githubusercontent.com/u/56131204?size=80" width="40" height="40" alt="Aklil Solomon"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/algattsm" title="algattsm"><img src="https://avatars.githubusercontent.com/u/56924086?size=80" width="40" height="40" alt="algattsm"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/Amanuelawol" title="Amanuelawol"><img src="https://avatars.githubusercontent.com/u/162971910?size=80" width="40" height="40" alt="Amanuelawol"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/avp9-nexus" title="Avp9"><img src="https://avatars.githubusercontent.com/u/282341195?size=80" width="40" height="40" alt="Avp9"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/back-y" title="Bereket Gezha"><img src="https://avatars.githubusercontent.com/u/133120241?size=80" width="40" height="40" alt="Bereket Gezha"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/bfs2021" title="zgy"><img src="https://avatars.githubusercontent.com/u/101915083?size=80" width="40" height="40" alt="zgy"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/Emanuel-js" title="Emanuel"><img src="https://avatars.githubusercontent.com/u/57919304?size=80" width="40" height="40" alt="Emanuel"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/Eshetugirma" title="Eshetu Girma"><img src="https://avatars.githubusercontent.com/u/115847211?size=80" width="40" height="40" alt="Eshetu Girma"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/khoap1220-hue" title="Khoa Phan"><img src="https://avatars.githubusercontent.com/u/233728558?size=80" width="40" height="40" alt="Khoa Phan"/></a></td>
    </tr>
    <tr>
      <td align="center" valign="top" width="10%"><a href="https://github.com/KunjMaheshwari" title="Kunj Maheshwari"><img src="https://avatars.githubusercontent.com/u/93459418?size=80" width="40" height="40" alt="Kunj Maheshwari"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/leemeo3" title="Lee Sang Hoon"><img src="https://avatars.githubusercontent.com/u/117142323?size=80" width="40" height="40" alt="Lee Sang Hoon"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/mafujahmedridoy22-commits" title="mafujahmedridoy22-commits"><img src="https://avatars.githubusercontent.com/u/314548970?size=80" width="40" height="40" alt="mafujahmedridoy22-commits"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/mahirhir" title="Arne Rei"><img src="https://avatars.githubusercontent.com/u/246701683?size=80" width="40" height="40" alt="Arne Rei"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/mir-ashiq" title="Ashiq Hussain Mir"><img src="https://avatars.githubusercontent.com/u/128612922?size=80" width="40" height="40" alt="Ashiq Hussain Mir"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/nischala755" title="Nischala G.S"><img src="https://avatars.githubusercontent.com/u/139974840?size=80" width="40" height="40" alt="Nischala G.S"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/prakharsharma13" title="Prakhar Sharma"><img src="https://avatars.githubusercontent.com/u/115884239?size=80" width="40" height="40" alt="Prakhar Sharma"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/reflectme-source" title="reflectme-source"><img src="https://avatars.githubusercontent.com/u/250825036?size=80" width="40" height="40" alt="reflectme-source"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/Ryuto-dev" title="浅沼 琉音"><img src="https://avatars.githubusercontent.com/u/135297197?size=80" width="40" height="40" alt="浅沼 琉音"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/Santoshkumarpuppala" title="Santosh Kumar Puppala"><img src="https://avatars.githubusercontent.com/u/24365101?size=80" width="40" height="40" alt="Santosh Kumar Puppala"/></a></td>
    </tr>
    <tr>
      <td align="center" valign="top" width="10%"><a href="https://github.com/Satyam810" title="Satyam Kumar"><img src="https://avatars.githubusercontent.com/u/152474324?size=80" width="40" height="40" alt="Satyam Kumar"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/simonether" title="Simon Sudarushkin"><img src="https://avatars.githubusercontent.com/u/68971770?size=80" width="40" height="40" alt="Simon Sudarushkin"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/sronix" title="Thomas Thomsen"><img src="https://avatars.githubusercontent.com/u/22137411?size=80" width="40" height="40" alt="Thomas Thomsen"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/sundaysebasidian-byte" title="sebasidian sunday"><img src="https://avatars.githubusercontent.com/u/292981763?size=80" width="40" height="40" alt="sebasidian sunday"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/thirukumaran-svg" title="Thiru Kumaran"><img src="https://avatars.githubusercontent.com/u/233418291?size=80" width="40" height="40" alt="Thiru Kumaran"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/tyza66" title="孙达明"><img src="https://avatars.githubusercontent.com/u/83948628?size=80" width="40" height="40" alt="孙达明"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/urumb" title="Noel Jacob Antony"><img src="https://avatars.githubusercontent.com/u/174009811?size=80" width="40" height="40" alt="Noel Jacob Antony"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/Vedikajawaria" title="Vedikajawaria"><img src="https://avatars.githubusercontent.com/u/144482494?size=80" width="40" height="40" alt="Vedikajawaria"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/wdwd200" title="wdwd200"><img src="https://avatars.githubusercontent.com/u/183635770?size=80" width="40" height="40" alt="wdwd200"/></a></td>
      <td align="center" valign="top" width="10%"><a href="https://github.com/wilsonccccc" title="Wilson C"><img src="https://avatars.githubusercontent.com/u/6146503?size=80" width="40" height="40" alt="Wilson C"/></a></td>
    </tr>
  </tbody>
</table>

<!-- markdownlint-restore -->
<!-- prettier-ignore-end -->

<!-- ALL-CONTRIBUTORS-LIST:END -->

---

MIT © [Lelu](https://lelu-ai.com?utm_source=github&utm_medium=readme&utm_campaign=footer)
