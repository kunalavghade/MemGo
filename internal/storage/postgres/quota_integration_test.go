//go:build integration

package postgres

import (
	"errors"
	"sync"
	"testing"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/models"
)

func TestIntegrationQuotaHoldsUnderConcurrentWrites(t *testing.T) {
	store := openIntegrationStore(t)
	const limit, writers = 5, 20
	store.SetQuotas(models.Quotas{Default: limit})
	tenantID := testUUID()
	service := history.NewService(store)

	var wg sync.WaitGroup
	results := make(chan error, writers)
	for range writers {
		wg.Go(func() {
			_, err := service.Commit(t.Context(), history.CommitRequest{Changes: []history.ChangeRequest{{
				EventType: models.EventMemoryCreated,
				Memory:    models.Memory{ID: testUUID(), TenantID: tenantID, MemoryType: models.MemoryTypeSemantic, Content: "tea"},
			}}})
			results <- err
		})
	}
	wg.Wait()
	close(results)

	saved := 0
	for err := range results {
		if err == nil {
			saved++
			continue
		}
		if !errors.Is(err, models.ErrQuotaExceeded) || !errors.Is(err, models.ErrNonRetryable) {
			t.Fatalf("got %v want ErrQuotaExceeded", err)
		}
	}
	usage, err := store.TenantUsage(t.Context(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	if saved != limit || usage.Memories != limit || usage.MemoryLimit != limit {
		t.Fatalf("saved %d, usage %+v, want exactly %d", saved, usage, limit)
	}
}

func TestIntegrationQueueDepths(t *testing.T) {
	store := openIntegrationStore(t)
	queue := "depth-" + testUUID()
	for range 3 {
		if err := store.Enqueue(t.Context(), models.Task{ID: testUUID(), QueueName: queue, Status: models.TaskStatusPending}); err != nil {
			t.Fatal(err)
		}
	}
	depths, err := store.QueueDepths(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, depth := range depths {
		if depth.Queue == queue {
			if depth.Status != models.TaskStatusPending || depth.Tasks != 3 {
				t.Fatalf("got %+v want 3 pending", depth)
			}
			return
		}
	}
	t.Fatalf("queue %s is missing from %+v", queue, depths)
}
