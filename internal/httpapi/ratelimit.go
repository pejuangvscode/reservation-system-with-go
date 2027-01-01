package httpapi

import (
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	requestsPerSecond = 5
	requestBurst      = 120
	// A bucket idle for this long is full again, so dropping it changes nothing.
	idleAfter = requestBurst / requestsPerSecond * time.Second
)

type bucket struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

type rateLimiter struct {
	mu        sync.Mutex
	buckets   map[string]*bucket
	lastSweep time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: make(map[string]*bucket), lastSweep: time.Now()}
}

func (l *rateLimiter) allow(client string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	if now.Sub(l.lastSweep) >= idleAfter {
		for key, b := range l.buckets {
			if now.Sub(b.lastSeen) >= idleAfter {
				delete(l.buckets, key)
			}
		}
		l.lastSweep = now
	}

	b := l.buckets[client]
	if b == nil {
		b = &bucket{limiter: rate.NewLimiter(requestsPerSecond, requestBurst)}
		l.buckets[client] = b
	}
	b.lastSeen = now
	return b.limiter.AllowN(now, 1)
}

func (a *api) limited(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.limiter.allow(a.client(r)) {
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
			return
		}
		next(w, r)
	}
}

// client identifies the caller by IP. IPv6 users usually control a whole /64, so it counts as one.
func (a *api) client(r *http.Request) string {
	var ip netip.Addr
	if a.clientIPHeader != "" {
		values := strings.Split(strings.Join(r.Header.Values(a.clientIPHeader), ","), ",")
		// Proxies append to the list, so only the last entry cannot be forged by the caller.
		ip, _ = netip.ParseAddr(strings.TrimSpace(values[len(values)-1]))
	}
	if !ip.IsValid() {
		addr, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			return r.RemoteAddr
		}
		ip = addr.Addr()
	}

	ip = ip.Unmap().WithZone("")
	if ip.Is6() {
		return netip.PrefixFrom(ip, 64).Masked().String()
	}
	return ip.String()
}
