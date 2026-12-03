package auth

import (
	"sync"
	"time"
)

// attemptLimiter brakes password guessing on the admin login. It counts
// failed attempts in a sliding window, per client address and overall:
//
//   - 5 failures from one address within 15 minutes block that address;
//   - 20 failures overall within 15 minutes block everyone.
//
// The overall cap matters behind a reverse proxy, where
// every request arrives from the proxy's own address. It lives in memory:
// a restart clears it, which is fine for a brake.
type attemptLimiter struct {
	mu      sync.Mutex
	window  time.Duration
	perAddr int
	overall int
	byAddr  map[string][]time.Time
	all     []time.Time
}

func newAttemptLimiter() *attemptLimiter {
	return &attemptLimiter{window: 15 * time.Minute, perAddr: 5, overall: 20, byAddr: map[string][]time.Time{}}
}

// blocked reports whether a login from addr must be refused right now.
func (l *attemptLimiter) blocked(addr string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune(now)
	return len(l.byAddr[addr]) >= l.perAddr || len(l.all) >= l.overall
}

func (l *attemptLimiter) failed(addr string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.byAddr[addr] = append(l.byAddr[addr], now)
	l.all = append(l.all, now)
}

// succeeded forgets addr's failures (the overall count stays).
func (l *attemptLimiter) succeeded(addr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.byAddr, addr)
}

// prune drops failures older than the window. Called with mu held.
func (l *attemptLimiter) prune(now time.Time) {
	cutoff := now.Add(-l.window)
	keep := func(ts []time.Time) []time.Time {
		i := 0
		for i < len(ts) && !ts[i].After(cutoff) {
			i++
		}
		return ts[i:]
	}
	for addr, ts := range l.byAddr {
		if ts = keep(ts); len(ts) == 0 {
			delete(l.byAddr, addr)
		} else {
			l.byAddr[addr] = ts
		}
	}
	l.all = keep(l.all)
}
