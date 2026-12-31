// COMBO-01 on the Security page (lib/nhi-scoring.ts), and that its patterns are
// the engine's (engine/internal/nhi/posture.go).
// Run: node scripts/nhi-scoring.test.mjs   (or: npm run test:nhi-scoring)
import assert from "node:assert/strict";
import fs from "node:fs";
import ts from "typescript";

const read = (file) => fs.readFileSync(new URL(file, import.meta.url), "utf8");
const js = ts.transpileModule(read("../lib/nhi-scoring.ts"), { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
const { CAPABILITY_PATTERNS, scoreNHI, toolCapabilities } = await import(`data:text/javascript;base64,${Buffer.from(js).toString("base64")}`);

const go = read("../../../engine/internal/nhi/posture.go");
for (const [cap, name] of [
  ["private_read", "defaultPrivateReadPatterns"],
  ["untrusted_input", "defaultUntrustedInputPatterns"],
  ["egress", "defaultEgressCapabilityPatterns"],
]) {
  const body = go.match(new RegExp(`${name} = \\[\\]string\\{([\\s\\S]*?)\\n\\t\\}`))[1];
  assert.deepEqual([...CAPABILITY_PATTERNS[cap]], [...body.matchAll(/"([^"]+)"/g)].map((m) => m[1]), `${cap} patterns differ from the engine's`);
}

for (const [tool, want] of [
  ["gmail_read", ["private_read"]],
  ["web_fetch", ["untrusted_input"]],
  ["slack_post", ["egress"]],
  ["slackPost", ["egress"]],
  ["Slack-Post", ["egress"]],
  ["postgres_query", []],
  ["add_numbers", []],
  ["*", []],
]) assert.deepEqual(toolCapabilities(tool), want, tool);

const agent = (scopes, extra = {}) => ({ id: "1", type: "registered_agent", name: "inbox", status: "active", scopes, lastSeen: null, createdAt: "2026-12-01", ownerEmail: "a@b.c", ...extra });
const combo = (entry, isGated) => scoreNHI(entry, isGated).findings.find((f) => f.checkId === "COMBO-01");
const all = ["gmail_read", "web_fetch", "slack_post"];
for (const tool of all) assert.ok(combo(agent(all)).description.includes(tool), `names ${tool}`);
assert.equal(combo(agent(all), (t) => t === "slack_post"), undefined, "gone once egress is reviewed");
assert.ok(combo(agent([...all, "send_email"]), (t) => t === "slack_post").description.includes("send_email"), "one ungated way out is enough");
for (const missing of all) assert.equal(combo(agent(all.filter((t) => t !== missing))), undefined, `no finding without ${missing}`);
assert.equal(combo(agent(all, { type: "api_key" })), undefined, "keys are not agents");

console.log("nhi-scoring: all checks passed");
