#!/usr/bin/env node
// Smoke test for the Docker MCP Catalog image (sdk/mcp/Dockerfile.catalog).
//
//   node sdk/mcp/scripts/catalog-smoke.mjs [image]   (default lelu/mcp-catalog:ci)
//
// Runs the image with no network, as an MCP client would over stdio, and checks
// that it initializes, lists its tools, and that the bundled engine decides:
// read_file is allowed and delete_database is denied by the starter policy.
import { spawn } from "node:child_process";
import { createInterface } from "node:readline";

const image = process.argv[2] ?? "lelu/mcp-catalog:ci";
const child = spawn("docker", ["run", "-i", "--rm", "--network", "none", image], {
  stdio: ["pipe", "pipe", "pipe"],
});
let stderr = "";
child.stderr.on("data", (d) => { stderr += d; });

const waiting = new Map();
createInterface({ input: child.stdout }).on("line", (line) => {
  let msg;
  try { msg = JSON.parse(line); } catch { return; }
  const resolve = waiting.get(msg.id);
  if (resolve) { waiting.delete(msg.id); resolve(msg); }
});

let nextId = 1;
function request(method, params) {
  const id = nextId++;
  child.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n");
  return new Promise((resolve) => waiting.set(id, resolve));
}

function fail(why) {
  console.error(`catalog smoke test failed: ${why}\n--- container stderr ---\n${stderr.slice(-4000)}`);
  child.kill();
  process.exit(1);
}

const timer = setTimeout(() => fail("timed out after 120s"), 120_000);
let done = false;
child.on("exit", (code) => { if (!done) fail(`container exited early (code ${code})`); });

const init = await request("initialize", {
  protocolVersion: "2025-06-18",
  capabilities: {},
  clientInfo: { name: "catalog-smoke", version: "1" },
});
if (init.result?.serverInfo?.name !== "lelu") fail(`unexpected initialize result ${JSON.stringify(init)}`);
child.stdin.write(JSON.stringify({ jsonrpc: "2.0", method: "notifications/initialized" }) + "\n");

const list = await request("tools/list", {});
const tools = (list.result?.tools ?? []).map((t) => t.name);
for (const name of ["lelu_agent_authorize", "lelu_get_review", "lelu_health"]) {
  if (!tools.includes(name)) fail(`tool ${name} missing from ${JSON.stringify(tools)}`);
}

async function decide(action) {
  const res = await request("tools/call", {
    name: "lelu_agent_authorize",
    arguments: { actor: "catalog-smoke", action, confidence: 0.95 },
  });
  const text = res.result?.content?.[0]?.text ?? "";
  try { return JSON.parse(text).status; } catch { fail(`${action}: unexpected result ${JSON.stringify(res)}`); }
}

const allowed = await decide("read_file");
if (allowed !== "ALLOWED") fail(`read_file: expected ALLOWED, got ${allowed}`);
const denied = await decide("delete_database");
if (denied !== "DENIED") fail(`delete_database: expected DENIED, got ${denied}`);

clearTimeout(timer);
done = true;
console.log(`ok: ${tools.length} tools; read_file ${allowed}; delete_database ${denied}`);
child.stdin.end();
child.kill();
process.exit(0);
