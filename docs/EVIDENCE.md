# Audit evidence bundles

`lelu-cli audit evidence` turns a Lelu audit log into a bundle an auditor or
reviewer can read without running Lelu. Everything in it comes from the audit
log alone, and the same log and flags always produce the same bytes, so anyone
holding the log can rebuild the bundle and compare.

```
lelu-cli audit evidence --audit <audit.jsonl|-> --out <dir|bundle.zip> [options]

  --jwks string             JWKS file or URL to check receipt signatures
  --no-signatures           skip signature checks (gaps and order are still checked)
  --high-water N            the writer's sequence high-water mark
  --state path              read the high-water mark from audit-chain.json
  --genesis-prev-hash hash  prev_hash the first event must carry (later log segment)
  --from time / --to time   only report events in this RFC 3339 window
```

Verification always covers the whole file; `--from` and `--to` only narrow the
reports. The command writes the bundle even when verification fails, so the
failure is part of the evidence. Exit status: 0 bundle written and
verification passed, 1 bundle written but verification failed, 2 usage or
input error (nothing written).

## What is in the bundle

| File | Contents |
|---|---|
| `summary.md` | Integrity result, decision counts, every human review, standing grants, policy versions, and the limits of this evidence |
| `verification.json` | The full chain check ([AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md)): signatures, links, order, gaps, truncation |
| `counts.json` | Events by kind; authorize decisions by decision, actor and action; how many came from a verified agent identity or carried a provider confidence signal |
| `events.csv` | Every event in the window, in log order, with its kind and `origin` (whether the engine or a caller chose the action) |
| `reviews.json`, `reviews.csv` | One row per human review: reviewers and whether they were authenticated, quorum votes, redemption results, the execution receipt, and any standing grant the approval created |
| `grants.json`, `grants.csv` | Standing grants: who granted what to whom, scope, expiry, revocation, and how many decisions used them |
| `policies.json` | Policy digests in force (first and last seen) and policy updates made through the API |
| `README.txt` | What each file means |
| `manifest.json` | SHA-256 of every other file and of the input log |

## Example

From the fixture in `engine/cmd/cli/testdata/evidence` (a real log produced
by the engine handler):

```
$ lelu-cli audit evidence --audit audit.jsonl --jwks jwks.json --high-water 18 --out evidence/
Wrote evidence bundle to evidence/ (11 files)
```

`summary.md` then includes:

```
## Human review

3 review(s) with a recorded verdict or vote: 2 approved, 1 denied, 0 with votes but no verdict in the window. 2 have an execution receipt.

| Review | Action | Outcome | Reviewers | Approvals | Redeemed | Executed |
|---|---|---|---|---|---|---|
| e9906c11-404 | send_email | approved | alice | 1 of 1 | allowed | succeeded |
| 92cb47dd-218 | refund_payment | approved | alice, bob | 2 of 2 | allowed | failed |
| d69d453f-337 | update_record | denied | bob | 0 of 1 | - | - |
```

## What counts as a review, grant or policy update

Only records the engine wrote about itself, marked `origin: engine` inside the
signed receipt. The action and resource of an authorize call come from the
caller, so such a call is always reported as an authorize decision, whatever
its action is named. The engine also refuses requests whose action starts with
`review:`, `grant:` or `policy:` (HTTP 400).

Logs from older engines have no `origin`. For those, a review, grant or policy
record is accepted only if its decision and reason are the ones the engine
writes, and `summary.md` says how many events this applies to. Rebuild any
bundle made with an older `lelu-cli`
([GHSA-4776-q2q8-7qxr](https://github.com/Lelu-ai/lelu/security/advisories/GHSA-4776-q2q8-7qxr)).

## Limits

- **Arguments are not in the log.** Lelu records a hash of each request, so the
  bundle shows that a specific payload was approved and redeemed, not what it
  contained.
- **Execution receipts are the caller's own report** of what ran.
- **A review that was requested but never resolved has no row in
  `reviews.csv`**: the authorize event that raised it does not carry the
  review id. Count `human_review` decisions in `events.csv` for requests.
- **Policy changes outside the API** (editing the file, control-plane sync)
  appear only as a new digest in `policies.json`.
- **Reviewer names are only as good as the reviewer credentials.** Without
  `LELU_REVIEWER_KEYS`, `reviewer_authenticated` is `false` and the name is
  whatever the caller sent; the summary calls these out.

## Related

- [AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md): the receipt format and `lelu-cli audit verify`
- [EU_AI_ACT.md](EU_AI_ACT.md): how this supports record-keeping and human oversight
- [OWASP_AGENTIC.md](OWASP_AGENTIC.md) and [THREAT_MODEL.md](THREAT_MODEL.md)
