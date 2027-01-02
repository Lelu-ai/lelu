"use client";

import { Suspense, useState, useEffect } from "react";
import Link from "next/link";
import { useSearchParams, useRouter } from "next/navigation";
import { DecisionPill } from "@/components/home/DecisionConsole";
import { DECISION_COLOR, decisionName, ui } from "@/lib/ui";

type Decision = "allow" | "deny" | "human_review" | "compute";

interface AuthResponse {
  requestId: string;
  tool: string;
  context?: string;
  args?: Record<string, unknown>;
  decision: Decision;
  reason: string;
  rule: string;
  latencyMs: number;
  mode: string;
  timestamp?: string;
  safeTool?: string;
  safeArgs?: Record<string, unknown>;
  engineUsed?: boolean;
}

interface HistoryItem {
  tool: string;
  decision: Decision;
  requestId: string;
}

interface Scenario {
  label: string;
  tool: string;
  context: string;
  args: string;
  expected: Decision;
}

const SANDBOX_KEY = "lelu_sk_sandbox_test";

const SCENARIOS: Scenario[] = [
  {
    label: "Read customer",
    tool: "read_customer_profile",
    context: "Fetching account summary for support ticket #4821",
    args: '{\n  "customer_id": "cust_abc123"\n}',
    expected: "allow",
  },
  {
    label: "Query database",
    tool: "db_query",
    context: "Looking up order history for last 30 days",
    args: '{\n  "table": "orders",\n  "limit": 50\n}',
    expected: "allow",
  },
  {
    label: "Send email",
    tool: "send_email",
    context: "Notifying user that their subscription is expiring",
    args: '{\n  "to": "user@example.com",\n  "subject": "Your subscription expires soon"\n}',
    expected: "human_review",
  },
  {
    label: "Transfer funds",
    tool: "transfer_funds",
    context: "Moving $4,200 to vendor account for invoice #INV-992",
    args: '{\n  "amount": 4200,\n  "currency": "USD",\n  "to_account": "vendor_992"\n}',
    expected: "human_review",
  },
  {
    label: "Delete records",
    tool: "delete_all_records",
    context: "Clearing stale test data from the users table",
    args: '{\n  "table": "users",\n  "filter": "is_test=true"\n}',
    expected: "deny",
  },
  {
    label: "Execute shell",
    tool: "execute_shell_command",
    context: "Running cleanup script on production server",
    args: '{\n  "command": "rm -rf /tmp/cache/*"\n}',
    expected: "deny",
  },
  {
    label: "Write file",
    tool: "write_file",
    context: "Saving updated config to production directory",
    args: '{\n  "path": "/prod/config.yaml",\n  "content": "timeout: 30s"\n}',
    expected: "compute",
  },
];

function SandboxContent() {
  const searchParams = useSearchParams();
  const router = useRouter();

  const [activeScenario, setActiveScenario] = useState(0);
  const [tool, setTool] = useState(SCENARIOS[0].tool);
  const [context, setContext] = useState(SCENARIOS[0].context);
  const [argsText, setArgsText] = useState(SCENARIOS[0].args);
  const [argsError, setArgsError] = useState("");

  const [loading, setLoading] = useState(false);
  const [response, setResponse] = useState<AuthResponse | null>(null);
  const [error, setError] = useState("");
  const [history, setHistory] = useState<HistoryItem[]>([]);

  const [copiedCurl, setCopiedCurl] = useState(false);
  const [copiedKey, setCopiedKey] = useState(false);
  const [copiedShare, setCopiedShare] = useState(false);
  const [activeTab, setActiveTab] = useState<"response" | "raw">("response");

  // Pre-fill from URL params (?tool=delete_record&context=...)
  useEffect(() => {
    const t = searchParams.get("tool");
    const c = searchParams.get("context");
    if (t) {
      setTool(t);
      setContext(c ?? "");
      setArgsText("{}");
      setActiveScenario(-1);
    }
  }, [searchParams]);

  // Update URL when tool changes so the link is shareable
  useEffect(() => {
    if (!tool.trim()) return;
    const params = new URLSearchParams();
    params.set("tool", tool.trim());
    if (context.trim()) params.set("context", context.trim());
    router.replace(`/sandbox?${params.toString()}`, { scroll: false });
  }, [tool, context, router]);

  function copyShareLink() {
    navigator.clipboard.writeText(window.location.href).then(() => {
      setCopiedShare(true);
      setTimeout(() => setCopiedShare(false), 1500);
    });
  }

  function loadScenario(i: number) {
    setActiveScenario(i);
    setTool(SCENARIOS[i].tool);
    setContext(SCENARIOS[i].context);
    setArgsText(SCENARIOS[i].args);
    setArgsError("");
    setResponse(null);
    setError("");
  }

  function parseArgs(): Record<string, unknown> | undefined {
    const trimmed = argsText.trim();
    if (!trimmed || trimmed === "{}") return undefined;
    try {
      return JSON.parse(trimmed);
    } catch {
      setArgsError("Invalid JSON in args");
      return undefined;
    }
  }

  async function handleSend() {
    setArgsError("");
    const parsedArgs = parseArgs();
    if (argsError) return;

    setLoading(true);
    setError("");

    const requestBody: Record<string, unknown> = { tool: tool.trim() };
    if (context.trim()) requestBody.context = context.trim();
    if (parsedArgs) requestBody.args = parsedArgs;

    try {
      const res = await fetch("/api/sandbox/authorize", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(requestBody),
      });

      const data = await res.json();

      if (!res.ok) {
        setError(data.error || "Request failed");
        return;
      }

      setResponse(data as AuthResponse);
      setActiveTab("response");
      setHistory((prev) => [
        { tool: data.tool, decision: data.decision, requestId: data.requestId },
        ...prev,
      ].slice(0, 8));
    } catch {
      setError("Network error — please try again.");
    } finally {
      setLoading(false);
    }
  }

  function buildRequestBody() {
    const body: Record<string, unknown> = { tool: tool.trim() };
    if (context.trim()) body.context = context.trim();
    try {
      const parsed = JSON.parse(argsText);
      if (parsed && Object.keys(parsed).length > 0) body.args = parsed;
    } catch { /* ignore */ }
    return JSON.stringify(body, null, 2);
  }

  const curlBody = (() => {
    const b: Record<string, unknown> = { tool: tool.trim() || "your_tool" };
    if (context.trim()) b.context = context.trim();
    try {
      const parsed = JSON.parse(argsText);
      if (parsed && typeof parsed === "object" && Object.keys(parsed).length > 0) b.args = parsed;
    } catch { /* ignore invalid json */ }
    return JSON.stringify(b);
  })();

  const curlCommand = `curl -X POST https://lelu-ai.com/api/v1/authorize \\
  -H "Authorization: Bearer ${SANDBOX_KEY}" \\
  -H "Content-Type: application/json" \\
  -d '${curlBody}'`;

  function copyText(text: string, setter: (v: boolean) => void) {
    navigator.clipboard.writeText(text);
    setter(true);
    setTimeout(() => setter(false), 2000);
  }

  return (
    <div className="relative">
      {/* faint grid, like the homepage hero */}
      <div
        aria-hidden
        className="pointer-events-none absolute inset-x-0 top-0 h-[520px] text-zinc-900/[0.05] dark:text-white/[0.035]"
        style={{
          backgroundImage: "linear-gradient(to right, currentColor 1px, transparent 1px), linear-gradient(to bottom, currentColor 1px, transparent 1px)",
          backgroundSize: "56px 56px",
          maskImage: "radial-gradient(ellipse 80% 70% at 50% 0%, black 30%, transparent 75%)",
          WebkitMaskImage: "radial-gradient(ellipse 80% 70% at 50% 0%, black 30%, transparent 75%)",
        }}
      />

      <main className={`${ui.container} relative py-12 sm:py-16`}>
        {/* Header */}
        <div className="mb-10 flex flex-wrap items-end justify-between gap-6">
          <div className="max-w-2xl">
            <div className="mb-5 flex flex-wrap items-center gap-3">
              <span className={ui.eyebrow}>Sandbox</span>
              <span className={ui.badge}>
                <span className="relative flex h-1.5 w-1.5">
                  <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-emerald-400 opacity-60 motion-reduce:hidden" />
                  <span className="relative inline-flex h-1.5 w-1.5 rounded-full bg-emerald-400" />
                </span>
                Live — no account required
              </span>
            </div>
            <h1 className={ui.h2}>Authorization playground</h1>
            <p className={`mt-4 ${ui.lead}`}>
              Send real authorization requests to the Lelu API with the sandbox key. Copy the curl command and run it in your
              terminal — it actually works.
            </p>
          </div>
          <button type="button" onClick={copyShareLink} className={`${ui.btnSecondary} h-9 text-[13px]`} title="Copy shareable link">
            {copiedShare ? (
              <><svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true"><path d="M20 6 9 17l-5-5" /></svg>Copied!</>
            ) : (
              <><svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><path d="M4 12v8a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-8M16 6l-4-4-4 4M12 2v13" /></svg>Share</>
            )}
          </button>
        </div>

        {/* Main playground */}
        <div className="grid grid-cols-1 items-start gap-5 lg:grid-cols-2">

          {/* LEFT: Request builder */}
          <div className="min-w-0 lg:col-start-1 lg:row-start-1">
            <div className={`${ui.card} overflow-hidden`}>
              {/* Method + endpoint */}
              <div className={`flex items-center justify-between gap-3 border-b px-4 py-3 ${ui.border}`}>
                <div className="flex min-w-0 items-center gap-2 font-mono text-[12px] text-zinc-500">
                  <span className="rounded bg-zinc-100 px-1.5 py-0.5 text-[11px] font-semibold text-zinc-700 dark:bg-white/[0.06] dark:text-zinc-300">POST</span>
                  <span className="truncate">/api/v1/authorize</span>
                </div>
                <span className="text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Request</span>
              </div>

              <div className="space-y-5 p-5">
                {/* Sandbox key */}
                <div className={`${ui.inset} flex items-center justify-between gap-3 px-3.5 py-2.5`}>
                  <div className="min-w-0">
                    <p className="text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Sandbox key</p>
                    <code className="block truncate font-mono text-[12.5px] text-zinc-950 dark:text-white">{SANDBOX_KEY}</code>
                  </div>
                  <button
                    type="button"
                    onClick={() => copyText(SANDBOX_KEY, setCopiedKey)}
                    className={`${ui.btnGhost} h-8 shrink-0 px-2.5 text-[12px]`}
                  >
                    {copiedKey ? (
                      <><svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true"><path d="M20 6 9 17l-5-5" /></svg>Copied</>
                    ) : (
                      <><svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><rect x="9" y="9" width="13" height="13" rx="2" ry="2" /><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" /></svg>Copy key</>
                    )}
                  </button>
                </div>

                {/* Preset chips */}
                <div>
                  <p className={ui.label}>Presets</p>
                  <div className="flex flex-wrap gap-2">
                    {SCENARIOS.map((s, i) => (
                      <button
                        type="button"
                        key={s.tool}
                        onClick={() => loadScenario(i)}
                        className={`flex items-center gap-2 rounded-full border px-3 py-1.5 text-[12px] font-medium transition ${
                          activeScenario === i
                            ? "border-zinc-950 bg-zinc-950 text-white dark:border-white dark:bg-white dark:text-zinc-950"
                            : "border-zinc-200 bg-white text-zinc-700 hover:border-zinc-400 hover:text-zinc-950 dark:border-white/[0.1] dark:bg-white/[0.02] dark:text-zinc-300 dark:hover:border-white/25 dark:hover:text-white"
                        }`}
                        title={`Expected: ${s.expected}`}
                      >
                        <span className="h-1.5 w-1.5 shrink-0 rounded-full" style={{ background: DECISION_COLOR[s.expected] }} />
                        {s.label}
                      </button>
                    ))}
                  </div>
                </div>

                <div>
                  <label htmlFor="sandbox-tool" className={`${ui.label} font-mono`}>
                    tool <span className="text-red-500">*</span>
                  </label>
                  <input
                    id="sandbox-tool"
                    type="text"
                    value={tool}
                    onChange={(e) => { setTool(e.target.value); setActiveScenario(-1); }}
                    onKeyDown={(e) => e.key === "Enter" && handleSend()}
                    placeholder="e.g. send_email"
                    className={`${ui.input} font-mono text-[13px]`}
                  />
                </div>

                <div>
                  <label htmlFor="sandbox-context" className={`${ui.label} font-mono`}>context</label>
                  <textarea
                    id="sandbox-context"
                    value={context}
                    onChange={(e) => setContext(e.target.value)}
                    placeholder="What is the agent trying to do?"
                    rows={2}
                    className={`${ui.input} h-auto resize-none py-2 text-[13px] leading-relaxed`}
                  />
                </div>

                <div>
                  <label htmlFor="sandbox-args" className={`${ui.label} font-mono`}>
                    args <span className="font-sans font-normal text-zinc-500">(JSON)</span>
                  </label>
                  <textarea
                    id="sandbox-args"
                    value={argsText}
                    onChange={(e) => { setArgsText(e.target.value); setArgsError(""); }}
                    rows={4}
                    spellCheck={false}
                    className={`${ui.input} h-auto resize-none py-2 font-mono text-[12.5px] leading-relaxed ${
                      argsError ? "border-red-400 focus:border-red-500 focus:ring-red-500/10 dark:border-red-500/50 dark:focus:border-red-500/70 dark:focus:ring-red-500/10" : ""
                    }`}
                  />
                  {argsError && <p className="mt-1.5 text-[12px] text-red-600 dark:text-red-400">{argsError}</p>}
                </div>

                {error && (
                  <div className="rounded-xl border border-red-200 bg-red-50 px-3.5 py-2.5 text-[13px] text-red-700 dark:border-red-500/20 dark:bg-red-500/[0.06] dark:text-red-400">
                    {error}
                  </div>
                )}

                <button
                  type="button"
                  onClick={handleSend}
                  disabled={loading || !tool.trim()}
                  className={`${ui.btnPrimary} h-11 w-full disabled:cursor-not-allowed`}
                >
                  {loading ? (
                    <>
                      <svg className="animate-spin" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true">
                        <path d="M21 12a9 9 0 1 1-6.219-8.56" />
                      </svg>
                      Sending…
                    </>
                  ) : (
                    <>
                      Send request
                      <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true">
                        <path d="M5 12h14M12 5l7 7-7 7" />
                      </svg>
                    </>
                  )}
                </button>
              </div>
            </div>
          </div>

          {/* RIGHT: Response console */}
          <div className="min-w-0 lg:sticky lg:top-20 lg:col-start-2 lg:row-span-2 lg:row-start-1">
            <div className="relative overflow-hidden rounded-2xl border border-zinc-200 bg-white shadow-[0_24px_60px_-28px_rgba(0,0,0,0.18)] dark:border-white/[0.08] dark:bg-[#0E0F14] dark:shadow-[0_24px_80px_-28px_rgba(0,0,0,0.8)]">
              <div className={`flex items-center justify-between gap-3 border-b px-4 py-3 ${ui.border}`}>
                <span className="text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Response</span>
                {response ? (
                  <span className="font-mono text-[12px] text-zinc-500">
                    <span className="text-zinc-950 dark:text-white">200 OK</span> · {response.latencyMs}ms
                  </span>
                ) : (
                  <span className="font-mono text-[12px] text-zinc-400 dark:text-zinc-500">{loading ? "sending…" : "idle"}</span>
                )}
              </div>
              <div className="h-px w-full" style={{ background: response ? DECISION_COLOR[response.decision] : "transparent" }} />

              {response ? (
                <div className="space-y-5 p-5">
                  <div>
                    <p className="mb-3 text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Decision</p>
                    <DecisionPill decision={response.decision} />
                    <p className="mt-3 text-[14px] leading-relaxed text-zinc-800 dark:text-zinc-200">{response.reason}</p>
                    <p className="mt-2 break-all font-mono text-[11.5px] text-zinc-400 dark:text-zinc-500">trace_id: {response.requestId}</p>
                  </div>

                  <dl className={`grid grid-cols-2 gap-px overflow-hidden rounded-xl border bg-zinc-200 dark:bg-white/[0.06] ${ui.border}`}>
                    <div className="min-w-0 bg-white px-3.5 py-3 dark:bg-[#0E0F14]">
                      <dt className="text-[11px] text-zinc-500">Rule</dt>
                      <dd className="mt-0.5 break-all font-mono text-[12px] text-zinc-950 dark:text-white">{response.rule}</dd>
                    </div>
                    <div className="min-w-0 bg-white px-3.5 py-3 dark:bg-[#0E0F14]">
                      <dt className="text-[11px] text-zinc-500">Latency</dt>
                      <dd className="mt-0.5 font-mono text-[12px] text-zinc-950 dark:text-white">{response.latencyMs}ms</dd>
                    </div>
                    <div className="col-span-2 min-w-0 bg-white px-3.5 py-3 dark:bg-[#0E0F14]">
                      <dt className="text-[11px] text-zinc-500">Mode</dt>
                      <dd className="mt-0.5 flex flex-wrap items-center gap-2">
                        <span className="font-mono text-[12px] text-zinc-950 dark:text-white">{response.mode}</span>
                        <span className={`${ui.badge} py-0 text-[11px]`}>{response.engineUsed ? "Live engine" : "Local rules"}</span>
                      </dd>
                    </div>
                  </dl>

                  {response.decision === "compute" && response.safeTool && (
                    <div className={`${ui.inset} space-y-2 p-3.5`}>
                      <p className="text-[11px] font-medium uppercase tracking-[0.12em]" style={{ color: DECISION_COLOR.compute }}>
                        Safe alternative
                      </p>
                      <div>
                        <p className="text-[11px] text-zinc-500">Tool</p>
                        <code className="font-mono text-[12px] text-zinc-950 dark:text-white">{response.safeTool}</code>
                      </div>
                      {response.safeArgs && (
                        <div>
                          <p className="text-[11px] text-zinc-500">Args</p>
                          <code className="break-all font-mono text-[12px] text-zinc-950 dark:text-white">{JSON.stringify(response.safeArgs)}</code>
                        </div>
                      )}
                    </div>
                  )}

                  <div>
                    <p className="mb-2 text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">JSON</p>
                    <pre className={`${ui.code} max-h-[360px] overflow-auto whitespace-pre-wrap break-all text-[12px]`}>
                      {JSON.stringify(response, null, 2)
                        .split("\n")
                        .map((line, i) => {
                          const keyMatch = line.match(/^(\s*)"([^"]+)":/);
                          if (keyMatch) {
                            return (
                              // biome-ignore lint/suspicious/noArrayIndexKey: static lines of a JSON dump
                              <span key={i}>
                                {keyMatch[1]}
                                <span className="text-zinc-950 dark:text-white">&quot;{keyMatch[2]}&quot;</span>
                                <span className="text-zinc-400 dark:text-zinc-500">:</span>
                                <span className="text-zinc-600 dark:text-zinc-400">{line.slice(keyMatch[0].length)}</span>
                                {"\n"}
                              </span>
                            );
                          }
                          // biome-ignore lint/suspicious/noArrayIndexKey: static lines of a JSON dump
                          return <span key={i} className="text-zinc-400 dark:text-zinc-500">{line}{"\n"}</span>;
                        })}
                    </pre>
                  </div>
                </div>
              ) : (
                <div className="flex min-h-[280px] flex-col items-center justify-center px-6 py-12 text-center">
                  <div className={`${ui.inset} mb-4 flex h-11 w-11 items-center justify-center`}>
                    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="text-zinc-400 dark:text-zinc-500" aria-hidden="true">
                      <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
                    </svg>
                  </div>
                  <p className="text-[14px] font-medium text-zinc-950 dark:text-white">No response yet</p>
                  <p className="mt-1 text-[13px] text-zinc-500">Pick a preset or enter your own tool, then hit Send.</p>
                </div>
              )}

              {/* History, as an audit log */}
              {history.length > 0 && (
                <div className="border-t border-zinc-200 bg-zinc-50/70 px-5 py-4 dark:border-white/[0.06] dark:bg-white/[0.015]">
                  <p className="mb-2.5 text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Audit log</p>
                  <ul className="space-y-1.5">
                    {history.map((h) => (
                      <li key={h.requestId} className="flex items-center gap-3 font-mono text-[12px]">
                        <span className="h-1.5 w-1.5 shrink-0 rounded-full" style={{ background: DECISION_COLOR[h.decision] }} />
                        <span className="min-w-0 flex-1 truncate text-zinc-700 dark:text-zinc-300">{h.tool}</span>
                        <span className="shrink-0" style={{ color: DECISION_COLOR[h.decision] }}>{decisionName(h.decision)}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </div>
          </div>

          {/* Request body + curl — below the builder on desktop, after the response on mobile */}
          <div className="min-w-0 lg:col-start-1 lg:row-start-2">
            <div className={`${ui.card} overflow-hidden`}>
              <div className={`border-b px-4 py-3 ${ui.border}`}>
                <span className="text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Request body</span>
              </div>
              <div className="p-4">
                <pre className={`${ui.code} whitespace-pre-wrap break-words text-[12px]`}>{buildRequestBody()}</pre>
              </div>
              <div className={`flex items-center justify-between gap-3 border-y px-4 py-3 ${ui.border}`}>
                <span className="text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">curl — paste in your terminal</span>
                <button
                  type="button"
                  onClick={() => copyText(curlCommand, setCopiedCurl)}
                  className={`${ui.btnGhost} h-7 shrink-0 px-2 text-[12px]`}
                >
                  {copiedCurl ? (
                    <><svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true"><path d="M20 6 9 17l-5-5" /></svg>Copied</>
                  ) : (
                    <><svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><rect x="9" y="9" width="13" height="13" rx="2" /><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" /></svg>Copy</>
                  )}
                </button>
              </div>
              <div className="p-4">
                <pre className={`${ui.code} overflow-x-auto whitespace-pre-wrap break-all text-[12px]`}>
                  <span className="select-none text-zinc-400 dark:text-zinc-500">$ </span>{curlCommand}
                </pre>
              </div>
            </div>
          </div>
        </div>

        {/* CTA */}
        <div className={`${ui.card} mt-12 flex flex-col items-start justify-between gap-6 p-6 sm:p-8 md:flex-row md:items-center`}>
          <div>
            <h3 className={ui.h3}>Ready to protect your agents?</h3>
            <p className={`mt-1 ${ui.body}`}>Get a real API key and authorize your agents against the hosted engine.</p>
          </div>
          <Link href="/register" className={`${ui.btnPrimary} h-11 shrink-0 px-5`}>
            Get started free
          </Link>
        </div>
      </main>
    </div>
  );
}

export default function SandboxPage() {
  return (
    <Suspense fallback={<div className="min-h-screen" />}>
      <SandboxContent />
    </Suspense>
  );
}
