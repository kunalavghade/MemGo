package frontend

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

const (
	accessFlushInterval = time.Second
	accessFlushTimeout  = 5 * time.Second
	maxTrackedAccesses  = 10000
)

type AccessRecorder interface {
	RecordAccess(ctx context.Context, tenantID string, hitsByID map[string]int64) error
}

type accessTracker struct {
	recorder AccessRecorder
	logger   *slog.Logger

	mu      sync.Mutex
	pending map[string]map[string]int64
	tracked int

	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

func newAccessTracker(recorder AccessRecorder, logger *slog.Logger) *accessTracker {
	t := &accessTracker{
		recorder: recorder,
		logger:   logger,
		pending:  make(map[string]map[string]int64),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	go t.run()
	return t
}

func (t *accessTracker) track(tenantID string, memoryIDs []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	hitsByID, ok := t.pending[tenantID]
	if !ok {
		hitsByID = make(map[string]int64, len(memoryIDs))
		t.pending[tenantID] = hitsByID
	}
	for _, id := range memoryIDs {
		if _, seen := hitsByID[id]; !seen {
			if t.tracked >= maxTrackedAccesses {
				continue
			}
			t.tracked++
		}
		hitsByID[id]++
	}
}

func (t *accessTracker) run() {
	defer close(t.done)
	ticker := time.NewTicker(accessFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			t.flush()
		case <-t.stop:
			t.flush()
			return
		}
	}
}

func (t *accessTracker) flush() {
	t.mu.Lock()
	batch := t.pending
	t.pending = make(map[string]map[string]int64)
	t.tracked = 0
	t.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), accessFlushTimeout)
	defer cancel()
	for tenantID, hitsByID := range batch {
		if err := t.recorder.RecordAccess(ctx, tenantID, hitsByID); err != nil {
			t.logger.Warn("recording memory access failed", "tenant_id", tenantID, "memories", len(hitsByID), "error", err)
		}
	}
}

func (t *accessTracker) close() {
	t.stopOnce.Do(func() { close(t.stop) })
	<-t.done
}
