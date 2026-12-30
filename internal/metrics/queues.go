package metrics

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/kunalavghade/MemGo/internal/models"
)

const (
	queueReadTimeout = 2 * time.Second
	queueReadEvery   = 5 * time.Second
)

var queueTasks = prometheus.NewDesc("memgo_queue_tasks", "Unfinished tasks by queue and status.", []string{"queue", "status"}, nil)

type QueueReader interface {
	QueueDepths(ctx context.Context) ([]models.QueueDepth, error)
}

type WaiterCounter interface {
	WaiterCount(queueName string) int
}

type queueCollector struct {
	reader QueueReader

	mu     sync.Mutex
	readAt time.Time
	depths []models.QueueDepth
}

func (c *queueCollector) Describe(out chan<- *prometheus.Desc) {
	out <- queueTasks
}

func (c *queueCollector) Collect(out chan<- prometheus.Metric) {
	for _, depth := range c.latest() {
		out <- prometheus.MustNewConstMetric(queueTasks, prometheus.GaugeValue, float64(depth.Tasks), depth.Queue, string(depth.Status))
	}
}

func (c *queueCollector) latest() []models.QueueDepth {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.readAt) < queueReadEvery {
		return c.depths
	}
	ctx, cancel := context.WithTimeout(context.Background(), queueReadTimeout)
	defer cancel()
	depths, err := c.reader.QueueDepths(ctx)
	if err != nil {
		slog.Warn("reading queue depths failed", "error", err)
		return nil
	}
	c.readAt, c.depths = time.Now(), withZeroes(depths)
	return c.depths
}

func withZeroes(depths []models.QueueDepth) []models.QueueDepth {
	known := make(map[models.QueueDepth]bool, len(depths))
	for _, depth := range depths {
		known[models.QueueDepth{Queue: depth.Queue, Status: depth.Status}] = true
	}
	for _, queue := range models.Queues() {
		for _, status := range []models.TaskStatus{models.TaskStatusPending, models.TaskStatusRunning, models.TaskStatusFailed} {
			empty := models.QueueDepth{Queue: queue, Status: status}
			if !known[empty] {
				depths = append(depths, empty)
			}
		}
	}
	return depths
}
