#!/usr/bin/env python3
"""Writes the default policies' name rules from config/default-policy.json.

Run from the repository root after editing that file:

    python3 scripts/generate-default-policy.py           # rewrite the generated blocks
    python3 scripts/generate-default-policy.py --check   # exit 1 when one is out of date (CI)

Each generated block sits between "BEGIN GENERATED <name>" and
"END GENERATED <name>" comments; the rest of the file is written by hand.
"""

import argparse
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SOURCE = "config/default-policy.json"
SANDBOX = "platform/ui/lib/sandbox-policy.ts"
HOSTED = "config/auth.yaml"
STARTER = "sdk/mcp/src/local-engine.ts"
STARTER_YAML = "sdk/mcp/testdata/starter-policy.general.yaml"

TARGETS = ("sandbox", "hosted", "starter")
VERBS = {"deny": "deny", "human_review": "review", "allow": "allow", "compute": "compute"}
ID_PREFIX = {"sandbox": "", "hosted": "cloud-", "starter": ""}


def quote(value):
    return json.dumps(value, ensure_ascii=False)


def rules_for(source, target):
    """{group name: [rule, ...]} for one policy, with its own ids and reasons filled in."""
    out = {}
    for group in source["groups"]:
        rules = []
        for rule in group["rules"]:
            if target not in rule.get("in", group.get("in", TARGETS)):
                continue
            merged = {"decision": group["decision"], **rule, **group.get(target, {}), **rule.get(target, {})}
            if "id" not in rule.get(target, {}):
                merged["id"] = f"{ID_PREFIX[target]}{VERBS[group['decision']]}-{rule['id']}"
            rules.append(merged)
        out[group["name"]] = rules
    return out


def validate(source):
    """Returns what is wrong with the source file, as a list of messages."""
    errors = []
    for group in source["groups"]:
        if group["decision"] not in VERBS:
            errors.append(f"group {group['name']}: unknown decision {group['decision']!r}")
        for rule in group["rules"]:
            where = f"group {group['name']}, rule {rule['id']} ({rule['match']})"
            targets = rule.get("in", group.get("in", TARGETS))
            unknown = set(targets) - set(TARGETS)
            if unknown or not targets:
                errors.append(f"{where}: `in` must list some of {', '.join(TARGETS)}")
            if set(targets) != set(TARGETS) and not rule.get("why", group.get("why")):
                errors.append(f"{where}: applies only to {', '.join(targets)}, so it needs a `why`")
    if errors:
        return errors
    for target in TARGETS:
        seen = set()
        for rules in rules_for(source, target).values():
            for rule in rules:
                if rule["id"] in seen:
                    errors.append(f"{target}: two rules have the id {rule['id']}")
                seen.add(rule["id"])
    return errors


# ── Hosted: YAML in config/auth.yaml ──────────────────────────────────────────


def hosted_rules(rules):
    lines = []
    for r in rules:
        lines.append(f"  - id: {r['id']}")
        if r.get("actor", "cloud_customer"):
            lines.append("    actor: cloud_customer")
        lines.append(f"    match: {quote(r['match'])}")
        if r.get("except"):
            lines.append(f"    except: [{', '.join(map(quote, r['except']))}]")
        lines += [f"    decision: {r['decision']}", f"    reason: {quote(r['reason'])}"]
    return lines


def hosted_blocks(source):
    g = rules_for(source, "hosted")
    denied = g["destructive"] + g["execution"]
    compute = []
    for r in g["redirects"]:
        compute += [f"      - action: {r['match']}", f"        safe_tool: {r['safe_tool']}", "        safe_args:"]
        compute += [f"          {k}: {v if isinstance(v, str) else quote(v)}" for k, v in r["safe_args"].items()]
    return {
        "cloud-deny": hosted_rules(denied),
        "cloud-secrets": hosted_rules(g["secrets"]),
        "bulk-data": hosted_rules(g["bulk_data"]),
        "cloud-egress": hosted_rules(g["outbound"]),
        "cloud-listed": [f"      - {quote(r['match'])}" for r in g["allowed"] + g["redirects"]],
        "cloud-compute": compute,
        # The scope's deny list has no `except`.
        "cloud-scope-deny": [f"      - {quote(r['match'])}" for r in denied if not r.get("except")],
    }


# ── Sandbox and starter: TypeScript tables ────────────────────────────────────


def ts_object(value):
    if isinstance(value, dict):
        return "{ " + ", ".join(f"{k}: {ts_object(v)}" for k, v in value.items()) + " }"
    if isinstance(value, list):
        return "[" + ", ".join(map(ts_object, value)) + "]"
    return quote(value)


def pick(rule, keys):
    """The named fields of a rule that it has: {field in the source: field in TypeScript}."""
    return {ts: rule[key] for key, ts in keys.items() if rule.get(key) is not None}


def sandbox_blocks(source):
    # Neighbouring rules with the same outcome share one entry.
    entries = []
    for rules in rules_for(source, "sandbox").values():
        for r in rules:
            result = pick(r, {"rule": "rule", "decision": "decision", "reason": "reason", "safe_tool": "safeTool", "safe_args": "safeArgs"})
            if not entries or entries[-1][0] != result:
                entries.append((result, []))
            entries[-1][1].append(pick(r, {"match": "match", "except": "except"}))
    lines = ["const RULES: readonly PolicyRule[] = ["]
    for result, names in entries:
        lines.append("  {")
        lines += [f"    {k}: {ts_object(v)}," for k, v in result.items()]
        lines.append("    names: [")
        lines += [f"      {ts_object(n)}," for n in names]
        lines += ["    ],", "  },"]
    return {"sandbox-rules": lines + ["];"]}


def starter_blocks(source):
    fields = {"id": "id", "match": "match", "except": "except", "decision": "decision", "reason": "reason", "safe_tool": "safeTool", "safe_args": "safeArgs"}
    lines = ["const DEFAULT_RULES = {"]
    for name, rules in rules_for(source, "starter").items():
        if not rules:
            continue
        lines.append(f"  {name}: [")
        lines += [f"    {ts_object(pick(r, fields))}," for r in rules]
        lines.append("  ],")
    return {"starter-rules": lines + ["} satisfies Record<string, readonly StarterRule[]>;"]}


# ── Files ─────────────────────────────────────────────────────────────────────


def replace_block(text, name, lines, path):
    begin = re.compile(rf"^[ ]*(?:#|//) BEGIN GENERATED {re.escape(name)}\b.*\n", re.M)
    end = re.compile(rf"^[ ]*(?:#|//) END GENERATED {re.escape(name)}$", re.M)
    starts, ends = list(begin.finditer(text)), list(end.finditer(text))
    if len(starts) != 1 or len(ends) != 1 or ends[0].start() < starts[0].end():
        raise ValueError(f"{path}: expected one BEGIN GENERATED {name} line and one END GENERATED {name} line after it")
    return text[: starts[0].end()] + "".join(f"{line}\n" for line in lines) + text[ends[0].start() :]


def when_of(policy, rule_id):
    """The `when: >-` condition of a rule in policy YAML, or None."""
    rule = re.search(rf"^  - id: {re.escape(rule_id)}\n((?:    .*\n)+)", policy, re.M)
    when = rule and re.search(r"^    when: >-\n((?:      .*\n)+)", rule[1], re.M)
    return when[1] if when else None


def when_differences(source, starter, hosted):
    errors = []
    for starter_id, hosted_id in source["same_when"].items():
        a, b = when_of(starter, starter_id), when_of(hosted, hosted_id)
        if a is None or b is None:
            errors.append(f"same_when: no `when: >-` found for {starter_id if a is None else hosted_id}")
        elif a != b:
            errors.append(f"the conditions of {starter_id} ({STARTER}) and {hosted_id} ({HOSTED}) must be the same")
    return errors


def generate(root):
    """Returns ({path: new text}, [error, ...])."""
    source = json.loads((root / SOURCE).read_text(encoding="utf-8"))
    errors = validate(source)
    if errors:
        return {}, errors
    files = {}
    for path, blocks in ((SANDBOX, sandbox_blocks(source)), (HOSTED, hosted_blocks(source)), (STARTER, starter_blocks(source))):
        text = (root / path).read_text(encoding="utf-8")
        for name, lines in blocks.items():
            text = replace_block(text, name, lines, path)
        files[path] = text
    starter = (root / STARTER_YAML).read_text(encoding="utf-8")
    return files, when_differences(source, starter, files[HOSTED])


def main(argv=None, root=ROOT):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--check", action="store_true", help="change nothing; exit 1 when a file is out of date")
    args = parser.parse_args(argv)
    try:
        files, errors = generate(root)
    except (ValueError, KeyError) as err:
        files, errors = {}, [f"{type(err).__name__}: {err}"]
    for path, text in files.items():
        if (root / path).read_text(encoding="utf-8") == text:
            continue
        if args.check:
            errors.append(f"{path} does not match {SOURCE}; run python3 scripts/generate-default-policy.py")
        else:
            (root / path).write_text(text, encoding="utf-8")
            print(f"wrote {path}")
    for error in errors:
        print(f"error: {error}", file=sys.stderr)
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
