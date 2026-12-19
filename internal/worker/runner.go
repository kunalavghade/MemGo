package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
)

type Handler func(ctx context.Context, task models.Task) error

type Options struct {
	Concurrency int
	PollTimeout time.Duration
	MaxRetries  int
	BaseBackoff time.Duration
	Logger      *slog.Logger
}

type Runner struct {
	matching *matching.Service
	handlers map[string]Handler
	opts     Options
}

func NewRunner(matcher *matching.Service, opts Options) *Runner {
	if opts.Concurrency < 1 {
		opts.Concurrency = 1
	}
	if opts.PollTimeout <= 0 {
		opts.PollTimeout = 30 * time.Second
	}
	if opts.MaxRetries < 0 {
		opts.MaxRetries = 0
	}
	if opts.BaseBackoff <= 0 {
		opts.BaseBackoff = 100 * time.Millisecond
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Runner{
		matching: matcher,
		handlers: make(map[string]Handler),
		opts:     opts,
	}
}

func (r *Runner) Register(queueName string, handler Handler) {
	r.handlers[queueName] = handler
}

func (r *Runner) Run(ctx context.Context) error {
	if len(r.handlers) == 0 {
		return nil
	}

	sem := make(chan struct{}, r.opts.Concurrency)
	var wg sync.WaitGroup

	for queueName, handler := range r.handlers {
		wg.Add(1)
		go func(q string, h Handler) {
			defer wg.Done()
			r.pollLoop(ctx, q, h, sem, &wg)
		}(queueName, handler)
	}

	<-ctx.Done()
	wg.Wait()
	return nil
}

func (r *Runner) pollLoop(ctx context.Context, queueName string, handler Handler, sem chan struct{}, wg *sync.WaitGroup) {
	for {
		if ctx.Err() != nil {
			return
		}

		pollCtx, cancel := context.WithTimeout(ctx, r.opts.PollTimeout)
		task, err := r.matching.Poll(pollCtx, queueName)
		cancel()

		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			r.opts.Logger.Error("poll failed", "queue", queueName, "error", err)
			if !sleepWithContext(ctx, r.opts.BaseBackoff) {
				return
			}
			continue
		}

		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			_ = r.matching.Requeue(context.Background(), task.ID, task.RetryCount, time.Now().UTC())
			return
		}

		wg.Add(1)
		go func(t models.Task) {
			defer wg.Done()
			defer func() { <-sem }()
			r.execute(ctx, t, handler)
		}(task)
	}
}

func (r *Runner) execute(ctx context.Context, task models.Task, handler Handler) {
	err := handler(ctx, task)
	if err == nil {
		ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if completeErr := r.matching.Complete(ackCtx, task.ID); completeErr != nil {
			r.opts.Logger.Error("complete task failed", "task_id", task.ID, "queue", task.QueueName, "error", completeErr)
		}
		return
	}

	canRetry := !errors.Is(err, models.ErrNonRetryable) && task.RetryCount < r.opts.MaxRetries
	if !canRetry {
		r.opts.Logger.Error("task failed permanently", "task_id", task.ID, "queue", task.QueueName, "retries", task.RetryCount, "error", err)
		return
	}

	nextRetry := task.RetryCount + 1
	delay := r.opts.BaseBackoff * time.Duration(1<<(nextRetry-1))
	availableAt := time.Now().UTC().Add(delay)
	requeueCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if requeueErr := r.matching.Requeue(requeueCtx, task.ID, nextRetry, availableAt); requeueErr != nil {
		r.opts.Logger.Error("requeue task failed", "task_id", task.ID, "queue", task.QueueName, "error", requeueErr)
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
