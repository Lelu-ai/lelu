package processor

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/lelu-ai/lelu/integrations/agentgateway/internal/engine"
	pb "github.com/lelu-ai/lelu/integrations/agentgateway/internal/extmcppb"
)

// TestOverGRPC drives the processor through a real gRPC server and client,
// as agentgateway does, to check the service is registered under the name
// and methods the gateway calls.
func TestOverGRPC(t *testing.T) {
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	f := &fakeEngine{decision: &engine.Decision{Reason: "no", TraceID: "t"}}
	pb.RegisterExtMcpServer(srv, New(f, Config{ScanOutputs: true}))
	go srv.Serve(lis)
	defer srv.Stop()

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := pb.NewExtMcpClient(conn)

	if pb.ExtMcp_ServiceDesc.ServiceName != "agentgateway.dev.ext_mcp.ExtMcp" {
		t.Fatalf("service name = %s", pb.ExtMcp_ServiceDesc.ServiceName)
	}
	res, err := client.CheckRequest(context.Background(), callReq(t, "drop_table", nil, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	wantDenied(t, res, pb.AuthorizationError_PERMISSION_DENIED, "no")

	out, err := client.CheckResponse(context.Background(), &pb.McpResponse{Method: "tools/call", McpResponse: []byte(`{"content":[]}`)})
	if err != nil || out.GetPass() == nil {
		t.Fatalf("response = %v, %v", out, err)
	}
}
