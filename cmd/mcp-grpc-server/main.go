package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"

	mcpv1 "github.com/0xArchiviste/gRPC-MCP/internal/gen/mcp/v1"
	grpcauth "github.com/0xArchiviste/gRPC-MCP/pkg/auth"
	grpcserver "github.com/0xArchiviste/gRPC-MCP/pkg/server"
	"google.golang.org/grpc"
)

func main() {
	var (
		addr     = flag.String("addr", "127.0.0.1:50051", "listen address")
		authMode = flag.String("auth", "none", "auth mode: none|bearer|mtls|apikey")
		apiKey   = flag.String("api-key", "dev-key", "api key value when auth=apikey")
	)
	flag.Parse()

	lis, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("listen failed: %v", err)
	}

	backend := grpcserver.NewMemoryBackend()
	authMeta := &mcpv1.ProtectedResourceMetadata{
		Resource:             "mcp-grpc://" + *addr,
		AuthorizationServers: []string{"https://issuer.example.com"},
		ScopesSupported:      []string{"mcp:tools.call", "mcp:tools.list", "mcp:resources.read", "mcp:prompts.read"},
		JwksUri:              "https://issuer.example.com/.well-known/jwks.json",
		BearerMethodsSupported: []string{
			"header",
		},
	}
	svc := grpcserver.NewService(backend, authMeta)

	policies := map[string]grpcauth.AuthPolicy{
		mcpv1.MCP_ListTools_FullMethodName:         {Method: mcpv1.MCP_ListTools_FullMethodName, RequiredScopes: []string{"mcp:tools.list"}},
		mcpv1.MCP_CallTool_FullMethodName:          {Method: mcpv1.MCP_CallTool_FullMethodName, RequiredScopes: []string{"mcp:tools.call"}},
		mcpv1.MCP_ListResources_FullMethodName:     {Method: mcpv1.MCP_ListResources_FullMethodName, RequiredScopes: []string{"mcp:resources.read"}},
		mcpv1.MCP_ReadResource_FullMethodName:      {Method: mcpv1.MCP_ReadResource_FullMethodName, RequiredScopes: []string{"mcp:resources.read"}},
		mcpv1.MCP_SubscribeResource_FullMethodName: {Method: mcpv1.MCP_SubscribeResource_FullMethodName, RequiredScopes: []string{"mcp:resources.subscribe"}},
	}
	cfg := grpcauth.Config{
		Policies:        policies,
		AllowInsecure:   *authMode == "none" || *authMode == "mtls",
		WWWAuthenticate: "Bearer resource_metadata=\"mcp.v1.AuthDiscovery/GetMetadata\"",
	}
	if *authMode == "apikey" {
		cfg.APIKeys = map[string]string{*apiKey: "apikey-user"}
	}
	if *authMode == "bearer" {
		// Example verifier for local development. In production configure JWKSVerifier.
		cfg.Verifier = &staticVerifier{principal: &grpcauth.Principal{
			Subject: "bearer-user", Method: "bearer", Scopes: map[string]struct{}{
				"mcp:tools.list":          {},
				"mcp:tools.call":          {},
				"mcp:resources.read":      {},
				"mcp:resources.subscribe": {},
				"mcp:*":                   {},
			},
		}}
	}

	serverOpts := []grpc.ServerOption{
		grpc.UnaryInterceptor(grpcauth.UnaryInterceptor(cfg)),
		grpc.StreamInterceptor(grpcauth.StreamInterceptor(cfg)),
	}
	// For local examples, mtls mode validates auth policy wiring without certificate setup.

	s := grpc.NewServer(serverOpts...)
	svc.Register(s)

	log.Printf("mcp gRPC server listening on %s (auth=%s)", *addr, *authMode)
	if err := s.Serve(lis); err != nil {
		log.Fatalf("serve failed: %v", err)
	}
}

type staticVerifier struct {
	principal *grpcauth.Principal
}

func (v *staticVerifier) VerifyBearer(_ context.Context, token string) (*grpcauth.Principal, error) {
	if token == "" {
		return nil, errors.New("empty bearer token")
	}
	return v.principal, nil
}
