// Package agentgateway holds the Lelu ExtMCP processor for agentgateway.
// Generating the protocol code needs protoc, protoc-gen-go and
// protoc-gen-go-grpc on PATH.
package agentgateway

//go:generate protoc -I proto --go_out=internal/extmcppb --go_opt=paths=source_relative --go_opt=Mext_mcp.proto=github.com/lelu-ai/lelu/integrations/agentgateway/internal/extmcppb --go-grpc_out=internal/extmcppb --go-grpc_opt=paths=source_relative --go-grpc_opt=Mext_mcp.proto=github.com/lelu-ai/lelu/integrations/agentgateway/internal/extmcppb ext_mcp.proto
