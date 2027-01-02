package frontend_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/redact"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

func newLimitsServer(t *testing.T, store *memory.Store, masker *redact.Masker) func(method string, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store, Lexical: lexicalAdapter{store: store}, History: history.NewService(store), Matching: matching.NewService(store), Masker: masker,
	})
	t.Cleanup(srv.Close)
	return func(method string, path string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Tenant-ID", "t-1")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
}

func TestQuotaStopsNewMemoriesUntilOneIsDeleted(t *testing.T) {
	store := memory.NewStore()
	quotas, err := models.ParseQuotas(100, "t-1:2")
	if err != nil {
		t.Fatal(err)
	}
	store.SetQuotas(quotas)
	call := newLimitsServer(t, store, nil)

	var created struct {
		Memory models.Memory `json:"memory"`
	}
	for i, want := range []int{http.StatusCreated, http.StatusCreated, http.StatusInsufficientStorage} {
		rec := call(http.MethodPost, "/v1/memories", `{"content":"tea"}`)
		if rec.Code != want {
			t.Fatalf("create %d: got %d want %d", i+1, rec.Code, want)
		}
		if i == 0 {
			if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Memory.ID == "" {
				t.Fatalf("reading created memory: %v %s", err, rec.Body)
			}
		}
	}
	if body := call(http.MethodGet, "/v1/tenants/t-1/usage", "").Body.String(); !strings.Contains(body, `"memories":2,"memory_limit":2`) {
		t.Fatalf("unexpected usage: %s", body)
	}
	if got := call(http.MethodDelete, "/v1/memories/"+created.Memory.ID, "").Code; got != http.StatusOK {
		t.Fatalf("delete: got %d", got)
	}
	if got := call(http.MethodPost, "/v1/memories", `{"content":"tea"}`).Code; got != http.StatusCreated {
		t.Fatalf("create after delete: got %d want 201", got)
	}
}

func TestPersonalDataIsMaskedBeforeItIsStored(t *testing.T) {
	store := memory.NewStore()
	call := newLimitsServer(t, store, redact.NewMasker())

	created := call(http.MethodPost, "/v1/memories", `{"content":"mail jane@example.com"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	if got := call(http.MethodPost, "/v1/memories/extract", `{"text":"mail jane@example.com"}`).Code; got != http.StatusAccepted {
		t.Fatalf("extract: got %d", got)
	}
	task, err := matching.NewService(store).Poll(t.Context(), models.QueueExtraction)
	if err != nil {
		t.Fatal(err)
	}
	if task.Payload["text"] != "mail [EMAIL]" {
		t.Fatalf("queued text was not masked: %v", task.Payload["text"])
	}
	if !strings.Contains(created.Body.String(), "mail [EMAIL]") || strings.Contains(created.Body.String(), "jane@") {
		t.Fatalf("stored text was not masked: %s", created.Body)
	}
}

type rejectingStore struct{ *memory.Store }

type malformedUUID struct{}

func (malformedUUID) Error() string    { return "invalid input syntax for type uuid" }
func (malformedUUID) SQLState() string { return "22P02" }

func (rejectingStore) GetByID(context.Context, string, string) (models.Memory, error) {
	return models.Memory{}, fmt.Errorf("loading memory: %w", malformedUUID{})
}

func TestMalformedIDIsTheCallersMistake(t *testing.T) {
	srv := frontend.NewServer(frontend.Dependencies{Metadata: rejectingStore{memory.NewStore()}})
	t.Cleanup(srv.Close)
	req := httptest.NewRequest(http.MethodGet, "/v1/memories/not-a-uuid", nil)
	req.Header.Set("X-Tenant-ID", "acme")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got status %d body=%s want 400", rec.Code, rec.Body.String())
	}
}
