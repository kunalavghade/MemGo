package frontend_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kunalavghade/MemGo/internal/auth"
	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

func mustAuth(t *testing.T, globalKey string, tenantKeys string) *auth.Authenticator {
	t.Helper()
	authenticator, err := auth.New(globalKey, tenantKeys, nil)
	if err != nil {
		t.Fatal(err)
	}
	return authenticator
}

func TestTenantKeyCannotReachAnotherTenant(t *testing.T) {
	store := memory.NewStore()
	if _, err := store.Create(context.Background(), models.Memory{ID: "secret", TenantID: "victim", Content: "tea", Version: 1}); err != nil {
		t.Fatal(err)
	}
	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store, Lexical: lexicalAdapter{store: store}, History: history.NewService(store), Matching: matching.NewService(store),
		Auth: mustAuth(t, "", "attacker:key-a,victim:key-v"),
	})
	defer srv.Close()

	for name, call := range map[string]struct{ method, path, body string }{
		"create":  {http.MethodPost, "/v1/memories", `{"tenant_id":"victim","content":"planted"}`},
		"search":  {http.MethodPost, "/v1/memories/search", `{"tenant_id":"victim","query":"tea"}`},
		"extract": {http.MethodPost, "/v1/memories/extract", `{"tenant_id":"victim","text":"planted"}`},
		"wipe":    {http.MethodDelete, "/v1/tenants/victim", ""},
	} {
		for _, header := range []string{"", "attacker"} {
			req := httptest.NewRequest(call.method, call.path, strings.NewReader(call.body))
			req.Header.Set("X-API-Key", "key-a")
			if header != "" {
				req.Header.Set("X-Tenant-ID", header)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s with header %q: got status %d want 403", name, header, rec.Code)
			}
		}
	}
	if _, err := store.GetByID(context.Background(), "victim", "secret"); err != nil {
		t.Fatalf("victim memory was removed: %v", err)
	}
}

type fixedVerifier auth.Principal

func (v fixedVerifier) Verify(context.Context, string) (auth.Principal, error) {
	return auth.Principal(v), nil
}

func serverFor(t *testing.T, principal auth.Principal, deps frontend.Dependencies) func(method string, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	authenticator, err := auth.New("", "", fixedVerifier(principal))
	if err != nil {
		t.Fatal(err)
	}
	deps.Auth = authenticator
	srv := frontend.NewServer(deps)
	t.Cleanup(srv.Close)
	return func(method string, path string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer token")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
}

func TestRolesLimitWhatACredentialCanDo(t *testing.T) {
	for name, tc := range map[string]struct {
		role                auth.Role
		search, write, wipe int
	}{
		"reader": {auth.RoleReader, http.StatusOK, http.StatusForbidden, http.StatusForbidden},
		"writer": {auth.RoleWriter, http.StatusOK, http.StatusCreated, http.StatusForbidden},
		"admin":  {auth.RoleAdmin, http.StatusOK, http.StatusCreated, http.StatusOK},
	} {
		store := memory.NewStore()
		call := serverFor(t, auth.Principal{TenantID: "t-1", Role: tc.role}, frontend.Dependencies{
			Metadata: store, Lexical: lexicalAdapter{store: store}, History: history.NewService(store),
		})
		if got := call(http.MethodPost, "/v1/memories/search", `{"query":"tea"}`).Code; got != tc.search {
			t.Errorf("%s search: got %d want %d", name, got, tc.search)
		}
		if got := call(http.MethodPost, "/v1/memories", `{"content":"tea"}`).Code; got != tc.write {
			t.Errorf("%s create: got %d want %d", name, got, tc.write)
		}
		if got := call(http.MethodDelete, "/v1/tenants/t-1", "").Code; got != tc.wipe {
			t.Errorf("%s wipe: got %d want %d", name, got, tc.wipe)
		}
	}
}

func TestNamespaceScopedCredentialStaysInItsNamespace(t *testing.T) {
	store := memory.NewStore()
	for _, m := range []models.Memory{
		{ID: "mine", Namespace: "team-a", Content: "tea"},
		{ID: "theirs", Namespace: "team-b", Content: "tea"},
	} {
		addMemory(t, store, m)
	}
	call := serverFor(t, auth.Principal{TenantID: "t-1", Namespace: "team-a", Role: auth.RoleAdmin}, frontend.Dependencies{
		Metadata: store, Lexical: lexicalAdapter{store: store}, Graph: store, History: history.NewService(store),
	})

	if rec := call(http.MethodPost, "/v1/memories/search", `{"query":"tea"}`); !strings.Contains(rec.Body.String(), "mine") || strings.Contains(rec.Body.String(), "theirs") {
		t.Errorf("search crossed namespaces: %s", rec.Body)
	}
	for name, got := range map[string]int{
		"get":      call(http.MethodGet, "/v1/memories/theirs", "").Code,
		"history":  call(http.MethodGet, "/v1/memories/theirs/history", "").Code,
		"link":     call(http.MethodPost, "/v1/memories/theirs/links", `{"related_memory_id":"mine","relation_type":"R"}`).Code,
		"feedback": call(http.MethodPost, "/v1/memories/theirs/feedback", `{"helpful":true}`).Code,
		"update":   call(http.MethodPatch, "/v1/memories/theirs", `{"expected_version":1,"content":"x"}`).Code,
		"delete":   call(http.MethodDelete, "/v1/memories/theirs", "").Code,
	} {
		if got != http.StatusNotFound {
			t.Errorf("%s on another namespace: got %d want 404", name, got)
		}
	}
	if got := call(http.MethodPost, "/v1/memories", `{"content":"x","namespace":"team-b"}`).Code; got != http.StatusForbidden {
		t.Errorf("create in another namespace: got %d want 403", got)
	}
	if got := call(http.MethodDelete, "/v1/tenants/t-1", "").Code; got != http.StatusForbidden {
		t.Errorf("wipe by scoped credential: got %d want 403", got)
	}
	if rec := call(http.MethodPost, "/v1/memories", `{"content":"x"}`); !strings.Contains(rec.Body.String(), `"namespace":"team-a"`) {
		t.Errorf("new memory should land in the caller's namespace: %s", rec.Body)
	}
}
