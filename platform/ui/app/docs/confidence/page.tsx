import { A, C, CodeBlock, DocPage, List, Note, P, Section, Table } from "@/components/docs/DocsContent";

export default function DocsConfidence() {
  return (
    <DocPage
      title="Confidence Scores"
      intro={
        <>
          A confidence signal lets a policy treat an action differently depending on how sure the model was.
          It can only make a decision stricter: a low score can turn an allow into review, read-only or deny,
          but a high score never overrides a deny.
        </>
      }
      prev={{ href: "/docs/concepts/api", label: "Agent Authorize" }}
      next={{ href: "/docs/concepts/delegation", label: "Delegation" }}
    >
      <Section title="Default thresholds" id="how-it-works">
        <P>
          Unless a policy sets its own thresholds, the engine maps the confidence score to an outcome like this
          (<C>engine/internal/confidence/confidence.go</C>):
        </P>
        <Table
          head={["Confidence", "Outcome"]}
          rows={[
            ["0.90 and above", "Allowed, if the policy allows it"],
            ["0.70 to 0.89", "Human review"],
            ["0.50 to 0.69", <>Downgraded to <C key="r">read_only</C>: a read still runs, a write is denied</>],
            ["Below 0.50", "Denied"],
          ]}
        />
        <P>
          An agent scope can change the thresholds in YAML with{" "}
          <C>require_human_approval_if_confidence_below</C>, <C>downgrade_to_read_only_if_confidence_below</C>{" "}
          and <C>hard_deny_if_confidence_below</C>. The risk model can also send a high-criticality action, such
          as a delete or a refund, to review at any confidence.
        </P>
      </Section>

      <Section title="Where the score comes from" id="providing-confidence">
        <P>
          The engine does not trust a bare number from the agent. By default it expects a{" "}
          <C>confidence_signal</C>: the token log-probs of the model response that proposed the action, from which
          the engine computes the score itself.
        </P>
        <List
          items={[
            <>A bare <C>confidence</C> number is ignored unless the engine runs with <C>CONFIDENCE_ALLOW_UNVERIFIED=true</C>. <C>npx lelu-mcp start</C> sets that for local development; the hosted cloud does not.</>,
            <>With no usable signal, <C>CONFIDENCE_MISSING_MODE</C> decides: <C>deny</C> (the default), <C>review</C> or <C>read_only</C>. A request that the policy denies stays denied either way. The hosted cloud runs with <C>deny</C>: a hosted call without a signal is denied, and there is no engine setting a cloud customer can change.</>,
            <>Anthropic&apos;s API does not return log-probs, so a signal labelled <C>anthropic</C> is rejected and the missing-signal mode decides.</>,
          ]}
        />
        <Note kind="warning" title="The engine cannot verify the signal">
          <p>
            It checks that the signal is well formed for the named provider, not that the numbers came from a real
            provider response. An agent can make up a high score. That is why confidence can only tighten a
            decision. See <A href="/docs/security/limits">What Lelu does not do</A>.
          </p>
        </Note>
        <CodeBlock file="agent.ts">{`import { createClient, LeluClient } from 'lelu-agent-auth';

const lelu = createClient({
  baseUrl: process.env.LELU_BASE_URL, // "https://lelu-ai.com" for the hosted cloud
  apiKey: process.env.LELU_API_KEY,
});

// completion: the OpenAI response (requested with logprobs: true) in which
// the model proposed this action. null when it has no log-probs.
const signal = LeluClient.signalFrom.openai(completion);

const response = await lelu.authorize({
  tool: 'delete_user',
  actor: 'agent-123',
  context: { ...(signal ? { signal } : {}), actingFor: 'user:456' },
});

if (response.decision === 'human_review') {
  // The queue handle is reviewId; requestId is only the trace ID.
  console.log('Queued for human review:', response.reviewId);
}`}</CodeBlock>
      </Section>

      <Section title="Using confidence in Rego" id="defining-thresholds">
        <P>
          A Rego policy sees the score as <C>input.confidence</C>. Name the output rules{" "}
          <C>allowed</C> and <C>requires_human_review</C>; see <A href="/docs/policies/rego">Rego Policies</A> for
          why.
        </P>
        <CodeBlock file="policy.rego">{`package lelu.authz

import rego.v1

default allowed := false

# Reads need modest confidence.
allowed if {
	startswith(input.action, "read_")
	input.confidence >= 0.5
}

# Writes need high confidence.
allowed if {
	startswith(input.action, "write_")
	input.confidence >= 0.9
}

# A write between 0.70 and 0.89 goes to a person.
requires_human_review if {
	startswith(input.action, "write_")
	input.confidence >= 0.7
	input.confidence < 0.9
}`}</CodeBlock>
        <P>The engine&apos;s default thresholds above still apply after the policy, so the stricter result wins.</P>
      </Section>
    </DocPage>
  );
}
