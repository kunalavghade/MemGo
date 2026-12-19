package storage

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

var ErrCircuitOpen = errors.New("circuit breaker open")

type circuitState int

const (
	stateClosed circuitState = iota
	stateOpen
	stateHalfOpen
)

type CircuitBreaker struct {
	threshold int
	cooldown  time.Duration
	now       func() time.Time

	mu       sync.Mutex
	state    circuitState
	failures int
	openedAt time.Time
}

func NewCircuitBreaker(threshold int, cooldown time.Duration) *CircuitBreaker {
	if threshold <= 0 {
		threshold = 5
	}
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	return &CircuitBreaker{
		threshold: threshold,
		cooldown:  cooldown,
		now:       time.Now,
	}
}

func (cb *CircuitBreaker) Allow() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	switch cb.state {
	case stateClosed:
		return true
	case stateOpen:
		if cb.now().Sub(cb.openedAt) >= cb.cooldown {
			cb.state = stateHalfOpen
			return true
		}
		return false
	case stateHalfOpen:
		return false
	default:
		return true
	}
}

func (cb *CircuitBreaker) RecordSuccess() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failures = 0
	cb.state = stateClosed
}

func (cb *CircuitBreaker) RecordFailure() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failures++
	if cb.state == stateHalfOpen || cb.failures >= cb.threshold {
		cb.state = stateOpen
		cb.openedAt = cb.now()
	}
}

type CircuitVectorStore struct {
	inner   VectorStore
	breaker *CircuitBreaker
}

func NewCircuitVectorStore(inner VectorStore, threshold int, cooldown time.Duration) *CircuitVectorStore {
	return &CircuitVectorStore{
		inner:   inner,
		breaker: NewCircuitBreaker(threshold, cooldown),
	}
}

func (c *CircuitVectorStore) Name() string {
	return c.inner.Name()
}

func (c *CircuitVectorStore) Capabilities() Capabilities {
	return c.inner.Capabilities()
}

func (c *CircuitVectorStore) EnsureIndex(ctx context.Context, spec IndexSpec) error {
	if !c.breaker.Allow() {
		return ErrCircuitOpen
	}
	err := c.inner.EnsureIndex(ctx, spec)
	c.record(err)
	return err
}

func (c *CircuitVectorStore) UpsertBatch(ctx context.Context, spec IndexSpec, records []VectorRecord) error {
	if !c.breaker.Allow() {
		return ErrCircuitOpen
	}
	err := c.inner.UpsertBatch(ctx, spec, records)
	c.record(err)
	return err
}

func (c *CircuitVectorStore) DeleteBatch(ctx context.Context, spec IndexSpec, memoryIDs []string) error {
	if !c.breaker.Allow() {
		return ErrCircuitOpen
	}
	err := c.inner.DeleteBatch(ctx, spec, memoryIDs)
	c.record(err)
	return err
}

func (c *CircuitVectorStore) Search(ctx context.Context, spec IndexSpec, query VectorQuery) ([]models.ScoredHit, error) {
	if !c.breaker.Allow() {
		return nil, ErrCircuitOpen
	}
	hits, err := c.inner.Search(ctx, spec, query)
	c.record(err)
	return hits, err
}

func (c *CircuitVectorStore) Close() error {
	return c.inner.Close()
}

func (c *CircuitVectorStore) record(err error) {
	if err != nil {
		c.breaker.RecordFailure()
		return
	}
	c.breaker.RecordSuccess()
}
