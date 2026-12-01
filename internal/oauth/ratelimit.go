package oauth

import (
	"math"
	"sync"
	"time"
)

// Limiter is an in-memory token bucket per key (client IP). Callers decide
// which events consume tokens (every registration; failed token requests).
type Limiter struct {
	mu       sync.Mutex
	capacity float64
	every    time.Duration
	buckets  map[string]*bucket
	now      func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

const maxBuckets = 10000

// NewLimiter allows capacity events in a burst, refilling one per every.
// A capacity of 0 allows nothing.
func NewLimiter(capacity int, every time.Duration) *Limiter {
	if every <= 0 {
		every = time.Second
	}
	return &Limiter{capacity: float64(capacity), every: every, buckets: map[string]*bucket{}, now: time.Now}
}

func (l *Limiter) refill(key string) *bucket {
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxBuckets {
			for k, ob := range l.buckets {
				if ob.tokens+float64(now.Sub(ob.last))/float64(l.every) >= l.capacity {
					delete(l.buckets, k)
				}
			}
		}
		b = &bucket{tokens: l.capacity, last: now}
		l.buckets[key] = b
		return b
	}
	b.tokens = math.Min(l.capacity, b.tokens+float64(now.Sub(b.last))/float64(l.every))
	b.last = now
	return b
}

// Allow reports whether key may proceed, and if not, how long to wait.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.refill(key)
	if b.tokens >= 1 {
		return true, 0
	}
	if l.capacity < 1 {
		return false, time.Hour
	}
	return false, time.Duration((1 - b.tokens) * float64(l.every))
}

// Take consumes a token for key.
func (l *Limiter) Take(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.refill(key)
	b.tokens = math.Max(0, b.tokens-1)
}
