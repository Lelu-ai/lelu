import type { Metadata } from "next";
import { A, C, CodeBlock, DocPage, GITHUB, List, Note, P, Section, Table } from "@/components/docs/DocsContent";

export const metadata: Metadata = {
  title: "SIEM Export for AI Agent Audit Logs",
  description:
    "Send a copy of every audit event to Splunk, Elastic or any HTTPS collector as OCSF events, or as OpenTelemetry logs.",
};

export default function DocsAuditSiem() {
  return (
    <DocPage
      title="SIEM Export"
      intro={
        <>
          A self-hosted engine can send a copy of every audit event to your SIEM: as OCSF events to Splunk,
          Elastic or any HTTPS collector, or as OpenTelemetry logs. You configure it with environment variables on
          the engine.
        </>
      }
      prev={{ href: "/docs/audit-query", label: "Audit Query API" }}
      next={{ href: "/docs/integrations/openai", label: "OpenAI" }}
    >
      <Section title="How the copy behaves">
        <List
          items={[
            <><strong>It never slows or blocks a decision.</strong> Each exporter has its own bounded queue; when it is full, events are dropped and counted. <C>LELU_AUDIT_BLOCK_ON_FULL</C> applies to the primary log only.</>,
            <><strong>It only sends what reached the primary log.</strong> An event is copied after it is written to stdout, with its signature (<C>prev_hash</C>, <C>signature</C>, <C>kid</C>) already set.</>,
            <><strong>It is not evidence on its own.</strong> A copy can be incomplete, so use it for search and alerting, and the primary log with <C>lelu-cli audit verify</C> when you need to show the record is complete.</>,
            <><strong>Retries.</strong> Network errors, timeouts, 408, 429 and 5xx are retried with backoff (0.5s doubling to 30s). Other 4xx responses, such as a bad token, are not retried.</>,
          ]}
        />
      </Section>

      <Section title="Settings">
        <Table
          head={["Variable", "Default", "Meaning"]}
          rows={[
            [<C key="1">LELU_SIEM_URL</C>, "unset", "Turns the SIEM exporter on."],
            [<C key="2">LELU_SIEM_FORMAT</C>, <C key="2d">ocsf</C>, <><C>ocsf</C> (NDJSON), <C>splunk_hec</C> or <C>elastic</C> (<C>_bulk</C>).</>],
            [<C key="3">LELU_SIEM_TOKEN</C>, "unset", "Sent as Splunk <t>, ApiKey <t> or Bearer <t>, depending on the format. Never logged."],
            [<C key="4">LELU_SIEM_HEADERS</C>, "unset", "Extra headers as k=v,..."],
            [<C key="5">LELU_SIEM_SPLUNK_SOURCETYPE</C>, <C key="5d">lelu:audit:ocsf</C>, "Splunk HEC sourcetype."],
            [<C key="6">LELU_SIEM_SPLUNK_INDEX</C>, "unset", "Splunk HEC index."],
            [<C key="7">LELU_SIEM_ELASTIC_INDEX</C>, <C key="7d">lelu-audit</C>, "Elastic index or data stream."],
            [<C key="8">LELU_OTLP_LOGS_ENDPOINT</C>, "unset", "Turns on OTLP/HTTP JSON logs. /v1/logs is appended when the URL has no path."],
            [<C key="9">OTEL_EXPORTER_OTLP_LOGS_HEADERS</C>, "unset", "OTLP headers (falls back to OTEL_EXPORTER_OTLP_HEADERS)."],
            [<C key="10">LELU_SIEM_ALLOW_HTTP</C>, "false", "Allow http:// to a host that isn't loopback. Use only on a network you trust."],
            [<><C key="11">LELU_SIEM_BATCH_SIZE</C>, <C key="11b">_FLUSH_INTERVAL</C>, <C key="11c">_QUEUE_DEPTH</C>, <C key="11d">_MAX_RETRIES</C>, <C key="11e">_TIMEOUT</C></>, "100, 2s, 10000, 5, 10s", "Tuning, shared by both exporters."],
          ]}
        />
      </Section>

      <Section title="Examples">
        <CodeBlock file="Splunk (HTTP Event Collector)">{`LELU_SIEM_URL=https://splunk.example.com:8088/services/collector/event
LELU_SIEM_FORMAT=splunk_hec
LELU_SIEM_TOKEN=<HEC token>
LELU_SIEM_SPLUNK_INDEX=security   # optional

# Search: sourcetype="lelu:audit:ocsf" disposition="Blocked"`}</CodeBlock>
        <CodeBlock file="Elasticsearch / Elastic Security">{`LELU_SIEM_URL=https://es.example.com:9200/_bulk
LELU_SIEM_FORMAT=elastic
LELU_SIEM_TOKEN=<base64 API key>           # sent as "Authorization: ApiKey ..."
LELU_SIEM_ELASTIC_INDEX=logs-lelu.audit-default`}</CodeBlock>
        <CodeBlock file="Any OpenTelemetry collector (Datadog, Grafana, Honeycomb, ...)">{`LELU_OTLP_LOGS_ENDPOINT=http://localhost:4318   # /v1/logs is appended
# A collector on another host needs https, or LELU_SIEM_ALLOW_HTTP=true`}</CodeBlock>
        <CodeBlock file="A generic HTTPS collector (Vector, Cribl, Fluent Bit, a webhook)">{`LELU_SIEM_URL=https://collector.example.com/lelu
LELU_SIEM_FORMAT=ocsf
LELU_SIEM_TOKEN=<token>   # sent as "Authorization: Bearer ..."
# Body: NDJSON, one OCSF object per line`}</CodeBlock>
        <P>
          For Datadog, sending through an OpenTelemetry collector is the simplest route; its direct OTLP intake URL
          depends on your Datadog site.
        </P>
      </Section>

      <Section title="The OCSF mapping">
        <P>
          Events are OCSF 1.1.0 API Activity (<C>class_uid</C> 6003), activity &quot;Authorize&quot;, with the
          security_control profile: allowed maps to disposition Allowed, denied to Blocked, human_review to Delayed and
          compute to Custom Action. Lelu-specific fields (seq, trace_id, policy_digest, hashes, signature, kid) are under{" "}
          <C>unmapped.lelu</C>. The full mapping is in{" "}
          <A href={`${GITHUB}/docs/SIEM_EXPORT.md`}>docs/SIEM_EXPORT.md</A>.
        </P>
      </Section>

      <Section title="Archive to S3">
        <P>
          The engine has no built-in S3 writer. For a searchable copy, point <C>LELU_OTLP_LOGS_ENDPOINT</C> at an
          OpenTelemetry Collector and use its <C>awss3</C> exporter (in <C>otelcol-contrib</C>). Those records are
          reshaped for search, so <C>lelu-cli audit verify</C> cannot check them. For an archive you can verify, ship the
          engine&apos;s stdout lines to S3 unchanged with a shipper such as Vector. Both configurations are in{" "}
          <A href={`${GITHUB}/docs/SIEM_EXPORT.md#archive-to-s3-or-other-object-storage`}>docs/SIEM_EXPORT.md</A>.
        </P>
      </Section>

      <Section title="Monitoring the exporters">
        <P>
          <C>/metrics</C> exposes <C>lelu_siem_events_total{"{sink, result}"}</C> (result is sent, dropped or failed)
          and <C>lelu_siem_retries_total{"{sink}"}</C>. Alert on dropped and failed.
        </P>
        <Note title="Hosted cloud">
          <p>
            These settings are for a self-hosted engine. On the hosted service, read audit events with the{" "}
            <A href="/docs/audit-query">Audit Query API</A>.
          </p>
        </Note>
      </Section>
    </DocPage>
  );
}
