package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCreationQuota(t *testing.T) {
	l := limiter{limit: 1, clients: make(map[netip.Addr]window)}
	h := l.wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) }))
	request := func(addr, path, proxyIP string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.RemoteAddr = addr
		r.Header.Set("X-Real-IP", proxyIP)
		r.Header.Set("X-Forwarded-For", proxyIP)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	require.Equal(t, http.StatusCreated, request("192.0.2.1:8000", "/shorten", "192.0.2.5").Code)
	blocked := request("[::ffff:192.0.2.1]:8888", "/api/v1/shorten", "192.0.2.6")
	require.Equal(t, http.StatusTooManyRequests, blocked.Code)
	require.NotEmpty(t, blocked.Header().Get("Retry-After"))
	require.Equal(t, "application/json", blocked.Header().Get("Content-Type"))
	require.Equal(t, http.StatusCreated, request("[2001:db8::1]:8000", "/shorten", "").Code)

	l.trustProxy = true
	require.Equal(t, http.StatusCreated, request("192.0.2.1:8000", "/shorten", "192.0.2.7").Code)
	require.Equal(t, http.StatusTooManyRequests, request("192.0.2.1:8888", "/shorten", "192.0.2.7").Code)
}

func TestCreationWindowExpires(t *testing.T) {
	l := limiter{limit: 1, clients: make(map[netip.Addr]window)}
	now := time.Now()
	ip := netip.MustParseAddr("192.0.2.1")
	require.Zero(t, l.retryAfter(ip, now))
	require.Equal(t, time.Second, l.retryAfter(ip, now.Add(59*time.Second)))
	require.Zero(t, l.retryAfter(ip, now.Add(time.Minute)))
	require.Zero(t, l.retryAfter(netip.MustParseAddr("192.0.2.2"), now.Add(2*time.Minute)))
	require.NotContains(t, l.clients, ip)
}
