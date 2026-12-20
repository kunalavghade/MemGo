package frontend

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
)

const headerTraceparent = "Traceparent"

type traceContextKey struct{}

type TraceInfo struct {
	TraceID string
	SpanID  string
	Header  string
}

func ResolveTrace(incoming string) TraceInfo {
	traceID := parseTraceID(incoming)
	if traceID == "" {
		traceID = randomHex(16)
	}
	spanID := randomHex(8)
	return TraceInfo{
		TraceID: traceID,
		SpanID:  spanID,
		Header:  "00-" + traceID + "-" + spanID + "-01",
	}
}

func WithTrace(ctx context.Context, info TraceInfo) context.Context {
	return context.WithValue(ctx, traceContextKey{}, info)
}

func TraceFromContext(ctx context.Context) (TraceInfo, bool) {
	info, ok := ctx.Value(traceContextKey{}).(TraceInfo)
	return info, ok
}

func parseTraceID(header string) string {
	parts := strings.Split(strings.TrimSpace(header), "-")
	if len(parts) != 4 {
		return ""
	}
	if len(parts[0]) != 2 || len(parts[1]) != 32 || len(parts[2]) != 16 || len(parts[3]) != 2 {
		return ""
	}
	if parts[1] == "00000000000000000000000000000000" {
		return ""
	}
	if _, err := hex.DecodeString(parts[1]); err != nil {
		return ""
	}
	if _, err := hex.DecodeString(parts[2]); err != nil {
		return ""
	}
	return strings.ToLower(parts[1])
}

func randomHex(byteLen int) string {
	raw := make([]byte, byteLen)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}
