import { describe, it, expect, vi, beforeEach } from "vitest";
import { LeluClient, ConfidenceSignalSchema } from "../src/index.js";

// #378: a Claude-based agent sends a lower-assurance consistency signal.

const mockFetch = vi.fn();
vi.stubGlobal("fetch", mockFetch);

function mockOK(body: unknown) {
  mockFetch.mockResolvedValueOnce({ ok: true, status: 200, json: async () => body });
}

describe("consistency confidence signal", () => {
  let client: LeluClient;
  beforeEach(() => {
    vi.clearAllMocks();
    client = new LeluClient({ baseUrl: "http://localhost:8080" });
  });

  it("signalFrom.consistency and .verifier build the wire block", () => {
    expect(LeluClient.signalFrom.consistency({ samples: 5, agreeing: 4 })).toEqual({
      provider: "anthropic",
      consistency: { method: "self_consistency", samples: 5, agreeing: 4 },
    });
    expect(LeluClient.signalFrom.verifier(0.9, "bedrock")).toEqual({
      provider: "bedrock",
      consistency: { method: "verifier", score: 0.9 },
    });
  });

  it("sends consistency in confidence_signal and reads confidence_source", async () => {
    mockOK({
      allowed: false, reason: "lower-assurance consistency signal: ...", trace_id: "t1",
      requires_human_review: true, provider_signal_present: false, confidence_source: "consistency",
    });
    const signal = LeluClient.signalFrom.consistency({ samples: 5, agreeing: 4 });
    const got = await client.authorize({ tool: "send_email", context: { signal } });

    const body = JSON.parse(mockFetch.mock.calls[0]![1].body as string);
    expect(body.confidence_signal).toEqual({
      provider: "anthropic",
      consistency: { method: "self_consistency", samples: 5, agreeing: 4 },
    });
    expect(got.confidenceSource).toBe("consistency");
    expect(got.providerSignalPresent).toBe(false);
  });

  it("omits confidenceSource for engines that don't send it", async () => {
    mockOK({ allowed: true, reason: "ok", trace_id: "t2", requires_human_review: false });
    expect("confidenceSource" in (await client.authorize({ tool: "read" }))).toBe(false);
  });

  it("rejects anthropic token data and mixed signals", () => {
    expect(ConfidenceSignalSchema.safeParse({ provider: "anthropic", tokenLogProbs: [-0.1] }).success).toBe(false);
    expect(ConfidenceSignalSchema.safeParse({
      provider: "openai", tokenLogProbs: [-0.1], consistency: { samples: 5, agreeing: 5 },
    }).success).toBe(false);
    expect(ConfidenceSignalSchema.safeParse({ provider: "openai", tokenLogProbs: [-0.1] }).success).toBe(true);
  });
});
