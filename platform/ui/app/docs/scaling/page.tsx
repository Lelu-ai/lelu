import type { Metadata } from "next";
import { A, C, CodeBlock, DocPage, GITHUB, List, Note, P, Section } from "@/components/docs/DocsContent";

export const metadata: Metadata = {
  title: "High Availability Status",
  description:
    "The self-hosted engine runs as a single process. What that means for availability, and how to run one engine reliably.",
};

export default function DocsScaling() {
  return (
    <DocPage
      title="High Availability Status"
      intro={
        <>
          The self-hosted engine runs as a single process. This page says what that means for availability today,
          and how to run one engine reliably.
        </>
      }
      prev={{ href: "/docs/docker", label: "Docker" }}
      next={{ href: "/docs/security/limits", label: "What Lelu does not do" }}
    >
      <Section title="Run exactly one engine">
        <Note kind="warning" title="Don't run more than one engine replica">
          <p>
            The engine keeps its state in a SQLite database (<C>DATABASE_PATH</C>) and in process memory. Several
            replicas behind a load balancer don&apos;t share that state, so a request can land on a replica that
            hasn&apos;t seen what another one recorded.
          </p>
        </Note>
        <P>Some of the state that is per process today, and what goes wrong when it is split:</P>
        <List
          items={[
            <>Tenant rate limits (<C>TENANT_AUTH_RATE_LIMIT</C>, <C>TENANT_MINT_RATE_LIMIT</C>) count per process, so each replica adds its own ceiling.</>,
            <>Session taint, actor reputation and anomaly windows are kept in memory, so an agent can avoid them by reaching a different replica.</>,
            <>Registered and suspended agents, MCP OAuth tokens and MCP tool pins live in each replica&apos;s SQLite file.</>,
            <><C>PUT /v1/policy</C> reloads only the replica that received it.</>,
            <>Each replica writes its own audit chain, so a missing replica&apos;s log is harder to notice.</>,
          ]}
        />
        <P>
          This limit is listed in the README&apos;s <A href="/docs/security/limits">What Lelu does not do</A> and, as
          not yet planned, in the <A href={`${GITHUB}/docs/SECURITY_ROADMAP.md`}>security roadmap</A>.
        </P>
      </Section>

      <Section title="Running one engine reliably">
        <List
          items={[
            <>Run one replica and let your platform restart it on failure. The Helm chart&apos;s engine <C>replicaCount</C> is 1; keep it there.</>,
            <>Put <C>DATABASE_PATH</C> and the audit chain state (<C>LELU_AUDIT_STATE_PATH</C>) on a persistent volume, and back them up.</>,
            <>Set <C>REDIS_ADDR</C> if you want the review queue in Redis. Redis holds only the queue; the rest stays in SQLite.</>,
            <>Keep the hosted control plane or a policy file as the source of truth for policy, so a restarted engine loads the same rules.</>,
          ]}
        />
        <CodeBlock file="docker-compose.yml">{`services:
  engine:
    build:
      context: .
      dockerfile: engine/Dockerfile
    # One replica: the engine is a single process.
    environment:
      DATABASE_PATH: /var/lib/lelu/lelu.db
      LELU_AUDIT_STATE_PATH: /var/lib/lelu/audit-chain.json
      # REDIS_ADDR: redis://redis:6379   # optional, review queue only
    volumes:
      - lelu-data:/var/lib/lelu
    restart: unless-stopped

volumes:
  lelu-data:`}</CodeBlock>
      </Section>

      <Section title="Performance">
        <P>
          Authorization is evaluated in process, so latency is low, but we don&apos;t publish a latency or throughput
          figure for self-hosted engines. Measure it on your own hardware and policy. By default{" "}
          <C>LELU_AUDIT_BLOCK_ON_FULL=true</C> stops audit events being dropped under load, which trades some
          throughput for a complete log.
        </P>
      </Section>
    </DocPage>
  );
}
