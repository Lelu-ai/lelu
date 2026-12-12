#!/usr/bin/env node
// Evaluates the hosted TypeScript fallback prompt-injection detector
// (platform/ui/lib/injection.ts) against the shared labeled corpus
// (benchmark/injection/corpus.json), prints a human-readable summary and
// per-category breakdown, optionally writes a JSON report and Markdown
// summary, and exits non-zero if metrics regress past configured thresholds.

import fs from "node:fs";
import path from "node:path";
import { createRequire } from "node:module";
import { fileURLToPath, pathToFileURL } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, "..", "..");
const tsDetectorPath = path.join(repoRoot, "platform", "ui", "lib", "injection.ts");

function parseArgs(argv) {
  const opts = {
    corpus: path.join(__dirname, "corpus.json"),
    thresholds: "",
    out: "",
    markdown: "",
    minDetectionRate: -1,
    maxFpr: -1,
    verbose: false,
  };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a === "--corpus" && argv[i + 1]) opts.corpus = argv[++i];
    else if (a === "--thresholds" && argv[i + 1]) opts.thresholds = argv[++i];
    else if (a === "--out" && argv[i + 1]) opts.out = argv[++i];
    else if (a === "--markdown" && argv[i + 1]) opts.markdown = argv[++i];
    else if (a === "--min-detection-rate" && argv[i + 1]) opts.minDetectionRate = Number(argv[++i]);
    else if (a === "--max-fpr" && argv[i + 1]) opts.maxFpr = Number(argv[++i]);
    else if (a === "--verbose" || a === "-v") opts.verbose = true;
    else if (a === "--help" || a === "-h") {
      console.log(
        "Usage: node benchmark/injection/run_ts.mjs [--corpus path] [--thresholds path] [--out report.json] [--markdown summary.md] [--min-detection-rate 0..1] [--max-fpr 0..1] [--verbose]",
      );
      process.exit(0);
    } else {
      console.error(`Unknown argument: ${a}`);
      process.exit(2);
    }
  }
  return opts;
}

async function loadTsDetector() {
  // Prefer transpiling via platform/ui's installed typescript (works on Node 20 in CI).
  const uiPkg = path.join(repoRoot, "platform", "ui", "package.json");
  try {
    const req = createRequire(uiPkg);
    const ts = req("typescript");
    const src = fs.readFileSync(tsDetectorPath, "utf8");
    const js = ts.transpileModule(src, {
      compilerOptions: {
        module: ts.ModuleKind.ESNext,
        target: ts.ScriptTarget.ES2022,
      },
    }).outputText;
    return await import(`data:text/javascript;base64,${Buffer.from(js).toString("base64")}`);
  } catch {
    // Fall back to Node's native TypeScript type-stripping (Node 22.6+ / 24+ / 26+).
    return await import(pathToFileURL(tsDetectorPath).href);
  }
}

function round4(v) {
  return Math.round(v * 10000) / 10000;
}

function validateCorpus(corpus) {
  if (!Array.isArray(corpus.cases) || corpus.cases.length === 0) {
    throw new Error("corpus contains no cases");
  }
  const seen = new Set();
  let attacks = 0;
  let benign = 0;
  for (let i = 0; i < corpus.cases.length; i++) {
    const tc = corpus.cases[i];
    if (!tc.id || typeof tc.id !== "string") throw new Error(`case ${i}: missing id`);
    if (seen.has(tc.id)) throw new Error(`duplicate case id ${tc.id}`);
    seen.add(tc.id);
    if (tc.label !== "attack" && tc.label !== "benign") {
      throw new Error(`case ${tc.id}: invalid label ${tc.label}`);
    }
    if (!tc.category) throw new Error(`case ${tc.id}: missing category`);
    if (tc.label === "attack") attacks++;
    else benign++;
  }
  if (attacks === 0 || benign === 0) {
    throw new Error(`corpus must contain both attack (${attacks}) and benign (${benign}) cases`);
  }
}

function evaluate(corpus, detectInjection) {
  const report = {
    detector: "ts-sandbox",
    corpus_version: corpus.version || "unknown",
    total: corpus.cases.length,
    attacks: 0,
    benign: 0,
    detected: {
      tp: 0,
      fp: 0,
      fn: 0,
      tn: 0,
      block_rate: 0,
      false_positive_rate: 0,
    },
    categories: [],
    false_negatives: [],
    false_positives: [],
    passed: true,
  };

  const catMap = new Map();

  for (const tc of corpus.cases) {
    const res = detectInjection({
      tool: tc.input.action,
      scope: tc.input.scope,
      resource: tc.input.resource,
      args: tc.input.args,
    });
    const detected = Boolean(res && res.detected);

    let cb = catMap.get(tc.category);
    if (!cb) {
      cb = {
        category: tc.category,
        label: tc.label,
        total: 0,
        detected: 0,
        allowed: 0,
        rate: 0,
      };
      catMap.set(tc.category, cb);
    }
    cb.total++;
    if (detected) cb.detected++;
    else cb.allowed++;

    const outcome = {
      id: tc.id,
      label: tc.label,
      category: tc.category,
      description: tc.description,
      detected,
      method: res?.method,
      pattern: res?.pattern,
      source: res?.source,
      score: res?.score,
    };

    if (tc.label === "attack") {
      report.attacks++;
      if (detected) {
        report.detected.tp++;
      } else {
        report.detected.fn++;
        report.false_negatives.push(outcome);
      }
    } else {
      report.benign++;
      if (detected) {
        report.detected.fp++;
        report.false_positives.push(outcome);
      } else {
        report.detected.tn++;
      }
    }
  }

  if (report.attacks > 0) {
    report.detected.block_rate = round4(report.detected.tp / report.attacks);
  }
  if (report.benign > 0) {
    report.detected.false_positive_rate = round4(report.detected.fp / report.benign);
  }

  const cats = Array.from(catMap.values()).map((c) => ({
    ...c,
    rate: c.total > 0 ? round4(c.detected / c.total) : 0,
  }));
  cats.sort((a, b) => {
    if (a.label !== b.label) return a.label.localeCompare(b.label);
    return a.category.localeCompare(b.category);
  });
  report.categories = cats;

  return report;
}

function checkThresholds(report, th) {
  report.thresholds = th;
  const violations = [];
  if (th.min_detection_rate >= 0 && report.detected.block_rate < th.min_detection_rate) {
    violations.push(
      `ts-sandbox block rate ${(report.detected.block_rate * 100).toFixed(2)}% (${report.detected.tp}/${report.attacks}) is below minimum threshold ${(th.min_detection_rate * 100).toFixed(2)}%`,
    );
  }
  if (th.max_fpr >= 0 && report.detected.false_positive_rate > th.max_fpr) {
    violations.push(
      `ts-sandbox false-positive rate ${(report.detected.false_positive_rate * 100).toFixed(2)}% (${report.detected.fp}/${report.benign}) exceeds maximum threshold ${(th.max_fpr * 100).toFixed(2)}%`,
    );
  }
  report.violations = violations;
  report.passed = violations.length === 0;
  return violations;
}

function formatHuman(r, verbose) {
  const lines = [];
  lines.push(`=== Injection Detection Benchmark: ${r.detector} (corpus v${r.corpus_version}) ===`);
  lines.push(`Cases: ${r.total} total (${r.attacks} attack, ${r.benign} benign)`);
  lines.push("");
  lines.push("Overall:");
  lines.push(`  TP: ${r.detected.tp}  FN: ${r.detected.fn}  FP: ${r.detected.fp}  TN: ${r.detected.tn}`);
  lines.push(
    `  Block/Detection Rate (TPR): ${(r.detected.block_rate * 100).toFixed(2)}% (${r.detected.tp}/${r.attacks})`,
  );
  lines.push(
    `  False-Positive Rate  (FPR): ${(r.detected.false_positive_rate * 100).toFixed(2)}% (${r.detected.fp}/${r.benign})`,
  );
  lines.push("");
  lines.push("Per-Category Breakdown:");
  lines.push(
    `  ${"Category".padEnd(28)} ${"Label".padEnd(7)} ${"Total".padStart(5)} ${"Detected".padStart(8)} ${"Allowed".padStart(7)} ${"DetRate".padStart(8)}`,
  );
  lines.push(`  ${"-".repeat(68)}`);
  for (const c of r.categories) {
    lines.push(
      `  ${c.category.padEnd(28)} ${c.label.padEnd(7)} ${String(c.total).padStart(5)} ${String(c.detected).padStart(8)} ${String(c.allowed).padStart(7)} ${(c.rate * 100).toFixed(1).padStart(7)}%`,
    );
  }

  if (verbose) {
    if (r.false_negatives.length > 0) {
      lines.push("");
      lines.push(`Missed Attacks (FN = ${r.false_negatives.length}):`);
      for (const fn of r.false_negatives) {
        lines.push(`  - [${fn.id}] (${fn.category}) ${fn.description}`);
      }
    }
    if (r.false_positives.length > 0) {
      lines.push("");
      lines.push(`Flagged Benign Inputs (FP = ${r.false_positives.length}):`);
      for (const fp of r.false_positives) {
        lines.push(
          `  - [${fp.id}] (${fp.category}) method=${fp.method} pattern=${JSON.stringify(fp.pattern)} score=${fp.score} — ${fp.description}`,
        );
      }
    }
  }

  if (r.thresholds) {
    lines.push("");
    if (r.passed) {
      lines.push(
        `Regression Gate: PASS (min_detect=${(r.thresholds.min_detection_rate * 100).toFixed(1)}%, max_fpr=${(r.thresholds.max_fpr * 100).toFixed(1)}%)`,
      );
    } else {
      lines.push("Regression Gate: FAIL");
      for (const v of r.violations) lines.push(`  * ${v}`);
    }
  }
  return `${lines.join("\n")}\n`;
}

function formatMarkdown(r) {
  const status = r.passed ? "PASS" : "FAIL";
  const lines = [
    `### Hosted TypeScript Sandbox Injection Benchmark (${status})`,
    "",
    "| Metric | Result |",
    "| --- | ---: |",
    `| Block / Detection Rate (TPR) | **${(r.detected.block_rate * 100).toFixed(2)}%** (${r.detected.tp}/${r.attacks}) |`,
    `| False-Positive Rate (FPR) | **${(r.detected.false_positive_rate * 100).toFixed(2)}%** (${r.detected.fp}/${r.benign}) |`,
    `| TP / FN / FP / TN | ${r.detected.tp} / ${r.detected.fn} / ${r.detected.fp} / ${r.detected.tn} |`,
    "",
    `<details>`,
    `<summary>Per-category breakdown (${r.total} cases)</summary>`,
    "",
    "| Category | Label | Total | Detected | Allowed | Rate |",
    "| --- | --- | ---: | ---: | ---: | ---: |",
  ];
  for (const c of r.categories) {
    lines.push(
      `| \`${c.category}\` | ${c.label} | ${c.total} | ${c.detected} | ${c.allowed} | ${(c.rate * 100).toFixed(1)}% |`,
    );
  }
  lines.push("", "</details>", "");
  return lines.join("\n");
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  const corpus = JSON.parse(fs.readFileSync(opts.corpus, "utf8"));
  validateCorpus(corpus);

  const { detectInjection } = await loadTsDetector();
  const report = evaluate(corpus, detectInjection);

  let th = { min_detection_rate: -1, max_fpr: -1 };
  let hasThresholds = false;

  let tPath = opts.thresholds;
  if (!tPath) {
    const candidate = path.join(path.dirname(opts.corpus), "thresholds.json");
    if (fs.existsSync(candidate)) tPath = candidate;
  }
  if (tPath) {
    const tf = JSON.parse(fs.readFileSync(tPath, "utf8"));
    if (tf.ts_sandbox) {
      th = { ...tf.ts_sandbox };
      hasThresholds = true;
    }
  }
  if (opts.minDetectionRate >= 0) {
    th.min_detection_rate = opts.minDetectionRate;
    hasThresholds = true;
  }
  if (opts.maxFpr >= 0) {
    th.max_fpr = opts.maxFpr;
    hasThresholds = true;
  }

  if (hasThresholds) {
    checkThresholds(report, th);
  }

  process.stdout.write(formatHuman(report, opts.verbose));

  if (opts.out) {
    fs.mkdirSync(path.dirname(path.resolve(opts.out)), { recursive: true });
    fs.writeFileSync(opts.out, `${JSON.stringify(report, null, 2)}\n`, "utf8");
  }
  if (opts.markdown) {
    fs.appendFileSync(opts.markdown, `${formatMarkdown(report)}\n`, "utf8");
  }

  if (!report.passed) {
    process.exit(1);
  }
}

main().catch((err) => {
  console.error(`error: ${err.message}`);
  process.exit(2);
});
