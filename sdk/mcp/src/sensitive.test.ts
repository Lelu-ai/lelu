import { describe, expect, it } from "vitest";
import { containsPlaceholder, describeRedactions, redactSensitive, redactSensitiveDeep } from "./sensitive.js";

// Assembled at run time, so secret scanners don't take this file for a leak.
const join = (...parts: string[]) => parts.join("");
const AN = "a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8s9T0"; // 40 characters
const AWS_ID = join("AKIA", "Z7QHXW3N5RTB2KLM");
const GITHUB = join("ghp", "_", AN.slice(0, 36));
const PEM = (type = "RSA ") => join("-----BEGIN ", type, "PRIVATE KEY-----\n", `${AN}${AN.slice(0, 24)}\n`.repeat(4), "-----END ", type, "PRIVATE KEY-----");

const secrets = (s: string) => redactSensitive(s, "secrets");
const all = (s: string) => redactSensitive(s, "all");

describe("secrets with a known format", () => {
  const cases: Array<[string, string]> = [
    ["aws_access_key_id", AWS_ID],
    ["github_token", GITHUB],
    ["github_token", join("github", "_pat_", AN, "_", AN)],
    ["gitlab_token", join("glpat", "-", AN.slice(0, 20))],
    ["slack_token", join("xoxb", "-123456789012-", AN.slice(0, 24))],
    ["slack_webhook", join("https://hooks.slack", ".com/services/T0AAAAAAA/B0BBBBBBB/", AN.slice(0, 24))],
    ["google_api_key", join("AIza", AN.slice(0, 35))],
    ["google_client_secret", join("GOCSPX", "-", AN.slice(0, 28))],
    ["google_oauth_token", join("ya29", ".", AN)],
    ["stripe_key", join("sk", "_live_", AN.slice(0, 24))],
    ["npm_token", join("npm", "_", AN.slice(0, 36))],
    ["pypi_token", join("pypi", "-AgEIcHlwaS5vcmc", AN, AN)],
    ["huggingface_token", join("hf", "_", AN.slice(0, 34))],
    ["sendgrid_key", join("SG", ".", AN.slice(0, 22), ".", AN, "abc")],
    ["lelu_key", join("lelu", "_review_", AN)],
    ["lelu_key", join("lelu", "_sk_", AN.slice(0, 24))],
    ["api_key", join("sk", "-ant-api03-", AN)],
    ["api_key", join("sk", "-proj-", AN)],
    ["jwt", join("eyJ", "hbGciOiJIUzI1NiJ9", ".eyJ", "zdWIiOiIxMjM0NTY3ODkwIn0.", AN)],
    ["private_key", PEM()],
    ["private_key", PEM("OPENSSH ")],
    ["private_key", PEM("")],
  ];

  it.each(cases)("replaces %s", (type, value) => {
    const want = `[lelu-redacted:${type}]`;
    expect(secrets(`before ${value} after`)).toEqual({ text: `before ${want} after`, counts: { [type]: 1 } });
    expect(secrets(`(${value})`).text).toBe(`(${want})`);
    // JSON inside a string, where the character before the value is an "n" or a quote.
    const json = JSON.stringify({ log: `line one\n${value}\nline "three" ${value}` });
    expect(JSON.parse(secrets(json).text)).toEqual({ log: `line one\n${want}\nline "three" ${want}` });
    // Colored terminal output.
    expect(secrets(`\u001b[32m${value}\u001b[0m`).text).toBe(`\u001b[32m${want}\u001b[0m`);
  });

  it("keeps what is around a value", () => {
    expect(secrets(`Authorization: Bearer ${AN}\nHost: x`).text).toBe("Authorization: Bearer [lelu-redacted:auth_header]\nHost: x");
    expect(secrets(`curl -H 'authorization: Basic dXNlcjpodW50ZXIy' x`).text).toBe("curl -H 'authorization: Basic [lelu-redacted:auth_header]' x");
    expect(secrets(`got bearer ${AN}`).text).toBe("got bearer [lelu-redacted:bearer_token]");
    expect(secrets("postgres://app:hunter22@db:5432/x").text).toBe("postgres://app:[lelu-redacted:url_password]@db:5432/x");
    expect(secrets(`aws_secret_access_key = ${AN}`).text).toBe("aws_secret_access_key = [lelu-redacted:aws_secret_key]");
    expect(secrets(`"SecretAccessKey": "${AN}",`).text).toBe('"SecretAccessKey": "[lelu-redacted:aws_secret_key]",');
  });

  it("replaces a key whose end was cut off, and nothing after it", () => {
    const cut = PEM().split("\n").slice(0, 3).join("\n");
    expect(secrets(`${cut}\n\nNext section.`).text).toBe("[lelu-redacted:private_key]\n\nNext section.");
  });

  it("finds a real key after a line that only mentions one", () => {
    const text = `if (s.startsWith("-----BEGIN PRIVATE KEY-----")) ok();\n${PEM()}\ndone`;
    const out = secrets(text).text;
    expect(out).not.toContain(AN);
    expect(out.endsWith("\ndone")).toBe(true);
  });
});

describe("secrets known by their name", () => {
  it.each([
    ["DB_PASSWORD=hunter22", "DB_PASSWORD=[lelu-redacted:secret_value]"],
    ["export STRIPE_API_KEY=\"abc def 123\"", "export STRIPE_API_KEY=\"[lelu-redacted:secret_value]\""],
    ["POSTGRES_PASSWORD: hunter22", "POSTGRES_PASSWORD: [lelu-redacted:secret_value]"],
    ["TOKEN=abcdefgh", "TOKEN=[lelu-redacted:secret_value]"],
    ['{"client_secret": "s3cr3tvalue"}', '{"client_secret": "[lelu-redacted:secret_value]"}'],
    ['{"accessToken":"s3cr3tvalue"}', '{"accessToken":"[lelu-redacted:secret_value]"}'],
  ])("%s", (input, want) => {
    expect(secrets(input).text).toBe(want);
    const nested = JSON.stringify({ body: `x\n${input}` });
    expect(JSON.parse(secrets(nested).text)).toEqual({ body: `x\n${want}` });
  });
});

describe("text that only looks like a secret", () => {
  it.each([
    "DB_PASSWORD=${DB_PASSWORD}", 'API_KEY: "${API_KEY:-some-default}"', "lelu_review_time_to_decision_seconds_count", "DB_PASSWORD=<your password>", "API_KEY=your-api-key-here", "API_KEY=changeme",
    "PASSWORD=********", "const USE_CREDENTIALS = 'use-credentials'", "API_KEY: !!process.env.API_KEY,", "redis://:yourpassword@localhost", "API_KEY=xxxxxxxxxxxx", "MAX_TOKENS=4096000", "TOKEN_LIMIT=100000000",
    "JWT_PRIVATE_KEY=/run/secrets/jwt.pem", "API_KEY = process.env.API_KEY", "const TOKEN = getToken(user);",
    "DEFAULT_TOKEN = SomeClassName;", "API_KEY: string;", 'password: "Enter your password"',
    '{"password": "Enter your password"}', '{"password": "string"}', '{"next_token_count": "1234567"}',
    "sk-loading-indicator-container-large", "the bearer of this letter is authorized", "https://example.com:8080/a@b",
    "postgres://user:password@localhost/db", "commit 3f786850e387550fdab836ed7e6dc881de23001b",
    "sha512-z4PhNX7vuL3xVChQ1m2AB9Yg5AULVxXcg/SpIdNs6c5H0NE8XYXysP+DGNKHfuwvY7kxvUdBeoGlODJ6+SfaPg==",
    'if (pem.includes("-----BEGIN PRIVATE KEY-----")) return;', "id 550e8400-e29b-41d4-a716-446655440000",
    "contact bob@example.com or +1 415 555 2671", "4111 1111 1111 1111",
  ])("leaves %s", (text) => {
    expect(secrets(text)).toEqual({ text, counts: {} });
  });
});

describe("personal data", () => {
  it.each([
    ["email", "bob.o+tag@mail.example.co.uk"], ["credit_card", "4111 1111 1111 1111"], ["credit_card", "378282246310005"],
    ["credit_card", "5555-5555-5555-4444"], ["iban", "GB82 WEST 1234 5698 7654 32"], ["iban", "DE89370400440532013000"],
    ["us_ssn", "536-22-1234"], ["phone", "+1 415 555 2671"], ["phone", "(415) 555-2671"], ["phone", "+44 20 7946 0958"],
  ])("replaces %s %s in all mode only", (type, value) => {
    const want = `[lelu-redacted:${type}]`;
    expect(all(`x ${value}, y`)).toEqual({ text: `x ${want}, y`, counts: { [type]: 1 } });
    expect(JSON.parse(all(JSON.stringify({ a: `x\n${value}\ny` })).text)).toEqual({ a: `x\n${want}\ny` });
    expect(secrets(value).text).toBe(value);
  });

  it("does not take a following number or word into the match", () => {
    expect(all("4111 1111 1111 1111 123 left").text).toBe("[lelu-redacted:credit_card] 123 left");
    expect(all("GB82 WEST 1234 5698 7654 32 AND more").text).toBe("[lelu-redacted:iban] AND more");
  });

  it.each([
    "4111 1111 1111 1112", "order 1234567890123456", "2026-12-29 12:10:47", "192.168.100.200", "000-12-3456", "v1.22.333",
    "1735474247000", "GB82 WEST 1234 5698 7654 33", "550e8400-e29b-41d4-a716-446655440000", "user@localhost",
  ])("leaves %s", (text) => {
    expect(all(text)).toEqual({ text, counts: {} });
  });
});

describe("structured values", () => {
  it("replaces strings at any depth, and values under a secret field name", () => {
    const { value, counts } = redactSensitiveDeep({
      user: { name: "bob", password: "hunter22", clientSecret: "abcdefgh" }, env: { DB_PASSWORD: "hunter22" },
      list: [`key ${AWS_ID}`, 7, null, true], password: 12345678, next_token: "abcdefgh",
    }, "secrets");
    expect(value).toEqual({
      user: { name: "bob", password: "[lelu-redacted:secret_value]", clientSecret: "[lelu-redacted:secret_value]" },
      env: { DB_PASSWORD: "[lelu-redacted:secret_value]" },
      list: ["key [lelu-redacted:aws_access_key_id]", 7, null, true], password: 12345678, next_token: "abcdefgh",
    });
    expect(counts).toEqual({ secret_value: 3, aws_access_key_id: 1 });
  });

  it("keeps a __proto__ field as data", () => {
    const { value } = redactSensitiveDeep(JSON.parse('{"__proto__": {"a": "b"}}'), "secrets");
    expect(JSON.stringify(value)).toBe('{"__proto__":{"a":"b"}}');
  });
});

describe("the rest", () => {
  it("does nothing when off", () => {
    expect(redactSensitive(`${AWS_ID} a@b.com`, "off")).toEqual({ text: `${AWS_ID} a@b.com`, counts: {} });
    const v = { password: "hunter22" };
    expect(redactSensitiveDeep(v, "off")).toEqual({ value: v, counts: {} });
  });

  it("changes nothing the second time", () => {
    const once = all(`DB_PASSWORD=hunter22 ${AWS_ID} bob@example.com postgres://a:hunter22@h`).text;
    expect(all(once)).toEqual({ text: once, counts: {} });
  });

  it("describes counts without values", () => {
    expect(describeRedactions({})).toBeUndefined();
    expect(describeRedactions({ jwt: 1 })).toBe("1 value (jwt)");
    expect(describeRedactions({ jwt: 1, email: 2 })).toBe("3 values (email ×2, jwt)");
  });

  it("finds a placeholder anywhere in arguments", () => {
    expect(containsPlaceholder({ a: [{ b: "x [lelu-redacted:jwt] y" }] })).toBe(true);
    expect(containsPlaceholder({ "[lelu-redacted:jwt]": 1 })).toBe(true);
    expect(containsPlaceholder({ a: ["redacted", 1, null] })).toBe(false);
  });

  // Quadratic matching would take minutes on these; the bound is generous for slow CI machines.
  it.each([
    ["letters", "a"], ["digits", "1"], ["spaced digits", "1 "], ["dashes", "eyJ-"], ["jwt starts", "eyJa.eyJ"], ["key begins", "-----BEGIN PRIVATE KEY-----\n"],
    ["url starts", "ab://a:"], ["emails", "a@a."], ["names", "A_PASSWORD"], ["escapes", "\\n"], ["upper", "A_"], ["bearer", "bearer "], ["plus", "+1 "], ["iban", "GB82 "],
    ["base64", "abcDEF123+/"], ["quotes", '\\"a\\":'], ["brackets", "[0;"],
  ])("stays fast on 300 KB of %s", (_name, unit) => {
    const text = unit.repeat(Math.ceil(300_000 / unit.length));
    const start = performance.now();
    all(text);
    expect(performance.now() - start).toBeLessThan(3_000);
  }, 60_000);
});
