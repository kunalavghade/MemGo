package metrics_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/metrics"
	"github.com/kunalavghade/MemGo/internal/models"
)

type fixedQueues []models.QueueDepth

func (q fixedQueues) QueueDepths(context.Context) ([]models.QueueDepth, error) { return q, nil }

func TestHandlerExposesRecordedValues(t *testing.T) {
	m := metrics.New()
	m.RecordRequest("GET /healthz", 200, 7*time.Millisecond)
	m.RecordTask(models.QueueIndexing, "completed", time.Second)
	m.WatchQueues(fixedQueues{{Queue: models.QueueIndexing, Status: models.TaskStatusPending, Tasks: 42}})

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	for _, line := range []string{
		`memgo_http_requests_total{route="GET /healthz",status="200"} 1`,
		`memgo_http_request_duration_ms_sum 7`,
		`memgo_tasks_total{outcome="completed",queue="indexing_queue"} 1`,
		`memgo_queue_tasks{queue="indexing_queue",status="PENDING"} 42`,
		`memgo_queue_tasks{queue="conflict_queue",status="PENDING"} 0`,
	} {
		if !strings.Contains(rec.Body.String(), line) {
			t.Errorf("missing %q", line)
		}
	}
}
