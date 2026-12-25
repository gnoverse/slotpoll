package auth

import (
	"maps"
	"sync"
	"time"
)

// Limiter allows a number of tries per key in a time window, then refuses for
// as long as the window.
type Limiter struct {
	max    int
	window time.Duration

	mu    sync.Mutex
	tries map[string]tries
}

type tries struct {
	count int
	since time.Time // first try or, once refused, the last one allowed
}

// NewLimiter returns a Limiter allowing max tries per window.
func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, tries: map[string]tries{}}
}

// Try counts a try and reports whether it is allowed. It counts before the
// caller checks anything, so parallel tries cannot exceed the limit.
func (l *Limiter) Try(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	maps.DeleteFunc(l.tries, func(_ string, t tries) bool { return now.Sub(t.since) >= l.window })
	t, ok := l.tries[key]
	if !ok {
		t.since = now
	}
	if t.count >= l.max {
		return false
	}
	t.count++
	if t.count == l.max {
		t.since = now
	}
	l.tries[key] = t
	return true
}

// Reset forgets a key's tries.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.tries, key)
}
