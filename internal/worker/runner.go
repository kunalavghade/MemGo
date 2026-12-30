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

const (
	ackTimeout = 5 * time.Second
	// leaseRenewalsPerPeriod leaves room for two missed renewals before a lease expires.
	leaseRenewalsPerPeriod = 3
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

	wg.Add(1)
	go func() {
		defer wg.Done()
		r.reclaimLoop(ctx)
	}()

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

		taskCtx, release := r.holdLease(ctx, task)
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			release()
			r.requeue(ctx, task, task.RetryCount, time.Now().UTC())
			return
		}

		wg.Add(1)
		go func(t models.Task) {
			defer wg.Done()
			defer func() { <-sem }()
			defer release()
			r.execute(ctx, taskCtx, t, handler)
		}(task)
	}
}

func (r *Runner) execute(ctx context.Context, taskCtx context.Context, task models.Task, handler Handler) {
	err := handler(taskCtx, task)
	if err == nil {
		r.complete(ctx, task)
		return
	}
	if ctx.Err() != nil {
		r.requeue(ctx, task, task.RetryCount, time.Now().UTC())
		return
	}
	if errors.Is(err, models.ErrNonRetryable) || task.RetryCount >= r.opts.MaxRetries {
		r.fail(ctx, task, err)
		return
	}

	nextRetry := task.RetryCount + 1
	delay := r.opts.BaseBackoff * time.Duration(1<<(nextRetry-1))
	r.requeue(ctx, task, nextRetry, time.Now().UTC().Add(delay))
}

func (r *Runner) complete(ctx context.Context, task models.Task) {
	ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ackTimeout)
	defer cancel()
	if err := r.matching.Complete(ackCtx, task.ID); err != nil {
		r.opts.Logger.Error("complete task failed", "task_id", task.ID, "queue", task.QueueName, "error", err)
	}
}

func (r *Runner) fail(ctx context.Context, task models.Task, cause error) {
	r.opts.Logger.Error("task failed permanently", "task_id", task.ID, "queue", task.QueueName, "retries", task.RetryCount, "error", cause)
	ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ackTimeout)
	defer cancel()
	r.logAckError("fail task failed", task, r.matching.Fail(ackCtx, task))
}

func (r *Runner) requeue(ctx context.Context, task models.Task, retryCount int, availableAt time.Time) {
	ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ackTimeout)
	defer cancel()
	r.logAckError("requeue task failed", task, r.matching.Requeue(ackCtx, task, retryCount, availableAt))
}

func (r *Runner) logAckError(message string, task models.Task, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, models.ErrTaskLost) {
		r.opts.Logger.Warn("task already finished or taken over", "task_id", task.ID, "queue", task.QueueName)
		return
	}
	r.opts.Logger.Error(message, "task_id", task.ID, "queue", task.QueueName, "error", err)
}

// holdLease renews the task's lease until release is called, cancelling the returned context if the task is lost.
func (r *Runner) holdLease(ctx context.Context, task models.Task) (context.Context, context.CancelFunc) {
	taskCtx, cancel := context.WithCancel(ctx)
	go func() {
		interval := r.matching.TaskLease() / leaseRenewalsPerPeriod
		for sleepWithContext(taskCtx, interval) {
			err := r.extendLease(taskCtx, task, interval)
			if errors.Is(err, models.ErrTaskLost) {
				cancel()
				return
			}
			if err != nil && taskCtx.Err() == nil {
				r.opts.Logger.Warn("extend task lease failed", "task_id", task.ID, "queue", task.QueueName, "error", err)
			}
		}
	}()
	return taskCtx, cancel
}

func (r *Runner) extendLease(ctx context.Context, task models.Task, timeout time.Duration) error {
	extendCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return r.matching.ExtendLease(extendCtx, task)
}

func (r *Runner) reclaimLoop(ctx context.Context) {
	for {
		r.reclaimExpired(ctx)
		if !sleepWithContext(ctx, r.matching.TaskLease()/leaseRenewalsPerPeriod) {
			return
		}
	}
}

func (r *Runner) reclaimExpired(ctx context.Context) {
	reclaimCtx, cancel := context.WithTimeout(ctx, ackTimeout)
	defer cancel()
	reclaimed, err := r.matching.ReclaimExpired(reclaimCtx, r.opts.MaxRetries)
	if err != nil {
		if ctx.Err() == nil {
			r.opts.Logger.Error("reclaim expired tasks failed", "error", err)
		}
		return
	}
	for _, task := range reclaimed {
		r.opts.Logger.Warn("reclaimed task from dead worker", "task_id", task.ID, "queue", task.QueueName, "status", task.Status, "retries", task.RetryCount)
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
