package listcore

import (
	"sync"
	"time"
)

// Limiter is an in-process sliding-window rate limiter. It is per instance
// (the deployment is a single replica), and refused hits are not recorded, so
// hammering a limit does not extend it.
type Limiter struct {
	mu        sync.Mutex
	now       func() time.Time
	hits      map[string][]time.Time
	longest   time.Duration
	lastSweep time.Time
}

const sweepEvery = time.Minute

func NewLimiter(now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{now: now, hits: map[string][]time.Time{}}
}

// Allow records a hit for key and reports whether it is within max hits per
// window.
func (l *Limiter) Allow(key string, max int, per time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if per > l.longest {
		l.longest = per
	}
	l.sweep(now)
	cutoff := now.Add(-per)
	h := l.hits[key]
	i := 0
	for i < len(h) && !h[i].After(cutoff) {
		i++
	}
	h = h[i:]
	if len(h) >= max {
		l.hits[key] = h
		return false
	}
	l.hits[key] = append(h, now)
	return true
}

// sweep drops keys whose newest hit is older than the longest window seen.
func (l *Limiter) sweep(now time.Time) {
	if now.Sub(l.lastSweep) < sweepEvery {
		return
	}
	l.lastSweep = now
	cutoff := now.Add(-l.longest)
	for k, h := range l.hits {
		if len(h) == 0 || !h[len(h)-1].After(cutoff) {
			delete(l.hits, k)
		}
	}
}

// Len is the number of keys held (for tests).
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.hits)
}
