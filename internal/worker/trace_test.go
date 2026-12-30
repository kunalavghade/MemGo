package worker_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/telemetry"
	"github.com/kunalavghade/MemGo/internal/worker"
)

type outcomeRecorder struct {
	mu       sync.Mutex
	outcomes []string
	done     chan struct{}
}

func (o *outcomeRecorder) RecordTask(_ string, outcome string, _ time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.outcomes = append(o.outcomes, outcome)
	if outcome == "completed" {
		close(o.done)
	}
}

func TestTaskContinuesTheTraceThatQueuedIt(t *testing.T) {
	flush, err := telemetry.Setup(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = flush(context.Background()) }()

	matcher := matching.NewService(memory.NewStore())
	requestCtx, span := telemetry.Start(t.Context(), "request")
	if _, err := matcher.Enqueue(requestCtx, models.Task{ID: "traced", QueueName: models.QueueIndexing, Payload: map[string]any{"text": "tea"}}); err != nil {
		t.Fatal(err)
	}
	telemetry.End(span, nil)

	recorder := &outcomeRecorder{done: make(chan struct{})}
	runner := worker.NewRunner(matcher, worker.Options{MaxRetries: 2, BaseBackoff: time.Millisecond, Observer: recorder})
	traces := make(chan string, 2)
	runner.Register(models.QueueIndexing, func(ctx context.Context, task models.Task) error {
		traces <- telemetry.Traceparent(ctx)
		if task.RetryCount == 0 {
			return context.DeadlineExceeded
		}
		return nil
	})
	runCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_ = runner.Run(runCtx)
	}()
	select {
	case <-recorder.done:
	case <-runCtx.Done():
		t.Fatal("task never completed")
	}
	stop()
	<-finished

	const tracePrefix = len("00-") + 32
	want := telemetry.Traceparent(requestCtx)[:tracePrefix]
	for range 2 {
		if got := <-traces; !strings.HasPrefix(got, want) {
			t.Errorf("task ran in trace %q want %q", got, want)
		}
	}
	if got := strings.Join(recorder.outcomes, ","); got != "retried,completed" {
		t.Errorf("got outcomes %q want retried,completed", got)
	}
}
