import { A, C, CodeBlock, DocPage, GITHUB, List, Note, P, Section, Table } from "@/components/docs/DocsContent";

export default function DocsGuidesProduction() {
  return (
    <DocPage
      title="Self-Hosting in Production"
      intro={
        <>
          Several of Lelu&apos;s controls only protect you if they are configured. This checklist covers the settings
          that decide whether a guarantee actually holds. The full reference is{" "}
          <A href={`${GITHUB}/docs/DEPLOYMENT_SECURITY.md`}>docs/DEPLOYMENT_SECURITY.md</A>.
        </>
      }
      prev={{ href: "/docs/integrations/vercel-ai", label: "Vercel AI SDK" }}
      next={{ href: "/docs/docker", label: "Docker" }}
    >
      <Section title="Pre-launch checklist">
        <List
          items={[
            <>Set <C>LELU_REVIEWER_KEYS</C> (<C>name:secret</C> pairs, secrets of 16+ characters). Without it, whoever holds the API key, including the agent, can approve its own reviews.</>,
            <>Keep the admin API key away from the agent. In the default single-key mode the agent&apos;s key can also change the policy.</>,
            <>Set <C>JWT_SIGNING_KEY</C> and <C>VAULT_KEY</C> to random values. The defaults are public.</>,
            <>Give the engine a writable, persistent <C>/var/lib/lelu</C> (or <C>DATABASE_PATH</C>): it holds the SQLite database, the audit signing key and the audit chain state (<C>LELU_AUDIT_STATE_PATH</C>).</>,
            <>Leave <C>LELU_AUDIT_BLOCK_ON_FULL</C> at its default (<C>true</C>) where the audit log is evidence. Setting it to <C>false</C> drops events under load.</>,
            <>If the engine pulls policy from the control plane (<C>CONTROL_PLANE_URL</C>), set <C>CP_HMAC_SECRET</C> so it accepts only signed policy.</>,
            <>Run exactly one engine. See <A href="/docs/scaling">High availability status</A>.</>,
            <>Build with cgo enabled. A <C>CGO_ENABLED=0</C> build has no working SQLite, so the audit signing key can&apos;t be published and receipts can&apos;t be verified.</>,
          ]}
        />
      </Section>

      <Section title="Check the running system">
        <P>
          <C>/healthz</C> reports what is actually running: whether reviewer keys are configured, whether rate limiting
          is on, and whether the audit pipeline has dropped anything.
        </P>
        <CodeBlock file="terminal">{`curl -s -H "Authorization: Bearer $API_KEY" http://127.0.0.1:8083/healthz | jq`}</CodeBlock>
        <P>
          A deployment reporting <C>&quot;status&quot;: &quot;degraded&quot;</C> with a non-zero{" "}
          <C>audit.events_dropped</C> is answering requests while losing the record of them.
        </P>
      </Section>

      <Section title="Settings that matter">
        <Table
          head={["Variable", "Default", "What it decides"]}
          rows={[
            [<C key="1">API_KEY</C>, "none", "The engine's static key. Callers send it as a Bearer token."],
            [<C key="2">LELU_REVIEWER_KEYS</C>, "unset", "Who can approve or deny a review (X-Lelu-Reviewer-Key header)."],
            [<C key="dashboard-tenant">LELU_DASHBOARD_TENANT</C>, "user ID", "Tenant for all signed-in dashboard users on a single-tenant self-host. Source docker-compose.yml passes default; other compose files must pass it to the UI."],
            [<C key="3">POLICY_PATH</C>, "/etc/lelu/auth.yaml", "The YAML policy file. REGO_POLICY_PATH loads Rego instead."],
            [<C key="4">DATABASE_PATH</C>, "/var/lib/lelu/lelu.db", "The engine's SQLite database."],
            [<C key="5">REDIS_ADDR</C>, "unset", "Optional Redis for the review queue (a redis:// URL)."],
            [<C key="6">LELU_AUDIT_BLOCK_ON_FULL</C>, "true", "false drops audit events under load instead of waiting."],
            [<C key="7">LELU_AUDIT_STATE_PATH</C>, "<db dir>/audit-chain.json", "Keeps the audit chain continuous across restarts."],
            [<C key="8">TENANT_AUTH_RATE_LIMIT</C>, "6000/min", "Authorize calls per tenant. 0 removes the ceiling."],
            [<C key="9">TENANT_MINT_RATE_LIMIT</C>, "600/min", "Token mints per tenant. 0 removes the ceiling."],
            [<C key="10">CONFIDENCE_ALLOW_UNVERIFIED</C>, "false", "true accepts a bare confidence number. Development only."],
            [<C key="11">CONFIDENCE_MISSING_MODE</C>, "deny", "What happens with no confidence signal: deny, review or read_only."],
            [<C key="12">LELU_MODE</C>, "enforce", "shadow records what would have been blocked, but allows everything."],
            [<C key="13">LELU_SIEM_URL</C>, "unset", "Copies audit events to a SIEM. See SIEM Export."],
            [<C key="14">LELU_METRICS_PUBLIC</C>, "false", "/metrics names agents and actions, so it is authenticated unless true."],
            [<C key="15">LELU_DEV_INSECURE</C>, "unset", "Local development only: no authentication at all."],
          ]}
        />
        <Note title="Start in shadow mode">
          <p>
            <C>LELU_MODE=shadow</C> allows everything but records what the policy would have blocked. Before you switch
            to <C>enforce</C>, replay that log against your policy with <C>lelu-cli policy replay</C> (see{" "}
            <A href="/docs/audit-trail#replay">Audit</A>) to see what would change.
          </p>
        </Note>
      </Section>

      <Section title="Monitoring">
        <List
          items={[
            <>Prometheus metrics at <C>/metrics</C>, including <C>lelu_siem_events_total</C> for the SIEM exporters.</>,
            <>OpenTelemetry traces when <C>OTEL_ENABLED=true</C> and <C>OTEL_EXPORTER_OTLP_ENDPOINT</C> is set.</>,
            <>Alert on a <C>degraded</C> <C>/healthz</C>, on dropped audit events, and on a growing review queue.</>,
            <>Verify the audit log regularly with <C>lelu-cli audit verify</C>.</>,
          ]}
        />
      </Section>
    </DocPage>
  );
}
