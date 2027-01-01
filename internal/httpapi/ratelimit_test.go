package httpapi

import (
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
)

func TestRateLimiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newRateLimiter()
		for range requestBurst {
			if !l.allow("a") {
				t.Fatal("request within burst was rejected")
			}
		}
		if l.allow("a") {
			t.Fatal("request over burst was allowed")
		}
		if !l.allow("b") {
			t.Fatal("one client exhausted another client's limit")
		}

		time.Sleep(time.Second)
		for range requestsPerSecond {
			if !l.allow("a") {
				t.Fatal("limit did not refill")
			}
		}
		if l.allow("a") {
			t.Fatal("limit refilled too much")
		}

		time.Sleep(idleAfter)
		l.allow("c")
		if len(l.buckets) != 1 {
			t.Fatalf("got %d buckets after sweep, want 1", len(l.buckets))
		}
	})
}

func TestClient(t *testing.T) {
	tests := []struct {
		name, header, value, remote, want string
	}{
		{"remote address", "", "", "203.0.113.7:1234", "203.0.113.7"},
		{"untrusted header is ignored", "", "198.51.100.1", "203.0.113.7:1234", "203.0.113.7"},
		{"trusted header", "X-Forwarded-For", "198.51.100.1", "10.0.0.1:1234", "198.51.100.1"},
		{"forged first entry", "X-Forwarded-For", "1.1.1.1, 198.51.100.1", "10.0.0.1:1234", "198.51.100.1"},
		{"invalid header", "X-Forwarded-For", "nope", "10.0.0.1:1234", "10.0.0.1"},
		{"IPv6 shares a /64", "", "", "[2001:db8:1:2:3:4:5:6]:1234", "2001:db8:1:2::/64"},
		{"IPv4-mapped IPv6", "", "", "[::ffff:203.0.113.7]:1234", "203.0.113.7"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tt.remote
			r.Header.Set("X-Forwarded-For", tt.value)
			a := &api{clientIPHeader: tt.header}
			if got := a.client(r); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}
