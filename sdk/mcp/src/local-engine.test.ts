import { describe, it, expect } from "vitest";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { PassThrough } from "node:stream";
import {
  findChecksum, sha256Hex, starterPolicy, repairStarterPolicy, ensurePolicy, resolvePreset, POLICY_PRESETS, ensureLocalSecrets, SECRET_PATH_RE,
  reviewerKeyPath, LOCAL_REVIEWER_NAME, createLineRelay, relayLines,
  reviewerKeyHashPath, reviewerEngineEnv, reviewerKeyNotice, reviewerSecretSha256, resolveReviewerCredential,
  PATH_KEY_RE, policyEngineWarning, STARTER_POLICY_MIN_ENGINE_VERSION,
  resolveAuditFile, engineSupportsAuditFile, auditFileUnsupportedMessage, AUDIT_FILE_MIN_ENGINE_VERSION,
} from "./local-engine.js";

describe("ensureLocalSecrets", () => {
  it("generates distinct random API, signing and vault keys once, 0600, and reuses them", async () => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-secrets-"));
    try {
      const first = await ensureLocalSecrets(home);
      expect(first.apiKey).toMatch(/^lelu_local_/);
      expect(first.signingKey.length).toBeGreaterThanOrEqual(43); // 32 random bytes
      expect(first.vaultKey.length).toBeGreaterThanOrEqual(43);
      expect(new Set([first.apiKey, first.signingKey, first.vaultKey]).size).toBe(3);
      expect(first.signingKey).not.toMatch(/change-me/);

      for (const file of ["engine.key", "engine.jwt.key", "engine.vault.key"]) {
        const p = path.join(home, file);
        expect(fs.existsSync(p), file).toBe(true);
        if (process.platform !== "win32") expect(fs.statSync(p).mode & 0o777, file).toBe(0o600);
      }

      expect(await ensureLocalSecrets(home)).toEqual(first);
    } finally {
      fs.rmSync(home, { recursive: true, force: true });
    }
  });

  it("keeps an existing API key from an earlier install", async () => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-secrets-"));
    try {
      fs.writeFileSync(path.join(home, "engine.key"), "lelu_local_existing\n", { mode: 0o600 });
      const s = await ensureLocalSecrets(home);
      expect(s.apiKey).toBe("lelu_local_existing");
      expect(fs.existsSync(path.join(home, "engine.jwt.key"))).toBe(true);
    } finally {
      fs.rmSync(home, { recursive: true, force: true });
    }
  });

  it("generates a reviewer key the engine accepts, 0600, distinct from the API key, and reuses it", async () => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-secrets-"));
    try {
      const first = await ensureLocalSecrets(home, {});
      if (first.reviewer.kind !== "file") throw new Error(`expected file mode, got ${first.reviewer.kind}`);
      // The engine ignores reviewer secrets under 16 characters and splits
      // LELU_REVIEWER_KEYS on "," and ":", so the secret must contain neither.
      expect(first.reviewer.secret).toMatch(/^lelu_review_[A-Za-z0-9_-]{43,}$/);
      expect(first.reviewer.secret).not.toBe(first.apiKey);
      expect(LOCAL_REVIEWER_NAME).toMatch(/^[a-z]+$/);

      const p = reviewerKeyPath(home);
      expect(p).toBe(path.join(home, "engine.reviewer.key"));
      expect(first.reviewer.path).toBe(p);
      expect(fs.readFileSync(p, "utf8").trim()).toBe(first.reviewer.secret);
      if (process.platform !== "win32") expect(fs.statSync(p).mode & 0o777).toBe(0o600);

      expect((await ensureLocalSecrets(home, {})).reviewer).toEqual(first.reviewer);
      expect(reviewerEngineEnv(first.reviewer)).toEqual({ LELU_REVIEWER_KEYS: `human:${first.reviewer.secret}` });
    } finally {
      fs.rmSync(home, { recursive: true, force: true });
    }
  });
});

describe("resolveReviewerCredential", () => {
  const withHome = async (fn: (home: string) => Promise<void>) => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-reviewer-"));
    try { await fn(home); } finally { fs.rmSync(home, { recursive: true, force: true }); }
  };

  it("writes no reviewer file when you set LELU_REVIEWER_KEYS or LELU_REVIEWER_KEY_HASHES", async () => {
    for (const env of [{ LELU_REVIEWER_KEYS: "me:my-own-reviewer-secret" }, { LELU_REVIEWER_KEY_HASHES: `me:${"a".repeat(64)}` }]) {
      await withHome(async (home) => {
        const r = await resolveReviewerCredential(home, env);
        expect(r).toEqual({ kind: "env" });
        expect(reviewerEngineEnv(r)).toEqual({});
        expect(fs.existsSync(reviewerKeyPath(home))).toBe(false);
      });
    }
  });

  it("uses only the stored digest when engine.reviewer.sha256 exists, and writes no plaintext key", async () => {
    await withHome(async (home) => {
      const digest = reviewerSecretSha256("lelu_review_kept-by-the-human");
      fs.writeFileSync(reviewerKeyHashPath(home), `${digest.toUpperCase()}\n`);
      const r = await resolveReviewerCredential(home, {});
      expect(r).toEqual({ kind: "hash", path: reviewerKeyHashPath(home), digest });
      expect(reviewerEngineEnv(r)).toEqual({ LELU_REVIEWER_KEY_HASHES: `human:${digest}` });
      expect(fs.existsSync(reviewerKeyPath(home))).toBe(false);
    });
  });

  it("passes a stored scrypt digest through as it is", async () => {
    await withHome(async (home) => {
      const digest = `scrypt$131072$8$1$${"ab".repeat(16)}$${"cd".repeat(32)}`;
      fs.writeFileSync(reviewerKeyHashPath(home), `${digest}\n`);
      const r = await resolveReviewerCredential(home, {});
      expect(r).toEqual({ kind: "hash", path: reviewerKeyHashPath(home), digest });
      expect(reviewerEngineEnv(r)).toEqual({ LELU_REVIEWER_KEY_HASHES: `human:${digest}` });
      expect(reviewerKeyNotice(r, { home }).join("\n")).toMatch(/only its scrypt digest is on this machine/);
    });
  });

  it("refuses a damaged digest file instead of falling back to a plaintext key", async () => {
    await withHome(async (home) => {
      fs.writeFileSync(reviewerKeyHashPath(home), "not-a-digest\n");
      await expect(resolveReviewerCredential(home, {})).rejects.toThrow(/SHA-256 digest/);
      expect(fs.existsSync(reviewerKeyPath(home))).toBe(false);
    });
  });
});

describe("reviewerKeyNotice", () => {
  it("warns in file mode that the agent's user can read the key, and names the fix", () => {
    const lines = reviewerKeyNotice({ kind: "file", path: "/h/.lelu/engine.reviewer.key", secret: "lelu_review_SECRET" }, { home: "/h/.lelu", fileMode: 0o100600 });
    const text = lines.join("\n");
    expect(text).toContain("/h/.lelu/engine.reviewer.key");
    expect(text).toMatch(/WARNING: the reviewer key file is readable by this OS user/);
    expect(text).toContain("npx lelu-mcp reviewer-key");
    expect(text).not.toContain("SECRET");
    expect(text).not.toMatch(/other users/);
  });

  it("also warns when other users can read the key file", () => {
    const text = reviewerKeyNotice({ kind: "file", path: "/k", secret: "s" }, { home: "/h", fileMode: 0o100644 }).join("\n");
    expect(text).toMatch(/readable by other users \(mode 644\)/);
    expect(text).toContain("chmod 600 /k");
  });

  it("does not warn in hash or env mode, except about a plaintext key left behind", () => {
    const hash = { kind: "hash", path: "/h/engine.reviewer.sha256", digest: "a".repeat(64) } as const;
    expect(reviewerKeyNotice(hash, { home: "/h" }).join("\n")).not.toMatch(/WARNING/);
    expect(reviewerKeyNotice(hash, { home: "/h", plaintextLeftover: true }).join("\n"))
      .toMatch(/WARNING: .*engine\.reviewer\.key is no longer used/);
    expect(reviewerKeyNotice({ kind: "env" }).join("\n")).not.toMatch(/WARNING/);
  });
});

describe("sha256Hex", () => {
  it("matches a known SHA-256 digest", () => {
    // sha256("hello world") — verified against `sha256sum` output.
    expect(sha256Hex(Buffer.from("hello world"))).toBe(
      "b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9"
    );
  });

  it("produces different digests for different content", () => {
    expect(sha256Hex(Buffer.from("a"))).not.toBe(sha256Hex(Buffer.from("b")));
  });
});

describe("findChecksum", () => {
  const sums = [
    "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  lelu-engine-linux-amd64",
    "b5bb9d8014a0f9b1d61e21e796d78dccdf1352f23cd32812f4850b878ae4944c  lelu-engine-linux-arm64",
    "aaf4c61ddcc5e8a2dabede0f3b482cd9aea9434d1efe1e3d5a04b3fd0da5a9c8  lelu-engine-darwin-amd64",
  ].join("\n");

  it("finds the digest for a listed asset", () => {
    expect(findChecksum(sums, "lelu-engine-linux-amd64")).toBe(
      "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
    );
  });

  it("returns null for an asset not in the checksums file", () => {
    expect(findChecksum(sums, "lelu-engine-windows-amd64.exe")).toBeNull();
  });

  it("returns null for empty checksums text", () => {
    expect(findChecksum("", "lelu-engine-linux-amd64")).toBeNull();
  });

  it("is case-insensitive on the hex digest but exact on the filename", () => {
    const upper = "E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855  lelu-engine-linux-amd64";
    expect(findChecksum(upper, "lelu-engine-linux-amd64")).toBe(
      "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
    );
    expect(findChecksum(sums, "lelu-engine-linux-amd6")).toBeNull();
  });

  it("handles the sha256sum '*' binary-mode marker before the filename", () => {
    const withMarker = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855 *lelu-engine-linux-amd64";
    expect(findChecksum(withMarker, "lelu-engine-linux-amd64")).toBe(
      "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
    );
  });

  it("ignores blank lines", () => {
    const withBlanks = `\n${sums}\n\n`;
    expect(findChecksum(withBlanks, "lelu-engine-linux-arm64")).toBe(
      "b5bb9d8014a0f9b1d61e21e796d78dccdf1352f23cd32812f4850b878ae4944c"
    );
  });
});

describe("starterPolicy", () => {
  // First match wins, so ordering is the security property: every deny and
  // review rule for risky names must come before the first allow prefix.
  const ruleIds = (yaml: string) => [...yaml.matchAll(/- id: (\S+)/g)].map((m) => m[1]!);

  for (const preset of POLICY_PRESETS) {
    it(`${preset}: secret, destructive and exec rules precede every allow rule`, () => {
      const ids = ruleIds(starterPolicy(preset, "~/.lelu/policy.yaml"));
      const firstAllow = ids.findIndex((id) => id.startsWith("allow-"));
      expect(firstAllow).toBeGreaterThan(0);
      for (const id of ["review-secret", "review-credential", "review-env-file", "review-secret-path", "deny-destroy", "deny-rm", "deny-remove", "deny-sql", "deny-command"]) {
        const idx = ids.indexOf(id);
        expect(idx, id).toBeGreaterThanOrEqual(0);
        expect(idx, id).toBeLessThan(firstAllow);
      }
      expect(ids.at(-1)).toBe("default-deny");
    });
  }

  it("coding-agent allows the edit/test loop and reviews installs and pushes", () => {
    const yaml = starterPolicy("coding-agent", "x");
    const ids = ruleIds(yaml);
    expect(ids).toEqual(expect.arrayContaining(["allow-edit", "allow-run-tests", "review-install", "review-push", "review-deploy"]));
    expect(ids.indexOf("review-push")).toBeLessThan(ids.indexOf("allow-edit"));
    expect(yaml).toContain('guidance: "Push to a new branch and open a pull request instead."');
  });

  // GitHub's create_or_update_file commits to any branch, so "create_*" must
  // not run by default. scripts/check-starter-policy.mjs asks the real engine.
  it("coding-agent reviews create_* apart from the everyday names", () => {
    const yaml = starterPolicy("coding-agent", "x");
    const ids = ruleIds(yaml);
    for (const id of ["allow-create-file", "allow-create-directory", "allow-create-branch", "allow-create-pull-request"]) {
      expect(ids, id).toContain(id);
      expect(ids.indexOf(id), id).toBeLessThan(ids.indexOf("review-create"));
    }
    expect(yaml).toContain(`- id: review-create\n    match: "create_*"\n    decision: human_review\n`);
    // Engine 0.4.2 ignores except, so the release lookups need rules of their own.
    expect(yaml).toContain(`- id: review-release\n    match: "*release*"\n    decision: human_review\n`);
    for (const id of ["allow-list-releases", "allow-get-latest-release", "allow-get-release-by-tag"]) {
      expect(ids, id).toContain(id);
      expect(ids.indexOf(id), id).toBeLessThan(ids.indexOf("review-release"));
    }
    expect(ids).not.toContain("allow-create");
    expect(ids).not.toContain("allow-create-verb");
    expect(new Set(ids).size).toBe(ids.length);
    expect(ruleIds(starterPolicy("general", "x"))).toContain("allow-create");
  });

  it("general does not allow edits or tests", () => {
    const ids = ruleIds(starterPolicy("general", "x"));
    expect(ids).not.toContain("allow-edit");
    expect(ids).not.toContain("allow-run-tests");
  });

  // read_file(path=".env") matches "read_*"; review-secret-path is what sends
  // it to review. The pattern is RE2 for the engine; it is also valid
  // JavaScript once the (?is) prefix is turned into flags.
  it("review-secret-path matches secret files and not ordinary ones", () => {
    const re = new RegExp(SECRET_PATH_RE.replace(/^\(\?is\)/, ""), "is");
    for (const p of [".env", "app/.env.production", "~/.ssh/id_ed25519", "/home/u/.aws/credentials", "C:\\Users\\me\\.ssh\\id_rsa",
      "config/server.pem", "certs/tls.key", "~/.lelu/engine.reviewer.key", ".npmrc", "deploy/secrets.yaml", "~/.kube/config",
      "/app/.env ", "/app/.env\n", "/app/.env/", ".env.", "'.env'", ".env:12", "https://x.test/.env?raw=1", "file:.env",
      "/etc/shadow", "/etc//shadow", "/etc/./shadow", "/etc/shadow-", "/private/etc/sudoers", "~/.git-credentials", "~/.azure/token"]) {
      expect(re.test(p), p).toBe(true);
    }
    for (const p of ["src/app.ts", "src/environment.ts", "docs/keys.md", "envoy.yaml", "src/secret_santa.ts", "README.md", "monkey.png",
      "docs/etc/shadows.md", "src/shadow.ts", "/etc/hosts", "environment", "src/tokens.ts", "https://x.test/keyboard?q=1", "docs/.envision.md"]) {
      expect(re.test(p), p).toBe(false);
    }
    expect(starterPolicy("coding-agent", "x")).toContain("id: review-secret-path");
  });

  it("checks path arguments under any common name, not content", () => {
    const re = new RegExp(PATH_KEY_RE.replace(/^\(\?i\)/, ""), "i");
    for (const k of ["path", "paths", "filePath", "file_path", "inputFile", "files", "p", "id", "uri", "targetUrl", "dest", "directory"]) {
      expect(re.test(k), k).toBe(true);
    }
    for (const k of ["content", "file_content", "fileText", "query", "message", "limit", "body"]) {
      expect(re.test(k), k).toBe(false);
    }
  });

  // engine/internal/server/starter_policy_test.go runs these files in the real
  // engine. After changing the starter policy: npx vitest run -u
  for (const preset of POLICY_PRESETS) {
    it(`${preset}: testdata holds the current policy`, async () => {
      await expect(starterPolicy(preset, "~/.lelu/policy.yaml")).toMatchFileSnapshot(`../testdata/starter-policy.${preset}.yaml`);
    });
  }

  // #224: "*delete*" and "*drop*" stay substring matches (so "deleteall" and
  // "droptable" are denied) but skip "undelete_*" and "dropdown_*".
  it("carves undelete and dropdown out of the destructive denies", () => {
    for (const preset of POLICY_PRESETS) {
      const yaml = starterPolicy(preset, "x");
      expect(yaml).toContain(`- id: deny-delete\n    match: "*delete*"\n    except: ["undelete", "undelete_*"]\n    decision: deny\n`);
      expect(yaml).toContain(`- id: deny-drop\n    match: "*drop*"\n    except: ["dropdown", "dropdown_*"]\n    decision: deny\n`);
      expect(yaml).toContain(`- id: deny-wipe\n    match: "*wipe*"\n    decision: deny\n`);
    }
  });

  it("names the policy file in the default-deny reason", () => {
    expect(starterPolicy("general", "/custom/p.yaml")).toContain("Add one to /custom/p.yaml and restart.");
  });
});

describe("resolvePreset", () => {
  it("defaults to general and rejects unknown presets", () => {
    const prev = process.env["LELU_POLICY_PRESET"];
    delete process.env["LELU_POLICY_PRESET"];
    try {
      expect(resolvePreset()).toBe("general");
      expect(resolvePreset("coding-agent")).toBe("coding-agent");
      expect(() => resolvePreset("nope")).toThrow(/Unknown policy preset/);
    } finally {
      if (prev !== undefined) process.env["LELU_POLICY_PRESET"] = prev;
    }
  });
});

// Issue #196: the engine log relay split each data chunk on "\n" and printed
// the pieces, so a line that straddled two chunks came out as two lines.
describe("createLineRelay", () => {
  const collect = () => {
    const lines: string[] = [];
    return { lines, relay: createLineRelay((line) => lines.push(line)) };
  };

  it("relays a line split across two chunks as one line", () => {
    const { lines, relay } = collect();
    const audit = '{"seq":572,"decision":"human_review","signature":"TDcViy0Cy8fhKrl5FCkpw9ta_ZNS6ZjRvtDFjzwyrigNHQTobxDw"}';
    const cut = audit.indexOf("ZjRv") + 4; // inside the signature
    relay.write(Buffer.from(audit.slice(0, cut)));
    expect(lines).toEqual([]); // nothing until the newline arrives
    relay.write(Buffer.from(`${audit.slice(cut)}\n`));
    expect(lines).toEqual([audit]);
    expect(JSON.parse(lines[0]!).seq).toBe(572);
  });

  it("keeps a multi-byte character that is split across two chunks", () => {
    const { lines, relay } = collect();
    const line = "reason: café ✓ 審査 🔒 done";
    const bytes = Buffer.from(`${line}\n`);
    // Cut inside every multi-byte character in turn: é (2 bytes), ✓ and the
    // CJK characters (3 bytes each), 🔒 (4 bytes).
    for (let cut = 1; cut < bytes.length; cut++) {
      relay.write(bytes.subarray(0, cut));
      relay.write(bytes.subarray(cut));
    }
    expect(lines).toHaveLength(bytes.length - 1);
    expect(new Set(lines)).toEqual(new Set([line]));
    expect(lines.join("")).not.toContain("\uFFFD");
  });

  it("relays a line delivered one byte at a time", () => {
    const { lines, relay } = collect();
    const text = '{"seq":1,"note":"naïve 🔒"}\nsecond line\n';
    for (const byte of Buffer.from(text)) relay.write(Buffer.from([byte]));
    expect(lines).toEqual(['{"seq":1,"note":"naïve 🔒"}', "second line"]);
  });

  it("relays every line of a chunk that holds several, and carries the unfinished one", () => {
    const { lines, relay } = collect();
    relay.write(Buffer.from("one\ntwo\nthr"));
    expect(lines).toEqual(["one", "two"]);
    relay.write(Buffer.from("ee\nfour\n"));
    expect(lines).toEqual(["one", "two", "three", "four"]);
  });

  it("drops blank lines and leaves the rest of a line untouched", () => {
    const { lines, relay } = collect();
    relay.write(Buffer.from("\n  \n  indented, trailing space \n\n"));
    expect(lines).toEqual(["  indented, trailing space "]);
  });

  it("flushes a last line that has no newline on end, once", () => {
    const { lines, relay } = collect();
    relay.write(Buffer.from("done\nlast line without newline"));
    expect(lines).toEqual(["done"]);
    relay.end();
    relay.end();
    expect(lines).toEqual(["done", "last line without newline"]);
    relay.write(Buffer.from("ignored after end\n"));
    expect(lines).toEqual(["done", "last line without newline"]);
  });

  it("emits nothing on end when the stream ended on a newline", () => {
    const { lines, relay } = collect();
    relay.write(Buffer.from("only\n"));
    relay.end();
    expect(lines).toEqual(["only"]);
  });

  it("keeps a separate remainder per relay, so stdout and stderr lines are not joined", () => {
    const lines: string[] = [];
    const stdout = createLineRelay((line) => lines.push(line));
    const stderr = createLineRelay((line) => lines.push(line));
    // Half an audit line on stdout, then a whole log line on stderr, then the
    // rest of the audit line. One shared remainder would relay
    // '{"seq":7,"sig":"abc2026/12/02 engine log line'.
    stdout.write(Buffer.from('{"seq":7,"sig":"abc'));
    stderr.write(Buffer.from("2026/12/02 engine log line\n"));
    stdout.write(Buffer.from('def"}\n'));
    expect(lines).toEqual(["2026/12/02 engine log line", '{"seq":7,"sig":"abcdef"}']);
  });
});

describe("relayLines", () => {
  it("relays whole lines from a stream and flushes the last one when it ends", async () => {
    const stream = new PassThrough();
    const lines: string[] = [];
    relayLines(stream, (line) => lines.push(line));
    const bytes = Buffer.from('{"seq":1,"who":"zoë"}\n{"seq":2}\ntail without newline');
    const cut = bytes.indexOf(0xc3) + 1; // between the two bytes of "ë"
    stream.write(bytes.subarray(0, cut));
    stream.write(bytes.subarray(cut));
    stream.end();
    await new Promise((resolve) => stream.once("close", resolve));
    expect(lines).toEqual(['{"seq":1,"who":"zoë"}', '{"seq":2}', "tail without newline"]);
  });

  it("flushes the last line when the stream is destroyed without ending", async () => {
    const stream = new PassThrough();
    const lines: string[] = [];
    relayLines(stream, (line) => lines.push(line));
    stream.write(Buffer.from("partial"));
    await new Promise((resolve) => setImmediate(resolve));
    stream.destroy();
    await new Promise((resolve) => stream.once("close", resolve));
    expect(lines).toEqual(["partial"]);
  });
});

describe("resolveAuditFile", () => {
  const cwd = path.resolve(os.tmpdir(), "work");

  it("is undefined when neither the flag nor LELU_AUDIT_LOG_PATH is set", () => {
    expect(resolveAuditFile(undefined, {}, cwd)).toBeUndefined();
    expect(resolveAuditFile(undefined, { LELU_AUDIT_LOG_PATH: "  " }, cwd)).toBeUndefined();
  });

  it("makes a relative path absolute against the current directory", () => {
    expect(resolveAuditFile("logs/audit.jsonl", {}, cwd)).toBe(path.join(cwd, "logs", "audit.jsonl"));
    expect(resolveAuditFile(undefined, { LELU_AUDIT_LOG_PATH: "audit.jsonl" }, cwd)).toBe(path.join(cwd, "audit.jsonl"));
  });

  it("keeps an absolute path, and the flag wins over the variable", () => {
    const abs = path.resolve(os.tmpdir(), "elsewhere", "audit.jsonl");
    expect(resolveAuditFile(abs, { LELU_AUDIT_LOG_PATH: "from-env.jsonl" }, cwd)).toBe(abs);
  });

  // An MCP host that starts lelu-mcp from a JSON config does not expand "~".
  it("expands a leading ~ to the home directory, for the flag and the variable", () => {
    const home = path.resolve(os.tmpdir(), "home", "pat");
    expect(resolveAuditFile("~/.lelu/audit.jsonl", {}, cwd, home)).toBe(path.join(home, ".lelu", "audit.jsonl"));
    expect(resolveAuditFile(undefined, { LELU_AUDIT_LOG_PATH: "~/.lelu/audit.jsonl" }, cwd, home)).toBe(path.join(home, ".lelu", "audit.jsonl"));
    expect(resolveAuditFile("~", {}, cwd, home)).toBe(home);
  });

  it("leaves ~ alone when it is not the leading path element", () => {
    const home = path.resolve(os.tmpdir(), "home", "pat");
    expect(resolveAuditFile("~sam/audit.jsonl", {}, cwd, home)).toBe(path.join(cwd, "~sam", "audit.jsonl"));
    expect(resolveAuditFile("logs/~/audit.jsonl", {}, cwd, home)).toBe(path.join(cwd, "logs", "~", "audit.jsonl"));
    expect(resolveAuditFile("audit~.jsonl", {}, cwd, home)).toBe(path.join(cwd, "audit~.jsonl"));
  });

  it("rejects a flag with no value", () => {
    expect(() => resolveAuditFile("true", {}, cwd)).toThrow(/--audit-file needs a file path/);
    expect(() => resolveAuditFile(" ", {}, cwd)).toThrow(/--audit-file needs a file path/);
  });
});

describe("policyEngineWarning", () => {
  const policy = starterPolicy("general", "x");

  it("is silent for an engine that reads when: conditions, and for policies without them", () => {
    for (const v of [STARTER_POLICY_MIN_ENGINE_VERSION, "0.4.5", "engine-v1.0.0", "dev"]) {
      expect(policyEngineWarning(v, policy), v).toBeUndefined();
    }
    expect(policyEngineWarning("0.3.0", "rules:\n  # when: is optional\n  - id: a\n")).toBeUndefined();
  });

  it("names the version found and the version needed", () => {
    expect(policyEngineWarning("0.4.0", policy)).toContain("reports version 0.4.0");
    expect(policyEngineWarning("0.4.0", policy)).toContain(`engine ${STARTER_POLICY_MIN_ENGINE_VERSION} or newer`);
    expect(policyEngineWarning("0.4.1", policy)).toContain("refuses every call");
    expect(policyEngineWarning(undefined, policy)).toContain("did not report a version");
  });
});

describe("engineSupportsAuditFile", () => {
  it("accepts the first release with the setting, newer ones, and source builds", () => {
    for (const v of [AUDIT_FILE_MIN_ENGINE_VERSION, "0.4.5", "0.5.0", "1.0.0", "v0.4.4", "engine-v0.4.4", "dev"]) {
      expect(engineSupportsAuditFile(v), v).toBe(true);
    }
  });

  it("refuses older releases, prereleases of the first one, and versions it cannot read", () => {
    for (const v of ["0.4.3", "0.3.9", "0.4.4-rc.1", "test", "", undefined]) {
      expect(engineSupportsAuditFile(v), String(v)).toBe(false);
    }
  });

  it("the error names the version found, the version needed and the file", () => {
    const msg = auditFileUnsupportedMessage("0.4.2", "/var/log/audit.jsonl");
    expect(msg).toContain("reports version 0.4.2");
    expect(msg).toContain(`engine ${AUDIT_FILE_MIN_ENGINE_VERSION} or newer`);
    expect(msg).toContain("/var/log/audit.jsonl");
    expect(auditFileUnsupportedMessage(undefined, "a")).toContain("did not report a version");
  });
});

describe("starterPolicy with a Windows path", () => {
  it("escapes backslashes in the default-deny reason", () => {
    const file = "~\\.lelu\\policy.yaml";
    for (const preset of ["general", "coding-agent"] as const) {
      const line = starterPolicy(preset, file).split("\n").find((l) => l.includes("Default-deny:"))!;
      expect(JSON.parse(line.slice(line.indexOf('"')))).toContain(file);
    }
  });
});

describe("a starter policy an older lelu-mcp wrote on Windows (#454)", () => {
  const file = "~\\.lelu\\policy.yaml";
  // As written before 0.1.10: the path's backslashes were not escaped.
  const broken = (preset: "general" | "coding-agent") => starterPolicy(preset, file).replace(JSON.stringify(file).slice(1, -1), () => file);

  it("is repaired to what is written today, and only once", () => {
    for (const preset of ["general", "coding-agent"] as const) {
      expect(broken(preset)).not.toBe(starterPolicy(preset, file));
      expect(repairStarterPolicy(broken(preset))).toBe(starterPolicy(preset, file));
      expect(repairStarterPolicy(starterPolicy(preset, file))).toBeUndefined();
    }
    expect(repairStarterPolicy(starterPolicy("general", "~/.lelu/policy.yaml"))).toBeUndefined();
  });

  it("keeps the user's own edits and line endings", () => {
    const mine = '  - id: mine\r\n    match: "x"\r\n    decision: deny\r\n    reason: "C:\\\\tmp is mine"\r\n';
    const fixed = repairStarterPolicy(mine + broken("general").replaceAll("\n", "\r\n"));
    expect(fixed).toBe(mine + starterPolicy("general", file).replaceAll("\n", "\r\n"));
  });

  it("is repaired in place on start, and a good file is not rewritten", async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-repair-"));
    const before = process.env["LELU_POLICY_PATH"];
    const p = path.join(dir, "policy.yaml");
    process.env["LELU_POLICY_PATH"] = p;
    try {
      fs.writeFileSync(p, broken("general"));
      expect(await ensurePolicy("general")).toBe(p);
      expect(fs.readFileSync(p, "utf8")).toBe(starterPolicy("general", file));
      const old = new Date(2020, 0, 1);
      fs.utimesSync(p, old, old);
      await ensurePolicy("general");
      expect(fs.statSync(p).mtime).toEqual(old);
    } finally {
      if (before === undefined) delete process.env["LELU_POLICY_PATH"]; else process.env["LELU_POLICY_PATH"] = before;
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });
});
