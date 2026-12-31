package server

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lelu-ai/lelu/engine/internal/mcptools"
	"github.com/lelu-ai/lelu/engine/internal/queue"
)

// The stored args can be redacted or cut, so they are compared by fingerprint.
func TestRedeemMismatch_ArgsAreComparedByFingerprint(t *testing.T) {
	req := agentAuthorizeRequest{Actor: "bot", Action: "send", Args: map[string]interface{}{"to": "a@example.com"}}
	item := &queue.ReviewRequest{
		Actor: "bot", Action: "send", Args: map[string]interface{}{"to": "[redacted]"}, ArgsRedacted: true,
		PayloadFingerprint: effectFingerprint(req),
	}
	other := req
	other.Actor = "bot2"
	assert.Equal(t, []string{"actor"}, redeemMismatch(item, other))
	other = req
	other.Args = map[string]interface{}{"to": "b@example.com"}
	assert.Equal(t, []string{"args"}, redeemMismatch(item, other))
	other = req
	other.MCPTool = &mcptools.ToolDefinition{Server: "mail", Name: "send"}
	assert.Equal(t, []string{"mcp_tool"}, redeemMismatch(item, other))
}
