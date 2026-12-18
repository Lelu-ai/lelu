// Cases the engine detector and this hosted port must decide the same way.
// The engine reads the same file in TestSharedCases
// (engine/internal/injection/scorer_test.go).
// Run: node scripts/injection-shared.test.mjs   (or: npm run test:injection-shared)
import fs from "node:fs";
import ts from "typescript";

const load = async (file) => {
  const src = fs.readFileSync(new URL(file, import.meta.url), "utf8");
  const js = ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
  return import(`data:text/javascript;base64,${Buffer.from(js).toString("base64")}`);
};
const { detectInjection, decide } = await load("../lib/injection.ts");

const cases = fs
  .readFileSync(new URL("../../../engine/internal/injection/testdata/shared_cases.jsonl", import.meta.url), "utf8")
  .split("\n")
  .filter((l) => l.trim())
  .map((l) => JSON.parse(l));

let passed = 0;
for (const c of cases) {
  const r = detectInjection({ tool: c.action, args: c.args });
  if (r.decision === c.want) {
    passed++;
  } else {
    console.error(`FAIL  ${c.id}: ${r.decision} (score ${r.score}, method=${r.method}, pattern="${r.pattern}"), want ${c.want}`);
    process.exitCode = 1;
  }
}
for (const [score, want] of [[0, "allow"], [0.49, "allow"], [0.5, "review"], [0.89, "review"], [0.9, "deny"], [1, "deny"]]) {
  if (decide(score) !== want) {
    console.error(`FAIL  decide(${score}) = ${decide(score)}, want ${want}`);
    process.exitCode = 1;
  }
}
if (cases.length < 20) {
  console.error(`FAIL  only ${cases.length} shared cases`);
  process.exitCode = 1;
}
console.log(`${passed}/${cases.length} shared injection cases agree with the engine${process.exitCode ? ", some FAILED" : ""}`);
