package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

var knownAgentAuthorizeFields = map[string]bool{
	"tenant_id":         true,
	"actor":             true,
	"action":            true,
	"resource":          true,
	"confidence":        true,
	"confidence_signal": true,
	"acting_for":        true,
	"scope":             true,
	"session_id":        true,
	"args":              true,
	"mcp_tool":          true,
	"original_request":  true,
	"value_labels":      true,
	"canary_triggered":  true,
}

// knownValueLabels are the labels the MCP proxy sends (#219). Anything else
// is refused, so a typo can't leave a policy rule silently unmatched.
var knownValueLabels = map[string]bool{"secret": true, "untrusted": true}

const maxValueLabels = 32

// valueLabelsError says what is wrong with a request's value_labels, or "".
func valueLabelsError(labels []string) string {
	if len(labels) > maxValueLabels {
		return fmt.Sprintf(`"value_labels" may contain at most %d entries`, maxValueLabels)
	}
	for _, l := range labels {
		if !knownValueLabels[l] {
			return fmt.Sprintf(`invalid "value_labels" entry %.64q: must be "secret" or "untrusted"`, l)
		}
	}
	return ""
}

// reservedActionError explains why a request naming an engine-only action was
// refused. The audit log uses these names for review verdicts, grants and
// policy updates, so a caller's call must not be recorded under one.
func reservedActionError(action string) string {
	return fmt.Sprintf(`action %q is reserved: names starting with "review:", "grant:" or "policy:" are for the engine's own audit records`, action)
}

// decodeAndValidateAgentAuthorizeRequest decodes an agentAuthorizeRequest and
// rejects common field misnamings (e.g. agent_id instead of actor,
// context.confidence instead of top-level confidence, tool instead of action)
// as well as empty actor when no verified X-Lelu-Agent-Token is present.
func decodeAndValidateAgentAuthorizeRequest(r *http.Request, hasIdentityReg bool) (agentAuthorizeRequest, string) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return agentAuthorizeRequest{}, fmt.Sprintf("read body: %v", err)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return agentAuthorizeRequest{}, err.Error()
	}

	// Check common misnamed fields with actionable error messages.
	if _, ok := raw["agent_id"]; ok {
		return agentAuthorizeRequest{}, `unknown field "agent_id": use "actor"`
	}
	if _, ok := raw["agent"]; ok {
		return agentAuthorizeRequest{}, `unknown field "agent": use "actor"`
	}
	if _, ok := raw["tool"]; ok {
		return agentAuthorizeRequest{}, `unknown field "tool": use "action" (or "mcp_tool" for MCP tool metadata)`
	}
	if ctxRaw, ok := raw["context"]; ok {
		var ctxMap map[string]json.RawMessage
		if json.Unmarshal(ctxRaw, &ctxMap) == nil {
			if _, hasConf := ctxMap["confidence"]; hasConf {
				return agentAuthorizeRequest{}, `unknown field "context.confidence": pass "confidence" (or "confidence_signal") as a top-level field`
			}
		}
	}

	if strings.EqualFold(strings.TrimSpace(os.Getenv("LELU_STRICT_REQUEST_FIELDS")), "true") {
		var unknown []string
		for k := range raw {
			if !knownAgentAuthorizeFields[k] {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return agentAuthorizeRequest{}, fmt.Sprintf("unknown field %q", unknown[0])
		}
	}

	var req agentAuthorizeRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return agentAuthorizeRequest{}, err.Error()
	}

	hasVerifiedToken := hasIdentityReg && strings.TrimSpace(r.Header.Get("X-Lelu-Agent-Token")) != ""
	if strings.TrimSpace(req.Actor) == "" && !hasVerifiedToken {
		return agentAuthorizeRequest{}, `"actor" is required (unless a verified X-Lelu-Agent-Token header is provided)`
	}
	if audit.IsReservedAction(req.Action) {
		return agentAuthorizeRequest{}, reservedActionError(req.Action)
	}
	if msg := valueLabelsError(req.ValueLabels); msg != "" {
		return agentAuthorizeRequest{}, msg
	}

	return req, ""
}
