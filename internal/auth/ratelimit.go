package auth

import (
	"sync"
	"time"
)

const (
	defaultLoginMaxPerIP  = 5
	defaultLoginMaxGlobal = 30
	defaultLoginWindow    = 5 * time.Minute
)

// LoginRateLimiter tracks recent failed login attempts per IP and globally
// using an in-memory sliding window.
type LoginRateLimiter struct {
	mu        sync.Mutex
	maxPerIP  int
	maxGlobal int
	window    time.Duration
	clock     func() time.Time
	perIP     map[string][]time.Time
	global    []time.Time
	lastAudit map[string]time.Time
}

// NewLoginRateLimiter constructs a sliding-window login failure rate limiter.
// Zero or negative arguments fall back to safe defaults (5/IP, 30 global, 5m).
func NewLoginRateLimiter(maxPerIP, maxGlobal int, window time.Duration, clock func() time.Time) *LoginRateLimiter {
	if maxPerIP <= 0 {
		maxPerIP = defaultLoginMaxPerIP
	}
	if maxGlobal <= 0 {
		maxGlobal = defaultLoginMaxGlobal
	}
	if window <= 0 {
		window = defaultLoginWindow
	}
	if clock == nil {
		clock = time.Now
	}
	return &LoginRateLimiter{
		maxPerIP:  maxPerIP,
		maxGlobal: maxGlobal,
		window:    window,
		clock:     clock,
		perIP:     make(map[string][]time.Time),
		lastAudit: make(map[string]time.Time),
	}
}

func (l *LoginRateLimiter) pruneLocked(now time.Time) {
	cutoff := now.Add(-l.window)
	l.global = pruneSlice(l.global, cutoff)
	for ip, times := range l.perIP {
		kept := pruneSlice(times, cutoff)
		if len(kept) == 0 {
			delete(l.perIP, ip)
		} else {
			l.perIP[ip] = kept
		}
	}
	for ip, ts := range l.lastAudit {
		if !ts.After(cutoff) {
			delete(l.lastAudit, ip)
		}
	}
}

func pruneSlice(times []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(times) && !times[idx].After(cutoff) {
		idx++
	}
	if idx == 0 {
		return times
	}
	kept := make([]time.Time, len(times)-idx)
	copy(kept, times[idx:])
	return kept
}

// Allow reports whether a login attempt from ip is permitted right now.
// When blocked, retryAfter indicates how long until the oldest blocking entry expires.
func (l *LoginRateLimiter) Allow(ip string) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock().UTC()
	l.pruneLocked(now)

	var retryAfter time.Duration
	if list := l.perIP[ip]; len(list) >= l.maxPerIP {
		wait := list[0].Add(l.window).Sub(now)
		if wait > retryAfter {
			retryAfter = wait
		}
	}
	if len(l.global) >= l.maxGlobal {
		wait := l.global[0].Add(l.window).Sub(now)
		if wait > retryAfter {
			retryAfter = wait
		}
	}
	if retryAfter > 0 {
		return false, retryAfter
	}
	return true, 0
}

// RecordFailure records a failed login attempt for ip.
func (l *LoginRateLimiter) RecordFailure(ip string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock().UTC()
	l.pruneLocked(now)
	l.perIP[ip] = append(l.perIP[ip], now)
	l.global = append(l.global, now)
}

// Reset clears per-IP failure history after a successful authentication.
func (l *LoginRateLimiter) Reset(ip string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.perIP, ip)
	delete(l.lastAudit, ip)
}

// ShouldAuditBlock reports whether a rate-limit block audit event should be
// emitted for ip (at most once per rate-limit window per IP to prevent audit floods).
func (l *LoginRateLimiter) ShouldAuditBlock(ip string) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock().UTC()
	l.pruneLocked(now)
	if prev, exists := l.lastAudit[ip]; exists && prev.Add(l.window).After(now) {
		return false
	}
	l.lastAudit[ip] = now
	return true
}
