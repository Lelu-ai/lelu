# Audit receipts and `lelu-cli audit verify`

The engine writes one JSON line per decision to its audit sink (standard
output by default). When the engine has a signing key, every line is also a
**receipt**: it is signed, and it is chained to the line before it. A receipt
log lets anyone holding the public key check that the log has not been edited,
reordered, cut short or had events removed, without trusting the engine that
wrote it.

This page describes the receipt format and how to check a log.

## Checking a log

Download `lelu-cli-<os>-<arch>` from the
[engine releases](https://github.com/Lelu-ai/lelu/releases) (attached to
releases after 0.4.9, listed in `SHA256SUMS.txt`), or build it from `engine/`:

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

For the engine `npx lelu-mcp start` runs, the keys stay in
`~/.lelu/jwks.json` after it exits, and the state file is
`~/.lelu/audit-chain.json`.

| Flag | Meaning |
|---|---|
| `--jwks <file\|url>` | The engine's public keys, from `/.well-known/jwks.json` or a saved copy. URLs must use `https`, except on `localhost`. Required unless `--no-signatures` is set. |
| `--state <path>` | The chain state file (`LELU_AUDIT_STATE_PATH`, default `audit-chain.json` next to the database). The command reads the high-water mark from it, and fails if the file belongs to another log. See [Several engines](#several-engines-on-one-directory). |
| `--high-water N` | The high-water mark given directly, instead of `--state`. |
| `--genesis-prev-hash <hash>` | Verify a later segment of a log on its own. Pass the chain hash the segment continues from. |
| `--checkpoints <file\|url>` | Signed checkpoints held outside the engine. Reports truncation and rewrites against them, and the last proven event. Needs `--jwks`. See [Checkpoints](#checkpoints). |
| `--no-signatures` | Check only sequence gaps and order, for a log that was never signed. Edits cannot be detected in this mode. |
| `--json` | Print the full report as JSON. |

Exit status is `0` when nothing wrong was found, `1` when verification failed
and `2` for a usage or input error.

### Several engines on one directory

A chain state file describes one engine's log. An engine locks its file while
it runs. If the default `audit-chain.json` is in use, the next engine takes
`audit-chain-2.json`, then `audit-chain-3.json`, and logs which one; pass that
file to `--state` for that engine's log. If you set `LELU_AUDIT_STATE_PATH`
and another engine holds that file, the engine waits 10 seconds for it and
then exits.

`audit verify` and `audit evidence` check that the last event the state file
names is in the log. If it isn't, the result is `FAILED`: the file's
high-water mark is another log's and can't show whether events were deleted
from the end of this one. Logs written by two engines up to 0.4.8 sharing one
directory can fail this way, because only the engine that wrote last left its
state behind. The other engine's log can't be certified complete.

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
cannot rewrite if you need to prove that nothing was cut from the end, or
publish [checkpoints](#checkpoints), which the engine sends out of reach as
it runs.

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

## Checkpoints

Signatures and the hash chain prove that a log was not changed relative to
itself. They cannot stop someone who holds the engine's signing key: they can
edit or cut the tail of the log, re-sign everything after the change, and the
chain verifies again. A **checkpoint** closes that gap. Every N events or T
seconds the engine signs a commitment to the log so far and sends it outside
the engine. A checkpoint that has already left cannot be re-signed along with
the log, so anyone holding it can later prove the log still contains exactly
what the engine committed to.

### Turning them on

Checkpoints are off until you give them a destination. A checkpoint is only
worth something somewhere the engine's operator cannot rewrite it, so the
engine does not invent a default location for them.

| Variable | Default | Meaning |
|---|---|---|
| `LELU_AUDIT_CHECKPOINT_PATH` | unset | Append-only JSONL file of checkpoints. Created `0600`, appended to across restarts, and locked like the audit log file. It must not be the audit log file. Put it on storage the engine host cannot rewrite (a different host, a mount with append-only or object-lock semantics), or ship it off the host as it is written. |
| `LELU_AUDIT_CHECKPOINT_URL` | unset | Webhook: each checkpoint is `POST`ed on its own as `application/json`. Requires https unless the host is loopback or `LELU_SIEM_ALLOW_HTTP=true`. Delivery is in the background and retried (3 retries with backoff on network errors, 408, 429 and 5xx); a checkpoint that still fails is counted and logged. Uses `LELU_SIEM_TIMEOUT` and `LELU_SIEM_INSECURE_SKIP_VERIFY`. |
| `LELU_AUDIT_CHECKPOINT_HEADERS` | unset | Extra webhook headers, `k1=v1,k2=v2` with URL-encoded values, for example `Authorization=Bearer%20<token>`. Never logged. |
| `LELU_AUDIT_CHECKPOINT_EVERY` | `1000` | Make a checkpoint after every N events. `0` turns this trigger off. |
| `LELU_AUDIT_CHECKPOINT_INTERVAL` | `60s` | Make a checkpoint when this much time has passed since the last one and new events were written. `0` turns this trigger off. |

Whichever trigger comes first wins, and the engine also makes a checkpoint at
shutdown. With the defaults, someone holding the key can rewrite at most about
a minute (or 1,000 events) of history before a checkpoint covers it, and the
cost is one extra signature per thousand events. An invalid value stops the
engine at startup. The startup log says where checkpoints go:
`audit: signed checkpoints every 1000 events or 1m0s to /mnt/worm/checkpoints.jsonl (LELU_AUDIT_CHECKPOINT_PATH)`.

A checkpoint is made only after the events it covers have been written and
synced to the audit sink, so a crash cannot leave a checkpoint pointing at
events that were never stored. A failing checkpoint destination never affects
the audit log or a decision.

### Format

One JSON object per checkpoint:

```json
{"type":"lelu.audit.checkpoint.v1","seq":1000,"head_hash":"q3J…","tree_size":1000,
 "merkle_root":"0Xc…","first_seq":1,"time":"2026-12-12T10:00:00Z",
 "kid":"x1Yb…","signature":"Kf9…"}
```

| Field | Meaning |
|---|---|
| `seq`, `head_hash` | The last event covered: its sequence number and chain hash (the `prev_hash` of the event after it). |
| `tree_size`, `merkle_root` | How many events the tree covers, and the root of an [RFC 6962](https://www.rfc-editor.org/rfc/rfc6962#section-2.1) Merkle tree over them. |
| `first_seq` | The sequence number of the tree's first event. `1` for a chain the engine started; later when the tree started after the chain did (an engine upgraded from a version without checkpoints). |
| `time` | When the checkpoint was made. |
| `kid`, `signature` | RS256, with the same key as the receipts, over the SHA-256 of the JSON of every other field in the order shown. `type` is signed too, so a checkpoint signature cannot be passed off as a receipt signature. |

The Merkle tree follows RFC 6962 §2.1. A leaf is
`SHA-256(0x00 || d)`, where `d` is the event's 32-byte chain digest (the
SHA-256 its receipt signature signs); an interior node is
`SHA-256(0x01 || left || right)`. Leaves are the signed events in the order
they were written, so dropped events (sequence gaps) are not leaves, and
`tree_size` can be smaller than `seq`. Hashes are unpadded base64url, like
chain hashes. The engine keeps the tree's compact state (one hash per set bit
of the tree size) in the chain state file, so the tree continues across
restarts.

### Checking a log against checkpoints

```bash
lelu-cli audit verify audit.jsonl \
  --jwks http://localhost:8080/.well-known/jwks.json \
  --checkpoints /mnt/worm/checkpoints.jsonl
```

`--checkpoints` also takes an `https` URL (or `http` on `localhost`). For each
checkpoint, the command checks its signature, finds the tree's first event in
the log, recomputes the Merkle root over `tree_size` events from there and
checks that the last of them is the event the checkpoint names.

| Result | Meaning |
|---|---|
| `ok` | The log contains exactly the events the checkpoint committed to. |
| `TRUNCATED` | The log has fewer events than the checkpoint covers. Events were cut from the end, even if the chain verifies. |
| `REWRITTEN` | The log has enough events, but not the ones the checkpoint committed to. The report narrows the change down: `changed: an event after seq 4000, up to seq 5000`, from the newest earlier checkpoint that still matches. |
| `bad_signature` | The checkpoint does not verify against the JWKS. It proves nothing. |
| `tree_start_missing` | The log does not contain the tree's first event: the head was cut, or the file is a later segment. |

Any of the last four fails the run (exit `1`). The report ends with the last
proven event:
`Last proven event: seq 5000 (tree size 5000); 37 event(s) after it are not yet covered by a checkpoint`.
Everything up to that event is the event the engine committed to before the
checkpoint left it. Events after it are protected only by the chain until the
next checkpoint. With `--json`, the per-checkpoint results are under
`checkpoint_report`.

### Proving one event

An inclusion proof shows that one event is in the log a checkpoint committed
to, without handing over the log. It is about 20 hashes for a million events.

```bash
lelu-cli audit prove audit.jsonl --seq 4242 \
  --checkpoints /mnt/worm/checkpoints.jsonl --jwks jwks.json --out proof-4242.json
```

By default the proof is against the newest checkpoint that covers the event;
`--tree-size N` picks a specific one, for example the one the other party
already holds. The command refuses to write a proof when the log no longer
matches the checkpoint. The proof file holds the event, its position, the
hashes and the checkpoint.

The other party checks it with the engine's public key alone:

```bash
lelu-cli audit verify-proof proof-4242.json --jwks jwks.json \
  --checkpoints checkpoints-we-hold.jsonl
```

This checks the checkpoint's signature, the event's receipt signature, and
that the event and the hashes reproduce the checkpoint's root. Pass
`--checkpoints` with checkpoints obtained independently (from the webhook
receiver or the checkpoint store, not from the party presenting the proof):
the proof's checkpoint must be one of them. Without it, a key holder could
make up a checkpoint for the occasion.

### What checkpoints do not cover

- Events after the newest checkpoint. Lower `LELU_AUDIT_CHECKPOINT_EVERY` or
  `LELU_AUDIT_CHECKPOINT_INTERVAL` to shrink that window.
- A destination the attacker also controls. A checkpoint file on the engine
  host's own disk can be rewritten together with the log; it only helps once
  it is copied somewhere else.
- Consistency proofs between two checkpoints (RFC 6962 §2.1.2) are not
  produced. A verifier with the log does not need them: every checkpoint is
  checked against the log directly.
- Object storage with a retention lock and a public transparency log (for
  example Sigstore Rekor) are not built in. The webhook can feed either.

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
guidance, downgraded_scope, latency_ms, input_hash, output_hash, policy_digest,
external_evidence_ref, external_evidence_receipt_digest,
payload_mode, payload_hash, payload_keys, origin,
actor_method, actor_issuer, delegation_chain,
task_alignment, decision_path, source, enforced, shadow_mode, review_id
```

All fields are always present except `guidance` and the last fifteen, which are
left out when empty. `resource` keys are sorted. This is `receiptCore` in `audit.go`. The
`payload_*` fields are only set in the `redact` and `hash` payload modes
(below), so a log written in `full` mode, or before those fields existed,
signs exactly the same bytes as before.

`origin` is `engine` for a record the engine wrote about something it did (a
review verdict, a grant, a policy update) and `caller` for a decision about a
call whose `action` and `resource` came from a request. Read it before
trusting an event's `action`: only an `engine` event named `review:approve` is
an approval. Logs written before the field existed do not have it and verify
as before. A log that has it needs a `lelu-cli` at least as new as the engine
that wrote it; an older one reports bad signatures.

`guidance` is what a deny rule told the agent to do instead
([POLICIES.md](POLICIES.md#block-with-guidance-a-nudge)). A log that has it
needs a `lelu-cli` at least as new as the engine that wrote it.

`shadow_mode` is `true` when the engine ran with `LELU_MODE=shadow`: `decision`
is what enforcement would have done, and the call was let through. `review_id`
is the review a held call waited on. The `review:approve` or `review:deny`
event about it has the same `review_id` in its `resource`, with the
`payload_fingerprint` of the call that was decided. A log with either field
needs a `lelu-cli` at least as new as the engine that wrote it.

`actor_method` says how a verified actor was proven: `oidc` (a token from a
trusted issuer, whose `iss` is `actor_issuer`), `registry` (an engine agent
token) or `agent_key`. Both are empty for an unverified actor, so events
without a verified identity sign the same bytes as before
([AGENT_IDENTITY.md](AGENT_IDENTITY.md)).

`delegation_chain` lists who a call was made for and through whom: the user
(from a verified `X-Lelu-User-Token` or the claimed `acting_for`), the agents
named in the user token's `act` claim, the agents that delegated the call, and
the calling agent, each with `role`, `id`, `issuer`, `verified` and `source`.
An agent that delegated the call also has the `token_id` of the delegation
([DELEGATION.md](DELEGATION.md)); a log with one needs a `lelu-cli` at least as
new as the engine that wrote it. The chain is left out when the call names no
user and isn't delegated ([ON_BEHALF_OF.md](ON_BEHALF_OF.md)).

`source` and `enforced: false` mark an event imported from another system's
log ([HOSTED_ASSISTANT_COMPLIANCE.md](HOSTED_ASSISTANT_COMPLIANCE.md)). Both
are left out of every decision Lelu makes. `lelu-cli import` does not sign the
events it writes.

The engine signs each event as it reads back from its log line, so a field the
line leaves out is signed with its empty value: an empty `resource` as `null`,
a zero `confidence_score` as `0`. Engines up to 0.4.7 could sign an empty
`resource` object as `{}`, or a negative zero `confidence_score` as `-0`,
without storing either, and `audit verify` then reported an untouched event as
edited. When such an event doesn't match as stored, the verifier also tries
those two forms, so logs from those engines verify without being changed.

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

## Hosted cloud logs

The hosted cloud (`platform/ui`) keeps its audit events in Postgres, not in a
log file, but writes each one as a receipt in the format above, so an export
is checked with the same `lelu-cli audit verify`.

```bash
curl -sS -D headers.txt -H "Authorization: Bearer $LELU_API_KEY" \
  https://lelu-ai.com/api/v1/audit/export > hosted-audit.jsonl
lelu-cli audit verify hosted-audit.jsonl \
  --jwks https://lelu-ai.com/api/v1/audit/jwks \
  --high-water "$(grep -i '^x-lelu-audit-head-seq' headers.txt | tr -dc 0-9)"
```

An account older than hosted signing starts with unsigned events, and the check
reports each one and then the sequence number where signing begins. Hosted
signing was turned on on 24 December 2026. If the unsigned events are all from
before that, add `--unsigned-before N` with that number. Their links are still
checked, and the first signed event covers them, so an edit made since signing
began shows.

How a hosted event maps onto a receipt:

- **One chain per account.** `tenant_id` is the account's user id (`sandbox`
  for the shared sandbox), and `seq` counts that account's events only, from
  1, with no gaps. The table-wide `id` the Audit Query API pages by is not
  part of the receipt.
- **Hosted-only columns are in `resource`**, which is signed: `mode`, `rule`,
  and, when set, `key_id` and `policy_name`. `origin` is `caller`;
  `actor_verified` and `downgraded_scope` are always empty.
- **Values are signed as stored**: `confidence_score` rounded to three
  decimals (the column is `NUMERIC(4,3)`), `timestamp` to the millisecond,
  and a missing `provider_signal_present` as `false`.

`GET /api/v1/audit/export` (an API key, or the dashboard session) returns the
caller's chained events oldest first, one receipt per line, up to the chain
head when the request started. Response headers: `X-Lelu-Audit-Head-Seq` and
`X-Lelu-Audit-Head-Hash` (the head; pass the seq as `--high-water`),
`X-Lelu-Audit-Chain-Id`, and `X-Lelu-Audit-Signing` (`enabled; kid=...` or
`disabled; reason=...`). `after_seq=N` exports only later events; verify such
a segment with `--genesis-prev-hash` set to the `hash` of event N from your
previous export. An account on a plan with limited audit history gets that
history only, so pass the first line's `prev_hash` as `--genesis-prev-hash`.
`GET /api/v1/audit` also returns `chain_id`, `seq`, `prev_hash`, `hash`,
`signature` and `kid` on each event, and `integrity` on the page.

What it does and does not prove: an edited event fails its signature, a
removed one leaves a gap and a broken link, reordered ones break links, and
events cut from the end show against `--high-water`. The head seq comes from
the same server, though: someone able to rewrite the database could cut the
newest events and the head together. Keeping your own exports closes that:
the chain you already hold must continue unchanged into the next export.

### Hosted operator setup

- `LELU_AUDIT_SIGNING_KEY`: an RSA private key (2048 bits or more), PEM. A
  PEM with `\n` escapes, or base64 of the whole PEM, also works. The `kid` is
  derived from the public key as in the engine. Unset or unusable, events are
  still numbered and chained but not signed; the API (`integrity`), the export
  header and the dashboard say so, and an unusable key is logged once.
  Authorize calls never fail because of it.
- `LELU_AUDIT_RETIRED_PUBLIC_KEYS`: the public keys (PEM, one after another)
  of keys used before. `/api/v1/audit/jwks` serves the current key and these.
  To rotate, move the old key's public half here, then set the new private
  key; events signed with the old key stay verifiable.

Events written before the chain existed (rows from before this change) keep
`seq`, `prev_hash`, `hash`, `signature` and `kid` empty. They are listed by the
API with `seq: null` and left out of the export; each account's chain starts
at `seq` 1 with its first event after the upgrade.

Appends are safe under parallel writes: each append runs in one transaction
that locks the account's row in `lelu_audit_chain_heads` (`SELECT ... FOR
UPDATE`), numbers and links the event from the head, inserts it and moves the
head. A second append for the same account waits; other accounts do not. A
failed append rolls back and uses no number, and a unique index on
`(chain_id, seq)` refuses a fork.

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

`guidance` is cleaned the same way as `reason`.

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
- Proving that nothing was cut from the end requires a high-water mark or
  [checkpoints](#checkpoints) stored outside the attacker's reach. Someone
  holding the signing key can rewrite and re-sign the log after the newest
  checkpoint they cannot reach.
- `--no-signatures` proves only that no sequence numbers are missing. Anyone
  with write access to the file can edit events without detection.
- `LELU_AUDIT_BLOCK_ON_FULL=false` (the default is `true`) lets the engine drop
  events under load. Dropped events show up as gaps: the verifier reports
  them, but it cannot recover them.

## Evidence bundles

`lelu-cli audit evidence` runs the same verification and turns the log into a
bundle for auditors: counts, human reviews, standing grants, redemptions,
execution receipts and policy versions. See [EVIDENCE.md](EVIDENCE.md).
