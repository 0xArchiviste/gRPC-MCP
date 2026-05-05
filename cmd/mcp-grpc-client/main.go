package main

import (
	"context"
	"flag"
	"log"
	"time"

	mcpv1 "github.com/0xArchiviste/gRPC-MCP/internal/gen/mcp/v1"
	grpcclient "github.com/0xArchiviste/gRPC-MCP/pkg/client"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/structpb"
)

func main() {
	var (
		addr      = flag.String("addr", "127.0.0.1:50051", "server address")
		authMode  = flag.String("auth", "none", "auth mode: none|bearer|mtls|apikey")
		apiKey    = flag.String("api-key", "dev-key", "api key when auth=apikey")
		bearer    = flag.String("bearer-token", "dev-token", "bearer token when auth=bearer")
		toolValue = flag.String("echo", "hello from go client", "value for echo tool")
	)
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	opts := []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}
	switch *authMode {
	case "bearer":
		src := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: *bearer})
		opts = append(opts, grpcclient.WithBearerToken(src))
	case "apikey":
		opts = append(opts, grpcclient.WithAPIKey(*apiKey))
	case "mtls":
		// Demo mode: exercise mTLS auth path selection without cert bootstrap.
		opts = []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}
	}

	c, err := grpcclient.Dial(ctx, *addr, opts...)
	if err != nil {
		log.Fatalf("dial failed: %v", err)
	}
	defer c.Close()

	initResp, err := c.Initialize(ctx, defaultInitRequest())
	if err != nil {
		log.Fatalf("initialize failed: %v", err)
	}
	log.Printf("initialized: protocol=%s session=%s", initResp.ProtocolVersion, initResp.SessionId)

	tools, err := c.ListTools(ctx)
	if err != nil {
		log.Fatalf("list tools failed: %v", err)
	}
	log.Printf("tools available: %d", len(tools.Tools))

	result, err := c.CallTool(ctx, "echo", map[string]any{"echo": *toolValue}, func(p *mcpv1.CallToolProgress) {
		log.Printf("progress: %d%% %s", p.GetPercentage(), p.GetMessage())
	})
	if err != nil {
		log.Fatalf("call tool failed: %v", err)
	}
	log.Printf("tool result: %+v", result)

	if _, err := c.Shutdown(ctx); err != nil {
		log.Printf("shutdown returned error: %v", err)
	}
}

func defaultInitRequest() *mcpv1.InitializeRequest {
	clientCaps, _ := structpb.NewStruct(map[string]any{
		"sampling": map[string]any{},
		"roots":    map[string]any{"listChanged": true},
	})
	return &mcpv1.InitializeRequest{
		ProtocolVersion: "2025-06-18",
		Capabilities:    &mcpv1.CapabilitySet{Values: clientCaps},
		ClientInfo:      &mcpv1.ClientInfo{Name: "go-example-client", Title: "Go Example Client", Version: "0.1.0"},
	}
}
