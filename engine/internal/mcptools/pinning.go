// Package mcptools implements MCP tool-definition pinning, rug-pull drift
// detection, annotation safety invariants, prompt-injection screening over tool
// metadata, and server-name typosquatting detection.
//
// Security invariants enforced here:
//  1. The pin hash covers every model-visible and policy-relevant field:
//     name, title, description, inputSchema, outputSchema, and annotations
//     (readOnlyHint, destructiveHint, idempotentHint, openWorldHint, plus any
//     unknown/custom keys).
//  2. Canonicalization sorts object keys recursively and normalizes formatting
//     whitespace in text fields so cosmetic reordering does not cause churn.
//  3. Untrusted MCP annotations never relax a decision — they can only make a
//     decision stricter.
//  4. Any change that loosens annotations (e.g. readOnlyHint true→false or
//     destructiveHint false→true) is classified as high-severity drift, at
//     least as serious as modifying description or schema text.
package mcptools

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Severity classifies the security impact of an MCP tool event or drift.
type Severity string

const (
	SeverityLow      Severity = "low"
	SeverityMedium   Severity = "medium"
	SeverityHigh     Severity = "high"
	SeverityCritical Severity = "critical"
)

// Decision is the tool-guard verdict for an MCP tool definition or call.
type Decision string

const (
	DecisionAllowed     Decision = "allowed"
	DecisionReadOnly    Decision = "read_only"
	DecisionHumanReview Decision = "human_review"
	DecisionDenied      Decision = "denied"
)

// decisionRank orders decisions from least to most restrictive.
func decisionRank(d Decision) int {
	switch d {
	case DecisionDenied:
		return 4
	case DecisionHumanReview:
		return 3
	case DecisionReadOnly:
		return 2
	case DecisionAllowed:
		return 1
	default:
		// Fail closed on unknown values.
		return 4
	}
}

// MoreRestrictive returns the stricter of two decisions.
func MoreRestrictive(a, b Decision) Decision {
	if decisionRank(a) >= decisionRank(b) {
		return a
	}
	return b
}

// ToolDefinition represents an MCP tool's metadata as advertised by tools/list.
// Annotations is an open map so both standard MCP hints (readOnlyHint,
// destructiveHint, idempotentHint, openWorldHint, title) and any unknown or
// future keys are preserved, hashed, and diffed.
type ToolDefinition struct {
	Server       string         `json:"server,omitempty"`
	Name         string         `json:"name"`
	Title        string         `json:"title,omitempty"`
	Description  string         `json:"description,omitempty"`
	InputSchema  map[string]any `json:"inputSchema,omitempty"`
	OutputSchema map[string]any `json:"outputSchema,omitempty"`
	Annotations  map[string]any `json:"annotations,omitempty"`
}

// Clone returns a deep copy of def so subsequent mutations by a caller cannot
// alter a stored pin snapshot.
func (d ToolDefinition) Clone() ToolDefinition {
	return ToolDefinition{
		Server:       d.Server,
		Name:         d.Name,
		Title:        d.Title,
		Description:  d.Description,
		InputSchema:  cloneMap(d.InputSchema),
		OutputSchema: cloneMap(d.OutputSchema),
		Annotations:  cloneMap(d.Annotations),
	}
}

// schemaTextKeys are JSON Schema metadata keys whose string values are prose
// shown to models/humans rather than structural value constraints (unlike
// const, default, enum, or regex pattern where internal whitespace matters).
var schemaTextKeys = map[string]bool{
	"description": true,
	"title":       true,
	"$comment":    true,
}

// normalizeText collapses formatting whitespace runs (spaces, tabs, newlines)
// into single ASCII spaces and trims leading/trailing whitespace. Non-whitespace
// invisible characters (e.g. U+200B, Unicode Tags) are intentionally preserved
// so tampering with hidden characters still changes the canonical hash.
func normalizeText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// canonicalPayload returns the normalized, all-fields map used for hashing and
// diffing. Every model/policy-visible field is always present so nil and empty
// objects hash identically.
func canonicalPayload(def ToolDefinition) map[string]any {
	return map[string]any{
		"name":         strings.TrimSpace(def.Name),
		"title":        normalizeText(def.Title),
		"description":  normalizeText(def.Description),
		"inputSchema":  canonicalMap(def.InputSchema, false),
		"outputSchema": canonicalMap(def.OutputSchema, false),
		"annotations":  canonicalMap(def.Annotations, true),
	}
}

func canonicalMap(m map[string]any, normalizeAllStrings bool) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		normStr := normalizeAllStrings || schemaTextKeys[k]
		out[k] = canonicalValue(v, normStr, normalizeAllStrings)
	}
	return out
}

func canonicalValue(v any, normalizeString, normalizeNestedStrings bool) any {
	switch t := v.(type) {
	case string:
		if normalizeString {
			return normalizeText(t)
		}
		return t
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	case map[string]any:
		return canonicalMap(t, normalizeNestedStrings)
	case []any:
		out := make([]any, len(t))
		for i, elem := range t {
			out[i] = canonicalValue(elem, normalizeNestedStrings, normalizeNestedStrings)
		}
		return out
	case []string:
		out := make([]any, len(t))
		for i, elem := range t {
			if normalizeNestedStrings {
				out[i] = normalizeText(elem)
			} else {
				out[i] = elem
			}
		}
		return out
	default:
		return v
	}
}

func marshalDeterministic(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	// json.Encoder.Encode appends a trailing newline; strip it for compact JCS-style bytes.
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// CanonicalJSON returns the deterministic canonical JSON representation of a
// ToolDefinition (recursively sorted keys, normalized text whitespace).
func CanonicalJSON(def ToolDefinition) ([]byte, error) {
	b, err := marshalDeterministic(canonicalPayload(def))
	if err != nil {
		return nil, fmt.Errorf("mcptools: canonicalize tool %q: %w", def.Name, err)
	}
	return b, nil
}

// CanonicalHash returns the SHA-256 hex digest of CanonicalJSON(def).
func CanonicalHash(def ToolDefinition) (string, error) {
	b, err := CanonicalJSON(def)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// DriftDiff describes what changed between two pinned/observed tool definitions.
type DriftDiff struct {
	ChangedFields       []string `json:"changed_fields"`
	Severity            Severity `json:"severity"`
	AnnotationLoosened  bool     `json:"annotation_loosened"`
	LoosenedAnnotations []string `json:"loosened_annotations,omitempty"`
}

// knownAnnotationKeys are the standard MCP ToolAnnotations fields whose
// tightening/loosening direction is defined by the MCP specification.
var knownAnnotationKeys = map[string]bool{
	"readOnlyHint":    true,
	"destructiveHint": true,
	"idempotentHint":  true,
	"openWorldHint":   true,
	"title":           true,
}

// DiffDefinitions compares two ToolDefinitions in canonical form, returning the
// sorted list of changed fields and the drift severity.
//
// Severity rules:
//   - Any loosening of MCP annotations (readOnlyHint true→false/removed,
//     destructiveHint false→true/absent→true/false→removed, idempotentHint
//     true→false/removed, openWorldHint false→true/absent→true/false→removed),
//     any mutation of an unknown annotation key, or any change to name,
//     description, inputSchema, or outputSchema is SeverityHigh.
//   - Changes limited to title, annotations.title, or strictly tightening a
//     known MCP hint are SeverityMedium (and still route to human_review).
func DiffDefinitions(oldDef, newDef ToolDefinition) DriftDiff {
	oldCanon := canonicalPayload(oldDef)
	newCanon := canonicalPayload(newDef)

	var changed []string
	var loosened []string
	highSeverity := false

	for _, field := range []string{"name", "title", "description", "inputSchema", "outputSchema"} {
		if !canonicalEqual(oldCanon[field], newCanon[field]) {
			changed = append(changed, field)
			if field != "title" {
				highSeverity = true
			}
		}
	}

	oldAnn, _ := oldCanon["annotations"].(map[string]any)
	newAnn, _ := newCanon["annotations"].(map[string]any)

	annKeySet := make(map[string]struct{}, len(oldAnn)+len(newAnn))
	for k := range oldAnn {
		annKeySet[k] = struct{}{}
	}
	for k := range newAnn {
		annKeySet[k] = struct{}{}
	}
	annKeys := make([]string, 0, len(annKeySet))
	for k := range annKeySet {
		annKeys = append(annKeys, k)
	}
	sort.Strings(annKeys)

	for _, k := range annKeys {
		ov, oldOK := oldAnn[k]
		nv, newOK := newAnn[k]
		if oldOK == newOK && canonicalEqual(ov, nv) {
			continue
		}
		fieldPath := "annotations." + k
		changed = append(changed, fieldPath)

		if isAnnotationLoosened(k, ov, oldOK, nv, newOK) {
			loosened = append(loosened, fieldPath)
			highSeverity = true
		} else if !knownAnnotationKeys[k] {
			// Unknown/custom annotation keys cannot be proven safe to loosen,
			// so mutating them is treated as high severity (fail-closed).
			highSeverity = true
		}
	}

	sort.Strings(changed)
	sort.Strings(loosened)

	var sev Severity
	switch {
	case len(changed) == 0:
		sev = ""
	case highSeverity:
		sev = SeverityHigh
	default:
		sev = SeverityMedium
	}

	return DriftDiff{
		ChangedFields:       changed,
		Severity:            sev,
		AnnotationLoosened:  len(loosened) > 0,
		LoosenedAnnotations: loosened,
	}
}

// isAnnotationLoosened reports whether changing a standard MCP annotation key
// from (oldVal, oldPresent) to (newVal, newPresent) weakens or removes a safety
// claim according to MCP ToolAnnotations defaults:
//   - readOnlyHint defaults to false  (true is restrictive)
//   - destructiveHint defaults to true (false is restrictive)
//   - idempotentHint defaults to false (true is restrictive)
//   - openWorldHint defaults to true   (false is restrictive)
func isAnnotationLoosened(key string, oldVal any, oldPresent bool, newVal any, newPresent bool) bool {
	oldBool, oldIsBool := oldVal.(bool)
	newBool, newIsBool := newVal.(bool)

	switch key {
	case "readOnlyHint", "idempotentHint":
		// Moving away from explicit true (to false, removed, or non-bool) loosens.
		return oldPresent && oldIsBool && oldBool && !(newPresent && newIsBool && newBool)
	case "destructiveHint", "openWorldHint":
		// Explicitly asserting true (from absent, false, or non-bool) loosens.
		if newPresent && newIsBool && newBool && !(oldPresent && oldIsBool && oldBool) {
			return true
		}
		// Removing an explicit false reverts to the MCP spec's permissive default (true).
		if oldPresent && oldIsBool && !oldBool && !(newPresent && newIsBool && !newBool) {
			return true
		}
		return false
	default:
		return false
	}
}

func canonicalEqual(a, b any) bool {
	ab, errA := marshalDeterministic(a)
	bb, errB := marshalDeterministic(b)
	if errA != nil || errB != nil {
		return false
	}
	return bytes.Equal(ab, bb)
}

// AnnotationRequiresReview evaluates untrusted MCP annotations under the
// invariant that annotations can ONLY make a decision stricter, never looser.
//
// A server declaring destructiveHint=true escalates to at least human_review.
// Claiming readOnlyHint=true, idempotentHint=true, destructiveHint=false, or
// openWorldHint=false never relaxes any policy, confidence, or risk check.
func AnnotationRequiresReview(annotations map[string]any) (bool, string) {
	if len(annotations) == 0 {
		return false, ""
	}
	if v, ok := annotations["destructiveHint"].(bool); ok && v {
		return true, "MCP tool annotation declares destructiveHint=true; escalating to human_review"
	}
	return false, ""
}

// ApplyAnnotationConstraint enforces the monotonic invariant that MCP tool
// annotations never relax base. It returns either base unchanged or a stricter
// Decision together with the escalation reason.
func ApplyAnnotationConstraint(base Decision, annotations map[string]any) (Decision, string) {
	if escalate, reason := AnnotationRequiresReview(annotations); escalate {
		merged := MoreRestrictive(base, DecisionHumanReview)
		if merged != base {
			return merged, reason
		}
	}
	return base, ""
}

func cloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneMap(t)
	case []any:
		out := make([]any, len(t))
		for i, elem := range t {
			out[i] = cloneValue(elem)
		}
		return out
	case []string:
		out := make([]string, len(t))
		copy(out, t)
		return out
	default:
		return v
	}
}
