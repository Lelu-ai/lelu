// Regression test for #125: platform/ui/scripts/vercel-ignore.sh must exit 0
// (skip build) for fork PRs and when platform/ui is untouched, and exit 1
// (proceed with build) when platform/ui has changes on the upstream repo.
// Run: node scripts/vercel-ignore.test.mjs
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoScript = path.join(__dirname, "vercel-ignore.sh");
const vercelJsonPath = path.join(__dirname, "..", "vercel.json");

// Verify vercel.json wires ignoreCommand to the script.
const vercelConfig = JSON.parse(fs.readFileSync(vercelJsonPath, "utf8"));
assert.equal(
  vercelConfig.ignoreCommand,
  "bash scripts/vercel-ignore.sh",
  "platform/ui/vercel.json must configure ignoreCommand",
);

function runGit(cwd, args) {
  const res = spawnSync("git", args, { cwd, encoding: "utf8" });
  assert.equal(
    res.status,
    0,
    `git ${args.join(" ")} failed: ${res.stderr || res.stdout}`,
  );
  return res.stdout.trim();
}

function runIgnore(cwd, scriptPath, extraEnv = {}) {
  const env = { ...process.env };
  delete env.VERCEL_GIT_REPO_OWNER;
  delete env.VERCEL_GIT_PREVIOUS_SHA;
  delete env.VERCEL_ENV;
  Object.assign(env, extraEnv);
  return spawnSync("bash", [scriptPath], { cwd, env, encoding: "utf8" });
}

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-vercel-ignore-"));
try {
  const uiDir = path.join(tmpDir, "platform", "ui");
  const scriptsDir = path.join(uiDir, "scripts");
  fs.mkdirSync(scriptsDir, { recursive: true });
  const testScript = path.join(scriptsDir, "vercel-ignore.sh");
  fs.copyFileSync(repoScript, testScript);
  fs.chmodSync(testScript, 0o755);

  runGit(tmpDir, ["init", "-q"]);
  runGit(tmpDir, ["config", "user.name", "Test"]);
  runGit(tmpDir, ["config", "user.email", "test@example.com"]);

  // Initial commit (no parent): should proceed with build (exit 1) on upstream.
  fs.writeFileSync(path.join(tmpDir, "README.md"), "initial\n");
  fs.writeFileSync(path.join(uiDir, "index.txt"), "ui v1\n");
  runGit(tmpDir, ["add", "."]);
  runGit(tmpDir, ["commit", "-q", "-m", "initial"]);

  const initialSha = runGit(tmpDir, ["rev-parse", "HEAD"]);

  let res = runIgnore(uiDir, testScript, { VERCEL_GIT_REPO_OWNER: "Lelu-ai" });
  assert.equal(
    res.status,
    1,
    `initial commit with no parent should build (exit 1), got ${res.status}: ${res.stdout} ${res.stderr}`,
  );

  // Commit touching only a non-UI file: should skip (exit 0) on upstream.
  fs.writeFileSync(path.join(tmpDir, "README.md"), "updated docs\n");
  runGit(tmpDir, ["add", "README.md"]);
  runGit(tmpDir, ["commit", "-q", "-m", "docs: update readme"]);

  res = runIgnore(uiDir, testScript, { VERCEL_GIT_REPO_OWNER: "Lelu-ai" });
  assert.equal(
    res.status,
    0,
    `non-UI commit should skip (exit 0), got ${res.status}: ${res.stdout} ${res.stderr}`,
  );

  // Also test running from repo root with lowercase org name.
  res = runIgnore(tmpDir, testScript, { VERCEL_GIT_REPO_OWNER: "lelu-ai" });
  assert.equal(
    res.status,
    0,
    `non-UI commit from repo root should skip (exit 0), got ${res.status}: ${res.stdout} ${res.stderr}`,
  );

  // Commit touching platform/ui: should build (exit 1) on upstream.
  fs.writeFileSync(path.join(uiDir, "index.txt"), "ui v2\n");
  runGit(tmpDir, ["add", "platform/ui/index.txt"]);
  runGit(tmpDir, ["commit", "-q", "-m", "feat(ui): update ui"]);

  res = runIgnore(uiDir, testScript, { VERCEL_GIT_REPO_OWNER: "Lelu-ai" });
  assert.equal(
    res.status,
    1,
    `UI commit on upstream should build (exit 1), got ${res.status}: ${res.stdout} ${res.stderr}`,
  );

  // Same UI commit, but from a fork: should skip (exit 0).
  res = runIgnore(uiDir, testScript, { VERCEL_GIT_REPO_OWNER: "contributor-fork" });
  assert.equal(
    res.status,
    0,
    `fork PR touching UI should skip (exit 0), got ${res.status}: ${res.stdout} ${res.stderr}`,
  );

  // Follow-up non-UI commit, but VERCEL_GIT_PREVIOUS_SHA points to initialSha
  // (before the UI commit): should build (exit 1) because UI changed since previous deploy.
  fs.writeFileSync(path.join(tmpDir, "README.md"), "updated docs again\n");
  runGit(tmpDir, ["add", "README.md"]);
  runGit(tmpDir, ["commit", "-q", "-m", "docs: update readme again"]);

  res = runIgnore(uiDir, testScript, {
    VERCEL_GIT_REPO_OWNER: "Lelu-ai",
    VERCEL_GIT_PREVIOUS_SHA: initialSha,
  });
  assert.equal(
    res.status,
    1,
    `diff against VERCEL_GIT_PREVIOUS_SHA with UI changes should build (exit 1), got ${res.status}: ${res.stdout} ${res.stderr}`,
  );

  // Same commit without VERCEL_GIT_PREVIOUS_SHA (HEAD^..HEAD only touches README): should skip (exit 0).
  res = runIgnore(uiDir, testScript, { VERCEL_GIT_REPO_OWNER: "Lelu-ai" });
  assert.equal(
    res.status,
    0,
    `HEAD^..HEAD non-UI commit should skip (exit 0), got ${res.status}: ${res.stdout} ${res.stderr}`,
  );

  console.log("vercel-ignore test passed: all 7 cases verified.");
} finally {
  fs.rmSync(tmpDir, { recursive: true, force: true });
}
