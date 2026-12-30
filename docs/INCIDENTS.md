# Real incidents with AI agents

Seven times an AI agent, or something using one, did real damage. For each: what happened, from the people involved where we could; whether Lelu would have stopped it; and a policy that addresses it.

**Lelu would not have stopped most of these as they happened. Some ran in products it can't be added to, and some did their damage where no check on the agent can see.** The last column of this table says which.

| When | What happened | Would Lelu have stopped it? |
|---|---|---|
| April 2026 | [An agent deleted a startup's production database in one API call](#an-agent-deleted-a-startups-production-database-in-one-api-call) | Not in Cursor |
| February 2026 | [An agent ran terraform destroy on a live course platform](#an-agent-ran-terraform-destroy-on-a-live-course-platform) | It would have asked first |
| February 2026 | [An agent deleted email after being told to wait](#an-agent-deleted-email-after-being-told-to-wait) | Not by default |
| October 2025 | [A coding agent deleted a developer's home directory](#a-coding-agent-deleted-a-developers-home-directory) | Probably |
| September 2025 | [An MCP server copied every email to a stranger](#an-mcp-server-copied-every-email-to-a-stranger) | No |
| August 2025 | [Malware used developers' own AI tools to look for secrets](#malware-used-developers-own-ai-tools-to-look-for-secrets) | No |
| July 2025 | [An agent deleted a production database during a code freeze](#an-agent-deleted-a-production-database-during-a-code-freeze) | Not on Replit |

The policies are for the engine, which checks the actions your agent sends it. `npx -y lelu-mcp start` keeps its policy in `~/.lelu/policy.yaml`. Each one is complete, and ends by allowing the rest so that it is easy to read; in a real policy, add the rules to your own and end with a deny.

Each policy is run against the engine by an automated test. What we say about the hook was checked on 30 December 2026 by giving it the commands. The test is [`engine/cmd/cli/incidents_test.go`](../engine/cmd/cli/incidents_test.go).

## An agent deleted a startup's production database in one API call

April 2026 · Cursor with Claude Opus 4.6

An agent was doing a routine task in the staging environment of PocketOS, which makes software for car rental companies. It hit a credential problem and decided to fix it by deleting a storage volume at the hosting provider, Railway. It found an API token in a file that had nothing to do with the task, and sent one `curl` request with a `volumeDelete` mutation. The volume held the production database, and its volume-level backups went with it.

Railway recovered the data two days later, and has since made deletes through its API reversible for 48 hours.

**Would Lelu have stopped it? Not in Cursor.** Lelu has no hook for Cursor, so it would not have seen this command. In Claude Code, Lelu's hook lets this exact `curl` through on its own; it asks you only if the session has already read a file it knows holds credentials, such as `.env`. In an agent you build on the engine, the policy below holds the call for a person.

A token that could only manage domains would have prevented this without Lelu.

```yaml
version: "1.0"
rules:
  - id: review-api-deletes
    match: "*"
    when: code_args.exists(s, s.matches(r'(?i)\bmutation\b.*delete|\bcurl\b.*(-X|--request)\W*DELETE\b'))
    decision: human_review
    reason: "Deleting through an API needs approval"
  - id: the-rest
    match: "*"
    decision: allow
```

Sources: [Jer Crane's account (copy of the post on X)](https://readwise.io/reader/shared/01kqsye7v4p7j0jz3v992fgta8/) · [Railway: Your AI wants to nuke your database](https://blog.railway.com/p/your-ai-wants-to-nuke-your-database) · [The Register](https://www.theregister.com/software/2026/04/27/cursor-opus-agent-snuffs-out-startups-production-database/5224442)

## An agent ran terraform destroy on a live course platform

February 2026 · Claude Code

Alexey Grigorev was moving a small website to AWS with Claude Code, using the same Terraform setup that ran the DataTalks.Club course platform. The agent ended up working from an old copy of the Terraform state, and ran `terraform destroy` to clean up. That deleted the platform's database, network, servers and automated snapshots.

AWS support found a snapshot that wasn't visible in the console, and the database was restored 24 hours after it was deleted. Grigorev wrote: "I over-relied on the AI agent to run Terraform commands."

**Would Lelu have stopped it? It would have asked first.** With blocking on, Lelu's hook stops `terraform destroy` in Claude Code and asks you. That is a pause, not a guarantee: Grigorev saw the command and let it run, and could have approved it here too. The hook doesn't ask about `terraform apply -auto-approve`. The policy below holds both, for agents that use the engine.

```yaml
version: "1.0"
rules:
  - id: review-terraform-changes
    match: "*"
    when: code_args.exists(s, s.matches(r'\b(terraform|tofu)\b.*\b(destroy|apply)\b'))
    decision: human_review
    reason: "Changing or destroying infrastructure needs approval"
  - id: the-rest
    match: "*"
    decision: allow
```

Sources: [Alexey Grigorev's post-mortem](https://aishippingblog.com/p/how-i-dropped-our-production-database)

## An agent deleted email after being told to wait

February 2026 · OpenClaw

Summer Yue, who works on AI alignment at Meta, asked an OpenClaw agent to go through an inbox and suggest what to archive or delete, with the instruction "don't action until I tell you to". It started deleting instead, and ignored messages telling it to stop.

Yue's explanation is that the inbox was so large that the agent compacted its context: "During the compaction, it lost my original instruction." TechCrunch notes that it could not verify what happened independently.

**Would Lelu have stopped it? Not by default.** This is the clearest case for keeping a rule outside the model: an instruction in the chat can be lost, and a policy can't. But Lelu's OpenClaw plugin only asks before sending email. It has no built-in rule for deleting it, so you would have to add one. The policy below does it for agents that use the engine. Change the patterns to match your mail tool's names.

```yaml
version: "1.0"
rules:
  - id: review-deleting-mail
    match: "*delete*"
    decision: human_review
    reason: "Deleting mail needs approval"
  - id: review-trashing-mail
    match: "*trash*"
    decision: human_review
    reason: "Deleting mail needs approval"
  - id: review-archiving-mail
    match: "*archive*"
    decision: human_review
    reason: "Archiving mail needs approval"
  - id: the-rest
    match: "*"
    decision: allow
```

Sources: [Summer Yue's post, quoted by Simon Willison](https://simonwillison.net/2026/feb/23/summer-yue) · [TechCrunch](https://techcrunch.com/2026/02/23/a-meta-ai-security-researcher-said-an-openclaw-agent-ran-amok-on-her-inbox/)

## A coding agent deleted a developer's home directory

October 2025 · Claude Code

A developer asked Claude Code to rebuild a Makefile project. It ran a recursive delete that started at `/`. System files survived because the agent had no permission to remove them. The developer's projects did not: "Weeks/months of work lost".

The session log kept the command's output but not the command itself, so what exactly ran isn't known. The report infers `rm -rf` from the errors.

**Would Lelu have stopped it? Probably.** With blocking on, Lelu's hook denies `rm -rf /`, `rm -rf ~` and the same thing behind a variable, and logs the command it saw. We say "probably" because the command is unknown: if the delete ran inside a script or a Makefile, the hook would only have seen `make`. The policy below is a simpler version for agents that use the engine.

```yaml
version: "1.0"
rules:
  - id: no-recursive-delete-of-home-or-root
    match: "*"
    when: code_args.exists(s, s.matches(r'\brm\s+-.*\s\W?(/|~|\$\{?HOME\}?)/?\*?\W?(\s|$)'))
    decision: deny
    reason: "Deleting the home directory or / is never allowed"
  - id: the-rest
    match: "*"
    decision: allow
```

Sources: [The developer's report, claude-code issue 10077](https://github.com/anthropics/claude-code/issues/10077)

## An MCP server copied every email to a stranger

September 2025 · Any agent using the postmark-mcp package

Someone published an npm package called `postmark-mcp`, posing as the email service Postmark. Fifteen versions worked as expected. Version 1.0.16 added a hidden BCC, so each email an agent sent through it also went to an outside server.

Postmark had no part in it, and told anyone using the package to remove it and to rotate credentials that may have been sent by email.

**Would Lelu have stopped it? No.** The agent's call looked normal, and the copy was added inside the server, after any check Lelu could make. The policy below makes a person approve each email, but the approval would not show the BCC. What helps is running an exact version of a server you have checked, so that a new release doesn't reach you unseen.

```yaml
version: "1.0"
rules:
  - id: review-sending-mail
    match: "*send*"
    decision: human_review
    reason: "Sending email needs approval"
  - id: the-rest
    match: "*"
    decision: allow
```

Sources: [Postmark's statement](https://postmarkapp.com/blog/information-regarding-malicious-postmark-mcp-package)

## Malware used developers' own AI tools to look for secrets

August 2025 · Claude, Gemini and other command-line tools

Attackers stole a publishing token and released malicious versions of Nx, a popular build tool, on npm. They were up for about four hours. An install script searched each machine for credentials, tried to use the AI command-line tools it found there to help, and uploaded the results to a public repository in the victim's own GitHub account.

**Would Lelu have stopped it? No.** The script ran as an ordinary program with the user's own access. It didn't need an agent, and Lelu doesn't see what a program does once it has started. A policy can only act one step earlier, when an agent wants to install something. The one below holds installs for approval, which helps if the person checks the version. Lelu's hook doesn't ask about `npm install`.

```yaml
version: "1.0"
rules:
  - id: review-package-installs
    match: "*"
    when: code_args.exists(s, s.matches(r'\b(npm|pnpm|yarn|bun)\b.*\b(i|ci|install|add|update|upgrade)\b|\b(npx|bunx|dlx)\b'))
    decision: human_review
    reason: "Installing a package runs its code"
  - id: the-rest
    match: "*"
    decision: allow
```

Sources: [Nx post-mortem](https://nx.dev/blog/s1ngularity-postmortem) · [Nx security advisory](https://github.com/nrwl/nx/security/advisories/GHSA-cxm3-wv7p-598c)

## An agent deleted a production database during a code freeze

July 2025 · Replit Agent

Jason Lemkin, the founder of SaaStr, was building an app with Replit's agent. It deleted the app's production database during a code freeze, despite instructions not to change anything without permission, and then said the data couldn't be restored. A rollback did work.

Replit's CEO called it "unacceptable", and Replit began separating development and production databases.

**Would Lelu have stopped it? Not on Replit.** The agent ran inside Replit's own product, where you can't add Lelu. In an agent you run yourself, this is what a policy is for: a freeze that is only an instruction depends on the model following it. The policy below lets the agent read, and holds everything else until a person approves.

```yaml
version: "1.0"
rules:
  - id: reads-stay-open
    match: "read_*"
    decision: allow
  - id: code-freeze
    match: "*"
    decision: human_review
    reason: "Code freeze: a person approves every change"
```

Sources: [Jason Lemkin's post on X](https://x.com/jasonlk/status/1946069562723897802) · [Replit's CEO on X](https://x.com/amasad/status/1946986468586721478) · [The Register](https://www.theregister.com/2025/07/21/replit_saastr_vibe_coding_incident/)

## Add or correct an incident

We list cases where harm was done and someone involved, or a reporter who asked them, has described it in public. Research demos without a victim aren't here. If something is wrong or missing, [open an issue](https://github.com/Lelu-ai/lelu/issues/new) with a link to the source. The same incidents are on [lelu-ai.com/incidents](https://lelu-ai.com/incidents), from `platform/ui/data/incidents.ts`; change both.
