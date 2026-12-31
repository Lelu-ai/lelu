// Package siem exports the engine's audit events to a SIEM or log collector.
//
// Exporters are taps on the audit Writer (audit.Writer.AddTap): they receive
// each event only after it has been written to the primary sink, with its
// receipt fields set. They are asynchronous and bounded. A slow or failing
// SIEM drops and counts events; it never blocks or fails an authorization,
// and it never changes the primary audit log or its receipt chain.
package siem

import (
	"sort"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

// OCSFVersion is the OCSF schema version events are mapped to.
//
// Mapping (OCSF 1.1.0):
//   - class API Activity (class_uid 6003, category Application Activity, 6),
//     activity "Other" (99) named "Authorize", so type_uid 600399. An
//     authorization decision is an API call to the engine; the API Activity
//     class requires actor, api and src_endpoint, all of which are filled.
//   - the security_control profile carries the decision:
//     action_id 1 Allowed / 2 Denied / 99 Other, and
//     disposition_id 1 Allowed, 2 Blocked, 14 Delayed (held for human
//     review), 7 Custom Action (redirected to a safe alternative).
//
// Lelu-specific fields that have no OCSF attribute (trace_id, seq,
// policy_digest, the receipt signature and chain hash, confidence, hashes)
// are kept under unmapped.lelu, so nothing in the signed record is lost and
// a SIEM rule can still verify or correlate on them.
const OCSFVersion = "1.1.0"

const (
	ocsfClassAPIActivity = 6003
	ocsfCategoryApp      = 6
	ocsfActivityOther    = 99
)

// Product identifies the exporting product in OCSF metadata.
type Product struct {
	Name    string
	Vendor  string
	Version string
}

type ocsfDecision struct {
	actionID      int
	action        string
	dispositionID int
	disposition   string
	severityID    int
	severity      string
}

// decisionFields maps an audit decision string to OCSF security_control and
// severity values. Unknown decisions map to Other so they are never reported
// as allowed.
func decisionFields(decision string) ocsfDecision {
	switch decision {
	case "allowed":
		return ocsfDecision{1, "Allowed", 1, "Allowed", 1, "Informational"}
	case "denied":
		return ocsfDecision{2, "Denied", 2, "Blocked", 3, "Medium"}
	case "human_review":
		return ocsfDecision{99, "Other", 14, "Delayed", 2, "Low"}
	case "compute":
		return ocsfDecision{2, "Denied", 7, "Custom Action", 1, "Informational"}
	case "shadow_detected":
		return ocsfDecision{99, "Other", 15, "Detected", 4, "High"}
	case "observed":
		return ocsfDecision{99, "Other", 17, "Logged", 1, "Informational"}
	default:
		return ocsfDecision{99, "Other", 99, "Other", 1, "Informational"}
	}
}

// ToOCSF maps one audit event to an OCSF 1.1.0 API Activity object.
func ToOCSF(e audit.Event, p Product) map[string]any {
	d := decisionFields(e.Decision)
	if !e.IsEnforced() {
		// Imported compliance records are observation-only and must never
		// appear in a SIEM as an enforced Allow or Block decision.
		d = ocsfDecision{99, "Other", 17, "Logged", 1, "Informational"}
	}
	if e.ShadowMode && e.Decision != "allowed" {
		// Shadow mode let the call through, so it must not appear as
		// blocked or held. unmapped.lelu has the decision and the marker.
		d = ocsfDecision{99, "Other", 17, "Logged", 1, "Informational"}
	}
	user := map[string]any{"name": e.Actor, "uid": e.Actor}
	if e.TenantID != "" {
		user["org"] = map[string]any{"uid": e.TenantID}
	}
	out := map[string]any{
		"class_uid":      ocsfClassAPIActivity,
		"class_name":     "API Activity",
		"category_uid":   ocsfCategoryApp,
		"category_name":  "Application Activity",
		"activity_id":    ocsfActivityOther,
		"activity_name":  "Authorize",
		"type_uid":       ocsfClassAPIActivity*100 + ocsfActivityOther,
		"type_name":      "API Activity: Authorize",
		"time":           e.Timestamp.UnixMilli(),
		"severity_id":    d.severityID,
		"severity":       d.severity,
		"status_id":      1,
		"status":         "Success",
		"message":        e.Reason,
		"action_id":      d.actionID,
		"action":         d.action,
		"disposition_id": d.dispositionID,
		"disposition":    d.disposition,
		"metadata": map[string]any{
			"version":  OCSFVersion,
			"uid":      e.TraceID,
			"log_name": "lelu-audit",
			"profiles": []string{"security_control"},
			"product": map[string]any{
				"name":        p.Name,
				"vendor_name": p.Vendor,
				"version":     p.Version,
			},
		},
		"actor": map[string]any{"user": user},
		"api": map[string]any{
			"operation": e.Action,
			"service":   map[string]any{"name": "lelu-engine"},
		},
		// The engine does not record the caller's network address, so the
		// required src_endpoint names the caller instead.
		"src_endpoint": map[string]any{"name": e.Actor},
		"unmapped":     map[string]any{"lelu": leluFields(e)},
	}
	if res := resources(e.Resource); len(res) > 0 {
		out["resources"] = res
	}
	return out
}

func resources(r map[string]string) []map[string]any {
	if len(r) == 0 {
		return nil
	}
	keys := make([]string, 0, len(r))
	for k := range r {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{"type": k, "uid": r[k]})
	}
	return out
}

// leluFields keeps every audit field with no OCSF home, including the
// receipt, so the exported record can still be correlated with and verified
// against the signed primary log.
func leluFields(e audit.Event) map[string]any {
	m := map[string]any{
		"seq":      e.Seq,
		"trace_id": e.TraceID,
		"decision": e.Decision,
	}
	put := func(k, v string) {
		if strings.TrimSpace(v) != "" {
			m[k] = v
		}
	}
	put("tenant_id", e.TenantID)
	put("guidance", e.Guidance)
	put("downgraded_scope", e.DowngradedScope)
	put("input_hash", e.InputHash)
	put("output_hash", e.OutputHash)
	put("policy_digest", e.PolicyDigest)
	put("external_evidence_ref", e.ExternalEvidenceRef)
	put("external_evidence_receipt_digest", e.ExternalEvidenceReceiptDigest)
	// The export is fed from the already-rewritten event (see
	// audit.PayloadPolicy), so it never holds more payload than the log.
	// These say what was left out.
	put("payload_mode", e.PayloadMode)
	put("payload_hash", e.PayloadHash)
	if len(e.PayloadKeys) > 0 {
		m["payload_keys"] = e.PayloadKeys
	}
	put("origin", e.Origin)
	put("source", e.Source)
	if e.Enforced != nil {
		m["enforced"] = *e.Enforced
	}
	if e.ShadowMode {
		m["shadow_mode"] = true
	}
	put("review_id", e.ReviewID)
	put("prev_hash", e.PrevHash)
	put("signature", e.Signature)
	put("kid", e.KeyID)
	if e.ConfidenceScore != 0 {
		m["confidence_score"] = e.ConfidenceScore
	}
	if e.ProviderSignalPresent {
		m["provider_signal_present"] = true
	}
	put("confidence_source", e.ConfidenceSource)
	if e.DecisionPath != nil {
		m["decision_path"] = e.DecisionPath
	}
	if e.ActorVerified {
		m["actor_verified"] = true
	}
	m["latency_ms"] = e.LatencyMS
	return m
}
