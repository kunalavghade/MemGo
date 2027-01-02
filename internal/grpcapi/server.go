package grpcapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

const ServiceName = "memgo.v1.MemoryService"

var forwardedHeaders = []string{"authorization", "x-api-key", "x-request-id", "traceparent"}

type jsonCodec struct{}

func (jsonCodec) Marshal(v any) ([]byte, error)   { return json.Marshal(v) }
func (jsonCodec) Unmarshal(d []byte, v any) error { return json.Unmarshal(d, v) }
func (jsonCodec) Name() string                    { return "json" }

func init() {
	encoding.RegisterCodec(jsonCodec{})
}

type HealthRequest struct{}

type HealthResponse struct {
	Status string `json:"status"`
}

type Memory struct {
	ID         string         `json:"id"`
	TenantID   string         `json:"tenant_id"`
	MemoryType string         `json:"memory_type"`
	Content    string         `json:"content"`
	Importance float64        `json:"importance"`
	Confidence float64        `json:"confidence"`
	Version    int64          `json:"version"`
	EventID    int64          `json:"event_id"`
	Metadata   map[string]any `json:"metadata,omitempty"`
	SessionID  string         `json:"session_id,omitempty"`
}

type CreateMemoryRequest struct {
	TenantID   string         `json:"tenant_id"`
	MemoryType string         `json:"memory_type"`
	Content    string         `json:"content"`
	Importance float64        `json:"importance"`
	Confidence float64        `json:"confidence"`
	Metadata   map[string]any `json:"metadata,omitempty"`
	SessionID  string         `json:"session_id,omitempty"`
	OccurredAt string         `json:"occurred_at,omitempty"`
}

type GetMemoryRequest struct {
	TenantID string `json:"tenant_id"`
	ID       string `json:"id"`
}

type DeleteMemoryRequest struct {
	TenantID string `json:"tenant_id"`
	ID       string `json:"id"`
}

type DeleteMemoryResponse struct {
	Deleted bool `json:"deleted"`
}

type SearchMemoriesRequest struct {
	TenantID    string         `json:"tenant_id"`
	Query       string         `json:"query"`
	Limit       int32          `json:"limit"`
	Consistency string         `json:"consistency,omitempty"`
	MemoryType  string         `json:"memory_type,omitempty"`
	Filter      map[string]any `json:"filter,omitempty"`
	SessionID   string         `json:"session_id,omitempty"`
}

type ScoredMemory struct {
	Memory Memory  `json:"memory"`
	Score  float64 `json:"score"`
	Source string  `json:"source"`
}

type SearchMemoriesResponse struct {
	Items          []ScoredMemory `json:"items"`
	DegradedStores []string       `json:"degraded_stores,omitempty"`
}

type MemoryServiceServer interface {
	Health(context.Context, *HealthRequest) (*HealthResponse, error)
	CreateMemory(context.Context, *CreateMemoryRequest) (*Memory, error)
	GetMemory(context.Context, *GetMemoryRequest) (*Memory, error)
	DeleteMemory(context.Context, *DeleteMemoryRequest) (*DeleteMemoryResponse, error)
	SearchMemories(context.Context, *SearchMemoriesRequest) (*SearchMemoriesResponse, error)
}

type HTTPProxyServer struct {
	handler http.Handler
	timeout time.Duration
}

func NewHTTPProxyServer(handler http.Handler, timeout time.Duration) *HTTPProxyServer {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &HTTPProxyServer{
		handler: handler,
		timeout: timeout,
	}
}

func (s *HTTPProxyServer) call(ctx context.Context, method string, path string, tenantID string, body any, out any) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.timeout)
		defer cancel()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return status.Errorf(codes.InvalidArgument, "encode request: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://memgo.local"+path, reader)
	if err != nil {
		return status.Errorf(codes.Internal, "build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tenantID != "" {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	forwardCaller(ctx, req)
	rec := newResponseCapture()
	s.handler.ServeHTTP(rec, req)
	if rec.code >= 300 {
		return status.Error(httpToGRPCCode(rec.code), strings.TrimSpace(rec.body.String()))
	}
	if out != nil && rec.body.Len() > 0 {
		if err := json.Unmarshal(rec.body.Bytes(), out); err != nil {
			return status.Errorf(codes.Internal, "decode response: %v", err)
		}
	}
	return nil
}

func forwardCaller(ctx context.Context, req *http.Request) {
	incoming, _ := metadata.FromIncomingContext(ctx)
	for _, name := range forwardedHeaders {
		if values := incoming.Get(name); len(values) > 0 {
			req.Header.Set(name, values[0])
		}
	}
	caller, ok := peer.FromContext(ctx)
	if !ok {
		return
	}
	if info, ok := caller.AuthInfo.(credentials.TLSInfo); ok {
		req.TLS = &info.State
	}
}

func (s *HTTPProxyServer) Health(ctx context.Context, _ *HealthRequest) (*HealthResponse, error) {
	if err := s.call(ctx, http.MethodGet, "/healthz", "", nil, nil); err != nil {
		return nil, err
	}
	return &HealthResponse{Status: "ok"}, nil
}

func (s *HTTPProxyServer) CreateMemory(ctx context.Context, req *CreateMemoryRequest) (*Memory, error) {
	if req.TenantID == "" || strings.TrimSpace(req.Content) == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id and content are required")
	}
	var resp struct {
		Memory  Memory `json:"memory"`
		EventID int64  `json:"event_id"`
	}
	if err := s.call(ctx, http.MethodPost, "/v1/memories", req.TenantID, req, &resp); err != nil {
		return nil, err
	}
	if resp.Memory.ID != "" {
		resp.Memory.EventID = resp.EventID
		return &resp.Memory, nil
	}
	return &resp.Memory, nil
}

func (s *HTTPProxyServer) GetMemory(ctx context.Context, req *GetMemoryRequest) (*Memory, error) {
	if req.TenantID == "" || req.ID == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id and id are required")
	}
	var out Memory
	if err := s.call(ctx, http.MethodGet, "/v1/memories/"+url.PathEscape(req.ID), req.TenantID, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *HTTPProxyServer) DeleteMemory(ctx context.Context, req *DeleteMemoryRequest) (*DeleteMemoryResponse, error) {
	if req.TenantID == "" || req.ID == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id and id are required")
	}
	if err := s.call(ctx, http.MethodDelete, "/v1/memories/"+url.PathEscape(req.ID), req.TenantID, nil, nil); err != nil {
		return nil, err
	}
	return &DeleteMemoryResponse{Deleted: true}, nil
}

func (s *HTTPProxyServer) SearchMemories(ctx context.Context, req *SearchMemoriesRequest) (*SearchMemoriesResponse, error) {
	if req.TenantID == "" || strings.TrimSpace(req.Query) == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id and query are required")
	}
	var out SearchMemoriesResponse
	if err := s.call(ctx, http.MethodPost, "/v1/memories/search", req.TenantID, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func RegisterMemoryServiceServer(s grpc.ServiceRegistrar, srv MemoryServiceServer) {
	s.RegisterService(&grpc.ServiceDesc{
		ServiceName: ServiceName,
		HandlerType: (*MemoryServiceServer)(nil),
		Methods: []grpc.MethodDesc{
			{MethodName: "Health", Handler: healthHandler},
			{MethodName: "CreateMemory", Handler: createMemoryHandler},
			{MethodName: "GetMemory", Handler: getMemoryHandler},
			{MethodName: "DeleteMemory", Handler: deleteMemoryHandler},
			{MethodName: "SearchMemories", Handler: searchMemoriesHandler},
		},
		Streams:  []grpc.StreamDesc{},
		Metadata: "proto/memgo/v1/memgo.proto",
	}, srv)
}

func NewGRPCServer(handler http.Handler, timeout time.Duration, opts ...grpc.ServerOption) *grpc.Server {
	opts = append([]grpc.ServerOption{grpc.ForceServerCodec(jsonCodec{})}, opts...)
	server := grpc.NewServer(opts...)
	RegisterMemoryServiceServer(server, NewHTTPProxyServer(handler, timeout))
	return server
}

func healthHandler(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	in := new(HealthRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MemoryServiceServer).Health(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/" + ServiceName + "/Health"}
	return interceptor(ctx, in, info, func(ctx context.Context, req any) (any, error) {
		return srv.(MemoryServiceServer).Health(ctx, req.(*HealthRequest))
	})
}

func createMemoryHandler(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	in := new(CreateMemoryRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MemoryServiceServer).CreateMemory(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/" + ServiceName + "/CreateMemory"}
	return interceptor(ctx, in, info, func(ctx context.Context, req any) (any, error) {
		return srv.(MemoryServiceServer).CreateMemory(ctx, req.(*CreateMemoryRequest))
	})
}

func getMemoryHandler(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	in := new(GetMemoryRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MemoryServiceServer).GetMemory(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/" + ServiceName + "/GetMemory"}
	return interceptor(ctx, in, info, func(ctx context.Context, req any) (any, error) {
		return srv.(MemoryServiceServer).GetMemory(ctx, req.(*GetMemoryRequest))
	})
}

func deleteMemoryHandler(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	in := new(DeleteMemoryRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MemoryServiceServer).DeleteMemory(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/" + ServiceName + "/DeleteMemory"}
	return interceptor(ctx, in, info, func(ctx context.Context, req any) (any, error) {
		return srv.(MemoryServiceServer).DeleteMemory(ctx, req.(*DeleteMemoryRequest))
	})
}

func searchMemoriesHandler(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	in := new(SearchMemoriesRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(MemoryServiceServer).SearchMemories(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/" + ServiceName + "/SearchMemories"}
	return interceptor(ctx, in, info, func(ctx context.Context, req any) (any, error) {
		return srv.(MemoryServiceServer).SearchMemories(ctx, req.(*SearchMemoriesRequest))
	})
}

func httpToGRPCCode(code int) codes.Code {
	switch code {
	case http.StatusBadRequest:
		return codes.InvalidArgument
	case http.StatusUnauthorized:
		return codes.Unauthenticated
	case http.StatusForbidden:
		return codes.PermissionDenied
	case http.StatusNotFound:
		return codes.NotFound
	case http.StatusConflict:
		return codes.Aborted
	case http.StatusTooManyRequests, http.StatusInsufficientStorage:
		return codes.ResourceExhausted
	case http.StatusServiceUnavailable:
		return codes.Unavailable
	default:
		return codes.Internal
	}
}

type responseCapture struct {
	headers http.Header
	code    int
	body    bytes.Buffer
}

func newResponseCapture() *responseCapture {
	return &responseCapture{
		headers: make(http.Header),
		code:    http.StatusOK,
	}
}

func (r *responseCapture) Header() http.Header         { return r.headers }
func (r *responseCapture) WriteHeader(statusCode int)  { r.code = statusCode }
func (r *responseCapture) Write(p []byte) (int, error) { return r.body.Write(p) }

func FormatTarget(addr string) string {
	return fmt.Sprintf("passthrough:///%s", addr)
}
