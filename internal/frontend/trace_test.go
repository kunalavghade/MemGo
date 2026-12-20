package frontend

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveTrace(t *testing.T) {
	t.Run("preserves valid incoming trace id with new span id", func(t *testing.T) {
		incoming := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
		info := ResolveTrace(incoming)
		if info.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
			t.Fatalf("got trace id %q", info.TraceID)
		}
		if info.SpanID == "00f067aa0ba902b7" || len(info.SpanID) != 16 {
			t.Fatalf("expected new 16-hex span id, got %q", info.SpanID)
		}
		if !strings.HasPrefix(info.Header, "00-"+info.TraceID+"-"+info.SpanID+"-01") {
			t.Fatalf("unexpected traceparent header %q", info.Header)
		}
	})

	t.Run("mints trace id when missing or invalid", func(t *testing.T) {
		for _, bad := range []string{"", "bad-header", "00-00000000000000000000000000000000-00f067aa0ba902b7-01"} {
			info := ResolveTrace(bad)
			if len(info.TraceID) != 32 || len(info.SpanID) != 16 {
				t.Fatalf("expected valid generated trace for %q, got %+v", bad, info)
			}
		}
	})

	t.Run("context round trip", func(t *testing.T) {
		info := ResolveTrace("")
		ctx := WithTrace(context.Background(), info)
		got, ok := TraceFromContext(ctx)
		if !ok || got.TraceID != info.TraceID {
			t.Fatalf("unexpected context trace: %+v ok=%v", got, ok)
		}
	})
}

func TestServerEchoesTraceparent(t *testing.T) {
	srv := NewServer(Dependencies{})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set(headerTraceparent, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	got := rec.Header().Get(headerTraceparent)
	if !strings.HasPrefix(got, "00-4bf92f3577b34da6a3ce929d0e0e4736-") {
		t.Fatalf("expected echoed traceparent keeping trace id, got %q", got)
	}
}
