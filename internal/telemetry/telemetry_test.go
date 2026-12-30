package telemetry_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kunalavghade/MemGo/internal/telemetry"
)

const incoming = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func TestSpansContinueAnIncomingTrace(t *testing.T) {
	shutdown, err := telemetry.Setup(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	ctx, span := telemetry.Start(telemetry.Continue(context.Background(), incoming), "work")
	defer telemetry.End(span, nil)
	got := telemetry.Traceparent(ctx)
	if !strings.HasPrefix(got, incoming[:36]) || got == incoming {
		t.Fatalf("got %q want the same trace with a new span", got)
	}

	fresh, freshSpan := telemetry.Start(telemetry.Continue(context.Background(), "nonsense"), "work")
	defer telemetry.End(freshSpan, nil)
	if got := telemetry.Traceparent(fresh); len(got) != len(incoming) || strings.HasPrefix(got, incoming[:36]) {
		t.Fatalf("got %q want a new trace", got)
	}
}
