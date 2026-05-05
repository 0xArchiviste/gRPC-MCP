package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	mcpv1 "github.com/0xArchiviste/gRPC-MCP/internal/gen/mcp/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Backend interface {
	Initialize(context.Context, *mcpv1.InitializeRequest) (*mcpv1.InitializeResponse, error)
	ListTools(context.Context, *mcpv1.ListToolsRequest) (*mcpv1.ListToolsResponse, error)
	CallTool(context.Context, *mcpv1.CallToolRequest, func(*mcpv1.CallToolEvent) error) error
	ListResources(context.Context, *mcpv1.ListResourcesRequest) (*mcpv1.ListResourcesResponse, error)
	ReadResource(context.Context, *mcpv1.ReadResourceRequest) (*mcpv1.ReadResourceResponse, error)
	SubscribeResource(context.Context, *mcpv1.SubscribeResourceRequest, func(*mcpv1.ResourceEvent) error) error
	ListPrompts(context.Context, *mcpv1.ListPromptsRequest) (*mcpv1.ListPromptsResponse, error)
	GetPrompt(context.Context, *mcpv1.GetPromptRequest) (*mcpv1.GetPromptResponse, error)
	Complete(context.Context, *mcpv1.CompleteRequest) (*mcpv1.CompleteResponse, error)
}

type Service struct {
	mcpv1.UnimplementedMCPServer
	mcpv1.UnimplementedAuthDiscoveryServer

	Backend      Backend
	AuthMetadata *mcpv1.ProtectedResourceMetadata

	mu       sync.RWMutex
	sessions map[string]struct{}
}

func NewService(backend Backend, authMeta *mcpv1.ProtectedResourceMetadata) *Service {
	return &Service{
		Backend:      backend,
		AuthMetadata: authMeta,
		sessions:     map[string]struct{}{},
	}
}

func (s *Service) Register(grpcServer *grpc.Server) {
	mcpv1.RegisterMCPServer(grpcServer, s)
	mcpv1.RegisterAuthDiscoveryServer(grpcServer, s)
}

func (s *Service) Initialize(ctx context.Context, req *mcpv1.InitializeRequest) (*mcpv1.InitializeResponse, error) {
	resp, err := s.Backend.Initialize(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.SessionId == "" {
		resp.SessionId = fmt.Sprintf("s-%d", time.Now().UnixNano())
	}
	s.mu.Lock()
	s.sessions[resp.SessionId] = struct{}{}
	s.mu.Unlock()
	return resp, nil
}

func (s *Service) Connect(stream grpc.BidiStreamingServer[mcpv1.Envelope, mcpv1.Envelope]) error {
	for {
		env, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}

		if env.GetNotification() != nil && env.GetMethod() == "notifications/initialized" {
			continue
		}

		req := env.GetRequest()
		if req == nil {
			continue
		}

		switch env.GetMethod() {
		case "ping":
			ping, _ := structpb.NewStruct(map[string]any{"ok": true, "ts": time.Now().UTC().Format(time.RFC3339Nano)})
			if err := stream.Send(&mcpv1.Envelope{
				Method: "ping",
				Kind: &mcpv1.Envelope_Response{
					Response: &mcpv1.JsonRpcResponse{
						Id:      req.Id,
						Outcome: &mcpv1.JsonRpcResponse_Result{Result: ping},
					},
				},
			}); err != nil {
				return err
			}
		default:
			if err := stream.Send(&mcpv1.Envelope{
				Method: env.GetMethod(),
				Kind: &mcpv1.Envelope_Response{
					Response: &mcpv1.JsonRpcResponse{
						Id: req.Id,
						Outcome: &mcpv1.JsonRpcResponse_Error{
							Error: &mcpv1.JsonRpcError{
								Code:    -32601,
								Message: "method not found",
							},
						},
					},
				},
			}); err != nil {
				return err
			}
		}
	}
}

func (s *Service) ListTools(ctx context.Context, req *mcpv1.ListToolsRequest) (*mcpv1.ListToolsResponse, error) {
	return s.Backend.ListTools(ctx, req)
}

func (s *Service) CallTool(req *mcpv1.CallToolRequest, stream grpc.ServerStreamingServer[mcpv1.CallToolEvent]) error {
	return s.Backend.CallTool(stream.Context(), req, stream.Send)
}

func (s *Service) ListResources(ctx context.Context, req *mcpv1.ListResourcesRequest) (*mcpv1.ListResourcesResponse, error) {
	return s.Backend.ListResources(ctx, req)
}

func (s *Service) ReadResource(ctx context.Context, req *mcpv1.ReadResourceRequest) (*mcpv1.ReadResourceResponse, error) {
	return s.Backend.ReadResource(ctx, req)
}

func (s *Service) SubscribeResource(req *mcpv1.SubscribeResourceRequest, stream grpc.ServerStreamingServer[mcpv1.ResourceEvent]) error {
	return s.Backend.SubscribeResource(stream.Context(), req, stream.Send)
}

func (s *Service) ListPrompts(ctx context.Context, req *mcpv1.ListPromptsRequest) (*mcpv1.ListPromptsResponse, error) {
	return s.Backend.ListPrompts(ctx, req)
}

func (s *Service) GetPrompt(ctx context.Context, req *mcpv1.GetPromptRequest) (*mcpv1.GetPromptResponse, error) {
	return s.Backend.GetPrompt(ctx, req)
}

func (s *Service) Complete(ctx context.Context, req *mcpv1.CompleteRequest) (*mcpv1.CompleteResponse, error) {
	return s.Backend.Complete(ctx, req)
}

func (s *Service) Ping(context.Context, *mcpv1.PingRequest) (*mcpv1.PingResponse, error) {
	return &mcpv1.PingResponse{ServerTime: timestamppb.Now()}, nil
}

func (s *Service) Shutdown(_ context.Context, _ *mcpv1.ShutdownRequest) (*mcpv1.ShutdownResponse, error) {
	return &mcpv1.ShutdownResponse{Accepted: true}, nil
}

func (s *Service) GetMetadata(context.Context, *mcpv1.GetMetadataRequest) (*mcpv1.ProtectedResourceMetadata, error) {
	if s.AuthMetadata == nil {
		return nil, status.Error(codes.NotFound, "auth metadata is not configured")
	}
	return s.AuthMetadata, nil
}

// MemoryBackend provides a tiny reference backend for examples.
type MemoryBackend struct {
	Tools     []*mcpv1.Tool
	Resources map[string]*mcpv1.ReadResourceResponse
	Prompts   map[string]*mcpv1.GetPromptResponse
}

func NewMemoryBackend() *MemoryBackend {
	schema, _ := structpb.NewStruct(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"echo": map[string]any{"type": "string"},
		},
	})
	return &MemoryBackend{
		Tools: []*mcpv1.Tool{
			{Name: "echo", Description: "Echoes input text with progress", InputSchema: schema},
		},
		Resources: map[string]*mcpv1.ReadResourceResponse{
			"memory://welcome": {
				Contents: []*mcpv1.Content{
					{Kind: &mcpv1.Content_Text{Text: &mcpv1.TextContent{Text: "Welcome from gRPC MCP server", MimeType: "text/plain"}}},
				},
			},
		},
		Prompts: map[string]*mcpv1.GetPromptResponse{
			"hello": {
				Description: "Simple hello prompt",
				Messages: []*mcpv1.Content{
					{Kind: &mcpv1.Content_Text{Text: &mcpv1.TextContent{Text: "Hello from MCP gRPC prompt", MimeType: "text/plain"}}},
				},
			},
		},
	}
}

func (m *MemoryBackend) Initialize(context.Context, *mcpv1.InitializeRequest) (*mcpv1.InitializeResponse, error) {
	clientCaps, _ := structpb.NewStruct(map[string]any{})
	serverCaps, _ := structpb.NewStruct(map[string]any{
		"tools":     map[string]any{"listChanged": true},
		"resources": map[string]any{"subscribe": true, "listChanged": true},
		"prompts":   map[string]any{"listChanged": true},
		"logging":   map[string]any{},
	})
	_ = clientCaps // retained to show request capability handling in a real adapter.
	return &mcpv1.InitializeResponse{
		ProtocolVersion: "2025-06-18",
		Capabilities:    &mcpv1.CapabilitySet{Values: serverCaps},
		ServerInfo:      &mcpv1.ServerInfo{Name: "mcp-grpc-go", Title: "MCP gRPC Go Server", Version: "0.1.0"},
		Instructions:    "Send notifications/initialized on Connect stream after Initialize.",
	}, nil
}

func (m *MemoryBackend) ListTools(context.Context, *mcpv1.ListToolsRequest) (*mcpv1.ListToolsResponse, error) {
	return &mcpv1.ListToolsResponse{Tools: m.Tools}, nil
}

func (m *MemoryBackend) CallTool(_ context.Context, req *mcpv1.CallToolRequest, send func(*mcpv1.CallToolEvent) error) error {
	if req.GetName() != "echo" {
		return send(&mcpv1.CallToolEvent{
			Kind: &mcpv1.CallToolEvent_Error{Error: &mcpv1.JsonRpcError{Code: -32601, Message: "unknown tool"}},
		})
	}
	if err := send(&mcpv1.CallToolEvent{
		Kind: &mcpv1.CallToolEvent_Progress{Progress: &mcpv1.CallToolProgress{Percentage: 50, Message: "halfway"}},
	}); err != nil {
		return err
	}

	msg := "ok"
	if req.Arguments != nil {
		if v, ok := req.Arguments.AsMap()["echo"]; ok {
			msg = fmt.Sprint(v)
		}
	}
	return send(&mcpv1.CallToolEvent{
		Kind: &mcpv1.CallToolEvent_Result{
			Result: &mcpv1.CallToolResult{
				Content: []*mcpv1.Content{
					{Kind: &mcpv1.Content_Text{Text: &mcpv1.TextContent{Text: msg, MimeType: "text/plain"}}},
				},
			},
		},
	})
}

func (m *MemoryBackend) ListResources(context.Context, *mcpv1.ListResourcesRequest) (*mcpv1.ListResourcesResponse, error) {
	items := make([]*mcpv1.Resource, 0, len(m.Resources))
	for uri := range m.Resources {
		items = append(items, &mcpv1.Resource{Uri: uri, Name: uri, Description: "In-memory resource", MimeType: "text/plain"})
	}
	return &mcpv1.ListResourcesResponse{Resources: items}, nil
}

func (m *MemoryBackend) ReadResource(_ context.Context, req *mcpv1.ReadResourceRequest) (*mcpv1.ReadResourceResponse, error) {
	res, ok := m.Resources[req.GetUri()]
	if !ok {
		return nil, status.Error(codes.NotFound, "resource not found")
	}
	return res, nil
}

func (m *MemoryBackend) SubscribeResource(_ context.Context, req *mcpv1.SubscribeResourceRequest, send func(*mcpv1.ResourceEvent) error) error {
	res, ok := m.Resources[req.GetUri()]
	if !ok {
		return status.Error(codes.NotFound, "resource not found")
	}
	return send(&mcpv1.ResourceEvent{Uri: req.GetUri(), At: timestamppb.Now(), Kind: &mcpv1.ResourceEvent_Update{Update: res}})
}

func (m *MemoryBackend) ListPrompts(context.Context, *mcpv1.ListPromptsRequest) (*mcpv1.ListPromptsResponse, error) {
	out := make([]*mcpv1.Prompt, 0, len(m.Prompts))
	for name := range m.Prompts {
		out = append(out, &mcpv1.Prompt{Name: name, Description: "In-memory prompt"})
	}
	return &mcpv1.ListPromptsResponse{Prompts: out}, nil
}

func (m *MemoryBackend) GetPrompt(_ context.Context, req *mcpv1.GetPromptRequest) (*mcpv1.GetPromptResponse, error) {
	p, ok := m.Prompts[req.GetName()]
	if !ok {
		return nil, status.Error(codes.NotFound, "prompt not found")
	}
	return p, nil
}

func (m *MemoryBackend) Complete(_ context.Context, req *mcpv1.CompleteRequest) (*mcpv1.CompleteResponse, error) {
	base := req.GetValue()
	if base == "" {
		base = "value"
	}
	return &mcpv1.CompleteResponse{Values: []string{base + "-1", base + "-2"}, Total: 2, HasMore: false}, nil
}
