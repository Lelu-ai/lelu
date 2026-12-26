/**
 * Which local engines are running on this machine.
 *
 * Every `lelu-mcp start`, `proxy` and `gateway` runs its own engine, and a
 * review can only be answered at the engine that holds the call. Each one
 * therefore has its own record, LELU_HOME/engines/<engine pid>.json.
 *
 * LELU_HOME/engine.json has the same content for one of them: the one started
 * last. The SDKs read it to find an engine, so it must keep naming one that is
 * running for as long as any is.
 */

import * as fs from "node:fs";
import * as fsp from "node:fs/promises";
import * as path from "node:path";

export interface EngineRecord {
  url: string;
  pid: number;
  startedAt: string;
}

const recordDir = (home: string) => path.join(home, "engines");
const recordPath = (home: string, pid: number) => path.join(recordDir(home), `${pid}.json`);
const currentPath = (home: string) => path.join(home, "engine.json");

function isRunning(pid: number): boolean {
  try {
    process.kill(pid, 0); // signal 0 only checks that the process exists
    return true;
  } catch (err) {
    return (err as NodeJS.ErrnoException).code === "EPERM";
  }
}

function readRecord(file: string): EngineRecord | undefined {
  try {
    const r = JSON.parse(fs.readFileSync(file, "utf8")) as Partial<EngineRecord>;
    if (typeof r.url !== "string" || typeof r.pid !== "number") return undefined;
    return { url: r.url, pid: r.pid, startedAt: typeof r.startedAt === "string" ? r.startedAt : "" };
  } catch {
    return undefined; // gone, or unreadable
  }
}

/** Writes through a rename, so a reader never sees half a record. */
function writeRecord(file: string, record: EngineRecord): void {
  const tmp = `${file}.${process.pid}.tmp`;
  fs.writeFileSync(tmp, `${JSON.stringify(record)}\n`, { mode: 0o600 });
  fs.renameSync(tmp, file);
}

/**
 * The engines that are running, newest first. Includes one started by an older
 * lelu-mcp, which is only in engine.json. Records of engines that were killed
 * are deleted on the way.
 */
export function runningEngines(home: string): EngineRecord[] {
  const byPid = new Map<number, EngineRecord>();
  let files: string[] = [];
  try {
    files = fs.readdirSync(recordDir(home)).filter((f) => /^\d+\.json$/.test(f));
  } catch { /* no engine has started here yet */ }
  for (const f of files) {
    const file = path.join(recordDir(home), f);
    const record = readRecord(file);
    if (!record) continue;
    if (isRunning(record.pid)) byPid.set(record.pid, record);
    else fs.rmSync(file, { force: true });
  }
  const current = readRecord(currentPath(home));
  if (current && !byPid.has(current.pid) && isRunning(current.pid)) byPid.set(current.pid, current);
  return [...byPid.values()].sort((a, b) => b.startedAt.localeCompare(a.startedAt));
}

/** Records an engine that has just become ready, and makes it the current one. */
export async function addEngine(home: string, record: EngineRecord): Promise<void> {
  await fsp.mkdir(recordDir(home), { recursive: true, mode: 0o700 });
  writeRecord(recordPath(home, record.pid), record);
  writeRecord(currentPath(home), record);
}

/**
 * Forgets an engine that is stopping. If it was the current one, engine.json
 * goes to the newest engine still running. Synchronous and never throws, so it
 * can run while the process exits.
 */
export function removeEngine(home: string, pid: number | undefined): void {
  if (pid === undefined) return;
  try {
    fs.rmSync(recordPath(home, pid), { force: true });
    if (readRecord(currentPath(home))?.pid !== pid) return;
    const next = runningEngines(home).find((e) => e.pid !== pid);
    if (next) writeRecord(currentPath(home), next);
    else fs.rmSync(currentPath(home), { force: true });
  } catch { /* the home folder is gone or read-only */ }
}
