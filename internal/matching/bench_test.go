package matching_test

import (
	"context"
	"fmt"
	"runtime"
	"testing"

	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

func BenchmarkEnqueuePersist(b *testing.B) {
	svc := matching.NewService(memory.NewStore())
	ctx := context.Background()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := svc.Enqueue(ctx, models.Task{
			ID:        fmt.Sprintf("t-%d", i),
			QueueName: models.QueueIndexing,
		})
		if err != nil {
			b.Fatalf("enqueue: %v", err)
		}
	}
}

func BenchmarkSyncMatchHandoff(b *testing.B) {
	svc := matching.NewService(memory.NewStore())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, err := svc.Poll(ctx, models.QueueIndexing); err != nil {
				return
			}
		}
	}()

	for svc.WaiterCount(models.QueueIndexing) == 0 {
		runtime.Gosched()
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := svc.Enqueue(ctx, models.Task{
			ID:        fmt.Sprintf("s-%d", i),
			QueueName: models.QueueIndexing,
		})
		if err != nil {
			b.Fatalf("enqueue: %v", err)
		}
	}
	b.StopTimer()
	cancel()
	<-done
}
