import { describe, it, expect, vi, beforeEach } from "vitest";
import { LeluClient } from "../src/index.js";

const mockFetch = vi.fn();
vi.stubGlobal("fetch", mockFetch);

function mockOK(body: unknown) {
  mockFetch.mockResolvedValueOnce({ ok: true, status: 200, json: async () => body });
}

function lastCall(): { url: string; method: string; body: Record<string, unknown> | undefined; headers: Record<string, string> } {
  const [url, init] = mockFetch.mock.calls[mockFetch.mock.calls.length - 1] as [string, { method: string; body?: string; headers: Record<string, string> }];
  return { url, method: init.method, body: init.body ? JSON.parse(init.body) : undefined, headers: init.headers };
}

describe("approval workflows", () => {
  let client: LeluClient;
  beforeEach(() => {
    mockFetch.mockReset();
    client = new LeluClient({ baseUrl: "http://localhost:8080" });
  });

  it("approveQueueItem sends scope and ttl_seconds for a standing grant", async () => {
    mockOK({ success: true, grant: { id: "g-1", scope: "action" } });
    const res = await client.approveQueueItem("rv-1", "alice", "ok", { reviewerKey: "secret", scope: "action", ttlSeconds: 600 });
    const call = lastCall();
    expect(call.url).toBe("http://localhost:8080/v1/queue/rv-1/approve");
    expect(call.body).toEqual({ resolved_by: "alice", note: "ok", scope: "action", ttl_seconds: 600 });
    expect(call.headers["X-Lelu-Reviewer-Key"]).toBe("secret");
    expect(res.grant?.id).toBe("g-1");
  });

  it("approveQueueItem sends neither field by default", async () => {
    mockOK({ success: true, status: "pending", approvals: 1, approvals_required: 2 });
    const res = await client.approveQueueItem("rv-1", "alice");
    expect(lastCall().body).toEqual({ resolved_by: "alice", note: "" });
    expect(res.status).toBe("pending");
  });

  it("reportExecution posts the receipt", async () => {
    mockOK({ review_id: "rv-1", execution: { status: "failed", error: "timeout" }, trace_id: "t" });
    await client.reportExecution("rv-1", { status: "failed", error: "timeout" });
    const call = lastCall();
    expect(call.url).toBe("http://localhost:8080/v1/queue/rv-1/executed");
    expect(call.method).toBe("POST");
    expect(call.body).toEqual({ status: "failed", error: "timeout" });
  });

  it("reportExecution takes the review id from a decision", async () => {
    mockOK({ review_id: "rv-9", execution: { status: "succeeded" }, trace_id: "t" });
    await client.reportExecution(
      { reviewId: "rv-9", requestId: "tr", tool: "x", decision: "human_review", reason: "", rule: "", latencyMs: 0, mode: "live", timestamp: "", allowed: false, computed: false } as never,
      { status: "succeeded", outputHash: "sha256:1" },
    );
    expect(lastCall().url).toBe("http://localhost:8080/v1/queue/rv-9/executed");
    expect(lastCall().body).toEqual({ status: "succeeded", output_hash: "sha256:1" });
  });

  it("listGrants and revokeGrant hit the grant endpoints", async () => {
    mockOK({ grants: [], count: 0 });
    await client.listGrants({ activeOnly: true });
    expect(lastCall().url).toBe("http://localhost:8080/v1/grants?active=true");
    mockOK({ grant: { id: "g 1" } });
    await client.revokeGrant("g 1");
    expect(lastCall().url).toBe("http://localhost:8080/v1/grants/g%201");
    expect(lastCall().method).toBe("DELETE");
  });
});
