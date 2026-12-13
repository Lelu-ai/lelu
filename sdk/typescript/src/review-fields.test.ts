import { describe, it, expect, vi, beforeEach } from "vitest";
import { LeluClient, type ReviewQueueItem } from "../src/index.js";

// Fields the engine added for reviewers and policy (#253, #237, #382).

const mockFetch = vi.fn();
vi.stubGlobal("fetch", mockFetch);

function mockOK(body: unknown) {
  mockFetch.mockResolvedValueOnce({ ok: true, status: 200, json: async () => body });
}

describe("engine fields for reviews and confidence", () => {
  let client: LeluClient;
  beforeEach(() => {
    vi.clearAllMocks();
    client = new LeluClient({ baseUrl: "http://localhost:8080" });
  });

  it("authorize() reports whether confidence came from a provider signal", async () => {
    mockOK({ allowed: true, reason: "ok", trace_id: "t1", requires_human_review: false, provider_signal_present: true });
    expect((await client.authorize({ tool: "read" })).providerSignalPresent).toBe(true);

    mockOK({ allowed: false, reason: "r", trace_id: "t2", requires_human_review: true, provider_signal_present: false });
    expect((await client.authorize({ tool: "wire" })).providerSignalPresent).toBe(false);

    // An older engine that doesn't send it: absent, not false.
    mockOK({ allowed: true, reason: "ok", trace_id: "t3", requires_human_review: false });
    expect("providerSignalPresent" in (await client.authorize({ tool: "read" }))).toBe(false);
  });

  it("getQueueItem() returns why, due_at and sla_breached", async () => {
    const item: ReviewQueueItem = {
      id: "rv-1",
      tenant_id: "t",
      actor: "mailer",
      action: "send_email",
      confidence_score: 0.9,
      reason: "needs a person",
      enqueued_at: "2026-12-01T10:00:00Z",
      status: "pending",
      due_at: "2026-12-01T10:30:00Z",
      sla_breached: true,
      why: {
        checks: [{ check: "policy", outcome: "review", reason: "needs a person" }],
        confidence: 0.9,
        provider_signal_present: false,
        risk_score: 0.4,
      },
    };
    mockOK(item);
    const got = await client.getQueueItem("rv-1");
    expect(got.sla_breached).toBe(true);
    expect(got.due_at).toBe("2026-12-01T10:30:00Z");
    expect(got.why?.checks[0].check).toBe("policy");
    expect(got.why?.provider_signal_present).toBe(false);
  });

  it("listQueue() passes the engine's total through", async () => {
    mockOK({ items: [], count: 0, total: 12, offset: 0, limit: 50 });
    expect((await client.listQueue()).total).toBe(12);
  });
});
