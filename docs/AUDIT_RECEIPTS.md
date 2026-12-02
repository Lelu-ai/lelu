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

Capture the engine's audit output to a file. Engine log messages go to
standard error, so standard output holds only the audit log:

```bash
lelu-engine > audit.jsonl
```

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
external_evidence_ref, external_evidence_receipt_digest
```

All fields are always present except the last two, which are left out when
empty. `resource` keys are sorted. This is `receiptCore` in `audit.go`.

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

## Limits

- The JWKS should come from somewhere the attacker does not control. If the
  same person can rewrite both the log and the key the engine publishes, they
  can re-sign a forged log.
- Proving that nothing was cut from the end requires a high-water mark that
  was stored outside the attacker's reach.
- `--no-signatures` proves only that no sequence numbers are missing. Anyone
  with write access to the file can edit events without detection.
- `LELU_AUDIT_BLOCK_ON_FULL=false` (the current default) lets the engine drop
  events under load. Dropped events show up as gaps: the verifier reports
  them, but it cannot recover them.

## Evidence bundles

`lelu-cli audit evidence` runs the same verification and turns the log into a
bundle for auditors: counts, human reviews, standing grants, redemptions,
execution receipts and policy versions. See [EVIDENCE.md](EVIDENCE.md).
