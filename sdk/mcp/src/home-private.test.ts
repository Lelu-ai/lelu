import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { makeHomePrivate } from "./local-engine.js";

describe.skipIf(process.platform === "win32")("makeHomePrivate", () => {
  let dir: string;
  const mode = (p: string) => fs.statSync(p).mode & 0o777;
  beforeEach(() => { dir = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-home-")); });
  afterEach(() => {
    vi.unstubAllEnvs();
    fs.rmSync(dir, { recursive: true, force: true });
  });

  it("creates ~/.lelu for this user only, and tightens one an older version made", async () => {
    vi.stubEnv("LELU_HOME", "");
    vi.stubEnv("HOME", dir);
    await makeHomePrivate();
    expect(mode(path.join(dir, ".lelu"))).toBe(0o700);
    fs.chmodSync(path.join(dir, ".lelu"), 0o775);
    await makeHomePrivate();
    expect(mode(path.join(dir, ".lelu"))).toBe(0o700);
  });

  it("leaves the mode of an existing LELU_HOME alone", async () => {
    const home = path.join(dir, "shared");
    fs.mkdirSync(home);
    fs.chmodSync(home, 0o750);
    vi.stubEnv("LELU_HOME", home);
    await makeHomePrivate();
    expect(mode(home)).toBe(0o750);
  });
});
