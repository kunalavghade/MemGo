package frontend

import (
	"testing"
	"time"
)

func TestRateLimiterTokenBucket(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	rl := NewRateLimiter(2)
	rl.now = func() time.Time { return now }

	for i := 0; i < 4; i++ {
		if !rl.Allow("t-1") {
			t.Fatalf("expected burst request %d to succeed", i)
		}
	}
	if rl.Allow("t-1") {
		t.Fatalf("expected request after burst exhaustion to be rejected")
	}
	if !rl.Allow("t-2") {
		t.Fatalf("expected separate tenant bucket to remain available")
	}

	now = now.Add(500 * time.Millisecond)
	if !rl.Allow("t-1") {
		t.Fatalf("expected refilled token to allow request")
	}
}

func TestRateLimiterDropsIdleTenants(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	rl := NewRateLimiter(2)
	rl.now = func() time.Time { return now }
	for _, tenant := range []string{"t-1", "t-2", "t-3"} {
		rl.Allow(tenant)
	}
	now = now.Add(2 * idleBucketTTL)
	rl.Allow("t-4")
	if len(rl.buckets) != 1 {
		t.Fatalf("got %d buckets want only the active tenant", len(rl.buckets))
	}
}
