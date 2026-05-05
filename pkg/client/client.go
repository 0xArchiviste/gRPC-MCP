package client

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/url"
	"strings"

	mcpv1 "github.com/0xArchiviste/gRPC-MCP/internal/gen/mcp/v1"
	grpcauth "github.com/0xArchiviste/gRPC-MCP/pkg/auth"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/structpb"
)

type Client struct {
	conn       *grpc.ClientConn
	mcp        mcpv1.MCPClient
	auth       mcpv1.AuthDiscoveryClient
	protoVer   string
	sessionID  string
	connectStr grpc.BidiStreamingClient[mcpv1.Envelope, mcpv1.Envelope]
}

func Dial(ctx context.Context, target string, opts ...grpc.DialOption) (*Client, error) {
	if len(opts) == 0 {
		opts = append(opts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}
	cc, err := grpc.DialContext(ctx, target, opts...)
	if err != nil {
		return nil, err
	}
	return &Client{
		conn: cc,
		mcp:  mcpv1.NewMCPClient(cc),
		auth: mcpv1.NewAuthDiscoveryClient(cc),
	}, nil
}

func (c *Client) Close() error { return c.conn.Close() }

func (c *Client) Initialize(ctx context.Context, req *mcpv1.InitializeRequest) (*mcpv1.InitializeResponse, error) {
	resp, err := c.mcp.Initialize(ctx, req)
	if err != nil {
		return nil, err
	}
	c.protoVer = resp.GetProtocolVersion()
	c.sessionID = resp.GetSessionId()
	return resp, nil
}

func (c *Client) metadataCtx(ctx context.Context) context.Context {
	if c.protoVer == "" {
		return ctx
	}
	md := map[string]string{"mcp-protocol-version": c.protoVer}
	if c.sessionID != "" {
		md["mcp-session-id"] = c.sessionID
	}
	return metadataAppend(ctx, md)
}

func metadataAppend(ctx context.Context, values map[string]string) context.Context {
	mdPairs := make([]string, 0, len(values)*2)
	for k, v := range values {
		mdPairs = append(mdPairs, k, v)
	}
	return metadata.AppendToOutgoingContext(ctx, mdPairs...)
}

func (c *Client) OpenConnect(ctx context.Context) error {
	s, err := c.mcp.Connect(c.metadataCtx(ctx))
	if err != nil {
		return err
	}
	c.connectStr = s
	empty, _ := structpb.NewStruct(map[string]any{})
	return c.connectStr.Send(&mcpv1.Envelope{
		Method: "notifications/initialized",
		Kind: &mcpv1.Envelope_Notification{
			Notification: &mcpv1.JsonRpcNotification{Params: empty},
		},
	})
}

func (c *Client) SendEnvelope(env *mcpv1.Envelope) error {
	if c.connectStr == nil {
		return errors.New("connect stream is not open")
	}
	return c.connectStr.Send(env)
}

func (c *Client) RecvEnvelope() (*mcpv1.Envelope, error) {
	if c.connectStr == nil {
		return nil, errors.New("connect stream is not open")
	}
	return c.connectStr.Recv()
}

func (c *Client) ListTools(ctx context.Context) (*mcpv1.ListToolsResponse, error) {
	return c.mcp.ListTools(c.metadataCtx(ctx), &mcpv1.ListToolsRequest{})
}

func (c *Client) CallTool(ctx context.Context, name string, args map[string]any, onProgress func(*mcpv1.CallToolProgress)) (*mcpv1.CallToolResult, error) {
	pbArgs, err := structpb.NewStruct(args)
	if err != nil {
		return nil, err
	}
	stream, err := c.mcp.CallTool(c.metadataCtx(ctx), &mcpv1.CallToolRequest{Name: name, Arguments: pbArgs})
	if err != nil {
		return nil, err
	}
	var result *mcpv1.CallToolResult
	for {
		ev, err := stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return result, nil
			}
			return nil, err
		}
		switch v := ev.Kind.(type) {
		case *mcpv1.CallToolEvent_Progress:
			if onProgress != nil {
				onProgress(v.Progress)
			}
		case *mcpv1.CallToolEvent_Result:
			result = v.Result
		case *mcpv1.CallToolEvent_Error:
			return nil, errors.New(v.Error.GetMessage())
		}
	}
}

func (c *Client) Shutdown(ctx context.Context) (*mcpv1.ShutdownResponse, error) {
	return c.mcp.Shutdown(c.metadataCtx(ctx), &mcpv1.ShutdownRequest{})
}

func (c *Client) GetAuthMetadata(ctx context.Context) (*mcpv1.ProtectedResourceMetadata, error) {
	return c.auth.GetMetadata(ctx, &mcpv1.GetMetadataRequest{})
}

func WithBearerToken(src oauth2.TokenSource) grpc.DialOption { return grpcauth.WithBearerToken(src) }
func WithAPIKey(s string) grpc.DialOption                    { return grpcauth.WithAPIKey(s) }
func WithMTLS(cfg *tls.Config) grpc.DialOption               { return grpcauth.WithMTLS(cfg) }
func WithUnixSocket(path string) (grpc.DialOption, grpc.DialOption) {
	return grpcauth.WithUnixSocket(path)
}

func ParseTarget(raw string) (string, error) {
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", err
		}
		return u.Host, nil
	}
	return raw, nil
}
