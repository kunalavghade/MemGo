package frontend

import (
	"context"
	"errors"
	"time"
)

const maxPendingQueryEmbeddings = 64

var (
	errEmbedderBusy    = errors.New("too many query embeddings in flight")
	errEmbedderSlow    = errors.New("query embedding is taking too long")
	errEmbedderInvalid = errors.New("embedder returned no usable vector")
)

type embedOutcome struct {
	vector []float32
	err    error
}

type queryEmbedder struct {
	inner    QueryEmbedder
	patience time.Duration
	timeout  time.Duration
	slots    chan struct{}
}

func newQueryEmbedder(inner QueryEmbedder, patience time.Duration, timeout time.Duration) *queryEmbedder {
	return &queryEmbedder{
		inner:    inner,
		patience: patience,
		timeout:  timeout,
		slots:    make(chan struct{}, maxPendingQueryEmbeddings),
	}
}

func (q *queryEmbedder) start(ctx context.Context, query string) <-chan embedOutcome {
	outcome := make(chan embedOutcome, 1)
	select {
	case q.slots <- struct{}{}:
	default:
		outcome <- embedOutcome{err: errEmbedderBusy}
		return outcome
	}
	go func() {
		defer func() { <-q.slots }()
		embedCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), q.timeout)
		defer cancel()
		vectors, err := q.inner.EmbedBatch(embedCtx, []string{query})
		if err == nil && (len(vectors) != 1 || len(vectors[0]) == 0) {
			err = errEmbedderInvalid
		}
		if err != nil {
			outcome <- embedOutcome{err: err}
			return
		}
		outcome <- embedOutcome{vector: vectors[0]}
	}()
	return outcome
}

func (q *queryEmbedder) await(ctx context.Context, pending <-chan embedOutcome) ([]float32, error) {
	timer := time.NewTimer(q.patience)
	defer timer.Stop()
	select {
	case outcome := <-pending:
		return outcome.vector, outcome.err
	case <-timer.C:
		return nil, errEmbedderSlow
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
