package frontend_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

type failingVectorStore struct{}

func (failingVectorStore) Name() string                                         { return "broken-vector" }
func (failingVectorStore) Capabilities() storage.Capabilities                   { return storage.Capabilities{} }
func (failingVectorStore) EnsureIndex(context.Context, storage.IndexSpec) error { return nil }
func (failingVectorStore) UpsertBatch(context.Context, storage.IndexSpec, []storage.VectorRecord) error {
	return nil
}
func (failingVectorStore) DeleteBatch(context.Context, storage.IndexSpec, []string) error { return nil }
func (failingVectorStore) Search(context.Context, storage.IndexSpec, storage.VectorQuery) ([]models.ScoredHit, error) {
	return nil, errors.New("boom")
}
func (failingVectorStore) Close() error { return nil }

type lexicalAdapter struct {
	store *memory.Store
}

func (a lexicalAdapter) Name() string                       { return a.store.Name() }
func (a lexicalAdapter) Capabilities() storage.Capabilities { return a.store.Capabilities() }
func (a lexicalAdapter) UpsertBatch(ctx context.Context, tenantID string, docs []models.LexicalDoc) error {
	return a.store.UpsertLexicalBatch(ctx, tenantID, docs)
}
func (a lexicalAdapter) DeleteBatch(ctx context.Context, tenantID string, ids []string) error {
	return a.store.DeleteLexicalBatch(ctx, tenantID, ids)
}
func (a lexicalAdapter) Search(ctx context.Context, tenantID string, text string, filter map[string]any, limit int) ([]models.ScoredHit, error) {
	return a.store.SearchLexical(ctx, tenantID, text, filter, limit)
}
func (a lexicalAdapter) Close() error { return nil }

func TestFuseRRF(t *testing.T) {
	sets := [][]models.ScoredHit{
		{
			{MemoryID: "a", Score: 0.9, Source: "vector"},
			{MemoryID: "b", Score: 0.8, Source: "vector"},
		},
		{
			{MemoryID: "b", Score: 0.9, Source: "lexical"},
			{MemoryID: "c", Score: 0.7, Source: "lexical"},
		},
	}

	got := frontend.FuseRRF(sets, 60, 2)
	if len(got) != 2 {
		t.Fatalf("got %d results want 2", len(got))
	}
	if got[0].MemoryID != "b" {
		t.Fatalf("got top hit %q want b", got[0].MemoryID)
	}
}

func TestServerCreateGetAndDegradedSearch(t *testing.T) {
	store := memory.NewStore()
	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		Vector:   failingVectorStore{},
		Lexical:  lexicalAdapter{store: store},
		Graph:    store,
		History:  history.NewService(store),
		Matching: matching.NewService(store),
	})
	handler := srv.Handler()

	createBody := `{"tenant_id":"t-1","memory_type":"preference","content":"User prefers Go concurrency"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/memories", bytes.NewBufferString(createBody))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("got status %d want 201 body=%s", rec.Code, rec.Body.String())
	}

	var created struct {
		Memory  models.Memory `json:"memory"`
		EventID int64         `json:"event_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal create response: %v", err)
	}
	if created.EventID != 1 {
		t.Fatalf("got event_id %d want 1", created.EventID)
	}

	if err := store.UpsertLexicalBatch(context.Background(), "t-1", []models.LexicalDoc{{
		MemoryID:   created.Memory.ID,
		TenantID:   "t-1",
		MemoryType: created.Memory.MemoryType,
		Version:    1,
		Content:    created.Memory.Content,
	}}); err != nil {
		t.Fatalf("upsert lexical failed: %v", err)
	}

	getReq := httptest.NewRequest(http.MethodGet, "/v1/memories/"+created.Memory.ID, nil)
	getReq.Header.Set("X-Tenant-ID", "t-1")
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("got status %d want 200", getRec.Code)
	}

	searchBody := `{"tenant_id":"t-1","query":"Go","embedding":[0.1,0.2],"limit":5}`
	searchReq := httptest.NewRequest(http.MethodPost, "/v1/memories/search", bytes.NewBufferString(searchBody))
	searchRec := httptest.NewRecorder()
	handler.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusOK {
		t.Fatalf("got status %d want 200 body=%s", searchRec.Code, searchRec.Body.String())
	}

	var result models.SearchResult
	if err := json.Unmarshal(searchRec.Body.Bytes(), &result); err != nil {
		t.Fatalf("unmarshal search response: %v", err)
	}
	if len(result.DegradedStores) != 1 || result.DegradedStores[0] != "broken-vector" {
		t.Fatalf("got degraded_stores %v want [broken-vector]", result.DegradedStores)
	}
	if len(result.Items) != 1 || result.Items[0].Memory.ID != created.Memory.ID {
		t.Fatalf("unexpected search items: %+v", result.Items)
	}
}

func TestServerRejectsUnknownField(t *testing.T) {
	store := memory.NewStore()
	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		History:  history.NewService(store),
		Matching: matching.NewService(store),
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/memories", bytes.NewBufferString(`{"tenant_id":"t-1","content":"ok","extra":true}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got status %d want 400", rec.Code)
	}
}

func TestServerUpdateConflictAndDelete(t *testing.T) {
	store := memory.NewStore()
	srv := frontend.NewServer(frontend.Dependencies{
		Metadata:    store,
		History:     history.NewService(store),
		Matching:    matching.NewService(store),
		Checkpoints: store,
	})
	handler := srv.Handler()

	createReq := httptest.NewRequest(http.MethodPost, "/v1/memories", bytes.NewBufferString(`{"tenant_id":"t-1","memory_type":"preference","content":"initial"}`))
	createRec := httptest.NewRecorder()
	handler.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create status %d body=%s", createRec.Code, createRec.Body.String())
	}

	var created struct {
		Memory models.Memory `json:"memory"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal create: %v", err)
	}

	patchReq := httptest.NewRequest(http.MethodPatch, "/v1/memories/"+created.Memory.ID, bytes.NewBufferString(`{"expected_version":1,"content":"updated"}`))
	patchReq.Header.Set("X-Tenant-ID", "t-1")
	patchRec := httptest.NewRecorder()
	handler.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch status %d body=%s", patchRec.Code, patchRec.Body.String())
	}

	var patched struct {
		Memory models.Memory `json:"memory"`
	}
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
		t.Fatalf("unmarshal patch: %v", err)
	}
	if patched.Memory.Version != 2 || patched.Memory.Content != "updated" {
		t.Fatalf("unexpected patched memory: %+v", patched.Memory)
	}

	staleReq := httptest.NewRequest(http.MethodPatch, "/v1/memories/"+created.Memory.ID, bytes.NewBufferString(`{"expected_version":1,"content":"stale"}`))
	staleReq.Header.Set("X-Tenant-ID", "t-1")
	staleRec := httptest.NewRecorder()
	handler.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("stale patch status %d want 409", staleRec.Code)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/v1/memories/"+created.Memory.ID, nil)
	delReq.Header.Set("X-Tenant-ID", "t-1")
	delRec := httptest.NewRecorder()
	handler.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete status %d body=%s", delRec.Code, delRec.Body.String())
	}

	getReq := httptest.NewRequest(http.MethodGet, "/v1/memories/"+created.Memory.ID, nil)
	getReq.Header.Set("X-Tenant-ID", "t-1")
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("get after delete status %d want 404", getRec.Code)
	}
}

func TestServerSessionConsistencyWait(t *testing.T) {
	store := memory.NewStore()
	srv := frontend.NewServer(frontend.Dependencies{
		Metadata:     store,
		Lexical:      lexicalAdapter{store: store},
		History:      history.NewService(store),
		Checkpoints:  store,
		StoreTimeout: 25 * time.Millisecond,
	})
	handler := srv.Handler()

	searchBody := `{"tenant_id":"t-1","query":"go","consistency":"session","min_event_id":5}`
	lagReq := httptest.NewRequest(http.MethodPost, "/v1/memories/search", bytes.NewBufferString(searchBody))
	lagRec := httptest.NewRecorder()
	handler.ServeHTTP(lagRec, lagReq)

	var lagResult models.SearchResult
	if err := json.Unmarshal(lagRec.Body.Bytes(), &lagResult); err != nil {
		t.Fatalf("unmarshal lag search: %v", err)
	}
	if len(lagResult.DegradedStores) != 1 || lagResult.DegradedStores[0] != "checkpoint_wait" {
		t.Fatalf("got degraded_stores %v want [checkpoint_wait]", lagResult.DegradedStores)
	}

	if err := store.AdvanceCheckpoint(context.Background(), "local-default", "t-1", 5, "active"); err != nil {
		t.Fatalf("advance checkpoint: %v", err)
	}
	okReq := httptest.NewRequest(http.MethodPost, "/v1/memories/search", bytes.NewBufferString(searchBody))
	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, okReq)

	var okResult models.SearchResult
	if err := json.Unmarshal(okRec.Body.Bytes(), &okResult); err != nil {
		t.Fatalf("unmarshal ok search: %v", err)
	}
	if len(okResult.DegradedStores) != 0 {
		t.Fatalf("expected no degraded stores after checkpoint caught up, got %v", okResult.DegradedStores)
	}
}

func TestServerHistoryAndMetrics(t *testing.T) {
	store := memory.NewStore()
	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		Vector:   failingVectorStore{},
		History:  history.NewService(store),
		Matching: matching.NewService(store),
	})
	handler := srv.Handler()

	createReq := httptest.NewRequest(http.MethodPost, "/v1/memories", bytes.NewBufferString(`{"tenant_id":"t-1","content":"v1"}`))
	createRec := httptest.NewRecorder()
	handler.ServeHTTP(createRec, createReq)
	var created struct {
		Memory models.Memory `json:"memory"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal create: %v", err)
	}

	patchReq := httptest.NewRequest(http.MethodPatch, "/v1/memories/"+created.Memory.ID, bytes.NewBufferString(`{"expected_version":1,"content":"v2"}`))
	patchReq.Header.Set("X-Tenant-ID", "t-1")
	handler.ServeHTTP(httptest.NewRecorder(), patchReq)

	histReq := httptest.NewRequest(http.MethodGet, "/v1/memories/"+created.Memory.ID+"/history", nil)
	histReq.Header.Set("X-Tenant-ID", "t-1")
	histRec := httptest.NewRecorder()
	handler.ServeHTTP(histRec, histReq)
	if histRec.Code != http.StatusOK {
		t.Fatalf("history status %d body=%s", histRec.Code, histRec.Body.String())
	}
	var histResp struct {
		Events []models.HistoryEvent `json:"events"`
	}
	if err := json.Unmarshal(histRec.Body.Bytes(), &histResp); err != nil {
		t.Fatalf("unmarshal history: %v", err)
	}
	if len(histResp.Events) != 2 || histResp.Events[0].EventType != models.EventMemoryCreated || histResp.Events[1].EventType != models.EventMemoryUpdated {
		t.Fatalf("unexpected history events: %+v", histResp.Events)
	}

	searchReq := httptest.NewRequest(http.MethodPost, "/v1/memories/search", bytes.NewBufferString(`{"tenant_id":"t-1","embedding":[0.1,0.2]}`))
	handler.ServeHTTP(httptest.NewRecorder(), searchReq)

	metricsReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	metricsRec := httptest.NewRecorder()
	handler.ServeHTTP(metricsRec, metricsReq)
	if metricsRec.Code != http.StatusOK {
		t.Fatalf("metrics status %d", metricsRec.Code)
	}
	body := metricsRec.Body.String()
	for _, want := range []string{
		"memgo_http_requests_total{",
		"memgo_search_degraded_total 1",
		"memgo_matching_waiters{queue=\"indexing_queue\"} 0",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics output missing %q:\n%s", want, body)
		}
	}
}

type stubQueryEmbedder struct {
	vec []float32
	err error
}

func (e stubQueryEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	if e.err != nil {
		return nil, e.err
	}
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = e.vec
	}
	return out, nil
}

func TestServerAutoEmbedAndGraphExpansion(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()

	seed := models.Memory{ID: "mem-seed", TenantID: "t-1", MemoryType: models.MemoryTypeSemantic, Content: "go runtime", Version: 1}
	linked := models.Memory{ID: "mem-linked", TenantID: "t-1", MemoryType: models.MemoryTypeSemantic, Content: "goroutine scheduler", Version: 1}
	_, _ = store.Create(ctx, seed)
	_, _ = store.Create(ctx, linked)
	_ = store.UpsertBatch(ctx, storage.IndexSpec{TenantID: "t-1"}, []storage.VectorRecord{
		{MemoryID: seed.ID, TenantID: "t-1", MemoryType: seed.MemoryType, Version: 1, Embedding: []float32{1, 0}},
	})
	_ = store.UpsertEdges(ctx, "t-1", []models.Edge{
		{MemoryID: seed.ID, RelatedMemoryID: linked.ID, RelationType: "related_to"},
	})

	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		Vector:   store,
		Graph:    store,
		Embedder: stubQueryEmbedder{vec: []float32{1, 0}},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/memories/search", bytes.NewBufferString(`{"tenant_id":"t-1","query":"runtime","limit":5}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("got status %d body=%s", rec.Code, rec.Body.String())
	}

	var result models.SearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("unmarshal search: %v", err)
	}
	if len(result.DegradedStores) != 0 {
		t.Fatalf("unexpected degraded stores: %v", result.DegradedStores)
	}
	if len(result.Items) != 2 {
		t.Fatalf("expected 2 items (vector seed + graph neighbor), got %+v", result.Items)
	}
}

func TestServerEmbedderDegradesGracefully(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()
	mem := models.Memory{ID: "mem-lex", TenantID: "t-1", MemoryType: models.MemoryTypeSemantic, Content: "channels in go", Version: 1}
	_, _ = store.Create(ctx, mem)
	_ = store.UpsertLexicalBatch(ctx, "t-1", []models.LexicalDoc{
		{MemoryID: mem.ID, TenantID: "t-1", MemoryType: mem.MemoryType, Version: 1, Content: mem.Content},
	})

	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		Vector:   store,
		Lexical:  lexicalAdapter{store: store},
		Embedder: stubQueryEmbedder{err: errors.New("embedder offline")},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/memories/search", bytes.NewBufferString(`{"tenant_id":"t-1","query":"channels","limit":5}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("got status %d body=%s", rec.Code, rec.Body.String())
	}

	var result models.SearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("unmarshal search: %v", err)
	}
	if len(result.DegradedStores) != 1 || result.DegradedStores[0] != "embedder" {
		t.Fatalf("got degraded_stores %v want [embedder]", result.DegradedStores)
	}
	if len(result.Items) != 1 || result.Items[0].Memory.ID != mem.ID {
		t.Fatalf("expected lexical fallback result, got %+v", result.Items)
	}
}

func TestServerAPIKeyAuth(t *testing.T) {
	store := memory.NewStore()
	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		History:  history.NewService(store),
		APIKey:   "top-secret",
	})
	handler := srv.Handler()

	healthRec := httptest.NewRecorder()
	handler.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if healthRec.Code != http.StatusOK {
		t.Fatalf("healthz should stay open, got %d", healthRec.Code)
	}

	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodPost, "/v1/memories", bytes.NewBufferString(`{"tenant_id":"t-1","content":"x"}`)))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("missing key status %d want 401", unauthRec.Code)
	}

	bearerReq := httptest.NewRequest(http.MethodPost, "/v1/memories", bytes.NewBufferString(`{"tenant_id":"t-1","content":"x"}`))
	bearerReq.Header.Set("Authorization", "Bearer top-secret")
	bearerRec := httptest.NewRecorder()
	handler.ServeHTTP(bearerRec, bearerReq)
	if bearerRec.Code != http.StatusCreated {
		t.Fatalf("bearer key status %d want 201", bearerRec.Code)
	}

	headerReq := httptest.NewRequest(http.MethodPost, "/v1/memories", bytes.NewBufferString(`{"tenant_id":"t-1","content":"y"}`))
	headerReq.Header.Set("X-API-Key", "top-secret")
	headerRec := httptest.NewRecorder()
	handler.ServeHTTP(headerRec, headerReq)
	if headerRec.Code != http.StatusCreated {
		t.Fatalf("x-api-key status %d want 201", headerRec.Code)
	}
}

func TestServerAddMemoryLink(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()
	a := models.Memory{ID: "mem-a", TenantID: "t-1", MemoryType: models.MemoryTypeSemantic, Content: "go", Version: 1}
	b := models.Memory{ID: "mem-b", TenantID: "t-1", MemoryType: models.MemoryTypeSemantic, Content: "channels", Version: 1}
	_, _ = store.Create(ctx, a)
	_, _ = store.Create(ctx, b)

	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		Graph:    store,
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/memories/mem-a/links", bytes.NewBufferString(`{"related_memory_id":"mem-b","relation_type":"uses"}`))
	req.Header.Set("X-Tenant-ID", "t-1")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("link status %d body=%s", rec.Code, rec.Body.String())
	}

	hits, err := store.Traverse(ctx, "t-1", []string{"mem-a"}, 1, 5)
	if err != nil || len(hits) != 1 || hits[0].MemoryID != "mem-b" {
		t.Fatalf("expected graph hit mem-b, got hits=%+v err=%v", hits, err)
	}
}

func TestServerServesDashboard(t *testing.T) {
	srv := frontend.NewServer(frontend.Dependencies{})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("got status %d want 200", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("got content-type %q want text/html", rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "MemGo Console") {
		t.Fatalf("dashboard html missing title")
	}
}

func TestServerSearchIncrementsAccessCount(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()
	mem := models.Memory{ID: "mem-freq", TenantID: "t-1", MemoryType: models.MemoryTypeSemantic, Content: "frequency tracking", Version: 1}
	_, _ = store.Create(ctx, mem)
	_ = store.UpsertLexicalBatch(ctx, "t-1", []models.LexicalDoc{{MemoryID: mem.ID, TenantID: "t-1", Content: mem.Content, Version: 1}})

	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		Lexical:  lexicalAdapter{store: store},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/memories/search", bytes.NewBufferString(`{"tenant_id":"t-1","query":"frequency"}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("search status %d", rec.Code)
	}

	got, err := store.GetByID(ctx, "t-1", mem.ID)
	if err != nil || got.AccessCount != 1 {
		t.Fatalf("expected access_count=1, got %+v err=%v", got, err)
	}
}

func TestServerWipeTenant(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()
	_, _ = store.Create(ctx, models.Memory{ID: "m-1", TenantID: "t-wipe", MemoryType: models.MemoryTypeSemantic, Content: "secret", Version: 1})
	_, _ = store.Create(ctx, models.Memory{ID: "m-2", TenantID: "t-keep", MemoryType: models.MemoryTypeSemantic, Content: "keep", Version: 1})

	srv := frontend.NewServer(frontend.Dependencies{Metadata: store})

	mismatchReq := httptest.NewRequest(http.MethodDelete, "/v1/tenants/t-wipe", nil)
	mismatchReq.Header.Set("X-Tenant-ID", "t-keep")
	mismatchRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(mismatchRec, mismatchReq)
	if mismatchRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on tenant mismatch, got %d", mismatchRec.Code)
	}

	req := httptest.NewRequest(http.MethodDelete, "/v1/tenants/t-wipe", nil)
	req.Header.Set("X-Tenant-ID", "t-wipe")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("wipe status %d body=%s", rec.Code, rec.Body.String())
	}

	if _, err := store.GetByID(ctx, "t-wipe", "m-1"); !errors.Is(err, models.ErrNotFound) {
		t.Fatalf("expected t-wipe memory deleted, got err=%v", err)
	}
	if _, err := store.GetByID(ctx, "t-keep", "m-2"); err != nil {
		t.Fatalf("expected t-keep memory preserved, got err=%v", err)
	}
}

func TestSearchTrimsToLimitAfterRankingAndBoost(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()
	for i := 0; i < 6; i++ {
		id := "m-" + string(rune('a'+i))
		content := "support group scheduling note"
		if i == 5 {
			content = "Caroline attended the LGBTQ support group on 7 May 2023"
		}
		_, _ = store.Create(ctx, models.Memory{ID: id, TenantID: "t-trim", MemoryType: models.MemoryTypeSemantic, Content: content, Version: 1})
		_ = store.UpsertLexicalBatch(ctx, "t-trim", []models.LexicalDoc{{MemoryID: id, TenantID: "t-trim", Content: content, Version: 1}})
	}

	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		Lexical:  lexicalAdapter{store: store},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/memories/search", bytes.NewBufferString(`{"tenant_id":"t-trim","query":"Caroline LGBTQ support group","limit":2}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("search status %d", rec.Code)
	}
	var out models.SearchResult
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(out.Items) != 2 {
		t.Fatalf("got %d items want 2", len(out.Items))
	}
	if out.Items[0].Memory.ID != "m-f" {
		t.Fatalf("expected exact boosted match m-f first, got %q", out.Items[0].Memory.ID)
	}
}
