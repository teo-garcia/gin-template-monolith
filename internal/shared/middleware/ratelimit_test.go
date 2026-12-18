package middleware

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestClientAddress(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		hops int
		xff  []string
		peer string
		want string
	}{
		{"no proxy ignores the header", 0, []string{"203.0.113.9"}, "10.0.0.5:4000", "10.0.0.5"},
		{"no header uses the peer", 1, nil, "10.0.0.5:4000", "10.0.0.5"},
		{"one proxy takes the last entry", 1, []string{"203.0.113.9"}, "10.0.0.5:4000", "203.0.113.9"},
		{"spoofed leading entry is ignored", 1, []string{"192.0.2.1, 203.0.113.9"}, "10.0.0.5:4000", "203.0.113.9"},
		{"two proxies take the second from the right", 2, []string{"192.0.2.1, 203.0.113.9, 10.1.1.1"}, "10.0.0.5:4000", "203.0.113.9"},
		{"repeated header lines are one chain", 1, []string{"192.0.2.1", "203.0.113.9"}, "10.0.0.5:4000", "203.0.113.9"},
		{"chain shorter than hops falls back", 2, []string{"203.0.113.9"}, "10.0.0.5:4000", "10.0.0.5"},
		{"invalid entry falls back", 1, []string{"not-an-ip"}, "10.0.0.5:4000", "10.0.0.5"},
		{"ipv6 entry is normalized", 1, []string{"2001:DB8:0:0:0:0:0:1"}, "10.0.0.5:4000", "2001:db8::1"},
		{"peer without a port", 0, nil, "10.0.0.5", "10.0.0.5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.RemoteAddr = tc.peer
			for _, line := range tc.xff {
				req.Header.Add("X-Forwarded-For", line)
			}
			if got := clientAddress(req, tc.hops); got != tc.want {
				t.Errorf("clientAddress = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMemoryLimiterDropsIdleClients(t *testing.T) {
	t.Parallel()

	limiter := NewMemoryLimiter()
	window := 20 * time.Millisecond
	for i := range 50 {
		if _, _, err := limiter.Allow(t.Context(), "client-"+strconv.Itoa(i), 10, window); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(2 * window)
	if _, _, err := limiter.Allow(t.Context(), "fresh", 10, window); err != nil {
		t.Fatal(err)
	}
	if got := len(limiter.windows); got != 1 {
		t.Errorf("windows = %d, want only the active client kept", got)
	}
}
