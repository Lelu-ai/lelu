---
title: MCP proxy: say in plain words why a call was held for review
labels: enhancement,level-2-intermediate
---
When a server marks a tool `destructiveHint: true`, the proxy holds the call. The reason it logs is hard to read:

```text
write_file: held for human review 4c190ef3-… (risk score 0.000 (criticality=0.90 from annotation, confidence=1.00, reliability=1.00, anomaly_factor=1.00) — floored to review: criticality at or above the high-criticality threshold is never resolved below RISK_HIGH_CRITICALITY_FLOOR, regardless of confidence)
```

A reviewer needs to know one thing: the server says this tool is destructive, so a person has to approve it.

**What to do**
- Find where the reason is built (`engine/internal/server/risk.go` and `authorize.go`).
- When the criticality comes from the annotation, start the reason with a plain sentence, for example: "The MCP server marks this tool as destructive, so it needs approval." Keep the scores after it for debugging.
- Check that nothing parses the old text: search the SDKs, the dashboard and `conformance` tests.

**Done when** a test covers the new reason, the decision itself is unchanged, and `go test ./...` passes in `engine`.
