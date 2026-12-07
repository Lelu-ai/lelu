# Lelu and the EU AI Act: logging and human oversight

**This page is not legal advice, and Lelu is not a compliance certification.**
Using Lelu does not make an AI system compliant with the EU AI Act. The Act's
obligations fall on the provider and the deployer of an AI system, and whether
they apply at all depends on whether the system is high-risk. What this page
does is map two of the Act's requirements for high-risk systems, record-keeping
(Article 12) and human oversight (Article 14), to Lelu features that can help
meet them, and say plainly where Lelu stops. Check the current text with your
own counsel before relying on any of it.

The Act is Regulation (EU) 2024/1689. Quotations below are paraphrased; read
the official text on [EUR-Lex](https://eur-lex.europa.eu/eli/reg/2024/1689/oj)
or the Commission's [AI Act Service Desk](https://ai-act-service-desk.ec.europa.eu/en/ai-act/article-14).

## When this applies

The high-risk obligations were originally due to apply from 2 August 2026. The
Digital Omnibus on AI, which the Council
[approved on 29 June 2026](https://www.consilium.europa.eu/en/press/press-releases/2026/06/29/artificial-intelligence-council-gives-final-green-light-to-simplify-and-streamline-rules/),
moves them to **2 December 2027** for stand-alone (Annex III) high-risk systems
and **2 August 2028** for high-risk AI embedded in products covered by Annex I
([European Parliament legislative train](https://www.europarl.europa.eu/legislative-train/package-digital-package/file-digital-omnibus-on-ai)).
Secondary sources report that the substance of Articles 12 and 14 did not
change, only the dates. Confirm the dates against the version published in the
Official Journal.

Harmonised standards that would give a presumption of conformity are still
drafts as of December 2026:
[prEN 18229-1](https://www.dinmedia.de/en/draft-standard/din-en-18229-1/402825863)
(AI trustworthiness framework, Part 1: Logging), which references
ISO/IEC 24970 (AI system logging), and prEN 18229-3 (human oversight). Nothing
on this page claims conformity with them.

## Article 12: record-keeping

**What it asks (paraphrased).** A high-risk AI system must technically allow
events to be recorded automatically (logs) over its lifetime, so that
situations that may present a risk or involve a substantial modification can
be identified, and so that post-market monitoring and the deployer's
monitoring of operation are possible. Separately, providers and deployers must
keep the logs under their control for an appropriate period, at least six
months unless other law says otherwise (Articles 19 and 26).

| What the article is after | What Lelu gives you | What you still have to do |
|---|---|---|
| Automatic recording of events | Every authorization decision, human review vote and verdict, standing grant, redemption, execution receipt, policy update and MCP tool check is written to the audit log automatically, with time, actor, action, decision, reason, policy digest and a hash of the request ([AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md)). | Route the engine's audit output to durable storage. Keep `LELU_AUDIT_BLOCK_ON_FULL` at its default, `true`: with `false`, events are dropped under load (drops are visible as sequence gaps, but they are still lost). |
| Logs that can be trusted later | Each event is signed (RS256) and hash-chained with a sequence number. `lelu-cli audit verify` detects edited, removed, reordered and (with the high-water mark) truncated events. | Keep the JWKS key id and the chain state file (`audit-chain.json`) somewhere the engine cannot rewrite. |
| Identifying risky situations | Denials, human reviews, injection blocks, MCP drift and typosquat flags, session-taint reviews and denial spikes are all distinct, searchable events. | Decide what you monitor and how. |
| Monitoring and post-market review | `lelu-cli audit evidence` builds a bundle from the log: verification result, counts, every review with its reviewers, grants, redemptions, execution receipts, policy versions ([EVIDENCE.md](EVIDENCE.md)). `lelu-cli policy replay` shows how a policy change would have decided past traffic ([POLICY_REPLAY.md](POLICY_REPLAY.md)). | Retain logs for the period the Act and other law require; Lelu does not manage retention. |

**Where Lelu's logs fall short.**

- They record a hash of each request, not its arguments, so the log proves
  *that* a specific payload was approved and run, not *what* it contained.
  If you need the content, log it yourself alongside the trace id.
- They cover the actions an agent asked Lelu about. Anything the agent did
  without asking, or through a path Lelu does not sit on, is not recorded.
- Some security events are not audited yet: failed authentication, rate-limit
  rejections, token mints, agent registry and vault events
  ([#117](https://github.com/Lelu-ai/lelu/issues/117)).
- Policy changes made by editing the file or by control-plane sync show up only
  as a new policy digest, not as their own event.
- Lelu logs Lelu's decisions. It does not log the AI system's own inputs,
  outputs or reasoning.

## Article 14: human oversight

**What it asks (paraphrased).** A high-risk AI system must be designed so that
natural persons can oversee it effectively while it is in use. The people
assigned to oversight must be able, as appropriate: to understand the system's
capacities and limits and monitor its operation; to stay aware of the tendency
to over-rely on its output (automation bias); to interpret its output; to
decide not to use it, or to disregard, override or reverse its output; and to
intervene or interrupt it through a "stop" button or a similar procedure that
brings it to a halt in a safe state. For certain remote biometric
identification systems, a decision must be verified by at least two people.

| Oversight measure | What Lelu gives you | Limits |
|---|---|---|
| Monitor operation | Decisions, pending reviews and audit events in real time; notifications to Slack, Teams or PagerDuty; escalation of reviews left pending (`LELU_REVIEW_ESCALATE_AFTER`). | Lelu shows what the agent asked to do, not the model's reasoning. |
| Interpret the output | Every decision carries a reason and the policy rule or gate that produced it. | The review item shows a fingerprint of the arguments, not the arguments themselves, so a reviewer cannot always see what they are approving (open gap; see the [threat model](THREAT_MODEL.md)). |
| Decide not to use, disregard or override | `human_review` holds an action until a person approves or denies it; the approval is bound to that exact call and redeemed once ([APPROVALS.md](APPROVALS.md)). Policy can deny or redirect actions outright. | Holding an action only works where an enforcement point obeys the decision: the plugin hook, `lelu-mcp proxy`, a gateway or code that checks it. |
| Two-person verification | Rules can require `approvals_required: N` distinct authenticated reviewers. | Needs `LELU_REVIEWER_KEYS`. Lelu does not decide which rules need it. |
| Intervene or stop | Change the policy to deny (takes effect on the next call); suspend or revoke an agent (`/v1/agents/{id}/suspend`, `DELETE /v1/agents/{id}`); revoke tokens and standing grants; switch the plugin to enforce mode. | There is no single "stop everything" command, and Lelu cannot halt an action that is already running or bring the AI system to a safe state. That is the system owner's design. |
| Automation bias | — | Not addressed. Standing grants reduce review fatigue but also reduce how often a person looks; set their TTLs with that in mind. |
| Oversight that cannot be bypassed | With `LELU_REVIEWER_KEYS` set, only a reviewer secret can resolve a review, and the reviewer's name comes from the secret. | Without it, any holder of the API key, including the agent, can resolve reviews. In the default single-key mode the agent's key can also change policy ([#127](https://github.com/Lelu-ai/lelu/issues/127)). |

## A short checklist for a deployment that wants this evidence

1. Put an enforcement point the model cannot skip in front of every action
   that matters (plugin hook, `lelu-mcp proxy`, gateway).
2. Set `LELU_REVIEWER_KEYS`, and give reviewer secrets to people, never to the
   agent.
3. Keep `LELU_AUDIT_BLOCK_ON_FULL=true` (the default) and send the engine's audit output
   straight to durable storage.
4. Keep `audit-chain.json` and the JWKS key id outside the engine's reach.
5. Run `lelu-cli audit verify` on a schedule, and `lelu-cli audit evidence`
   when someone asks for evidence.
6. Read [What Lelu does not do](../README.md#what-lelu-does-not-do) and the
   [threat model](THREAT_MODEL.md), and record which of those limits you accept.

## Sources

- Regulation (EU) 2024/1689 (Artificial Intelligence Act), [EUR-Lex](https://eur-lex.europa.eu/eli/reg/2024/1689/oj); Article 14 on the [AI Act Service Desk](https://ai-act-service-desk.ec.europa.eu/en/ai-act/article-14).
- Council of the EU, [press release, 29 June 2026](https://www.consilium.europa.eu/en/press/press-releases/2026/06/29/artificial-intelligence-council-gives-final-green-light-to-simplify-and-streamline-rules/).
- European Parliament, [Digital Omnibus on AI (legislative train)](https://www.europarl.europa.eu/legislative-train/package-digital-package/file-digital-omnibus-on-ai).
- DIN Media, [prEN 18229-1:2026, AI trustworthiness framework, Part 1: Logging](https://www.dinmedia.de/en/draft-standard/din-en-18229-1/402825863) (draft).
