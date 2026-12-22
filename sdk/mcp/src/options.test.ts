import { describe, expect, it } from "vitest";
import { engineUrlError, optionError, parseArgs, type Command } from "./options.js";

const check = (command: Command, ...argv: string[]) => optionError(command, parseArgs(argv));

describe("parseArgs", () => {
  it("reads --name value, --name=value and --name", () => {
    expect(parseArgs(["--preset", "general", "--timeout=5", "--no-local"])).toEqual({ preset: "general", timeout: "5", "no-local": "true" });
  });

  it("does not let an option without a value take the next word", () => {
    expect(parseArgs(["--no-local", "stray"])).toEqual({ "no-local": "true" });
    expect(parseArgs(["--no-local", "false"])).toEqual({ "no-local": "false" });
  });
});

describe("optionError", () => {
  it("names a mistyped option and suggests the right one", () => {
    expect(check("start", "--prest", "coding-agent")).toMatch(/Unknown option for "start": --prest\. Did you mean --preset\?/);
    expect(check("start", "--qqqqqqqqqq")).not.toMatch(/Did you mean/);
  });

  it("does not repeat a value, which may be a key", () => {
    expect(check("start", "--api-kye", "sk_secret")).not.toContain("sk_secret");
    expect(check("start", "--api-kye=sk_secret")).not.toContain("sk_secret");
  });

  it("rejects an option of another command", () => {
    expect(check("start", "--url", "https://x")).toMatch(/Unknown option/);
  });

  it("rejects a value option without a value", () => {
    expect(check("start", "--engine-url")).toBe("--engine-url needs a value");
    expect(check("start", "--engine-url", "--no-local")).toBe("--engine-url needs a value");
  });

  it("accepts every documented option", () => {
    expect(check("start", "--engine-url", "http://x", "--api-key", "k", "--timeout", "1", "--transport", "http", "--port", "1",
      "--no-local", "--preset", "general", "--audit-file", "a")).toBeUndefined();
    expect(check("proxy", "--url", "https://x", "--header", "A: b", "--allow-insecure-http", "--server-name", "s", "--actor", "a",
      "--confidence", "none", "--review-timeout", "1", "--no-scan-output", "--approve-in-chat", "--allow-image-hosts", "h", "--inject-credential", "g:env=T",
      "--user-id", "u", "--proxy-api-key", "k", "--filter-tools", "off", "--preset", "general", "--no-local")).toBeUndefined();
    expect(check("add", "--cursor", "--claude", "--open-code", "--manual", "--write", "--mode", "sse", "--preset", "general", "--url", "http://x")).toBeUndefined();
    expect(check("setup", "--claude", "--codex", "--uninstall", "--yes", "--dry-run")).toBeUndefined();
    expect(check("reviewer-key", "--stdin", "--allow-pipe", "--format", "scrypt")).toBeUndefined();
  });
});

describe("engineUrlError", () => {
  it("accepts http and https only", () => {
    expect(engineUrlError("http://localhost:8082", "--engine-url")).toBeUndefined();
    expect(engineUrlError("https://lelu.internal", "--engine-url")).toBeUndefined();
    for (const bad of ["true", "notaurl", "localhost:8082", "file:///x"]) {
      expect(engineUrlError(bad, "LELU_ENGINE_URL")).toMatch(/^LELU_ENGINE_URL must be an http/);
    }
  });
});
