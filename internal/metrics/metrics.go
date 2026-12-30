package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/kunalavghade/MemGo/internal/models"
)

var (
	requestBucketsMs = []float64{1, 2.5, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}
	taskBucketsMs    = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 5000, 15000, 60000, 300000}
)

type Metrics struct {
	registry     *prometheus.Registry
	requests     *prometheus.CounterVec
	latency      prometheus.Histogram
	degraded     prometheus.Counter
	tasks        *prometheus.CounterVec
	taskDuration *prometheus.HistogramVec
}

func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "memgo_http_requests_total", Help: "HTTP requests by route and status.",
		}, []string{"route", "status"}),
		latency: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "memgo_http_request_duration_ms", Help: "HTTP request duration in milliseconds.", Buckets: requestBucketsMs,
		}),
		degraded: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "memgo_search_degraded_total", Help: "Stores that failed or timed out during searches.",
		}),
		tasks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "memgo_tasks_total", Help: "Finished task attempts by queue and outcome.",
		}, []string{"queue", "outcome"}),
		taskDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "memgo_task_duration_ms", Help: "Task attempt duration in milliseconds.", Buckets: taskBucketsMs,
		}, []string{"queue"}),
	}
	m.registry.MustRegister(m.requests, m.latency, m.degraded, m.tasks, m.taskDuration,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

func (m *Metrics) RecordRequest(route string, status int, duration time.Duration) {
	m.requests.WithLabelValues(route, strconv.Itoa(status)).Inc()
	m.latency.Observe(milliseconds(duration))
}

func (m *Metrics) RecordSearchDegraded(count int) {
	m.degraded.Add(float64(count))
}

func (m *Metrics) RecordTask(queue string, outcome string, duration time.Duration) {
	m.tasks.WithLabelValues(queue, outcome).Inc()
	m.taskDuration.WithLabelValues(queue).Observe(milliseconds(duration))
}

func (m *Metrics) WatchQueues(reader QueueReader) {
	m.registry.MustRegister(&queueCollector{reader: reader})
}

func (m *Metrics) WatchWaiters(counter WaiterCounter) {
	for _, queue := range models.Queues() {
		m.registry.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "memgo_matching_waiters", Help: "Workers waiting for a task by queue.", ConstLabels: prometheus.Labels{"queue": queue},
		}, func() float64 { return float64(counter.WaiterCount(queue)) }))
	}
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

func milliseconds(duration time.Duration) float64 {
	return float64(duration) / float64(time.Millisecond)
}
