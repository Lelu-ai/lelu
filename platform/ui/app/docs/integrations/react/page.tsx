import type { Metadata } from "next";
import { A, C, CodeBlock, DocPage, Note, P, Section } from "@/components/docs/DocsContent";

export const metadata: Metadata = {
  title: "React Integration",
  description:
    "A React hook that asks Lelu whether an agent may take an action, so your UI can show or hide it.",
};

export default function DocsIntegrationsReact() {
  return (
    <DocPage
      title="React / Frontend"
      intro={
        <>
          <C>lelu-agent-auth/react</C> provides a hook that asks Lelu whether an agent may take an action, so your UI
          can show or hide what the agent is about to do.
        </>
      }
      prev={{ href: "/docs/integrations/nextjs", label: "Next.js" }}
      next={{ href: "/docs/integrations/mobile", label: "Mobile" }}
    >
      <Note kind="warning" title="Never expose an engine key in the browser">
        <p>
          A key in client code can be read by anyone using your app, and it can call the engine as your agent. Point the
          hook at your own backend, which adds the key and forwards the request to the engine.
        </p>
      </Note>

      <Section title="Installation">
        <CodeBlock file="terminal">{`npm install lelu-agent-auth`}</CodeBlock>
      </Section>

      <Section title="useAgentPermission">
        <P>
          The hook calls <C>agentAuthorize</C> and returns <C>canExecute</C>, <C>loading</C>, <C>reason</C> and{" "}
          <C>decision</C> (<C>allowed</C>, <C>denied</C>, <C>human_review</C> or <C>compute</C>). <C>canExecute</C>{" "}
          is true only for an allow; a compute redirect means the action asked about must not run.
        </P>
        <CodeBlock file="AgentAction.tsx">{`"use client";
import { useAgentPermission } from "lelu-agent-auth/react";

export function RefundButton({ onRefund }: { onRefund: () => void }) {
  const { canExecute, loading, decision, reason } = useAgentPermission(
    "billing-agent",       // actor
    "refund:process",      // action
    undefined,             // confidence: omit it and let the engine decide
    { baseUrl: "/api/lelu" } // your backend, which forwards to the engine
  );

  if (loading) return <span>Checking…</span>;
  if (decision === "human_review") return <span>Waiting for approval: {reason}</span>;
  return (
    <button disabled={!canExecute} onClick={onRefund} title={reason}>
      Refund
    </button>
  );
}`}</CodeBlock>
        <P>
          The hook only tells the UI what to show. The decision that matters is the one your backend gets before it
          actually runs the action.
        </P>
      </Section>

      <Section title="Approval UI">
        <P>
          Build the reviewer&apos;s view on the engine&apos;s queue API, called from your backend:{" "}
          <C>GET /v1/queue/pending</C>, then <C>POST /v1/queue/{"{id}"}/approve</C> or <C>/deny</C> with the
          reviewer&apos;s <C>X-Lelu-Reviewer-Key</C>. See the <A href="/docs/api/queue">Queue API</A> and{" "}
          <A href="/docs/approvals">Approvals</A>.
        </P>
        <Note kind="warning">
          <p>
            The package also exports <C>LeluApprovalUI</C> and <C>AgentReputationDashboard</C>, but they call{" "}
            <C>/v1/reviews/*</C> and <C>/v1/analytics/agents</C>, which the engine doesn&apos;t serve, and they send
            no credentials. They don&apos;t work against an engine today.
          </p>
        </Note>
      </Section>
    </DocPage>
  );
}
