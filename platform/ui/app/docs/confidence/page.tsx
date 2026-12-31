import type { Metadata } from "next";
import { A, C, CodeBlock, DocPage, List, Note, P, Section, Table } from "@/components/docs/DocsContent";

export const metadata: Metadata = {
  title: "Confidence Scores",
  description:
    "How a confidence signal lets a policy treat an action more strictly when the model is unsure. It never overrides a deny.",
};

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
            <>Anthropic&apos;s API does not return log-probs, so token data labelled <C>anthropic</C> is rejected. A Claude-based agent can send a lower-assurance consistency signal instead (below), or none and let the missing-signal mode decide.</>,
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

      <Section title="Consistency signal (lower assurance)" id="consistency">
        <P>
          For a provider without log-probs, such as Claude, an agent can sample the next tool call several times
          and report how many samples agreed, or send a verifier model&apos;s score. It goes in the same{" "}
          <C>confidence_signal</C> field as a <C>consistency</C> block.
        </P>
        <CodeBlock file="request.json">{`{
  "action": "send_email",
  "confidence_signal": {
    "provider": "anthropic",
    "consistency": { "method": "self_consistency", "samples": 5, "agreeing": 4 }
  }
}`}</CodeBlock>
        <List
          items={[
            <>The score is <C>agreeing / samples</C> (at least 3 samples), or the verifier&apos;s <C>score</C> with <C>{`{"method": "verifier", "score": 0.9}`}</C>.</>,
            <>It is gated against its own, stricter thresholds: full permission at 0.95, review at 0.80, hard deny below 0.60 (log-probs: 0.90, 0.70, 0.50). With five samples, 5/5 runs, 4/5 goes to a person, 3/5 is read_only and 2/5 is denied. Engine operators can raise them with <C>CONFIDENCE_CONSISTENCY_FULL</C>, <C>CONFIDENCE_CONSISTENCY_REVIEW</C>, <C>CONFIDENCE_CONSISTENCY_DENY</C> and <C>CONFIDENCE_CONSISTENCY_MIN_SAMPLES</C>; a value below the log-prob threshold is raised to it.</>,
            <>The response, the audit log and the review queue report <C>confidence_source: &quot;consistency&quot;</C>, and <C>provider_signal_present</C> stays false. Policy can tell it apart from log-probs with <C>context.confidence_source</C> (YAML <C>when:</C>) or <C>input.confidence_source</C> (Rego).</>,
          ]}
        />
        <CodeBlock file="agent.ts">{`// Sampled the next tool call 5 times; 4 proposed this one.
const signal = LeluClient.signalFrom.consistency({ samples: 5, agreeing: 4 });
const response = await lelu.authorize({ tool: 'send_email', actor: 'agent-123', context: { signal } });
// response.confidenceSource === 'consistency'`}</CodeBlock>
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
