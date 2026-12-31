// Tools reported by machines, for the Security page: lib/local-tools.ts.
// Run: node scripts/local-tools.test.mjs   (or: npm run test:nhi-scoring, which runs both)
import assert from "node:assert/strict";
import fs from "node:fs";
import ts from "typescript";

const src = fs.readFileSync(new URL("../lib/local-tools.ts", import.meta.url), "utf8");
const js = ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
const { groupByHost, listLocalTools, localToolsConfig } = await import(`data:text/javascript;base64,${Buffer.from(js).toString("base64")}`);

assert.equal(localToolsConfig({}).enabled, false, "off by default");
assert.equal(localToolsConfig({ LELU_DASHBOARD_LOCAL_TOOLS: "off" }).enabled, false);
assert.deepEqual(localToolsConfig({ LELU_DASHBOARD_LOCAL_TOOLS: "ON", LELU_ENGINE_URL: "http://e:1/", LELU_API_KEY: "k" }), { enabled: true, engineUrl: "http://e:1", apiKey: "k" });

const tool = (host, name, status) => ({ id: name, type: "local_tool", host, agent: "cursor", kind: "mcp_server", name, status, source: "f", last_seen: "2026-12-31T00:00:00Z" });
const hosts = groupByHost({ nhis: [
  { id: "x", type: "registered_agent", name: "bot", status: "active" },
  tool("a", "a1", "enforced"), tool("b", "b1", "enforced"), tool("b", "b2", "unenforced"), tool("b", "b3", "stale"),
] });
assert.deepEqual(hosts.map(({ tools, ...h }) => ({ ...h, tools: tools.map((t) => t.name) })), [
  { host: "b", enforced: 1, unenforced: 1, stale: 1, tools: ["b2", "b3", "b1"] },
  { host: "a", enforced: 1, unenforced: 0, stale: 0, tools: ["a1"] },
]);
for (const odd of [null, {}, { nhis: "x" }]) assert.deepEqual(groupByHost(odd), []);

const cfg = { enabled: true, engineUrl: "http://engine", apiKey: "admin-key" };
globalThis.fetch = async (url, init) => {
  assert.equal(url, "http://engine/v1/nhi");
  assert.equal(init.headers.Authorization, "Bearer admin-key");
  return { ok: true, status: 200, json: async () => ({ nhis: [tool("a", "a1", "unenforced")] }) };
};
assert.equal((await listLocalTools(cfg))[0].unenforced, 1);
globalThis.fetch = async () => ({ ok: false, status: 403, json: async () => ({ error: "x" }) });
await assert.rejects(listLocalTools(cfg), /answered 403/);

console.log("local-tools: all passed");
