---
description: What Lelu caught — current mode, risky actions it stopped (or would have, in shadow mode), and the latest ones
allowed-tools: Read, Grep
---

Show the user what Lelu has been doing. Use only the Read and Grep tools.

The data directory is `.lelu/claude-plugin` in the user's home directory, unless the user set `LELU_DATA_DIR` (or `LELU_HOME`) to another folder. Use the full path, with the home directory written out. If the files below are not there and the user may have moved the data directory, ask them where it is rather than guessing.

The ledger (`ledger.jsonl` in the data directory) logs every tool call and can be large, so **do not read the whole file**. Instead:

- Mode: Read `mode` in the data directory. Lelu ignores case and whitespace in this file: `enforce` (or `Enforce`, `ENFORCE`, with spaces or a newline) means enforce, and `shadow` means shadow. A missing file means shadow, the default. **Anything else, including an empty file, is not recognised**: Lelu runs in shadow mode and blocks nothing.
- Totals: Grep the ledger in count mode, once for each pattern. The ledger keeps entries from both modes, so count them separately and never add them together:
  - every checked call: `^`
  - blocked: `"outcome":"deny".*"shadow":false`
  - asked: `"outcome":"ask".*"shadow":false`
  - would have been blocked: `"outcome":"deny".*"shadow":true`
  - would have asked: `"outcome":"ask".*"shadow":true`
  - of those, only because Lelu has no rule for the tool: `"outcome":"ask".*"rule":"unknown-tool".*"shadow":true`
  - of those, really asked, in shadow mode too: `"outcome":"ask".*"rule":"self-protection".*"shadow":true`
- The latest catches: Grep the ledger in content mode with line numbers for `"outcome":"(deny|ask)"`, and keep the last 5 lines of the result.

Each line looks like `{"ts":"...","tool":"Bash","command":"...","file_path":"...","path":"...","glob":"...","url":"...","outcome":"deny","rule":"recursive-force-delete","reason":"...","shadow":true}`. `path` and `glob` are what a `Grep` or `Glob` call searched. `"shadow":true` means Lelu was in shadow mode: it only recorded the decision and let the call through, except for a `self-protection` ask, which asks in shadow mode too.

Then reply briefly:

1. **Mode** — shadow (records, blocks nothing) or enforce (blocks and asks). If the mode file holds a value Lelu does not recognise, say so explicitly: show the value, say Lelu is in shadow mode because of it, and tell the user to run `/lelu:enforce` (or `/lelu:shadow`) to set it.
2. **What it caught** — whatever the mode is now, report what happened in enforce mode and in shadow mode separately, and leave out a mode with nothing caught. For example: "Checked 1,240 tool calls. In enforce mode: 21 blocked, 4 asked you. In shadow mode, where the calls went ahead: 18 would have been blocked and 7 would have asked you (5 of them tools Lelu has no rule for)." Take `self-protection` asks out of the "would have asked" number and report them as asked. An `ask` entry says Lelu asked, not what the user answered, so don't say a call was approved or refused.
3. **Latest catches** — a compact table of up to 5: time, mode (`shadow` or `enforce`, from `"shadow"`), tool, the command / file / searched path / URL (shortened), outcome, rule.
4. If the mode is shadow and something was caught, end with one line: run `/lelu:enforce` to start blocking.

If the ledger doesn't exist yet, say nothing has been checked yet.
