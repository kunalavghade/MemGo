package frontend

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

type Metrics struct {
	mu             sync.Mutex
	requestsByKey  map[string]*atomic.Int64
	durationMsSum  atomic.Int64
	durationCount  atomic.Int64
	searchDegraded atomic.Int64
}

func NewMetrics() *Metrics {
	return &Metrics{
		requestsByKey: make(map[string]*atomic.Int64),
	}
}

func (m *Metrics) RecordRequest(route string, status int, durationMs int64) {
	key := fmt.Sprintf("%s|%d", route, status)
	m.mu.Lock()
	counter, ok := m.requestsByKey[key]
	if !ok {
		counter = &atomic.Int64{}
		m.requestsByKey[key] = counter
	}
	m.mu.Unlock()
	counter.Add(1)
	m.durationMsSum.Add(durationMs)
	m.durationCount.Add(1)
}

func (m *Metrics) RecordSearchDegraded(count int) {
	if count > 0 {
		m.searchDegraded.Add(int64(count))
	}
}

func (m *Metrics) WritePrometheus(w http.ResponseWriter, waitersByQueue map[string]int) {
	var b strings.Builder
	b.WriteString("# TYPE memgo_http_requests_total counter\n")

	m.mu.Lock()
	keys := make([]string, 0, len(m.requestsByKey))
	for k := range m.requestsByKey {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		parts := strings.SplitN(k, "|", 2)
		route := parts[0]
		status := ""
		if len(parts) == 2 {
			status = parts[1]
		}
		fmt.Fprintf(&b, "memgo_http_requests_total{route=%q,status=%q} %d\n", route, status, m.requestsByKey[k].Load())
	}
	m.mu.Unlock()

	b.WriteString("# TYPE memgo_http_request_duration_ms_sum counter\n")
	fmt.Fprintf(&b, "memgo_http_request_duration_ms_sum %d\n", m.durationMsSum.Load())
	b.WriteString("# TYPE memgo_http_request_duration_ms_count counter\n")
	fmt.Fprintf(&b, "memgo_http_request_duration_ms_count %d\n", m.durationCount.Load())
	b.WriteString("# TYPE memgo_search_degraded_total counter\n")
	fmt.Fprintf(&b, "memgo_search_degraded_total %d\n", m.searchDegraded.Load())

	if len(waitersByQueue) > 0 {
		b.WriteString("# TYPE memgo_matching_waiters gauge\n")
		queues := make([]string, 0, len(waitersByQueue))
		for q := range waitersByQueue {
			queues = append(queues, q)
		}
		slices.Sort(queues)
		for _, q := range queues {
			fmt.Fprintf(&b, "memgo_matching_waiters{queue=%q} %d\n", q, waitersByQueue[q])
		}
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}
