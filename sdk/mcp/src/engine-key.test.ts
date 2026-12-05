import { describe, expect, it } from "vitest";
import { chooseEngineApiKey } from "./engine-key.js";

describe("chooseEngineApiKey", () => {
  it("uses the local engine's own key over LELU_API_KEY, and says so without printing the key", () => {
    const choice = chooseEngineApiKey({ localKey: "lelu_local_abc", envKey: "lelu_sk_cloud_secret" });
    expect(choice.apiKey).toBe("lelu_local_abc");
    expect(choice.notice).toBe(
      "[lelu-mcp] LELU_API_KEY is set but ignored: the local engine uses its own key. " +
        "LELU_API_KEY is only used with --engine-url / LELU_ENGINE_URL (or --no-local).",
    );
    expect(choice.notice).not.toContain("lelu_sk_cloud_secret");
    expect(choice.notice).not.toContain("secret");
  });

  it("ignores --api-key with the local engine too", () => {
    const choice = chooseEngineApiKey({ localKey: "local", flagKey: "flag-key", envKey: "env-key" });
    expect(choice.apiKey).toBe("local");
    expect(choice.notice).toMatch(/^\[lelu-mcp\] --api-key and LELU_API_KEY are set but ignored/);
    expect(choice.notice).not.toMatch(/flag-key|env-key/);
    expect(choice.notice!.split("\n")).toHaveLength(1);
  });

  it("says nothing when no other key is set, or it is the local key", () => {
    expect(chooseEngineApiKey({ localKey: "local" })).toEqual({ apiKey: "local" });
    expect(chooseEngineApiKey({ localKey: "local", envKey: "local" })).toEqual({ apiKey: "local" });
    expect(chooseEngineApiKey({ localKey: "local", envKey: "" })).toEqual({ apiKey: "local" });
  });

  it("uses --api-key, then LELU_API_KEY, with an engine the user chose", () => {
    expect(chooseEngineApiKey({ flagKey: "flag", envKey: "env" })).toEqual({ apiKey: "flag" });
    expect(chooseEngineApiKey({ envKey: "env" })).toEqual({ apiKey: "env" });
    expect(chooseEngineApiKey({})).toEqual({ apiKey: undefined });
  });
});
