package auth

import (
	"math"
	"sync"
	"time"
)

// limiter is an in-memory token bucket per key, used to slow down password
// guessing. Only failed logins consume tokens.
type limiter struct {
	mu       sync.Mutex
	capacity float64
	every    time.Duration // one token is added back per interval
	buckets  map[string]*bucket
	now      func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// maxBuckets bounds memory: beyond it, full (idle) buckets are dropped.
const maxBuckets = 10000

func newLimiter(capacity int, every time.Duration) *limiter {
	return &limiter{capacity: float64(capacity), every: every, buckets: map[string]*bucket{}, now: time.Now}
}

// refill must be called with mu held.
func (l *limiter) refill(key string) *bucket {
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxBuckets {
			l.prune(now)
		}
		b = &bucket{tokens: l.capacity, last: now}
		l.buckets[key] = b
		return b
	}
	b.tokens = math.Min(l.capacity, b.tokens+float64(now.Sub(b.last))/float64(l.every))
	b.last = now
	return b
}

func (l *limiter) prune(now time.Time) {
	for k, b := range l.buckets {
		if b.tokens+float64(now.Sub(b.last))/float64(l.every) >= l.capacity {
			delete(l.buckets, k)
		}
	}
}

// allow reports whether key may attempt a login, and if not, how long until
// it may.
func (l *limiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.refill(key)
	if b.tokens >= 1 {
		return true, 0
	}
	return false, time.Duration((1 - b.tokens) * float64(l.every))
}

// fail consumes a token for key.
func (l *limiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.refill(key)
	b.tokens = math.Max(0, b.tokens-1)
}

// reset forgets key (after a successful login).
func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}
