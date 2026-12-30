package postgres

import (
	"errors"
	"strings"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

func TestFormatVector(t *testing.T) {
	cases := []struct {
		name   string
		values []float32
		want   string
	}{
		{name: "empty", values: nil, want: "[]"},
		{name: "single", values: []float32{0.5}, want: "[0.5]"},
		{name: "multiple", values: []float32{1, -0.25, 0.75}, want: "[1,-0.25,0.75]"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatVector(tc.values); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestBuildHNSWIndexSQL(t *testing.T) {
	cases := []struct {
		name    string
		spec    storage.IndexSpec
		wantOp  string
		wantErr bool
	}{
		{
			name:   "cosine index",
			spec:   storage.IndexSpec{ModelID: "bge-small-en-v1.5", Dimensions: 384, Metric: storage.MetricCosine},
			wantOp: "halfvec_cosine_ops",
		},
		{
			name:   "dot product index",
			spec:   storage.IndexSpec{ModelID: "text-embedding-3-small", Dimensions: 1536, Metric: storage.MetricDot},
			wantOp: "halfvec_ip_ops",
		},
		{
			name:   "l2 index",
			spec:   storage.IndexSpec{ModelID: "nomic/embed:v1", Dimensions: 768, Metric: storage.MetricL2},
			wantOp: "halfvec_l2_ops",
		},
		{
			name:    "rejects injection in model id",
			spec:    storage.IndexSpec{ModelID: "bad'; DROP TABLE memories;--", Dimensions: 384, Metric: storage.MetricCosine},
			wantErr: true,
		},
		{
			name:    "rejects invalid dimensions",
			spec:    storage.IndexSpec{ModelID: "bge-small", Dimensions: 0, Metric: storage.MetricCosine},
			wantErr: true,
		},
		{
			name:    "rejects dimensions pgvector cannot index",
			spec:    storage.IndexSpec{ModelID: "bge-small", Dimensions: 4001, Metric: storage.MetricCosine},
			wantErr: true,
		},
		{
			name:    "rejects unsupported metric",
			spec:    storage.IndexSpec{ModelID: "bge-small", Dimensions: 384, Metric: "manhattan"},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, query, err := buildHNSWIndexSQL(tc.spec)
			if tc.wantErr {
				if !errors.Is(err, models.ErrInvalidInput) {
					t.Fatalf("got error %v want ErrInvalidInput", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(query, tc.wantOp) {
				t.Fatalf("query %q missing operator class %q", query, tc.wantOp)
			}
			if !strings.Contains(query, "WHERE model_id = '"+tc.spec.ModelID+"'") {
				t.Fatalf("query %q missing model filter", query)
			}
		})
	}
}

func TestDistanceOperatorCastsDimensions(t *testing.T) {
	op, score := distanceOperator(storage.MetricCosine, 384)
	if op != "<=>" {
		t.Fatalf("got op %q want <=>", op)
	}
	if !strings.Contains(score, "halfvec(384)") {
		t.Fatalf("score expr %q missing dimension cast", score)
	}
}
