import * as http from "node:http";
import * as net from "node:net";
import { afterEach, describe, expect, it } from "vitest";
import type { EngineRecord } from "./engine-registry.js";
import { describeCall, pendingReviews, printable, resolveReview } from "./review.js";

const KEYS = { apiKey: "agent-key", reviewerKey: "reviewer-secret-1234" };
const servers: http.Server[] = [];
afterEach(() => { for (const s of servers.splice(0)) { s.closeAllConnections(); s.close(); } });

/** An engine holding `reviews`: answers like the real one, and records what it was asked. */
async function engine(reviews: Record<string, "pending" | "approved">, reviewerKey = KEYS.reviewerKey) {
  const seen: Array<{ url: string; body: string }> = [];
  const server = http.createServer((req, res) => {
    let body = "";
    req.on("data", (c) => { body += c; });
    req.on("end", () => {
      seen.push({ url: req.url!, body });
      const send = (status: number, json: object) => { res.writeHead(status, { "Content-Type": "application/json" }); res.end(JSON.stringify(json)); };
      const agentKey = req.headers.authorization === `Bearer ${KEYS.apiKey}`;
      if (agentKey !== (req.method === "POST")) return send(403, { error: "unauthorized" });
      if (req.headers["x-lelu-reviewer-key"] !== reviewerKey) return send(403, { error: "reviewer key required" });
      if (req.url!.startsWith("/v1/queue/pending")) {
        return send(200, {
          items: Object.entries(reviews).filter(([, s]) => s === "pending")
            .map(([id], i) => ({ id, actor: "bot", action: "write_file", reason: "held", args: { amount: 80 }, enqueued_at: `2026-01-01T00:00:0${i}Z` })),
        });
      }
      const m = /^\/v1\/queue\/([^/]+)\/(approve|deny)$/.exec(req.url!);
      const id = m && decodeURIComponent(m[1]!);
      if (!id || !(id in reviews)) return send(404, { error: "not found" });
      if (reviews[id] !== "pending") return send(409, { error: "already resolved" });
      reviews[id] = "approved";
      send(200, { ok: true });
    });
  });
  servers.push(server);
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  const record: EngineRecord = { url: `http://127.0.0.1:${(server.address() as net.AddressInfo).port}`, pid: 1, startedAt: "" };
  return { record, seen, reviews };
}
const dead: EngineRecord = { url: "http://127.0.0.1:1", pid: 2, startedAt: "" };

describe("answering a review", () => {
  it("reaches the engine holding the call, whichever it is", async () => {
    const a = await engine({ r1: "pending" });
    const b = await engine({ r2: "pending" });
    await resolveReview([b.record, dead, a.record], KEYS, "approve", "r1", "checked");
    expect(a.reviews).toEqual({ r1: "approved" });
    expect(b.reviews).toEqual({ r2: "pending" });
    expect(a.seen).toEqual([{ url: "/v1/queue/r1/approve", body: '{"note":"checked"}' }]);
  });

  it("reaches every engine that has a copy, since only one of them holds the call", async () => {
    const holder = await engine({ r1: "pending" });
    const copy = await engine({ r1: "pending" });
    await resolveReview([copy.record, holder.record], KEYS, "approve", "r1", "");
    expect(holder.reviews).toEqual({ r1: "approved" });
  });

  it("says when no engine has it, when it was already answered, and when the secret is wrong", async () => {
    const a = await engine({ done: "approved" });
    const other = await engine({ r1: "pending" }, "another-secret-567890");
    await expect(resolveReview([a.record], KEYS, "approve", "gone", "")).rejects.toThrow(/No running engine holds review gone/);
    await expect(resolveReview([a.record], KEYS, "deny", "done", "")).rejects.toThrow(/already answered, or has expired/);
    await expect(resolveReview([a.record, other.record], KEYS, "approve", "r1", "")).rejects.toThrow(/refused the reviewer secret/);
    await expect(resolveReview([dead], KEYS, "approve", "r1", "")).rejects.toThrow(/No running Lelu engine answered/);
  });

  it("can't be steered to another endpoint by the review ID", async () => {
    const a = await engine({});
    await expect(resolveReview([a.record], KEYS, "approve", "../policy?x=", "")).rejects.toThrow(/No running engine holds/);
    expect(a.seen[0]!.url).toBe("/v1/queue/..%2Fpolicy%3Fx%3D/approve");
  });
});

describe("listing reviews", () => {
  it("lists each review once, from every engine that answers", async () => {
    const a = await engine({ r1: "pending", r2: "pending", old: "approved" });
    const b = await engine({ r1: "pending" });
    expect((await pendingReviews([a.record, dead, b.record], KEYS)).map((r) => r.id).sort()).toEqual(["r1", "r2"]);
  });

  it("shows the arguments an approval would cover", async () => {
    const a = await engine({ r1: "pending" });
    const [r] = await pendingReviews([a.record], KEYS);
    expect(r!.call.join("\n")).toBe('Arguments: {\n  "amount": 80\n}');
  });

  it("shows everything else the approval binds", () => {
    const text = describeCall({ resource: { env: "prod" }, acting_for: "user_7", scope: "outbound", args: {} }).join("\n");
    expect(text).toContain('"env": "prod"');
    expect(text).toContain('"acting_for": "user_7"');
    expect(text).toContain('"scope": "outbound"');
    expect(text).toContain("Arguments: none sent to Lelu");
  });

  it("escapes hidden characters in arguments, so they can't redraw the terminal or fake a line", () => {
    const text = describeCall({ args: { to: "a\u001b[2J\u202eb\nArguments: {}" } }).join("\n");
    // eslint-disable-next-line no-control-regex
    expect(text).not.toMatch(/[\u001b\u202e]/);
    expect(text.split("\n")).toHaveLength(3);
  });

  it("says when arguments were shortened, previewed or redacted", () => {
    expect(describeCall({ args: { body: "x".repeat(10_000) } }).join("\n")).toContain("long values were shortened");
    expect(describeCall({ args: { a: 1 }, args_truncated: true }).join("\n")).toContain("only a preview");
    expect(describeCall({ args: { a: 1 }, args_redacted: true }).join("\n")).toContain("redacted");
  });

  it("prints a number JSON.parse would round exactly as it was sent", () => {
    const lines = describeCall({ args: { id: 9007199254740992 }, args_exact: '{"id":9007199254740993}' });
    expect(lines).toEqual(['Arguments: {"id":9007199254740993}']);
  });

  it("reports a refused secret instead of an empty list", async () => {
    const a = await engine({ r1: "pending" }, "another-secret-567890");
    await expect(pendingReviews([a.record], KEYS)).rejects.toThrow(/refused the reviewer secret/);
  });

  it("shows control characters an agent put in a name", () => {
    expect(printable("ok\u001b[2Jrm\u202e\nx")).toBe("ok\ufffd[2Jrm\ufffd\ufffdx");
  });
});
