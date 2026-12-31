import type { Metadata } from "next";
import { A, C, CodeBlock, DocPage, GITHUB, List, Note, P, Section, Table } from "@/components/docs/DocsContent";
import { connection } from "next/server";
import { signingStatus } from "@/lib/audit-chain";

export const metadata: Metadata = {
  title: "Signed Audit Trail for AI Agents",
  description:
    "The engine writes every decision as a signed, hash-chained event. Verify a log, replay it against a new policy, or package it as evidence.",
};

export default async function DocsAuditTrail() {
  // The hosted section says events are signed only while this deployment has a
  // usable LELU_AUDIT_SIGNING_KEY, decided per request.
  await connection();
  const hostedSigned = signingStatus().signing === "enabled";
  return (
    <DocPage
      title="Audit Trail"
      intro={
        <>
          The engine writes every authorization decision as a signed, hash-chained event. You can check that a log is
          complete and unmodified, replay it against a new policy, and package it as evidence for an auditor.
        </>
      }
      prev={{ href: "/docs/approvals", label: "Approvals" }}
      next={{ href: "/docs/audit-query", label: "Audit Query API" }}
    >
      <Section title="Where events go">
        <List
          items={[
            <><strong>Self-hosted engine:</strong> one JSON line per event on the engine&apos;s stdout. Capture it to durable storage, for example <C>lelu-engine &gt; audit.jsonl</C> or your log shipper. This is the primary record.</>,
            <><strong>A SIEM copy</strong> (OCSF, Splunk HEC, Elastic or OpenTelemetry logs) with <C>LELU_SIEM_URL</C> or <C>LELU_OTLP_LOGS_ENDPOINT</C>. See <A href="/docs/audit-siem">SIEM Export</A>. The copy is best effort.</>,
            <><strong>Hosted cloud:</strong> the dashboard&apos;s Audit page, the <A href="/docs/audit-query">Audit Query API</A>, and an export in the same receipt format. See <A href="#hosted">Verify a hosted log</A>.</>,
          ]}
        />
        <Note kind="warning">
          <p>
            Under heavy load the engine slows decisions down rather than drop audit events. Setting{" "}
            <C>LELU_AUDIT_BLOCK_ON_FULL=false</C> drops events instead; only do that where the log is telemetry, not
            evidence. <C>/healthz</C> reports how many events were dropped.
          </p>
        </Note>
      </Section>

      <Section title="What an event contains">
        <Table
          head={["Field", "Meaning"]}
          rows={[
            [<C key="1">seq</C>, "Position in the chain; gaps show missing events."],
            [<C key="2">trace_id</C>, "Matches the trace_id (requestId in the SDK) returned to the caller."],
            [<C key="3">actor, action, resource</C>, "Who asked to do what, on what."],
            [<C key="4">decision, reason</C>, "allowed, denied, human_review or compute, and why."],
            [<C key="5">confidence_score</C>, "The confidence used, and whether it came from a provider signal (provider_signal_present)."],
            [<C key="6">actor_verified</C>, "true only when the actor presented a workload token."],
            [<C key="7">downgraded_scope</C>, "read_only when the call was downgraded."],
            [<C key="8">input_hash, output_hash</C>, "Hashes of the request and the decision. The call's arguments are not stored."],
            [<C key="9">policy_digest</C>, "Which policy made the decision."],
            [<C key="10">prev_hash, signature, kid</C>, "The chain link and the RSA signature, and which key signed it."],
          ]}
        />
        <P>
          Review approvals, redemptions, standing grants and execution reports are written to the same log, so a
          review reads as proposed, approved, redeemed and executed.
        </P>
        <P>
          Security events go to the same log too. None of them contains a key, token or vault credential; a rejected
          credential is identified by a short SHA-256 fingerprint.
        </P>
        <Table
          head={["Action", "Written when"]}
          rows={[
            [<C key="1">auth:failed</C>, "A request had no valid credential (401). actor is the fingerprint of the presented credential, or anonymous."],
            [<C key="2">ratelimit:exceeded</C>, "A request was refused by the rate limiter (429)."],
            [<C key="3">token:mint, token:revoke</C>, "A capability token was minted or revoked. The token itself is never logged."],
            [<C key="4">agent:register, agent:suspend, agent:revoke, agent:token_issue</C>, "An agent identity was registered, suspended or revoked, or issued a workload token."],
            [<C key="5">vault:store, vault:read, vault:revoke, vault:list</C>, "A vault credential was stored, read, revoked or listed. A refused cross-account read or revoke is logged as denied."],
          ]}
        />
        <Note>
          <p>
            Anyone who can reach the engine can cause 401s and 429s, so those two are coalesced: the first from a source
            (client address for 401, credential for 429) in each minute is written in full, and later ones in that
            minute are counted and written as one summary event with <C>suppressed_count</C>. A flood of bad requests
            adds a bounded number of events instead of one per request.
          </p>
        </Note>
      </Section>

      <Section title="Verify a log" id="verify">
        <P>
          <C>lelu-cli audit verify</C> checks every signature and chain link and reports edited, missing, reordered and
          (given the chain state) truncated events. The public keys are at the engine&apos;s{" "}
          <C>/.well-known/jwks.json</C>.
        </P>
        <CodeBlock file="terminal">{`lelu-cli audit verify audit.jsonl \\
  --jwks https://engine.example.com/.well-known/jwks.json \\
  --state /var/lib/lelu/audit-chain.json`}</CodeBlock>
        <P>
          Keep <C>LELU_AUDIT_STATE_PATH</C> on persistent storage so the chain continues across restarts. Format and
          options: <A href={`${GITHUB}/docs/AUDIT_RECEIPTS.md`}>docs/AUDIT_RECEIPTS.md</A>.
        </P>
      </Section>

      <Section title="Verify a hosted log" id="hosted">
        <P>
          On the hosted cloud each account has its own chain: every event gets the account&apos;s next sequence number
          (no gaps) and the hash of the event before it
          {hostedSigned ? <>, and an RS256 signature with the cloud&apos;s audit key</> : null}. The export is in the
          engine&apos;s receipt format, so the same verifier checks it
          {hostedSigned ? <>, against the cloud&apos;s public keys and without trusting the dashboard</> : null}.
        </P>
        {hostedSigned ? null : (
          <Note kind="warning">
            <p>
              Hosted events are <strong>not signed yet</strong>. The check below finds gaps, reordering and broken
              links, but it can&apos;t prove that the log wasn&apos;t rewritten as a whole. For signed logs today, use a
              self-hosted engine.
            </p>
          </Note>
        )}
        <CodeBlock file="terminal">{`curl -sS -D headers.txt -H "Authorization: Bearer $LELU_API_KEY" \\
  https://lelu-ai.com/api/v1/audit/export > hosted-audit.jsonl
lelu-cli audit verify hosted-audit.jsonl \\
  ${hostedSigned ? "--jwks https://lelu-ai.com/api/v1/audit/jwks" : "--no-signatures"} \\
  --high-water "$(grep -i '^x-lelu-audit-head-seq' headers.txt | tr -dc 0-9)"`}</CodeBlock>
        <List
          items={[
            <>{hostedSigned ? "An edited event fails its signature; a" : "A"} removed event leaves a gap in <C>seq</C> and a broken link; reordered events break links. <C>--high-water</C> (the <C>X-Lelu-Audit-Head-Seq</C> header) reports events cut from the end.</>,
            <>Events written before the chain existed are not in the export and have <C>seq: null</C> in the API. Each account&apos;s chain starts at <C>seq</C> 1.</>,
            <>Keep your exports. Pass <C>after_seq</C> to export only newer events, and verify that segment with <C>--genesis-prev-hash</C> set to the last <C>hash</C> you already hold: a later rewrite of events you exported earlier then shows up.</>,
            <>On the Free plan the export covers the plan&apos;s audit history; its first event continues from an earlier one, so pass that event&apos;s <C>prev_hash</C> as <C>--genesis-prev-hash</C>.</>,
            <>Hosted signing was turned on on 24 December 2026. If your account is older, the check fails on the unsigned events and names the <C>seq</C> where signing begins. If those events are all from before that date, add <C>--unsigned-before</C> with that number: their links are still checked, and the first signed event covers them.</>,
            <>If the <C>X-Lelu-Audit-Signing</C> header says <C>disabled</C>, the deployment has no signing key: events are chained but unsigned, and only <C>--no-signatures</C> (gaps and order) applies.</>,
          ]}
        />
        <P>
          Format and key rotation: <A href={`${GITHUB}/docs/AUDIT_RECEIPTS.md#hosted-cloud-logs`}>docs/AUDIT_RECEIPTS.md</A>.
        </P>
      </Section>

      <Section title="Replay a log against a new policy" id="replay">
        <P>
          Before changing a policy, or moving from shadow mode to enforcement, see what the new policy would have done
          to real past decisions. <C>--fail-on-new-deny</C> makes it usable as a CI check on policy pull requests.
        </P>
        <CodeBlock file="terminal">{`lelu-cli policy replay --audit audit.jsonl \\
  --policy proposed.yaml --current policy.yaml --fail-on-new-deny`}</CodeBlock>
        <P>
          Decisions that depend on the call&apos;s arguments can&apos;t be replayed, because the log keeps only a hash of
          them; they are reported as not replayable. Details:{" "}
          <A href={`${GITHUB}/docs/POLICY_REPLAY.md`}>docs/POLICY_REPLAY.md</A>.
        </P>
      </Section>

      <Section title="Evidence bundles" id="evidence">
        <P>
          <C>lelu-cli audit evidence</C> verifies the log and writes a bundle for an auditor: a summary, the
          verification report, counts, every review with its reviewers, grants and policy changes, and a manifest of
          hashes.
        </P>
        <CodeBlock file="terminal">{`lelu-cli audit evidence --audit audit.jsonl --jwks jwks.json \\
  --from 2026-11-01T00:00:00Z --to 2026-12-01T00:00:00Z --out evidence.zip`}</CodeBlock>
        <P>
          Details: <A href={`${GITHUB}/docs/EVIDENCE.md`}>docs/EVIDENCE.md</A>.
        </P>
      </Section>
    </DocPage>
  );
}
