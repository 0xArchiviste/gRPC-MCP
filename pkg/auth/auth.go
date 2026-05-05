package auth

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// Principal represents the authenticated caller identity.
type Principal struct {
	Subject string
	Issuer  string
	Method  string
	Scopes  map[string]struct{}
	Raw     map[string]any
}

type principalKey struct{}

func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(*Principal)
	return p, ok
}

func AppendOutgoingContext(ctx context.Context, kv ...string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, kv...)
}

type AuthPolicy struct {
	Method         string
	RequiredScopes []string
}

type Verifier interface {
	VerifyBearer(ctx context.Context, token string) (*Principal, error)
}

type Config struct {
	Policies        map[string]AuthPolicy
	Verifier        Verifier
	APIKeys         map[string]string
	AllowInsecure   bool
	WWWAuthenticate string
}

func (c Config) requiredScopes(method string) []string {
	if p, ok := c.Policies[method]; ok {
		return p.RequiredScopes
	}
	return nil
}

func (c Config) authenticate(ctx context.Context) (*Principal, error) {
	md, _ := metadata.FromIncomingContext(ctx)

	if token := bearerToken(md); token != "" {
		if c.Verifier == nil {
			return nil, errors.New("bearer verifier is not configured")
		}
		p, err := c.Verifier.VerifyBearer(ctx, token)
		if err != nil {
			return nil, err
		}
		p.Method = "bearer"
		return p, nil
	}

	if key := first(md.Get("x-mcp-api-key")); key != "" {
		sub, ok := c.APIKeys[key]
		if !ok {
			return nil, errors.New("invalid api key")
		}
		return &Principal{
			Subject: sub,
			Method:  "apikey",
			Scopes:  map[string]struct{}{"mcp:*": {}},
		}, nil
	}

	if p, ok := peer.FromContext(ctx); ok {
		if ti, ok := p.AuthInfo.(credentials.TLSInfo); ok && len(ti.State.PeerCertificates) > 0 {
			cert := ti.State.PeerCertificates[0]
			subject := cert.Subject.String()
			if len(cert.URIs) > 0 && strings.HasPrefix(cert.URIs[0].String(), "spiffe://") {
				subject = cert.URIs[0].String()
			}
			return &Principal{Subject: subject, Method: "mtls", Scopes: map[string]struct{}{"mcp:*": {}}}, nil
		}
		if strings.HasPrefix(p.Addr.Network(), "unix") {
			return &Principal{Subject: p.Addr.String(), Method: "peer", Scopes: map[string]struct{}{"mcp:*": {}}}, nil
		}
	}

	if c.AllowInsecure {
		return &Principal{Subject: "anonymous", Method: "none", Scopes: map[string]struct{}{"mcp:*": {}}}, nil
	}

	return nil, errors.New("no valid authentication mechanism")
}

func (c Config) authorize(method string, principal *Principal) error {
	required := c.requiredScopes(method)
	if len(required) == 0 {
		return nil
	}
	if principal == nil {
		return errors.New("missing principal")
	}
	if _, ok := principal.Scopes["mcp:*"]; ok {
		return nil
	}
	for _, scope := range required {
		if _, ok := principal.Scopes[scope]; !ok {
			return fmt.Errorf("missing scope %q", scope)
		}
	}
	return nil
}

func UnaryInterceptor(cfg Config) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if strings.HasSuffix(info.FullMethod, "/GetMetadata") {
			return handler(ctx, req)
		}
		principal, err := cfg.authenticate(ctx)
		if err != nil {
			return nil, unauthenticated(cfg, err)
		}
		if err := cfg.authorize(info.FullMethod, principal); err != nil {
			return nil, permissionDenied(err)
		}
		return handler(WithPrincipal(ctx, principal), req)
	}
}

func StreamInterceptor(cfg Config) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if strings.HasSuffix(info.FullMethod, "/GetMetadata") {
			return handler(srv, ss)
		}
		principal, err := cfg.authenticate(ss.Context())
		if err != nil {
			return unauthenticated(cfg, err)
		}
		if err := cfg.authorize(info.FullMethod, principal); err != nil {
			return permissionDenied(err)
		}
		w := &wrappedServerStream{ServerStream: ss, ctx: WithPrincipal(ss.Context(), principal)}
		return handler(srv, w)
	}
}

type wrappedServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (w *wrappedServerStream) Context() context.Context { return w.ctx }

func unauthenticated(cfg Config, err error) error {
	return status.New(codes.Unauthenticated, err.Error()).Err()
}

func permissionDenied(err error) error {
	return status.Error(codes.PermissionDenied, err.Error())
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

func bearerToken(md metadata.MD) string {
	raw := first(md.Get("authorization"))
	if raw == "" {
		return ""
	}
	parts := strings.SplitN(raw, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

type BearerTokenSourceCredentials struct {
	Source oauth2.TokenSource
}

func (c BearerTokenSourceCredentials) RequireTransportSecurity() bool { return false }

func (c BearerTokenSourceCredentials) GetRequestMetadata(ctx context.Context, _ ...string) (map[string]string, error) {
	tok, err := c.Source.Token()
	if err != nil {
		return nil, err
	}
	return map[string]string{"authorization": "Bearer " + tok.AccessToken}, nil
}

type APIKeyCredentials struct{ Key string }

func (c APIKeyCredentials) RequireTransportSecurity() bool { return false }

func (c APIKeyCredentials) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"x-mcp-api-key": c.Key}, nil
}

func WithBearerToken(source oauth2.TokenSource) grpc.DialOption {
	return grpc.WithPerRPCCredentials(BearerTokenSourceCredentials{Source: source})
}

func WithAPIKey(key string) grpc.DialOption {
	return grpc.WithPerRPCCredentials(APIKeyCredentials{Key: key})
}

func WithMTLS(cfg *tls.Config) grpc.DialOption {
	return grpc.WithTransportCredentials(credentials.NewTLS(cfg))
}

func WithUnixSocket(path string) (grpc.DialOption, grpc.DialOption) {
	dialer := func(ctx context.Context, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}
	return grpc.WithContextDialer(dialer), grpc.WithTransportCredentials(insecure.NewCredentials())
}

type JWKSVerifier struct {
	Issuer   string
	Audience string
	JWKSURI  string
	Client   *http.Client
	TTL      time.Duration

	mu      sync.RWMutex
	cache   *jose.JSONWebKeySet
	expires time.Time
}

func (v *JWKSVerifier) VerifyBearer(ctx context.Context, token string) (*Principal, error) {
	set, err := v.jwks(ctx)
	if err != nil {
		return nil, err
	}

	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{
		jose.RS256, jose.RS384, jose.RS512,
		jose.PS256, jose.PS384, jose.PS512,
		jose.ES256, jose.ES384, jose.ES512,
		jose.EdDSA,
	})
	if err != nil {
		return nil, err
	}

	var (
		claims jwt.Claims
		priv   struct {
			Scope string   `json:"scope"`
			Scp   []string `json:"scp"`
		}
		ok bool
	)
	for _, key := range set.Keys {
		if err := parsed.Claims(key.Key, &claims, &priv); err == nil {
			ok = true
			break
		}
	}
	if !ok {
		return nil, errors.New("token signature verification failed")
	}

	expected := jwt.Expected{Time: time.Now()}
	if v.Issuer != "" {
		expected.Issuer = v.Issuer
	}
	if v.Audience != "" {
		expected.AnyAudience = jwt.Audience{v.Audience}
	}
	if err := claims.Validate(expected); err != nil {
		return nil, err
	}

	scopes := map[string]struct{}{}
	for _, s := range strings.Fields(priv.Scope) {
		scopes[s] = struct{}{}
	}
	for _, s := range priv.Scp {
		scopes[s] = struct{}{}
	}

	return &Principal{
		Subject: claims.Subject,
		Issuer:  claims.Issuer,
		Scopes:  scopes,
	}, nil
}

func (v *JWKSVerifier) jwks(ctx context.Context) (*jose.JSONWebKeySet, error) {
	v.mu.RLock()
	if v.cache != nil && time.Now().Before(v.expires) {
		defer v.mu.RUnlock()
		return v.cache, nil
	}
	v.mu.RUnlock()

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cache != nil && time.Now().Before(v.expires) {
		return v.cache, nil
	}
	client := v.Client
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.JWKSURI, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("jwks fetch failed: %s", resp.Status)
	}
	var set jose.JSONWebKeySet
	if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
		return nil, err
	}
	ttl := v.TTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	v.cache = &set
	v.expires = time.Now().Add(ttl)
	return &set, nil
}
