import { spawn, type ChildProcess } from "node:child_process";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { addEngine, removeEngine, runningEngines } from "./engine-registry.js";

let home: string;
let procs: ChildProcess[];
beforeEach(() => {
  home = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-engines-"));
  procs = [];
});
afterEach(() => {
  for (const p of procs) p.kill("SIGKILL");
  fs.rmSync(home, { recursive: true, force: true });
});

/** A process that stands in for an engine; its pid is real. */
function engineProcess(): number {
  const p = spawn(process.execPath, ["-e", "setInterval(() => {}, 1000)"], { stdio: "ignore" });
  procs.push(p);
  return p.pid!;
}
async function killed(pid: number) {
  const p = procs.find((x) => x.pid === pid)!;
  const gone = new Promise((r) => p.once("exit", r));
  p.kill("SIGKILL");
  await gone;
}
const record = (pid: number, n: number) => ({ url: `http://127.0.0.1:${9000 + n}`, pid, startedAt: `2026-01-01T00:00:0${n}.000Z` });
const current = () => {
  try { return (JSON.parse(fs.readFileSync(path.join(home, "engine.json"), "utf8")) as { pid: number }).pid; } catch { return undefined; }
};

describe("engine registry", () => {
  it("keeps every running engine, newest first, and engine.json names the newest", async () => {
    const [a, b] = [engineProcess(), engineProcess()];
    await addEngine(home, record(a, 1));
    await addEngine(home, record(b, 2));
    expect(runningEngines(home).map((e) => e.pid)).toEqual([b, a]);
    expect(current()).toBe(b);
  });

  it("points engine.json back at an engine that is still running when the current one stops", async () => {
    const [a, b, c] = [engineProcess(), engineProcess(), engineProcess()];
    await addEngine(home, record(a, 1));
    await addEngine(home, record(b, 2));
    await addEngine(home, record(c, 3));
    removeEngine(home, c);
    expect(current()).toBe(b);
    removeEngine(home, a); // not the current one
    expect(current()).toBe(b);
    removeEngine(home, b);
    expect(current()).toBeUndefined();
    expect(runningEngines(home)).toEqual([]);
  });

  it("drops engines that were killed", async () => {
    const [a, b] = [engineProcess(), engineProcess()];
    await addEngine(home, record(a, 1));
    await addEngine(home, record(b, 2));
    await killed(a);
    expect(runningEngines(home).map((e) => e.pid)).toEqual([b]);
    expect(fs.readdirSync(path.join(home, "engines"))).toEqual([`${b}.json`]);
  });

  it("includes an engine an older lelu-mcp recorded only in engine.json", async () => {
    const old = engineProcess();
    fs.writeFileSync(path.join(home, "engine.json"), JSON.stringify(record(old, 1)));
    expect(runningEngines(home).map((e) => e.pid)).toEqual([old]);
  });

  it("survives damaged records and a missing home", () => {
    expect(runningEngines(path.join(home, "none"))).toEqual([]);
    fs.mkdirSync(path.join(home, "engines"));
    fs.writeFileSync(path.join(home, "engines", "1.json"), "{");
    fs.writeFileSync(path.join(home, "engine.json"), "null");
    expect(runningEngines(home)).toEqual([]);
    removeEngine(home, 1);
    removeEngine(home, undefined);
  });

  it.skipIf(process.platform === "win32")("writes records only their owner can read", async () => {
    const a = engineProcess();
    await addEngine(home, record(a, 1));
    for (const f of [path.join(home, "engine.json"), path.join(home, "engines", `${a}.json`)]) {
      expect(fs.statSync(f).mode & 0o777).toBe(0o600);
    }
  });
});
