package grpcapi_test

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/grpcapi"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

type lexAdapter struct{ s *memory.Store }

func (a lexAdapter) Name() string                       { return a.s.Name() }
func (a lexAdapter) Capabilities() storage.Capabilities { return a.s.Capabilities() }
func (a lexAdapter) UpsertBatch(ctx context.Context, t string, docs []models.LexicalDoc) error {
	return a.s.UpsertLexicalBatch(ctx, t, docs)
}
func (a lexAdapter) DeleteBatch(ctx context.Context, t string, ids []string) error {
	return a.s.DeleteLexicalBatch(ctx, t, ids)
}
func (a lexAdapter) Search(ctx context.Context, t, q string, f map[string]any, l int) ([]models.ScoredHit, error) {
	return a.s.SearchLexical(ctx, t, q, f, l)
}
func (a lexAdapter) Close() error { return nil }

func TestGRPCMemoryServiceLifecycle(t *testing.T) {
	store := memory.NewStore()
	httpSrv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		Vector:   store,
		Lexical:  lexAdapter{s: store},
		Graph:    store,
		History:  history.NewService(store),
		Matching: matching.NewService(store),
	})

	lis := bufconn.Listen(1 << 20)
	grpcSrv := grpcapi.NewGRPCServer(httpSrv.Handler(), "", 5*time.Second)
	go func() { _ = grpcSrv.Serve(lis) }()
	t.Cleanup(grpcSrv.Stop)

	conn, err := grpc.NewClient(
		grpcapi.FormatTarget("bufnet"),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.CallContentSubtype("json")),
	)
	if err != nil {
		t.Fatalf("dial grpc: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ctx := context.Background()
	var health grpcapi.HealthResponse
	if err := conn.Invoke(ctx, "/"+grpcapi.ServiceName+"/Health", &grpcapi.HealthRequest{}, &health); err != nil {
		t.Fatalf("health rpc: %v", err)
	}
	if health.Status != "ok" {
		t.Fatalf("got health %q want ok", health.Status)
	}

	var created grpcapi.Memory
	if err := conn.Invoke(ctx, "/"+grpcapi.ServiceName+"/CreateMemory", &grpcapi.CreateMemoryRequest{
		TenantID:   "t-grpc",
		MemoryType: "preference",
		Content:    "prefers Go gRPC services",
		Importance: 0.8,
		Confidence: 0.9,
	}, &created); err != nil {
		t.Fatalf("create rpc: %v", err)
	}
	if created.ID == "" {
		t.Fatalf("expected created memory ID")
	}

	var fetched grpcapi.Memory
	if err := conn.Invoke(ctx, "/"+grpcapi.ServiceName+"/GetMemory", &grpcapi.GetMemoryRequest{
		TenantID: "t-grpc",
		ID:       created.ID,
	}, &fetched); err != nil {
		t.Fatalf("get rpc: %v", err)
	}
	if fetched.Content != created.Content {
		t.Fatalf("got content %q want %q", fetched.Content, created.Content)
	}

	var search grpcapi.SearchMemoriesResponse
	if err := conn.Invoke(ctx, "/"+grpcapi.ServiceName+"/SearchMemories", &grpcapi.SearchMemoriesRequest{
		TenantID: "t-grpc",
		Query:    "Go gRPC",
		Limit:    5,
	}, &search); err != nil {
		t.Fatalf("search rpc: %v", err)
	}

	var del grpcapi.DeleteMemoryResponse
	if err := conn.Invoke(ctx, "/"+grpcapi.ServiceName+"/DeleteMemory", &grpcapi.DeleteMemoryRequest{
		TenantID: "t-grpc",
		ID:       created.ID,
	}, &del); err != nil || !del.Deleted {
		t.Fatalf("delete rpc: deleted=%v err=%v", del.Deleted, err)
	}
}
