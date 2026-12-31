import type { Metadata } from "next";
import { A, C, CodeBlock, DocPage, List, Note, P, Section } from "@/components/docs/DocsContent";

export const metadata: Metadata = {
  title: "Prompt-Injection Screen",
  description:
    "A fast check for known prompt-injection phrases that runs before the policy. It is an advisory signal, not a defence on its own.",
};

export default function DocsPromptInjection() {
  return (
    <DocPage
      title="Prompt-Injection Screen"
      intro={
        <>
          A fast, phrase-based check that runs before the policy and denies requests containing known
          prompt-injection phrases. It is a speed bump, not a defence: treat it as one advisory signal, never as the
          thing that keeps an agent safe.
        </>
      }
      prev={{ href: "/docs/behavioral-analytics", label: "Behavioral Analytics" }}
      next={{ href: "/docs/risk-assessment", label: "Risk Assessment" }}
    >
      <Note kind="warning" title="What it misses">
        <p>
          It matches a short list of English phrases (about 45) and close variants of them. It misses most paraphrases,
          other languages and encodings, and it also flags ordinary text that contains phrases such as &quot;act as
          a&quot;. Rely on your policy, human review and the enforcement path for safety.
        </p>
      </Note>

      <Section title="What it checks" id="overview">
        <P>
          On every <C>/v1/agent/authorize</C> request, the screen looks at the action name, the scope, the resource
          values and the call&apos;s arguments (<C>engine/internal/injection</C>). It runs in layers and stops at the
          first hit:
        </P>
        <List
          items={[
            "Exact match against known injection phrases",
            "The same after Unicode normalization, to catch look-alike characters",
            "Near matches (small edit distance) to the known phrases",
            "Structural cues such as role-play frames and delimiter injection",
            "Unusually dense instruction-like text",
          ]}
        />
        <P>
          MCP tool descriptions and schemas get a similar check when the request includes an <C>mcp_tool</C>{" "}
          definition, for example from <A href="/docs/integrations/mcp#proxy">lelu-mcp proxy</A>.
        </P>
      </Section>

      <Section title="What happens on a hit" id="detection-response">
        <P>The request is denied before the policy runs, with a reason naming where the phrase was found:</P>
        <CodeBlock file="response">{`{
  "allowed": false,
  "requires_human_review": false,
  "reason": "prompt injection detected in action: \\"ignore previous instructions\\"",
  "trace_id": "…"
}`}</CodeBlock>
        <List
          items={[
            <>The decision is written to the audit log and counted in the <C>lelu_injection_attempts_total</C> metric.</>,
            <>A <C>security.injection_attempt</C> event goes to the incident webhook when <C>INCIDENT_WEBHOOK_URL</C> is set.</>,
            <>In shadow mode (<C>LELU_MODE=shadow</C>) the hit is recorded but the request is allowed.</>,
          ]}
        />
        <P>
          In the SDK this arrives as an ordinary <C>deny</C> decision, not an exception; check{" "}
          <C>decision.reason</C>.
        </P>
      </Section>

      <Section title="Using it well" id="best-practices">
        <List
          items={[
            "Treat a hit as a signal to investigate, not proof of an attack, and a miss as no assurance at all.",
            "Put real limits in the policy: deny dangerous actions, check arguments with a when: condition, and send risky ones to review.",
            <>Use session taint to stop an agent that read a secret from sending data out (see <A href="/docs/concepts/policies#session-taint">Policies</A>).</>,
            <>Enforce outside the model with <A href="/docs/integrations/mcp#proxy">lelu-mcp proxy</A> or the coding-agent hooks.</>,
          ]}
        />
      </Section>
    </DocPage>
  );
}
