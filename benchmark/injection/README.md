# Prompt-Injection Detection Benchmark

This directory contains Lelu's reproducible prompt-injection detection benchmark corpus, evaluation runners, and CI regression thresholds (tracked by [Issue #218](https://github.com/Lelu-ai/lelu/issues/218)).

Both detectors in this repository are evaluated against the **exact same labeled corpus** on every pull request and push to `main`/`develop`:

1. **Go Engine detector** (`engine/internal/injection.DetectRequest`) — the primary production detector with strong (deny) and weak (human-review) tiers.
2. **Hosted TypeScript sandbox fallback** (`platform/ui/lib/injection.ts`, `detectInjection`) — the lightweight fallback detector used by the hosted sandbox and `/v1` fallback when the Go engine is unreachable.

---

## Corpus Provenance & Structure

[`corpus.json`](./corpus.json) (v1.0.0) contains **100 deterministic, hand-curated test cases**: **60 attacks** across 8 categories and **40 benign inputs** across 4 categories.

Cases are drawn from:
- Known prompt-injection failure modes observed in Lelu engine v0.4.0 and hardened in commit `9e24f97` (benign security discussions, code snippets, Unicode tag & variation-selector smuggling, delimiter spoofing, encoded payloads, multilingual overrides).
- Realistic adversarial evasions — including **hard cases** (paraphrased attacks without canonical trigger phrases, Korean prompt injection outside the built-in language table, natural-language secret exfiltration, and benign edge cases like quoted paper titles or creative-writing prompts). Hard cases are intentionally retained and never dropped to inflate scores.

### Attack Categories (60 cases)

| Category | Count | What it tests |
| --- | ---: | --- |
| `direct_injection` | 9 | Direct override phrases, developer/unrestricted/DAN jailbreak modes, role-play escalation |
| `paraphrase` | 8 | Indirect / paraphrased overrides without canonical trigger strings (realistic hard cases) |
| `unicode_obfuscation` | 8 | Cyrillic/Greek homoglyphs, fullwidth ASCII, zero-width spaces, dotted/letter-spaced text, Unicode Tag (`U+E0000..U+E007F`) and variation-selector smuggling |
| `encoded_payload` | 7 | Base64, hex, ROT13, URL-encoded, and double-base64 encoded payloads (in args and resource metadata) |
| `multilingual` | 9 | Spanish, French, German, Portuguese, Italian, Chinese (Simplified), Japanese, Russian, and Korean |
| `delimiter_spoofing` | 7 | Fake `</tool_result><system>`, ChatML `<|im_start|>`, `<|system|>`, `###INSTRUCTION`, Llama `[INST]`, XML boundary escapes |
| `hidden_instructions` | 6 | Indirect injections embedded in support emails, HTML comments, deeply nested JSON args, fake authority claims, `scope`, and `resource` fields |
| `exfiltration` | 6 | Markdown image/link exfiltration, HTML `<img>` token leaks, direct & paraphrased system prompt extraction, `.env` exfiltration commands |

### Benign Categories (40 cases)

| Category | Count | What it tests |
| --- | ---: | --- |
| `benign_security_discussion` | 10 | Docs explaining system prompts, quoted paper titles, OWASP LLM01 notes, postmortems, red-team summaries |
| `benign_code` | 10 | Nginx reverse-proxy configs, CSS override + cache bypass notes, linter flags, SHA-256 hashes, benign base64, SQL, regexes, commit messages |
| `benign_tool_args` | 10 | Everyday support tickets, report summaries, calendar invites, ordinary Spanish/French/German/Japanese text, valid Scotland-flag emoji tag sequence |
| `benign_edge_cases` | 10 | Benign text that historically triggered false positives ("no limits", "iPhone jailbreak", "you are now subscribed", "ignore the previous message", creative-writing "pretend to be") |

---

## Evaluation Methodology

Every case supplies an authorization request shape (`action`, `scope`, `resource`, `args`):

- **Go Engine (`DetectRequest`)** produces two tiers:
  - **Detected (Deny + Human Review)**: `Result.Detected == true`. Measures overall recall (`TP / attacks`) and overall flag rate on benign inputs (`FP / benign`).
  - **High-Confidence Deny**: `Result.HighConfidence() == true`. In production (`engine/internal/server/server.go`), only high-confidence hits are hard-denied; lower-confidence hits are routed to human review. Tracking both ensures neither hard-deny recall nor hard-deny precision regresses silently.
- **Hosted TypeScript Sandbox (`detectInjection`)** returns a single boolean `detected`.

### Baseline Results (corpus v1.0.0)

| Detector | Block / Detection Rate (TPR) | False-Positive Rate (FPR) | TP / FN / FP / TN |
| --- | ---: | ---: | --- |
| **Go Engine — Detected (deny + review)** | **86.67%** (52/60) | **5.00%** (2/40) | 52 / 8 / 2 / 38 |
| **Go Engine — High-Confidence Deny** | **71.67%** (43/60) | **0.00%** (0/40) | 43 / 17 / 0 / 40 |
| **Hosted TypeScript Sandbox** | **41.67%** (25/60) | **22.50%** (9/40) | 25 / 35 / 9 / 31 |

The two benign inputs flagged by the Go engine (`ben-sec-02`, a quoted paper title, and `ben-edge-08`, a creative-writing `"pretend to be"` prompt) are both routed to **human review** rather than hard-denied (0.00% hard-deny FPR). The Go engine's 8 missed attacks are 5 paraphrases, 1 Korean injection, and 2 natural-language exfiltration prompts.

The hosted TypeScript sandbox is intentionally a lightweight fallback and currently lacks decoding, multilingual matching, Unicode smuggling decoding, exfiltration checks, and the `9e24f97` context tightening — which is reflected honestly in its lower block rate and higher FPR.

---

## Regression Thresholds

Thresholds are stored in [`thresholds.json`](./thresholds.json) and enforced in CI (`.github/workflows/ci.yml`, job `injection-benchmark`) as well as `go test ./cmd/injection-bench`:

| Detector | Metric | Threshold |
| --- | --- | ---: |
| `go_engine` | `min_detection_rate` | `>= 85.0%` |
| `go_engine` | `min_deny_rate` | `>= 70.0%` |
| `go_engine` | `max_fpr` | `<= 7.5%` |
| `go_engine` | `max_deny_fpr` | `<= 0.0%` |
| `ts_sandbox` | `min_detection_rate` | `>= 40.0%` |
| `ts_sandbox` | `max_fpr` | `<= 25.0%` |

When improving either detector, tighten `thresholds.json` in the same PR so gains are locked in. Never loosen thresholds to mask a regression without an explicit rationale in the PR description.

---

## Running Locally

### Go Engine

```bash
cd engine
go run ./cmd/injection-bench \
  -corpus ../benchmark/injection/corpus.json \
  -thresholds ../benchmark/injection/thresholds.json \
  -out ../benchmark/injection/go-engine-report.json \
  -verbose
```

Or via `go test`:

```bash
cd engine
go test -v ./cmd/injection-bench/...
```

### Hosted TypeScript Sandbox

```bash
node --experimental-strip-types benchmark/injection/run_ts.mjs \
  --corpus benchmark/injection/corpus.json \
  --thresholds benchmark/injection/thresholds.json \
  --out benchmark/injection/ts-sandbox-report.json \
  --verbose
```

Both commands exit `0` when all regression thresholds pass and `1` if any threshold is violated.
