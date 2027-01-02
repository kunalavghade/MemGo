package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/telemetry"
)

const (
	ackTimeout             = 5 * time.Second
	leaseRenewalsPerPeriod = 3
	maxPollBackoff         = 5 * time.Second
	briefPollFailures      = 5

	outcomeCompleted   = "completed"
	outcomeFailed      = "failed"
	outcomeRetried     = "retried"
	outcomeInterrupted = "interrupted"
)

type TaskObserver interface {
	RecordTask(queue string, outcome string, duration time.Duration)
}

type Handler func(ctx context.Context, task models.Task) error

type Options struct {
	Concurrency int
	PollTimeout time.Duration
	MaxRetries  int
	BaseBackoff time.Duration
	Logger      *slog.Logger
	Observer    TaskObserver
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
	failures := 0
	for {
		if ctx.Err() != nil {
			return
		}

		pollCtx, cancel := context.WithTimeout(ctx, r.opts.PollTimeout)
		task, err := r.matching.Poll(pollCtx, queueName)
		cancel()

		if ctx.Err() != nil && err != nil {
			return
		}
		isIdle := errors.Is(err, context.DeadlineExceeded)
		if err != nil && !isIdle {
			failures++
			delay := pollBackoff(r.opts.BaseBackoff, failures)
			r.opts.Logger.Log(ctx, pollFailureLevel(failures), "poll failed, retrying", "queue", queueName, "attempt", failures, "retry_in", delay.String(), "error", err)
			if !sleepWithContext(ctx, delay) {
				return
			}
			continue
		}
		if failures > 0 {
			r.opts.Logger.Info("poll recovered", "queue", queueName, "failed_attempts", failures)
			failures = 0
		}
		if isIdle {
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

func pollBackoff(base time.Duration, failures int) time.Duration {
	delay := base
	for range failures - 1 {
		if delay >= maxPollBackoff {
			break
		}
		delay *= 2
	}
	return min(delay, maxPollBackoff)
}

func pollFailureLevel(failures int) slog.Level {
	if failures <= briefPollFailures {
		return slog.LevelWarn
	}
	return slog.LevelError
}

func (r *Runner) execute(ctx context.Context, taskCtx context.Context, task models.Task, handler Handler) {
	start := time.Now()
	spanCtx, span := telemetry.Start(telemetry.Continue(taskCtx, task.Traceparent()), "task "+task.QueueName,
		attribute.String("memgo.task_id", task.ID), attribute.Int("memgo.retry", task.RetryCount))
	err := handler(spanCtx, task)
	telemetry.End(span, err)
	outcome := r.settle(ctx, task, err)
	if r.opts.Observer != nil {
		r.opts.Observer.RecordTask(task.QueueName, outcome, time.Since(start))
	}
}

func (r *Runner) settle(ctx context.Context, task models.Task, err error) string {
	if err == nil {
		r.complete(ctx, task)
		return outcomeCompleted
	}
	if ctx.Err() != nil {
		r.requeue(ctx, task, task.RetryCount, time.Now().UTC())
		return outcomeInterrupted
	}
	if errors.Is(err, models.ErrNonRetryable) || task.RetryCount >= r.opts.MaxRetries {
		r.fail(ctx, task, err)
		return outcomeFailed
	}

	nextRetry := task.RetryCount + 1
	delay := r.opts.BaseBackoff * time.Duration(1<<(nextRetry-1))
	r.requeue(ctx, task, nextRetry, time.Now().UTC().Add(delay))
	return outcomeRetried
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
