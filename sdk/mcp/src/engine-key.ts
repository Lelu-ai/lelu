// Which API key lelu-mcp sends to the engine.

export interface EngineKeyChoice {
  /** The key to send as the Bearer token, if any. */
  apiKey: string | undefined;
  /** One line for stderr when a key the user set is not used. Never contains a key. */
  notice?: string;
}

/**
 * The local engine lelu-mcp starts always runs with its own generated key
 * (~/.lelu/engine.key), so that key is the only one it accepts. A cloud or
 * self-hosted key from LELU_API_KEY or --api-key would get 401 on every tool
 * call, which is easy to hit with the dashboard's `.env` line in your shell.
 * Those keys are used only with an engine you chose (--engine-url,
 * LELU_ENGINE_URL or --no-local).
 *
 * `localKey` is set when lelu-mcp is using the local engine it started.
 */
export function chooseEngineApiKey(opts: {
  localKey?: string | undefined;
  flagKey?: string | undefined;
  envKey?: string | undefined;
}): EngineKeyChoice {
  const flagKey = opts.flagKey || undefined;
  const envKey = opts.envKey || undefined;
  if (opts.localKey === undefined) return { apiKey: flagKey ?? envKey };

  const ignored = [
    ...(flagKey !== undefined && flagKey !== opts.localKey ? ["--api-key"] : []),
    ...(envKey !== undefined && envKey !== opts.localKey ? ["LELU_API_KEY"] : []),
  ];
  if (ignored.length === 0) return { apiKey: opts.localKey };
  const what = ignored.join(" and ");
  return {
    apiKey: opts.localKey,
    notice:
      `[lelu-mcp] ${what} ${ignored.length > 1 ? "are" : "is"} set but ignored: the local engine uses its own key. ` +
      `${what} ${ignored.length > 1 ? "are" : "is"} only used with --engine-url / LELU_ENGINE_URL (or --no-local).`,
  };
}
