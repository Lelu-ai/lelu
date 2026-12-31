import type { Metadata } from "next";
import { A, C, CodeBlock, DocPage, GITHUB, List, Note, P, Section, Table } from "@/components/docs/DocsContent";

export const metadata: Metadata = {
  title: "Rego Policies",
  description:
    "Write Open Policy Agent (OPA) Rego policies for AI agents, in the exact shape the Lelu engine reads.",
};

export default function DocsPoliciesRego() {
  return (
    <DocPage
      title="Rego Policies"
      intro={
        <>
          For rules that YAML can&apos;t express, the engine can evaluate an Open Policy Agent (OPA) Rego
          policy instead. This page shows the exact shape the engine reads, so a policy you write here
          behaves the way you expect.
        </>
      }
      prev={{ href: "/docs/concepts/policies", label: "Policies" }}
      next={{ href: "/docs/guides/testing", label: "Testing Policies" }}
    >
      <Section title="When to use Rego">
        <P>
          Start with YAML rules: they cover roles, deny lists, confidence thresholds, compute redirects and,
          with a <C>when:</C> condition, checks on the call&apos;s arguments. Use Rego when you need logic
          YAML can&apos;t express, such as time-of-day rules or combining several fields.
        </P>
      </Section>

      <Section title="What the engine reads">
        <P>
          The engine evaluates the query <C>data.lelu.authz</C> (change it with <C>REGO_POLICY_QUERY</C>) and
          reads these keys from the result. Rules with any other name are helpers, and the engine ignores them.
        </P>
        <Table
          head={["Key", "Type", "Effect"]}
          rows={[
            [<C key="a">allowed</C>, "boolean", "true allows the action. Missing or false denies it."],
            [<C key="r">requires_human_review</C>, "boolean", "true sends the action to human review. Review wins over allowed."],
            [<C key="d">downgraded_scope</C>, "string", <>Set it to <C>read_only</C> to downgrade: a read still runs, a write is denied.</>],
            [<C key="x">reason</C>, "string", "Shown to the caller and written to the audit log."],
          ]}
        />
        <Note kind="warning" title="Rules named allow, deny or require_approval do nothing">
          <p>
            Under <C>package lelu.authz</C>, a rule named <C>allow</C> creates the key <C>allow</C>, which the
            engine doesn&apos;t read. The key <C>allowed</C> is then missing, so every request is denied. Name the
            rules after the keys above.
          </p>
        </Note>
        <P>The input for an agent request:</P>
        <CodeBlock file="input">{`{
  "kind": "agent",
  "actor": "billing-agent",
  "action": "send_payment",      // the tool name
  "resource": { "account": "acme" },
  "confidence": 0.92,
  "acting_for": "user_42",
  "scope": "",
  "args": { "amount": 25000 }   // the call's arguments
}`}</CodeBlock>
        <P>
          A human request (<C>POST /v1/authorize</C>) has <C>kind: &quot;human&quot;</C>, <C>user_id</C>,{" "}
          <C>action</C> and <C>resource</C>.
        </P>
      </Section>

      <Section title="Example policy">
        <CodeBlock file="policy.rego">{`package lelu.authz

import rego.v1

# The engine evaluates data.lelu.authz and reads these keys from it:
#   allowed, requires_human_review, downgraded_scope, reason
# Other rules in this package are helpers; the engine ignores them.

default allowed := false

destructive if regex.match(\`delete|drop|truncate\`, input.action)

out_of_hours if time.clock(time.now_ns())[0] < 8

out_of_hours if time.clock(time.now_ns())[0] >= 18

large_payment if {
	regex.match(\`transfer|payment\`, input.action)
	to_number(input.args.amount) > 10000
}

blocked if {
	destructive
	out_of_hours
}

# Payments over $10k go to a person.
requires_human_review if {
	not blocked
	large_payment
}

# Everything else is allowed.
allowed if {
	not blocked
	not large_payment
}

reason := "destructive action outside 08:00-18:00 UTC" if blocked

reason := "payments over $10,000 need a person" if {
	not blocked
	large_payment
}`}</CodeBlock>
        <P>
          This policy was checked against the engine&apos;s own Rego loader: a payment of 25,000 goes to review,
          a payment of 50 is allowed, and a destructive action outside business hours is denied. The repository&apos;s{" "}
          <A href={`${GITHUB}/config/auth.rego`}>config/auth.rego</A> shows another valid style, where a single{" "}
          <C>authz</C> rule returns the whole object.
        </P>
      </Section>

      <Section title="Loading a Rego policy">
        <P>
          Rego policies are loaded from a file or a directory of <C>.rego</C> files when the engine starts. They
          are not uploaded through an API, and the hosted policy API stores YAML.
        </P>
        <CodeBlock file="terminal">{`REGO_POLICY_PATH=./policy/ \\
REGO_POLICY_QUERY=data.lelu.authz \\
./lelu-engine`}</CodeBlock>
        <List
          items={[
            <>With <C>REGO_POLICY_PATH</C> set, the Rego policy decides instead of the YAML rules.</>,
            <>Restart the engine to load a changed policy.</>,
            <>The engine&apos;s confidence gate and risk model still run after the policy, and can only make a decision stricter, for example sending a high-criticality action to review.</>,
            <>Before switching, replay real traffic against the new policy with <A href="/docs/audit-trail#replay">lelu-cli policy replay</A>.</>,
          ]}
        />
      </Section>
    </DocPage>
  );
}
