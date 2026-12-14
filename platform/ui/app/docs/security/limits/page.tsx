import type { Metadata } from "next";
import { A, C, DocPage, GITHUB, List, Note, P, Section } from "@/components/docs/DocsContent";

export const metadata: Metadata = {
  title: "What Lelu Does Not Do",
  description: "The limits to know before you rely on Lelu, and the settings that close the ones you can close.",
};

export default function DocsSecurityLimits() {
  return (
    <DocPage
      title="What Lelu Does Not Do"
      intro={
        <>
          Read this before you depend on Lelu. Each limit has a tracking issue, and several can be closed with a
          setting. The same list is at the top of the repository&apos;s README.
        </>
      }
      prev={{ href: "/docs/quickstart", label: "Quickstart" }}
      next={{ href: "/docs/concepts/actors", label: "Actors" }}
    >
      <Section title="The limits">
        <List
          items={[
            <><strong>It advises; it does not enforce on its own.</strong> Lelu returns a decision, and something on the agent&apos;s side must obey it. <A href="/docs/integrations/mcp#proxy">lelu-mcp proxy</A>, the <A href="/docs/integrations/claude-code-plugin">Claude Code and Codex hooks</A> and a gateway integration put that step outside the model. An MCP tool the model may choose to call does not.</>,
            <><strong>Separate credentials in production.</strong> Set <C>LELU_AGENT_KEYS</C>, <C>LELU_REVIEWER_KEYS</C> (16+ chars), <C>LELU_ADMIN_KEY</C>, and <C>LELU_STRICT_AUTH=true</C>. Approvals always require a reviewer key (<C>API_KEY</C>-only engines refuse approvals with 403), and admin keys do not inherit reviewer permissions. Name each agent key after its actor and set <C>LELU_REQUIRE_VERIFIED_ACTOR=true</C> so a key can only act as its own agent.</>,
            <><strong>Actor names are self-asserted</strong> unless the caller presents a workload token (<C>X-Lelu-Agent-Token</C>). A policy keyed on the name alone protects nothing against a caller that lies about it.</>,
            <><strong>YAML roles and deny lists match action names, not arguments.</strong> Put argument checks in a rule&apos;s <A href="/docs/concepts/policies#conditions">when: condition</A> (CEL) or in Rego.</>,
            <><strong>The prompt-injection screen is a speed bump:</strong> a short list of English phrases, easy to evade with paraphrases, other languages or encodings.</>,
            <><strong>Confidence can be faked.</strong> The engine checks that a confidence signal is well formed, not that it came from a real provider response, so confidence can only make a decision stricter.</>,
            <><strong>Audit writes slow decisions under heavy load</strong> rather than drop events. <C>LELU_AUDIT_BLOCK_ON_FULL=false</C> drops events instead, for throughput.</>,
            <><strong>Single process.</strong> The engine keeps state in SQLite and memory; don&apos;t run more than one replica. See <A href="/docs/scaling">High availability status</A>.</>,
            <><strong>Set <C>JWT_SIGNING_KEY</C> and <C>VAULT_KEY</C></strong> to random values. The defaults are public.</>,
          ]}
        />
      </Section>

      <Section title="Before you go to production">
        <Note kind="warning">
          <p>
            Work through the <A href="/docs/guides/production">production checklist</A>. Several controls only
            protect you once they are configured, and <C>/healthz</C> reports which of them are on.
          </p>
        </Note>
      </Section>

      <Section title="More">
        <P>
          <A href="/docs/guides/identity-stack">Identity stack architectures</A> ·{" "}
          <A href={`${GITHUB}/docs/SECURITY_ROADMAP.md`}>Security roadmap</A> ·{" "}
          <A href={`${GITHUB}/docs/THREAT_MODEL.md`}>Threat model</A> ·{" "}
          <A href={`${GITHUB}/docs/OWASP_AGENTIC.md`}>OWASP agentic Top 10 mapping</A> ·{" "}
          <A href={`${GITHUB}/docs/EU_AI_ACT.md`}>EU AI Act notes</A> ·{" "}
          <A href={`${GITHUB}/SECURITY.md`}>Reporting a vulnerability</A>
        </P>
      </Section>
    </DocPage>
  );
}
