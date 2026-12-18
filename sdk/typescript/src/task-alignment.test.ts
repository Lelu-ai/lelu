import { describe, it, expect, vi, beforeEach } from "vitest";
import { LeluClient } from "../src/index.js";

// #380: originalRequest is sent as original_request, and the engine's
// auto-approve fields come back.

const mockFetch = vi.fn();
vi.stubGlobal("fetch", mockFetch);

function mockOK(body: unknown) {
  mockFetch.mockResolvedValueOnce({ ok: true, status: 200, json: async () => body });
}

describe("task-aligned auto-approve", () => {
  let client: LeluClient;
  beforeEach(() => {
    vi.clearAllMocks();
    client = new LeluClient({ baseUrl: "http://localhost:8080" });
  });

  it("sends original_request and reads auto_approved and task_alignment", async () => {
    const taskAlignment = {
      mode: "task_aligned", rule: "issue-reads", auto_approved: true, original_request_bytes: 20,
      judgment: { judge: "lexical-v1", aligned: true, reason: "ok", fields: [{ field: "action", grounded: true, how: "word" }] },
    };
    mockOK({ allowed: true, reason: "auto-approved", trace_id: "t1", requires_human_review: false, auto_approved: true, task_alignment: taskAlignment });
    const got = await client.authorize({ tool: "list_issues", context: { originalRequest: "list the open issues" } });

    const body = JSON.parse(mockFetch.mock.calls[0]![1].body as string);
    expect(body.original_request).toBe("list the open issues");
    expect(got.decision).toBe("allow");
    expect(got.autoApproved).toBe(true);
    expect(got.taskAlignment).toEqual(taskAlignment);
  });

  it("omits the fields when unused", async () => {
    mockOK({ allowed: true, reason: "ok", trace_id: "t2", requires_human_review: false });
    const got = await client.authorize({ tool: "read" });
    const body = JSON.parse(mockFetch.mock.calls[0]![1].body as string);
    expect("original_request" in body).toBe(false);
    expect("autoApproved" in got).toBe(false);
    expect("taskAlignment" in got).toBe(false);
  });
});
