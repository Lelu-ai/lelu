import { describe, it, expect, vi, beforeEach } from "vitest";
import { AuthEngineError, lelu, LeluClient } from "../src/index.js";

// ── Mock fetch globally ────────────────────────────────────────────────────────

const mockFetch = vi.fn();
vi.stubGlobal("fetch", mockFetch);

function mockOK(body: unknown) {
  mockFetch.mockResolvedValueOnce({
    ok: true,
    status: 200,
    json: async () => body,
  });
}

function mockEngineError(status: number, errorMsg: string) {
  mockFetch.mockResolvedValueOnce({
    ok: false,
    status,
    json: async () => ({ error: errorMsg }),
  });
}

// Mirrors the engine's POST /v1/agent/authorize response shape.
function authorizeResponse(allowed: boolean, reqId = "req-1") {
  return {
    allowed,
    requires_human_review: false,
    compute: false,
    reason: allowed ? "action allowed" : "action denied",
    trace_id: reqId,
    confidence_used: 0,
  };
}

function sentBody(callIndex = 0): Record<string, unknown> {
  const init = mockFetch.mock.calls[callIndex]?.[1] as { body: string };
  return JSON.parse(init.body);
}

// ─────────────────────────────────────────────────────────────────────────────

describe("lelu() factory", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("exposes the full client as .api", () => {
    const auth = lelu({ baseUrl: "http://localhost:8080" });
    expect(auth.api).toBeInstanceOf(LeluClient);
  });

  it("keeps the options it was created with", () => {
    const auth = lelu({ baseUrl: "http://localhost:8080", actor: "billing-agent" });
    expect(auth.options.actor).toBe("billing-agent");
  });

  describe("authorize()", () => {
    it("fills in the default actor when the request omits one", async () => {
      mockOK(authorizeResponse(true));
      const auth = lelu({ baseUrl: "http://localhost:8080", actor: "billing-agent" });

      const dec = await auth.authorize({ tool: "refund:process" });

      expect(dec.allowed).toBe(true);
      expect(sentBody().actor).toBe("billing-agent");
    });

    it("lets an explicit actor win over the default", async () => {
      mockOK(authorizeResponse(true));
      const auth = lelu({ baseUrl: "http://localhost:8080", actor: "billing-agent" });

      await auth.authorize({ tool: "refund:process", actor: "support-agent" });

      expect(sentBody().actor).toBe("support-agent");
    });

    it("sends no actor when neither default nor request provides one", async () => {
      mockOK(authorizeResponse(true));
      const auth = lelu({ baseUrl: "http://localhost:8080" });

      await auth.authorize({ tool: "refund:process" });

      expect(sentBody().actor).toBeUndefined();
    });
  });

  describe("handler()", () => {
    const base = "http://localhost:3000/api/lelu";

    function post(path: string, body: unknown, headers: Record<string, string> = {}): Request {
      return new Request(`${base}${path}`, {
        method: "POST",
        body: JSON.stringify(body),
        headers,
      });
    }

    // Stands in for an app's session check: the x-test-user header names the
    // caller, and "alice" is a reviewer.
    const authenticate = (request: Request) => {
      const user = request.headers.get("x-test-user");
      if (!user) return null;
      return user === "alice" ? { reviewer: "alice" } : {};
    };
    const asAlice = { "x-test-user": "alice" };

    it("routes POST /authorize to the engine and returns the decision", async () => {
      mockOK(authorizeResponse(true, "t-handler"));
      const auth = lelu({ baseUrl: "http://localhost:8080", actor: "billing-agent", authenticate });

      const res = await auth.handler(post("/authorize", { tool: "refund:process" }, { "x-test-user": "bob" }));
      const decision = await res.json();

      expect(res.status).toBe(200);
      expect(decision.allowed).toBe(true);
      expect(decision.requestId).toBe("t-handler");
      // Default actor applies through the handler too.
      expect(sentBody().actor).toBe("billing-agent");
    });

    it("routes GET /queue to the engine", async () => {
      mockOK({ items: [], count: 0 });
      const auth = lelu({ baseUrl: "http://localhost:8080", authenticate });

      const res = await auth.handler(new Request(`${base}/queue`, { headers: asAlice }));

      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ items: [], count: 0 });
    });

    it("routes POST /queue/:id/approve to the engine as the authenticated reviewer", async () => {
      mockOK({ success: true });
      const auth = lelu({ baseUrl: "http://localhost:8080", authenticate });

      const res = await auth.handler(
        post("/queue/item-1/approve", { resolvedBy: "mallory", note: "ok" }, asAlice)
      );

      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ success: true });
      const engineUrl = mockFetch.mock.calls[0]?.[0] as string;
      expect(engineUrl).toContain("/item-1/");
      // The body's resolvedBy is ignored; the resolver is the authenticated caller.
      expect(sentBody()).toEqual({ resolved_by: "alice", note: "ok" });
    });

    it("sends the reviewer key when resolving", async () => {
      mockOK({ success: true });
      const auth = lelu({ baseUrl: "http://localhost:8080", authenticate, reviewerKey: "rk-secret-0123456789" });

      await auth.handler(post("/queue/item-1/deny", {}, asAlice));

      const init = mockFetch.mock.calls[0]?.[1] as { headers: Record<string, string> };
      expect(init.headers["X-Lelu-Reviewer-Key"]).toBe("rk-secret-0123456789");
    });

    // Reported in the Nauro pilot (L-2): the handler served every route to
    // any caller and let the body name the reviewer.
    describe("access", () => {
      it("refuses everything but /ok when no authenticate option is set", async () => {
        const auth = lelu({ baseUrl: "http://localhost:8080" });

        for (const req of [
          post("/authorize", { tool: "refund:process" }),
          new Request(`${base}/queue`),
          post("/queue/item-1/approve", { resolvedBy: "alice" }),
          post("/queue/item-1/deny", { resolvedBy: "alice" }),
        ]) {
          const res = await auth.handler(req);
          expect(res.status).toBe(403);
          expect((await res.json()).error).toBe("handler_not_configured");
        }
        expect(mockFetch).not.toHaveBeenCalled();
      });

      it("returns 401 when authenticate refuses the caller", async () => {
        const auth = lelu({ baseUrl: "http://localhost:8080", authenticate });

        const res = await auth.handler(post("/queue/item-1/approve", { resolvedBy: "alice" }));

        expect(res.status).toBe(401);
        expect(mockFetch).not.toHaveBeenCalled();
      });

      it("keeps a caller who is not a reviewer out of the queue", async () => {
        const auth = lelu({ baseUrl: "http://localhost:8080", authenticate });
        const bob = { "x-test-user": "bob" };

        expect((await auth.handler(new Request(`${base}/queue`, { headers: bob }))).status).toBe(403);
        expect((await auth.handler(post("/queue/item-1/approve", {}, bob))).status).toBe(403);
        expect((await auth.handler(post("/queue/item-1/deny", {}, bob))).status).toBe(403);
        expect(mockFetch).not.toHaveBeenCalled();
      });

      it("accepts an async authenticate", async () => {
        mockOK({ items: [], count: 0 });
        const auth = lelu({
          baseUrl: "http://localhost:8080",
          authenticate: async () => ({ reviewer: "alice" }),
        });

        expect((await auth.handler(new Request(`${base}/queue`))).status).toBe(200);
      });
    });

    it("routes GET /ok to the health check", async () => {
      mockOK({ status: "ok" });
      const auth = lelu({ baseUrl: "http://localhost:8080" });

      const res = await auth.handler(new Request(`${base}/ok`));

      expect(await res.json()).toEqual({ ok: true });
    });

    it("returns 404 for unknown routes", async () => {
      const auth = lelu({ baseUrl: "http://localhost:8080", authenticate });

      const res = await auth.handler(new Request(`${base}/nope`, { headers: asAlice }));

      expect(res.status).toBe(404);
      expect(mockFetch).not.toHaveBeenCalled();
    });

    it("returns 404 for paths outside basePath", async () => {
      const auth = lelu({ baseUrl: "http://localhost:8080" });

      const res = await auth.handler(
        new Request("http://localhost:3000/other/authorize", { method: "POST", body: "{}" })
      );

      expect(res.status).toBe(404);
      expect(mockFetch).not.toHaveBeenCalled();
    });

    it("respects a custom basePath", async () => {
      mockOK({ status: "ok" });
      const auth = lelu({ baseUrl: "http://localhost:8080", basePath: "/auth/agent" });

      const res = await auth.handler(new Request("http://localhost:3000/auth/agent/ok"));

      expect(await res.json()).toEqual({ ok: true });
    });

    it("maps engine errors to the error status", async () => {
      mockEngineError(403, "denied by policy");
      const auth = lelu({ baseUrl: "http://localhost:8080", authenticate });

      const res = await auth.handler(post("/authorize", { tool: "refund:process" }, asAlice));

      expect(res.status).toBe(403);
    });

    it("trims trailing slashes from a custom basePath", async () => {
      mockOK({ status: "ok" });
      const auth = lelu({ baseUrl: "http://localhost:8080", basePath: "/auth/agent///" });

      const res = await auth.handler(new Request("http://localhost:3000/auth/agent//ok/"));

      expect(await res.json()).toEqual({ ok: true });
    });

    it("answers quickly for a path with a long run of slashes", async () => {
      // A trailing-slash regex backtracks quadratically on this shape.
      const auth = lelu({ baseUrl: "http://localhost:8080", authenticate });
      const path = `/api/lelu/ok${"/".repeat(50_000)}x`;

      const started = Date.now();
      const res = await auth.handler(new Request(`http://localhost:3000${path}`, { headers: asAlice }));

      expect(res.status).toBe(404);
      expect(Date.now() - started).toBeLessThan(1000);
    });

    it("does not send an unexpected error's message to the caller", async () => {
      const logged = vi.spyOn(console, "error").mockImplementation(() => {});
      const failing = () => {
        throw new Error("connect ECONNREFUSED /var/run/sessions.sock");
      };
      const auth = lelu({ baseUrl: "http://localhost:8080", authenticate: failing });

      const res = await auth.handler(post("/authorize", { tool: "refund:process" }));

      expect(res.status).toBe(500);
      expect(await res.json()).toEqual({ error: "internal_error" });
      expect(logged).toHaveBeenCalled();
      logged.mockRestore();
    });
  });
});

describe("redeeming on the lelu() instance", () => {
  const auth = lelu({ baseUrl: "http://localhost:8080", actor: "invoice_bot" });
  const req = { tool: "invoice:pay", args: { id: 1 } };

  beforeEach(() => {
    mockFetch.mockReset();
  });

  it("waitAndRedeem sends the default actor, like authorize()", async () => {
    mockOK({ ...authorizeResponse(false), requires_human_review: true, review_id: "rv-1" });
    mockOK({ id: "rv-1", status: "approved" });
    mockOK({ allowed: true, reason: "ok", review_id: "rv-1" });
    const decision = await auth.authorize(req);
    const result = await auth.waitAndRedeem(decision, req, { timeoutMs: 1_000 });
    expect(result.allowed).toBe(true);
    expect(sentBody(0)["actor"]).toBe("invoice_bot");
    expect(String(mockFetch.mock.calls[2]![0])).toContain("/v1/queue/rv-1/redeem");
    expect(sentBody(2)).toEqual(sentBody(0));
  });

  it("redeemReview sends the default actor, and keeps one the request names", async () => {
    mockOK({ allowed: true, reason: "ok" });
    mockOK({ allowed: true, reason: "ok" });
    await auth.redeemReview("rv-1", req);
    await auth.redeemReview("rv-1", { ...req, actor: "other_bot" });
    expect(sentBody(0)["actor"]).toBe("invoice_bot");
    expect(sentBody(1)["actor"]).toBe("other_bot");
  });
});

describe("an engine that does not answer", () => {
  const auth = lelu({ baseUrl: "http://engine.internal:8080", actor: "bot", timeoutMs: 20, authenticate: () => ({}) });
  const refused = () => new TypeError("fetch failed", { cause: Object.assign(new Error("connect ECONNREFUSED 10.0.0.1:8080"), { code: "ECONNREFUSED" }) });

  beforeEach(() => {
    mockFetch.mockReset();
  });

  it("rejects with an AuthEngineError that keeps the cause", async () => {
    const cause = refused();
    mockFetch.mockRejectedValue(cause);
    for (const call of [
      auth.authorize({ tool: "x" }),
      auth.api.listGrants(),
      auth.api.revokeGrant("g-1"),
      auth.api.getEnginePolicy(),
      auth.api.putEnginePolicy("rules: []"),
      auth.api.listAuditEvents(),
      auth.api.waitForApproval("rv-1", { timeoutMs: 50 }),
    ]) {
      const err = await call.catch((e: unknown) => e);
      expect(err).toBeInstanceOf(AuthEngineError);
      expect(err).toMatchObject({ status: undefined, cause });
      expect((err as Error).message).toMatch(/^(GET|POST|PUT|DELETE) \/\S+ failed: could not reach the engine \(ECONNREFUSED\)$/);
    }
  });

  it("says so when the request timed out", async () => {
    mockFetch.mockImplementation((_url: string, init: { signal: AbortSignal }) =>
      new Promise((_resolve, reject) => init.signal.addEventListener("abort", () => reject(init.signal.reason))));
    await expect(auth.authorize({ tool: "x" })).rejects.toThrow("POST /v1/agent/authorize failed: the engine did not answer in time");
  });

  it("answers 502 from the handler without the engine's address", async () => {
    mockFetch.mockRejectedValue(refused());
    const res = await auth.handler(new Request("http://app/api/lelu/authorize", { method: "POST", body: JSON.stringify({ tool: "x" }) }));
    expect(res.status).toBe(502);
    expect(await res.text()).not.toMatch(/engine\.internal|10\.0\.0\.1/);
  });
});
