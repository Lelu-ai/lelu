import type { Metadata } from "next";
import { A, C, CodeBlock, DocPage, GITHUB, List, Note, P, Section, Table } from "@/components/docs/DocsContent";

export const metadata: Metadata = {
  title: "Lelu with Your Identity Stack",
  description:
    "Reference architectures for running Lelu alongside an IdP (Okta, Entra ID, Auth0, Scalekit), workload identity (SPIFFE, cloud OIDC, Aembit), and policy engines (OPA/Rego, Cedar).",
};

export default function DocsGuidesIdentityStack() {
  return (
    <DocPage
      title="Lelu with Your Identity Stack"
      intro={
        <>
          Lelu decides whether an agent&apos;s action should go ahead right now (<C>allow</C>, <C>deny</C>,{" "}
          <C>human_review</C>, or <C>compute</C>) based on policy, confidence, prompt-injection screening, MCP tool
          pinning, and session taint. Identity authentication and upstream credential issuance happen in your existing
          identity stack. Full diagrams and configs are also in{" "}
          <A href={`${GITHUB}/docs/IDENTITY_STACK.md`}>docs/IDENTITY_STACK.md</A>.
        </>
      }
      prev={{ href: "/docs/guides/production", label: "Self-Hosting" }}
      next={{ href: "/docs/docker", label: "Docker" }}
    >
      <Section title="Division of responsibilities" id="responsibilities">
        <Table
          head={["Concern", "Owned by", "What Lelu does not do"]}
          rows={[
            [
              "Human login, MFA, directory sync, OAuth consent",
              "IdP (Okta, Entra ID, Auth0, Scalekit, Keycloak)",
              <>
                No SAML/SCIM provisioning (<A href="/docs/sso">SSO</A>); no end-user OAuth token check on{" "}
                <C>POST /v1/agent/authorize</C> yet (
                <A href="https://github.com/Lelu-ai/lelu/issues/231">#231</A>).
              </>,
            ],
            [
              "Workload attestation & upstream API secrets",
              "SPIFFE/SPIRE, cloud workload identity, credential brokers (Aembit, Vault)",
              <>
                Does not attest pods/VMs or accept external workload OIDC tokens in <C>X-Lelu-Agent-Token</C> yet (
                <A href="https://github.com/Lelu-ai/lelu/issues/230">#230</A>); proxy vault injection is{" "}
                <A href="https://github.com/Lelu-ai/lelu/issues/229">#229</A>.
              </>,
            ],
            [
              "Binding Lelu's actor to a Lelu credential",
              <>
                <C>lelu-engine</C> with <C>LELU_REQUIRE_VERIFIED_ACTOR=true</C> (
                <A href="https://github.com/Lelu-ai/lelu/issues/128">#128</A>)
              </>,
              <>
                Verifies named <C>LELU_AGENT_KEYS</C> or Lelu-issued <C>X-Lelu-Agent-Token</C>, not external IdP agent
                JWTs yet (<A href="https://github.com/Lelu-ai/lelu/issues/230">#230</A>).
              </>,
            ],
            [
              "Static entitlements vs. per-call behavioral checks",
              <>
                OPA/Rego, AWS Cedar, gateway PEP (<C>agentgateway</C>, Envoy) + <C>lelu-engine</C>
              </>,
              <>
                No native Cedar runtime; <C>REGO_POLICY_PATH</C> replaces YAML evaluation rather than layering on it.
                Lelu advises and requires a PEP (<A href="/docs/integrations/mcp">lelu-mcp proxy</A>, hooks, or
                gateway) to enforce.
              </>,
            ],
          ]}
        />
      </Section>

      <Section title="1. IdP & OAuth delegated access (Okta, Entra ID, Auth0, Scalekit)" id="idp-oauth">
        <P>
          When an agent acts on behalf of a signed-in user, your IdP authenticates the user and issues delegated OAuth
          scopes. Your backend verifies that JWT against the IdP&apos;s JWKS, calls <C>POST /v1/agent/authorize</C>{" "}
          authenticating the agent with its named <C>LELU_AGENT_KEYS</C> secret, and forwards the verified user{" "}
          <C>sub</C> as <C>acting_for</C> and delegated scopes as <C>scope</C>.
        </P>
        <CodeBlock file="flow">{`Human User ──(OIDC / OAuth 2.1)──► IdP (Okta / Entra ID / Auth0 / Scalekit)
                                           │
                                           ▼  Signed JWT (sub, groups, scope)
Trusted Backend / Orchestrator ◄── JWKS signature & aud/exp check
     │
     ├── POST /v1/agent/authorize (Bearer named LELU_AGENT_KEYS)
     │   { actor: "support_bot", acting_for: jwt.sub, scope: jwt.scope, args, confidence_signal }
     ▼
lelu-engine (LELU_REQUIRE_VERIFIED_ACTOR=true) ──(human_review)──► Reviewer (X-Lelu-Reviewer-Key)
     │
     ▼  allow (or redeemed effect-fingerprinted approval)
Downstream Tool / SaaS API (executed with delegated OAuth token)`}</CodeBlock>
        <CodeBlock file="auth.yaml">{`version: "1.0"

rules:
  - id: review-absent-user
    actor: support_bot
    match: "issue_refund"
    when: 'context.acting_for == ""'
    decision: human_review
    reason: "Refund requested without a signed-in user context"

  - id: require-delegated-refund-scope
    actor: support_bot
    match: "issue_refund"
    when: '!context.scope.matches(r"(^|\\s)billing:refund(\\s|$)")'
    decision: deny
    reason: "Delegated user token lacks billing:refund scope"

  - id: review-high-value-refund
    actor: support_bot
    match: "issue_refund"
    when: "has(args.amount_usd) && args.amount_usd > 500"
    decision: human_review
    reason: "Refunds above $500 require reviewer approval"

roles:
  support_role:
    allow: [read_customer, issue_refund]

agent_scopes:
  support_bot:
    inherits: support_role
    constraints:
      - require_human_approval_if_confidence_below: 0.85
      - hard_deny_if_confidence_below: 0.50`}</CodeBlock>
        <List
          items={[
            <>
              <strong>What Lelu does not do:</strong> user authentication, MFA, SAML, or SCIM lifecycle (
              <A href="/docs/sso">SSO</A>). Today <C>acting_for</C> and <C>scope</C> are strings your verified backend
              supplies; native user-token verification (RFC 8693 / signed assertions) and <C>user.*</C> policy
              intersection are tracked in <A href="https://github.com/Lelu-ai/lelu/issues/231">#231</A>.
            </>,
            <>
              <strong>Actor binding:</strong> enable <C>LELU_STRICT_AUTH=true</C> and{" "}
              <C>LELU_REQUIRE_VERIFIED_ACTOR=true</C> (<A href="https://github.com/Lelu-ai/lelu/issues/128">#128</A>) so{" "}
              <C>support_bot</C>&apos;s key cannot claim another agent&apos;s policy. External IdP agent tokens in{" "}
              <C>X-Lelu-Agent-Token</C> are tracked in <A href="https://github.com/Lelu-ai/lelu/issues/230">#230</A>.
            </>,
          ]}
        />
      </Section>

      <Section title="2. Workload identity & secretless access (SPIFFE, cloud OIDC, Aembit)" id="workload-identity">
        <P>
          For autonomous agents in Kubernetes or cloud workloads, SPIFFE/SPIRE or cloud workload identity attests the
          container, a credential broker (Aembit, Vault, Envoy) holds and injects short-lived upstream API credentials
          outside the LLM context, and <C>lelu-mcp proxy</C> + <C>lelu-engine</C> authorize every tool call.
        </P>
        <CodeBlock file="flow">{`SPIFFE / Cloud Workload Identity ──(SVID / OIDC)──► Credential Broker (Aembit / Vault / Envoy)
                                                          │
AI Agent (holds zero upstream secrets)                    │  Short-lived upstream token
     │  tools/call                                        ▼
     └──► lelu-mcp proxy ──(X-Lelu-Agent-Token)──► lelu-engine ──(allow)──► Upstream MCP / API`}</CodeBlock>
        <CodeBlock file="mcp.json">{`{
  "mcpServers": {
    "incident-tools": {
      "command": "npx",
      "args": [
        "-y", "lelu-mcp", "proxy",
        "--engine-url", "http://127.0.0.1:8080",
        "--server-name", "incident-tools",
        "--actor", "triage_worker",
        "--url", "https://mcp-gateway.internal.acme.com/mcp",
        "--header", "Authorization: Bearer \${BROKER_SHORT_LIVED_TOKEN}"
      ],
      "env": {
        "LELU_API_KEY": "\${LELU_TRIAGE_AGENT_KEY}",
        "BROKER_SHORT_LIVED_TOKEN": "\${BROKER_SHORT_LIVED_TOKEN}"
      }
    }
  }
}`}</CodeBlock>
        <List
          items={[
            <>
              <strong>What Lelu does not do:</strong> pod/VM workload attestation or cloud IAM token issuance. Today an
              init sidecar registers the workload (<C>POST /v1/agents</C> with <C>metadata.policy_scope</C>) and mints
              Lelu&apos;s RS256 <C>X-Lelu-Agent-Token</C> (<A href="https://github.com/Lelu-ai/lelu/issues/128">#128</A>
              ); direct federation of SPIFFE JWT-SVIDs and Kubernetes/cloud OIDC tokens is tracked in{" "}
              <A href="https://github.com/Lelu-ai/lelu/issues/230">#230</A>.
            </>,
            <>
              <strong>Secretless injection:</strong> <C>GET /v1/vault/token</C> currently returns stored credentials to
              an admin caller rather than injecting them inside <C>lelu-mcp proxy</C>. Execution-time proxy vault
              injection is tracked in <A href="https://github.com/Lelu-ai/lelu/issues/229">#229</A>.
            </>,
          ]}
        />
      </Section>

      <Section title="3. Policy engines (OPA/Rego & AWS Cedar)" id="policy-engines">
        <P>
          Keep coarse, static principal-action-resource entitlements in AWS Cedar or external OPA at your gateway PEP (
          <C>agentgateway</C> / Envoy <C>ext_authz</C>), or run Rego directly inside <C>lelu-engine</C> via{" "}
          <C>REGO_POLICY_PATH</C>. Lelu adds per-call confidence tightening, prompt-injection and MCP drift checks,
          session taint after sensitive reads, effect-bound <C>human_review</C>, and signed RS256 audit receipts.
        </P>
        <Note kind="warning" title="REGO_POLICY_PATH replaces YAML">
          <p>
            Setting <C>REGO_POLICY_PATH</C> replaces <C>POLICY_PATH</C> YAML evaluation rather than layering on top of
            it (<A href="https://github.com/Lelu-ai/lelu/issues/242">#242</A>). Put all rules for that engine instance
            in Rego when <C>REGO_POLICY_PATH</C> is set.
          </p>
        </Note>
        <CodeBlock file="policies/authz.rego">{`package lelu

import rego.v1

default authz := { "allowed": false, "reason": "default deny" }

authz := { "allowed": true, "reason": "automated payout within threshold" } if {
  input.kind == "agent"
  input.policy_scope == "finance_ops"
  input.action_normalized == "execute_payout"
  input.args.amount_usd <= 1000
  input.confidence >= 0.92
}

authz := {
  "allowed": true,
  "requires_human_review": true,
  "reason": "payout exceeds automated threshold or confidence band",
} if {
  input.kind == "agent"
  input.policy_scope == "finance_ops"
  input.action_normalized == "execute_payout"
  input.confidence >= 0.70
  not auto_payout_eligible
}

auto_payout_eligible if {
  input.args.amount_usd <= 1000
  input.confidence >= 0.92
}`}</CodeBlock>
        <List
          items={[
            <>
              <strong>What Lelu does not do:</strong> evaluate Cedar policies natively or synchronize external directory
              / ReBAC entity graphs. Run Cedar or data-heavy OPA bundles at the gateway PEP and pass resolved attributes
              in <C>resource</C> or <C>args</C>.
            </>,
            <>
              <strong>Replay before enforcing:</strong> run <C>LELU_MODE=shadow</C> and verify policy changes against
              signed logs with <C>lelu-cli policy replay --fail-on-new-deny</C>.
            </>,
          ]}
        />
      </Section>

      <Section title="4. Pre-deploy supply-chain checks vs. runtime enforcement" id="predeploy-vs-runtime">
        <P>
          Pre-deploy CI checks verify static artifacts before rollout — policy unit tests (<C>opa test</C> /{" "}
          <C>conftest</C>), MCP config hygiene (no hardcoded keys or unpinned <C>@latest</C> packages in{" "}
          <C>mcp.json</C>), signed agent metadata (<C>agent-card.json</C> JWS), and image provenance (<C>cosign</C>).{" "}
          <C>lelu-mcp proxy</C> and <C>lelu-engine</C> then enforce live per-call decisions, tool-definition pinning,
          session taint, and human approvals at runtime.
        </P>
        <CodeBlock file=".github/workflows/agent-predeploy.yml">{`jobs:
  verify-static-and-policy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - name: Run OPA policy unit tests
        run: docker run --rm -v "$PWD/policies:/policies:ro" openpolicyagent/opa:latest test /policies -v

      - name: Audit MCP config and signed AgentCard
        uses: argonmesh/argonmesh-gate@v1
        with:
          target: "."
          mode: "scan-repo"
          strict-v1: "true"
          min-score: "85"`}</CodeBlock>
      </Section>
    </DocPage>
  );
}
