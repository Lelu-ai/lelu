package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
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
	"value_labels":      true,
	"canary_triggered":  true,
}

var allowedValueLabels = map[string]bool{
	"untrusted": true,
	"secret":    true,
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
	if len(req.ValueLabels) > 32 {
		return agentAuthorizeRequest{}, `"value_labels" may contain at most 32 entries`
	}
	for _, lbl := range req.ValueLabels {
		if len(lbl) > 64 {
			return agentAuthorizeRequest{}, `each entry in "value_labels" must be at most 64 bytes`
		}
		if !allowedValueLabels[lbl] {
			return agentAuthorizeRequest{}, fmt.Sprintf(`invalid "value_labels" entry %q: must be one of "untrusted", "secret"`, lbl)
		}
	}

	return req, ""
}
