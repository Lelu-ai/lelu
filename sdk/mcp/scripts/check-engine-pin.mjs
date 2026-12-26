// Checks that the engine release lelu-mcp downloads by default (ENGINE_VERSION
// in src/local-engine.ts) has a binary for every platform lelu-mcp supports.
// Run before publishing (release-please.yml). Also warns when a newer engine
// is out, so a published lelu-mcp doesn't fall behind unnoticed.
//
//   node scripts/check-engine-pin.mjs
import * as fs from "node:fs";

const source = fs.readFileSync(new URL("../src/local-engine.ts", import.meta.url), "utf8");
const version = /ENGINE_VERSION = "(\d+\.\d+\.\d+)";\n\nconst ENGINE_RELEASE_TAG_PREFIX/.exec(source)?.[1];
if (!version) throw new Error("ENGINE_VERSION not found in src/local-engine.ts");

const PLATFORMS = ["linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64", "windows-amd64.exe"];
const headers = process.env.GITHUB_TOKEN ? { Authorization: `Bearer ${process.env.GITHUB_TOKEN}` } : {};
const api = async (path) => {
  const res = await fetch(`https://api.github.com/repos/Lelu-ai/lelu/releases${path}`, { headers });
  if (!res.ok) throw new Error(`GitHub answered ${res.status} for releases${path}`);
  return res.json();
};

const release = await api(`/tags/engine-v${version}`);
const assets = new Set(release.assets.map((a) => a.name));
const missing = ["SHA256SUMS.txt", ...PLATFORMS.map((p) => `lelu-engine-${p}`)].filter((n) => !assets.has(n));
if (missing.length) {
  console.error(`::error::engine-v${version}, which lelu-mcp downloads, is missing: ${missing.join(", ")}`);
  process.exit(1);
}
console.log(`engine-v${version} has a binary for every platform.`);

const newest = (await api("?per_page=50")).find((r) => !r.draft && r.tag_name.startsWith("engine-v"))?.tag_name;
if (newest && newest !== `engine-v${version}`) {
  console.log(`::warning::${newest} is out, but this lelu-mcp still runs engine-v${version}. Raise ENGINE_VERSION in sdk/mcp/src/local-engine.ts to ship it.`);
}
