# Exporting the audit log to a SIEM

The engine writes every decision to its audit log on stdout as signed,
hash-chained JSON lines ([AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md)). That log is
the record of truth. The exporters on this page send a **copy** of each event
to a SIEM or log collector, so decisions show up next to the rest of your
security data.

Two exporters, which can run together:

| Exporter | Turn it on with | Sends |
|---|---|---|
| SIEM | `LELU_SIEM_URL` | OCSF events, as NDJSON, Splunk HEC envelopes or an Elasticsearch `_bulk` body |
| OTLP logs | `LELU_OTLP_LOGS_ENDPOINT` | OTLP/HTTP JSON log records, for an OpenTelemetry collector, Datadog, Grafana and others |

## How the copy behaves

- **It never slows or blocks a decision.** Each exporter has its own bounded
  queue. When the queue is full, or the SIEM is down long enough to fill it,
  events are dropped and counted. `LELU_AUDIT_BLOCK_ON_FULL` applies to the
  primary log only: turning it on makes the engine wait for the primary log,
  never for the SIEM.
- **It only sends what reached the primary log.** An event is copied after it
  has been written to stdout, with its receipt (`prev_hash`, `signature`,
  `kid`) already set. A copy never contains an event the primary log does not.
- **It follows the payload mode.** The copy is taken from the event as
  written, after `LELU_AUDIT_PAYLOAD_MODE` was applied, so a `redact` or
  `hash` deployment never sends the SIEM a payload the primary log does not
  hold. OCSF records carry `payload_mode`, `payload_hash` and `payload_keys`
  in the `unmapped.lelu` object; OTLP records carry them as
  `lelu.payload_mode`, `lelu.payload_hash` and `lelu.payload_keys`. See
  [AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md#payload-privacy).
- **It says who wrote each record.** `origin` (`lelu.origin` in OTLP) is
  `engine` or `caller`. A rule that looks for approvals, grants or policy
  updates should require `engine`.
- **It says when Lelu did not enforce a record.** An event imported from a
  hosted assistant's compliance log has `source` and `enforced: false`
  (`lelu.source` and `lelu.enforced` in OTLP). Neither field is present on
  Lelu's own decisions. See
  [HOSTED_ASSISTANT_COMPLIANCE.md](HOSTED_ASSISTANT_COMPLIANCE.md).
- **It is not evidence on its own.** Because it can drop, a SIEM copy can be
  incomplete. Use it for search and alerting. Use the primary log and
  `lelu-cli audit verify` when you need to show the record is complete. The
  copy carries `seq` and the signature, so you can match the two.
- **Retries.** Batches that fail with a network error, a timeout, HTTP 408,
  429 or 5xx are retried with exponential backoff (0.5s doubling to 30s, up
  to `LELU_SIEM_MAX_RETRIES`). Other 4xx responses, such as a bad token, are
  not retried: the batch is counted as failed and the reason is logged.
- **Shutdown.** On shutdown the engine sends what is queued, with one attempt
  per batch, and gives up after 10 seconds.

Metrics on `/metrics`:

| Metric | Meaning |
|---|---|
| `lelu_siem_events_total{sink, result="sent"}` | Events the SIEM accepted |
| `lelu_siem_events_total{sink, result="dropped"}` | Events dropped because the queue was full |
| `lelu_siem_events_total{sink, result="failed"}` | Events in batches that failed after retries, or got a non-retryable answer |
| `lelu_siem_retries_total{sink}` | Retried requests |

Alert on `dropped` and `failed`. `sink` is `ocsf`, `splunk_hec`, `elastic` or
`otlp`.

## Settings

| Variable | Default | Meaning |
|---|---|---|
| `LELU_SIEM_URL` | unset | Endpoint batches are POSTed to. Setting it turns the SIEM exporter on |
| `LELU_SIEM_FORMAT` | `ocsf` | `ocsf` (NDJSON), `splunk_hec` or `elastic` |
| `LELU_SIEM_TOKEN` | unset | Sent as `Authorization: Splunk <token>` (splunk_hec), `ApiKey <token>` (elastic) or `Bearer <token>` (ocsf) |
| `LELU_SIEM_HEADERS` | unset | Extra headers: `key1=value1,key2=value2`, values URL-encoded |
| `LELU_SIEM_SPLUNK_SOURCETYPE` | `lelu:audit:ocsf` | HEC `sourcetype` |
| `LELU_SIEM_SPLUNK_INDEX` | unset | HEC `index`. Unset uses the token's default index |
| `LELU_SIEM_ELASTIC_INDEX` | `lelu-audit` | Index or data stream for `_bulk` `create` actions |
| `LELU_OTLP_LOGS_ENDPOINT` | unset | OTLP/HTTP endpoint. A URL with no path gets `/v1/logs` appended; a URL with a path is used as given |
| `OTEL_EXPORTER_OTLP_LOGS_HEADERS`, `OTEL_EXPORTER_OTLP_HEADERS` | unset | OTLP headers in the same `key=value,...` form (the logs variable wins) |
| `LELU_SIEM_BATCH_SIZE` | `100` | Events per request |
| `LELU_SIEM_FLUSH_INTERVAL` | `2s` | Longest an event waits before its batch is sent |
| `LELU_SIEM_QUEUE_DEPTH` | `10000` | Events held per exporter before dropping |
| `LELU_SIEM_MAX_RETRIES` | `5` | Retries after the first attempt. `0` means no retries |
| `LELU_SIEM_TIMEOUT` | `10s` | Per request |
| `LELU_SIEM_ALLOW_HTTP` | `false` | Allow `http://` to a host that is not loopback. Without it the engine refuses to start, so a token is not sent in clear text by accident |
| `LELU_SIEM_INSECURE_SKIP_VERIFY` | `false` | Turn off TLS certificate checks. Testing only |

The tuning settings apply to both exporters. An invalid value stops the
engine at startup with a message naming the variable. Tokens and header
values are never written to the log.

## The OCSF mapping

Events are mapped to **OCSF 1.1.0, class API Activity** (`class_uid` 6003,
category Application Activity) with the **security_control** profile. An
authorization decision is an API call to the engine, and API Activity is the
OCSF class for API calls.

| OCSF attribute | From |
|---|---|
| `activity_id` / `activity_name` | `99` / `Authorize` (`type_uid` 600399) |
| `time` | event timestamp, ms since epoch |
| `actor.user.name`, `actor.user.uid` | `actor` |
| `actor.user.org.uid` | `tenant_id` |
| `api.operation` | `action` |
| `api.service.name` | `lelu-engine` |
| `src_endpoint.name` | `actor` (the engine does not record the caller's address) |
| `resources[]` | `resource` map, one `{type, uid}` per key |
| `message` | `reason` |
| `metadata.uid` | `trace_id` |
| `metadata.product` | `Lelu`, engine version |
| `action_id`, `disposition_id`, `severity_id` | from `decision`, below |
| `unmapped.lelu` | `seq`, `trace_id`, `decision`, `tenant_id`, `policy_digest`, `input_hash`, `output_hash`, `prev_hash`, `signature`, `kid`, `shadow_mode`, `review_id`, confidence fields, `latency_ms` |

| Lelu decision | `action_id` | `disposition_id` | `severity_id` |
|---|---|---|---|
| `allowed` | 1 Allowed | 1 Allowed | 1 Informational |
| `denied` | 2 Denied | 2 Blocked | 3 Medium |
| `human_review` | 99 Other | 14 Delayed | 2 Low |
| `compute` (redirected) | 2 Denied | 7 Custom Action | 1 Informational |
| `shadow_detected` | 99 Other | 15 Detected | 4 High |
| `observed`, any event with `enforced: false`, or anything but `allowed` with `shadow_mode: true` (the call was let through) | 99 Other | 17 Logged | 1 Informational |
| anything else | 99 Other | 99 Other | 1 Informational |

`disposition_id` numbers follow the OCSF 1.1.0 `security_control` profile.
Check them against your SIEM's OCSF version if it uses a different one.

Example (from the tests):

```json
{"action":"Denied","action_id":2,"activity_id":99,"activity_name":"Authorize",
 "actor":{"user":{"name":"billing_bot","org":{"uid":"acme"},"uid":"billing_bot"}},
 "api":{"operation":"refund_payment","service":{"name":"lelu-engine"}},
 "category_name":"Application Activity","category_uid":6,"class_name":"API Activity","class_uid":6003,
 "disposition":"Blocked","disposition_id":2,"message":"policy says so",
 "metadata":{"log_name":"lelu-audit","product":{"name":"Lelu","vendor_name":"Lelu","version":"0.4.0"},
   "profiles":["security_control"],"uid":"6f1c2b9e-3a4d-4e5f-8a7b-0c1d2e3f4a5b","version":"1.1.0"},
 "resources":[{"type":"order","uid":"o-42"}],"severity":"Medium","severity_id":3,
 "src_endpoint":{"name":"billing_bot"},"status":"Success","status_id":1,"time":1796205600000,
 "type_name":"API Activity: Authorize","type_uid":600399,
 "unmapped":{"lelu":{"decision":"denied","kid":"kid1","latency_ms":1.5,"policy_digest":"pd",
   "prev_hash":"ph","seq":7,"signature":"sig","tenant_id":"acme","trace_id":"6f1c2b9e-..."}}}
```

## Examples

### Splunk (HTTP Event Collector)

```bash
LELU_SIEM_URL=https://splunk.example.com:8088/services/collector/event
LELU_SIEM_FORMAT=splunk_hec
LELU_SIEM_TOKEN=<HEC token>
LELU_SIEM_SPLUNK_INDEX=security   # optional
```

Each event arrives with `sourcetype=lelu:audit:ocsf`. Search with
`sourcetype="lelu:audit:ocsf" disposition="Blocked"`.

### Elasticsearch / Elastic Security

```bash
LELU_SIEM_URL=https://es.example.com:9200/_bulk
LELU_SIEM_FORMAT=elastic
LELU_SIEM_TOKEN=<base64 API key>        # sent as "Authorization: ApiKey ..."
LELU_SIEM_ELASTIC_INDEX=logs-lelu.audit-default   # an index or a data stream
```

Documents carry `@timestamp`. A `_bulk` response that reports item errors
(for example a mapping conflict) counts the whole batch as failed.

### Datadog

Through an OpenTelemetry collector (recommended), or directly to Datadog's
OTLP logs intake where your site supports it:

```bash
LELU_OTLP_LOGS_ENDPOINT=https://otlp.datadoghq.com/v1/logs   # check the URL for your Datadog site
OTEL_EXPORTER_OTLP_LOGS_HEADERS=dd-api-key=<API key>
```

### Any OpenTelemetry collector (Grafana, Honeycomb, New Relic, ...)

```bash
LELU_OTLP_LOGS_ENDPOINT=http://localhost:4318   # /v1/logs is appended
```

A collector on another host needs https, or `LELU_SIEM_ALLOW_HTTP=true` on a
network you trust (for example a sidecar in the same pod network).

Each log record has `service.name=lelu-engine`, the decision in the body
(`denied: <reason>`), severity INFO for allowed, WARN for denied and review,
ERROR for shadow-agent detection, the trace id from `trace_id`, and
attributes `lelu.decision`, `lelu.actor`, `lelu.action`, `lelu.seq`,
`lelu.signature` and the rest of the record under `lelu.*`.

### A generic HTTPS collector (Vector, Cribl, Fluent Bit, a webhook)

```bash
LELU_SIEM_URL=https://collector.example.com/lelu
LELU_SIEM_FORMAT=ocsf
LELU_SIEM_TOKEN=<token>   # sent as "Authorization: Bearer ..."
```

The body is NDJSON, one OCSF object per line,
`Content-Type: application/x-ndjson`.

## Archive to S3 or other object storage

The engine has no built-in S3 writer. Use one of these two routes, depending
on what the archive is for.

### A copy for search and retention: the OpenTelemetry Collector

Point `LELU_OTLP_LOGS_ENDPOINT` at an OpenTelemetry Collector and let the
Collector write to S3 with the `awss3` exporter. It ships in the
`otelcol-contrib` distribution, not the core one.

```yaml
# otelcol-contrib config
receivers:
  otlp:
    protocols:
      http:
        endpoint: 0.0.0.0:4318

exporters:
  awss3:
    s3uploader:
      region: us-east-1
      s3_bucket: my-audit-bucket
      s3_prefix: lelu/audit
    marshaler: otlp_json

service:
  pipelines:
    logs:
      receivers: [otlp]
      exporters: [awss3]
```

For MinIO, R2 or another S3-compatible store, set `endpoint` and
`s3_force_path_style: true` under `s3uploader`. The Collector takes AWS
credentials the usual ways (environment, instance role, profile). Check the
exporter's documentation for your Collector version, since option names have
changed between releases.

These records are reshaped for search: each audit field becomes an
attribute. They carry `lelu.signature` and `lelu.prev_hash`, but they are not
the signed lines themselves, so `lelu-cli audit verify` cannot check them.

### An archive you can verify: ship the raw lines

The engine writes each signed audit event as one JSON line on stdout. To keep
an archive that `lelu-cli audit verify` and `lelu-cli audit evidence` can
check, copy those lines to S3 unchanged. For example, with the engine's
stdout written to a file and [Vector](https://vector.dev) tailing it:

```bash
lelu-engine > /var/log/lelu/audit.jsonl
```

```toml
# vector.toml
[sources.lelu_audit]
type = "file"
include = ["/var/log/lelu/audit.jsonl"]

[sinks.audit_archive]
type = "aws_s3"
inputs = ["lelu_audit"]
bucket = "my-audit-bucket"
key_prefix = "lelu/audit/date=%Y-%m-%d/"
region = "us-east-1"
compression = "gzip"
encoding.codec = "text"   # write each line exactly as the engine wrote it
```

Any shipper works as long as it writes the lines byte for byte, with no
reformatting or added fields. To verify later, download the objects in order,
decompress them, and run `lelu-cli audit verify` on the result
([AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md)). Turn on S3 Object Lock or
versioning on the bucket if the archive has to resist deletion.
