package worker

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

func TestPollBackoffGrowsToALimit(t *testing.T) {
	cases := map[int]time.Duration{
		1:    100 * time.Millisecond,
		2:    200 * time.Millisecond,
		4:    800 * time.Millisecond,
		7:    maxPollBackoff,
		5000: maxPollBackoff,
	}
	for failures, want := range cases {
		if got := pollBackoff(100*time.Millisecond, failures); got != want {
			t.Errorf("failures=%d got %s want %s", failures, got, want)
		}
	}
}

func TestOnlyLastingPollFailuresAreErrors(t *testing.T) {
	if got := pollFailureLevel(1); got != slog.LevelWarn {
		t.Errorf("first failure logged at %s", got)
	}
	if got := pollFailureLevel(briefPollFailures + 1); got != slog.LevelError {
		t.Errorf("lasting failure logged at %s", got)
	}
}

type flakyQueue struct {
	*memory.Store
	failures atomic.Int32
	polls    atomic.Int32
}

func (q *flakyQueue) ClaimNext(ctx context.Context, queueName string, lease time.Duration) (models.Task, error) {
	q.polls.Add(1)
	if q.failures.Add(-1) >= 0 {
		return models.Task{}, errors.New("connection refused")
	}
	return q.Store.ClaimNext(ctx, queueName, lease)
}

type logBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *logBuffer) Write(line []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(line)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

func TestIdleQueueRecoversAfterAnOutage(t *testing.T) {
	queue := &flakyQueue{Store: memory.NewStore()}
	queue.failures.Store(3)
	logs := &logBuffer{}
	runner := NewRunner(matching.NewService(queue), Options{
		PollTimeout: 20 * time.Millisecond, BaseBackoff: time.Millisecond, Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	runner.Register("idle", func(context.Context, models.Task) error { return nil })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(logs.String(), "poll recovered") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if got := strings.Count(logs.String(), "poll recovered"); got != 1 {
		t.Fatalf("got %d recovery messages want 1, polls=%d logs:\n%s", got, queue.polls.Load(), logs.String())
	}
}
