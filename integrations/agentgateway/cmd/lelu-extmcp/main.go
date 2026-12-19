// lelu-extmcp is an agentgateway ExtMCP processor backed by the Lelu engine.
// agentgateway sends it MCP tool calls, tool results and tool lists; it asks
// the engine about each and tells the gateway to pass, change or reject them.
//
// Usage:
//
//	lelu-extmcp [--listen :9001] [--engine-url http://localhost:8080]
//
// Every flag can also be set with the environment variable in its help text.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/lelu-ai/lelu/integrations/agentgateway/internal/engine"
	pb "github.com/lelu-ai/lelu/integrations/agentgateway/internal/extmcppb"
	"github.com/lelu-ai/lelu/integrations/agentgateway/internal/processor"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		b, err := strconv.ParseBool(v)
		if err == nil {
			return b
		}
		log.Fatalf("%s=%q is not a boolean", key, v)
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err == nil {
			return d
		}
		log.Fatalf("%s=%q is not a duration (for example 5s)", key, v)
	}
	return def
}

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	log.SetPrefix("lelu-extmcp: ")

	listen := flag.String("listen", env("LELU_EXTMCP_LISTEN", ":9001"), "gRPC address to serve ExtMCP on (LELU_EXTMCP_LISTEN)")
	engineURL := flag.String("engine-url", env("LELU_ENGINE_URL", "http://localhost:8080"), "Lelu engine URL (LELU_ENGINE_URL)")
	timeout := flag.Duration("engine-timeout", envDuration("LELU_ENGINE_TIMEOUT", 3*time.Second), "timeout for each engine request (LELU_ENGINE_TIMEOUT)")
	actor := flag.String("default-actor", env("LELU_EXTMCP_DEFAULT_ACTOR", "agentgateway"), "actor when the gateway sends none (LELU_EXTMCP_DEFAULT_ACTOR)")
	actorHeader := flag.String("actor-header", env("LELU_EXTMCP_ACTOR_HEADER", ""), "request header naming the actor; self-asserted, so prefer the actor metadata (LELU_EXTMCP_ACTOR_HEADER)")
	confidence := flag.String("confidence", env("LELU_EXTMCP_CONFIDENCE", "1"), "confidence sent with every call, 0 to 1, or none. The gateway has no model signal, so with 1 policy and the risk model decide; with none the engine's CONFIDENCE_MISSING_MODE does (LELU_EXTMCP_CONFIDENCE)")
	hold := flag.Duration("review-hold", envDuration("LELU_EXTMCP_REVIEW_HOLD", 5*time.Second), "how long to hold a call waiting for human review before rejecting it as pending; keep it under the gateway's processor timeout (LELU_EXTMCP_REVIEW_HOLD)")
	scan := flag.Bool("scan-outputs", envBool("LELU_SCAN_OUTPUT", true), "scan tools/call results for prompt injection (LELU_SCAN_OUTPUT)")
	wrapAll := flag.Bool("wrap-all-outputs", envBool("LELU_EXTMCP_WRAP_ALL", false), "wrap every tool result in <untrusted_tool_output>, not only flagged ones (LELU_EXTMCP_WRAP_ALL)")
	screen := flag.Bool("screen-tools", envBool("LELU_EXTMCP_SCREEN_TOOLS", true), "pin-check tools/list results and hide poisoned or drifted tools (LELU_EXTMCP_SCREEN_TOOLS)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	cfg := processor.Config{
		DefaultActor:   *actor,
		ActorHeader:    strings.ToLower(strings.TrimSpace(*actorHeader)),
		ReviewHold:     *hold,
		ScanOutputs:    *scan,
		WrapAllOutputs: *wrapAll,
		ScreenTools:    *screen,
		Logf:           log.Printf,
	}
	if s := strings.TrimSpace(*confidence); s != "none" {
		c, err := strconv.ParseFloat(s, 64)
		if err != nil || c < 0 || c > 1 {
			log.Fatalf("--confidence %q must be a number from 0 to 1, or none", s)
		}
		cfg.Confidence = &c
	}

	apiKey := os.Getenv("LELU_API_KEY")
	eng := engine.New(*engineURL, apiKey, *timeout)
	proc := processor.New(eng, cfg)

	lis, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("listen on %s: %v", *listen, err)
	}
	srv := grpc.NewServer()
	pb.RegisterExtMcpServer(srv, proc)
	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	hs.SetServingStatus(pb.ExtMcp_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(srv, hs)

	if apiKey == "" {
		log.Printf("LELU_API_KEY is not set; engine requests are sent without a key")
	}
	log.Printf("%s serving ExtMCP on %s; engine %s; review hold %s; output scan %t; tool screening %t",
		version, lis.Addr(), *engineURL, *hold, *scan, *screen)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		log.Printf("shutting down")
		hs.Shutdown()
		srv.GracefulStop()
	}()
	if err := srv.Serve(lis); err != nil {
		log.Fatalf("serve: %v", err)
	}
}
