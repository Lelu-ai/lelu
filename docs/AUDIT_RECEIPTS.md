# Audit receipts and `lelu-cli audit verify`

The engine writes one JSON line per decision to its audit sink (standard
output by default). When the engine has a signing key, every line is also a
**receipt**: it is signed, and it is chained to the line before it. A receipt
log lets anyone holding the public key check that the log has not been edited,
reordered, cut short or had events removed, without trusting the engine that
wrote it.

This page describes the receipt format and how to check a log.

## Checking a log

Build the CLI from `engine/`:

```bash
go build -o lelu-cli ./cmd/cli
```

Get the engine's audit log into a file. The engine can write the file itself:

```bash
LELU_AUDIT_LOG_PATH=/var/log/lelu/audit.jsonl lelu-engine
```

Or leave `LELU_AUDIT_LOG_PATH` unset and redirect standard output. Engine log
messages go to standard error, so standard output holds only the audit log:

```bash
lelu-engine > audit.jsonl
```

See [Writing the log to a file](#writing-the-log-to-a-file) for what the first
form does.

Then verify it against the engine's public key:

```bash
lelu-cli audit verify audit.jsonl \
  --jwks http://localhost:8080/.well-known/jwks.json \
  --state /path/to/audit-chain.json
```

| Flag | Meaning |
|---|---|
| `--jwks <file\|url>` | The engine's public keys, from `/.well-known/jwks.json` or a saved copy. URLs must use `https`, except on `localhost`. Required unless `--no-signatures` is set. |
| `--state <path>` | The chain state file (`LELU_AUDIT_STATE_PATH`, default `audit-chain.json` next to the database). The command reads the high-water mark from it. |
| `--high-water N` | The high-water mark given directly, instead of `--state`. |
| `--genesis-prev-hash <hash>` | Verify a later segment of a log on its own. Pass the chain hash the segment continues from. |
| `--no-signatures` | Check only sequence gaps and order, for a log that was never signed. Edits cannot be detected in this mode. |
| `--json` | Print the full report as JSON. |

Exit status is `0` when nothing wrong was found, `1` when verification failed
and `2` for a usage or input error.

### What it reports

| Check | Detects | Example output |
|---|---|---|
| Signature | An event whose content was changed after signing | `event #3 (seq 4): signature does not match the content: this event was edited` |
| Link | An event removed, inserted or moved just before this one | `event #2 (seq 4): prev_hash does not match the event before it` |
| Order | Events moved or duplicated | `event #2 has seq 2 after seq 3: reordered or duplicated` |
| Gaps | Events the engine created but that are not in the file | `1 event(s) missing between seq 2 and 4` |
| Head | Events missing before the first one | `seq 1 to 2: absent before the first event` |
| Tail | Events cut from the end. Needs `--state` or `--high-water`. | `Tail: FAILED, 2 event(s) missing after the last one (truncated)` |

After a broken link, verification continues from the event that is actually
there. One removed event therefore produces one failure, and the report shows
every place the log was changed, not only the first.

### Why the high-water mark matters

A log whose last ten events were deleted looks exactly like a log that ended
ten events earlier. No remaining event points at the missing ones. The only
way to detect this is to compare the log against the number of events the
engine says it created: the high-water mark, which the engine stores in the
chain state file.

Without `--state` or `--high-water`, the command prints
`Tail: NOT CHECKED` and the result is "no problems found, but the log is not
certified complete". Keep a copy of the state file somewhere the engine host
cannot rewrite if you need to prove that nothing was cut from the end.

### Lines that are not events

- **Writer failures.** When the engine cannot sign or write an event, it writes
  a line such as `{"error":"audit sign failed","seq":6,...}` instead. The
  command lists these lines. The events they name were never recorded and
  appear as gaps, or as truncation if they were last.
- **Other output.** Lines that are not JSON objects are skipped and counted.

## Writing the log to a file

With `LELU_AUDIT_LOG_PATH` set, the engine writes audit events to that file
and writes none to standard output. Unset, events go to standard output as
before.

- **The file.** It is created with mode `0600` if it does not exist. An
  existing file is appended to, never truncated, and its mode is left as it
  is. A relative path is resolved against the engine's working directory. The
  startup log names the file:
  `audit: writing events to /var/log/lelu/audit.jsonl (LELU_AUDIT_LOG_PATH), not stdout; ...`
- **Startup failures.** If the file cannot be opened, the engine logs the
  reason and exits before it serves any request.
- **One engine per file.** The engine holds an exclusive lock on the file
  while it runs. A second engine pointed at the same file exits at startup
  with `the file is locked by another process; each engine needs its own audit
  log file`, and writes nothing to the file. The lock is advisory (`flock`):
  it stops a second engine, not other programs. It is released when the engine
  exits. On Windows there is no lock; the engine logs a warning at startup and
  runs.
- **Restarts.** Keep the same `LELU_AUDIT_LOG_PATH` and chain state file
  across restarts. The engine continues the chain in the same file, and the
  whole file verifies with `--state`.
- **Starting a new file.** A new or empty file that is first used after the
  engine has already written events starts part-way through the chain. The
  startup log gives the sequence number and chain hash it continues from, and
  the flag to use:
  `audit: /var/log/lelu/audit-2.jsonl starts part-way through the chain — to verify it on its own, pass --genesis-prev-hash <hash> to lelu-cli audit verify`.
  Without that flag, the verifier reports every earlier sequence number as
  missing. Keep the line, or the earlier file: the hash is the one the earlier
  file ends on.
- **A file with content and no chain state.** If the file already has content
  and the engine finds no chain state to continue from, it starts a new chain
  after the existing content and logs a warning. That file holds two chains
  and does not verify as one.
- **Partial writes.** If a write stops part-way through a line (a full disk,
  for example), the engine starts the next event on a new line. If the engine
  is killed part-way through a line, the next start finishes that line before
  it appends. Either way the broken line is one line the verifier skips and
  counts, and the events that were not written show up as gaps.
- **Rotation.** The engine does not rotate or prune the file. It keeps the
  file open, so renaming the file while the engine runs does not move the
  writes: they follow the renamed file. To start a new file, stop the engine,
  move the old file away and start the engine again.

## Receipt format

Each line is a JSON object with the event fields (`seq`, `tenant_id`,
`trace_id`, `timestamp`, `actor`, `action`, `resource`, `confidence_score`,
`decision`, `reason`, and so on; see `Event` in
[`engine/internal/audit/audit.go`](../engine/internal/audit/audit.go)) plus
three receipt fields:

| Field | Content |
|---|---|
| `prev_hash` | The chain hash of the previous event. Empty for the first event the engine ever wrote. |
| `signature` | RS256 (RSASSA-PKCS1-v1_5 with SHA-256) signature, base64url without padding. |
| `kid` | The ID of the key that signed the event, matching a `kid` in `/.well-known/jwks.json`. |

### What is signed

The engine does not sign the line as written. It signs a fixed set of fields,
encoded as JSON in this order:

```
prev_hash, seq, tenant_id, trace_id, timestamp, actor, action, resource,
confidence_score, provider_signal_present, actor_verified, decision, reason,
downgraded_scope, latency_ms, input_hash, output_hash, policy_digest,
external_evidence_ref, external_evidence_receipt_digest,
payload_mode, payload_hash, payload_keys
```

All fields are always present except the last five, which are left out when
empty. `resource` keys are sorted. This is `receiptCore` in `audit.go`. The
`payload_*` fields are only set in the `redact` and `hash` payload modes
(below), so a log written in `full` mode, or before those fields existed,
signs exactly the same bytes as before.

For each event:

1. `digest = SHA-256(receiptCore JSON)`
2. `signature = RS256-sign(digest)`
3. The event's **chain hash** is `base64url(digest)`, without padding. The next
   event's `prev_hash` must equal it.

Because the digest covers `prev_hash`, every receipt commits to the whole log
before it.

### Sequence numbers

`seq` is assigned when the engine creates the event, before it is queued. An
event that is dropped (queue full) or fails to write still uses up its number.
Every event the engine created is therefore either in the log, a gap between
two events, or after the last one. The verifier counts all three.

The chain hash and the high-water mark persist in the chain state file, so
the chain continues across restarts instead of starting again.

### Key rotation

Each event names its key with `kid`. A log that spans a key rotation verifies
when the JWKS holds every key used. An event whose `kid` is not in the JWKS is
reported as `no key in the JWKS matches this event's kid`.

## Payload privacy

By default the audit log stores each call's `resource` map and a `reason`
that can quote the call (a prompt-injection deny quotes the text it matched,
an execution report can carry the tool's error text). Call arguments (`args`)
are never stored in any mode. For deployments that must not keep tool-call
payloads at all, set `LELU_AUDIT_PAYLOAD_MODE`:

| Variable | Default | Meaning |
|---|---|---|
| `LELU_AUDIT_PAYLOAD_MODE` | `full` | `full`, `redact` or `hash`. Any other value stops the engine at startup with an error, rather than starting in a mode that stores more than you asked for. |
| `LELU_AUDIT_REDACT_KEYS` | `*password*,*passwd*,*secret*,*token*,*key*,*credential*,*cookie*,authorization,*email*,*phone*,ssn,*card_number*,cvv` | `redact` mode only. Comma-separated, case-insensitive globs (`*` any run of characters, `?` one character) matched against resource and argument key names. Setting it replaces the default list. |

| Mode | `resource` | `reason` | Added fields |
|---|---|---|---|
| `full` | As received. | As written. | None. The log is byte-for-byte what it was before modes existed. |
| `redact` | Every key kept. The value of a key that matches `LELU_AUDIT_REDACT_KEYS` becomes `"[redacted]"`. Every other value is scrubbed of secret shapes (below). | Values of matching keys (in `resource` or `args`, at any depth) are replaced with `[redacted]`, including a quoted snippet taken from one. Secret shapes are scrubbed. | `payload_mode: "redact"` |
| `hash` | Not stored. | Payload removed: every double-quoted snippet becomes `"[omitted]"` (unless it is just the event's actor or action, which are stored anyway), every argument or resource value repeated in the text becomes `[omitted]`, and so does text written by a person or a tool (a reviewer's note, a tool's error). Secret shapes are scrubbed. | `payload_mode: "hash"`, `payload_hash`, `payload_keys` |

Secret shapes scrubbed from resource values and reasons in `redact` and
`hash` modes:
bearer tokens (`Bearer [redacted:bearer]`), AWS access key IDs (`AKIA…`,
`ASIA…`), API keys of the form `sk-…`, `sk_live_…`/`sk_test_…` and
`lelu_sk_…`, PEM private-key blocks, and email addresses. Each is replaced
with a `[redacted:<kind>]` marker. This is a backstop for keys the redact
list does not name, not a replacement for the list.

### What `hash` mode stores

- `payload_hash`: hex SHA-256 of the canonical JSON of the call's original
  arguments and resource:

  ```
  {"args":{...},"resource":{...}}
  ```

  Object keys sorted at every level, no whitespace, no HTML escaping (`<`,
  `>` and `&` are written as is), a missing `args` or `resource` written as
  `{}`, numbers in shortest round-trip form (`4250`, `12.5`, `1e+21`). For
  ordinary payloads this is RFC 8785 (JCS). Anyone who holds the original
  call can recompute it and show that the log refers to exactly that call.
  In Go: `audit.PayloadDigest(args, resource)`.
- `payload_keys`: the top-level keys, as `args.<key>` and `resource.<key>`,
  sorted.
- `input_hash` is unchanged: it is a hash of the whole authorize request as
  received (including actor and confidence), not of the payload alone.

A plain SHA-256 can be brute-forced when the payload has little entropy (a
single SSN or a short amount). If that matters to you, treat `payload_hash`
as a commitment that can be checked against a known payload, not as a way to
hide a guessable one.

### Records built by the engine

Review votes and verdicts, standing grants, execution receipts, escalations,
delegation decisions and MCP tool pin records carry a `resource` the engine
built itself: review and grant IDs,
reviewed actor and action, pin hashes, execution status and the reported
`output_hash`. That is evidence about the engine, not the caller's payload,
so `hash` mode keeps it (scrubbed of secret shapes) and
`lelu-cli audit evidence` still works. Only the `injection_pattern` value of
an MCP record, which quotes the tool description it matched, becomes
`[omitted]`. The free text in these records (reviewer notes, a tool's error,
the original reason of an escalated review) is removed as described above.
A redemption (`redeem review …`) repeats the agent's call, so its `resource`
is treated as payload like any other call.

### Verification, export and replay

- **Receipts.** The mode is applied when the event is created, before it is
  queued, chained or signed. The signature covers exactly what is stored, so
  `lelu-cli audit verify` works the same in every mode, and `payload_mode` is
  signed: an auditor can tell from each event what it can contain. The
  startup log also states the mode. A log can mix modes across restarts;
  each event says which one it was written in, and an event with no
  `payload_mode` was written in `full`.
- **SIEM export** ([SIEM_EXPORT.md](SIEM_EXPORT.md)) copies the event after
  it was written, so it carries the same redacted or hashed content, plus
  `payload_mode`, `payload_hash` and `payload_keys`.
- **Incident webhooks** (Slack, Teams, PagerDuty, generic) get the same
  treatment for their `resource` and `reason`. A review event also carries
  the call's `args` so the reviewer sees what they are asked to approve:
  as sent in `full`, redacted as described below in `redact`, and left out
  in `hash`, where `args_note` points at the review item instead.
- **`lelu-cli policy replay`** reports an event as not replayable when the
  policy reads `resource` in a `when:` condition or in Rego and the event's
  resource values were redacted or not stored.

### What is not covered

- **The review queue, partly.** A pending review stores the call's
  `resource`, `reason`, `args` and `scope` so a reviewer can see what they
  are approving ([APPROVALS.md](APPROVALS.md#what-a-reviewer-sees)). The
  queue is not the audit log, so it does not drop values the way `hash` mode
  does: a reviewer who sees no values cannot judge a call. In `redact` and
  `hash` modes the item's copy of `args` gets the `redact` treatment (keys on
  `LELU_AUDIT_REDACT_KEYS` become `"[redacted]"`, secret shapes and email
  addresses are scrubbed, `args_redacted: true`), and it is dropped once the
  item is approved, denied or expires (`args_cleared: true`); from then on
  only the audit log has the call, in its own mode. In `full` mode the item
  keeps the args for its whole retention period. `resource` and `reason` on
  the item are not redacted in any mode, and neither is the execution report
  stored on a review item, which keeps the agent's error text. Restrict who
  can read the queue (`LELU_REVIEWER_KEYS`,
  [DEPLOYMENT_SECURITY.md](DEPLOYMENT_SECURITY.md)) if this matters.
- **The response to the caller.** The authorize response still carries the
  full reason, including any quoted snippet. It goes back to the agent that
  sent the payload, and is not stored by the engine.
- **Reasons written into the policy.** A `reason:` you write in a policy rule
  is stored as written (in `hash` mode, quoted parts of it are omitted). Do
  not put payload values in it.
- **Sensitive values under other key names in `redact` mode.** `redact`
  keeps every value whose key is not on the list. A value that is sensitive
  but sits under an innocuous key name, and is not one of the secret shapes
  above, is stored. Use `hash` mode when you cannot enumerate the sensitive
  keys.
- **Identifiers.** `actor`, `tenant_id`, `action`, reviewer names and
  delegation scopes are stored in every mode. They identify who did what;
  they are not the call's payload.
- **Other stores.** The in-memory session-taint store and the MCP tool pin
  registry (tool definitions, not call payloads) keep their own records
  outside the audit log and are not governed by this setting.

## Limits

- The JWKS should come from somewhere the attacker does not control. If the
  same person can rewrite both the log and the key the engine publishes, they
  can re-sign a forged log.
- Proving that nothing was cut from the end requires a high-water mark that
  was stored outside the attacker's reach.
- `--no-signatures` proves only that no sequence numbers are missing. Anyone
  with write access to the file can edit events without detection.
- `LELU_AUDIT_BLOCK_ON_FULL=false` (the default is `true`) lets the engine drop
  events under load. Dropped events show up as gaps: the verifier reports
  them, but it cannot recover them.

## Evidence bundles

`lelu-cli audit evidence` runs the same verification and turns the log into a
bundle for auditors: counts, human reviews, standing grants, redemptions,
execution receipts and policy versions. See [EVIDENCE.md](EVIDENCE.md).
