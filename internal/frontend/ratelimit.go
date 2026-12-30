package frontend

import (
	"sync"
	"time"
)

const idleBucketTTL = time.Minute

type bucket struct {
	tokens     float64
	lastRefill time.Time
}

type RateLimiter struct {
	rps   float64
	burst float64
	now   func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
	sweptAt time.Time
}

func NewRateLimiter(rps int) *RateLimiter {
	if rps <= 0 {
		return nil
	}
	return &RateLimiter{
		rps:     float64(rps),
		burst:   float64(max(rps*2, 1)),
		now:     time.Now,
		buckets: make(map[string]*bucket),
	}
}

func (rl *RateLimiter) Allow(key string) bool {
	if rl == nil {
		return true
	}
	if key == "" {
		key = "default"
	}

	now := rl.now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.dropIdleBucketsLocked(now)

	b, ok := rl.buckets[key]
	if !ok {
		rl.buckets[key] = &bucket{tokens: rl.burst - 1, lastRefill: now}
		return true
	}

	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens = min(rl.burst, b.tokens+elapsed*rl.rps)
		b.lastRefill = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (rl *RateLimiter) dropIdleBucketsLocked(now time.Time) {
	if now.Sub(rl.sweptAt) < idleBucketTTL {
		return
	}
	rl.sweptAt = now
	for key, b := range rl.buckets {
		if now.Sub(b.lastRefill) >= idleBucketTTL {
			delete(rl.buckets, key)
		}
	}
}
