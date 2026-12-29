package handlers

import (
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

const maxClients = 65536

type window struct {
	count int
	until time.Time
}

// A single quota covers both the web form and the JSON API.
type limiter struct {
	mu         sync.Mutex
	clients    map[netip.Addr]window
	nextSweep  time.Time
	limit      int
	trustProxy bool
}

func (l *limiter) client(r *http.Request) netip.Addr {
	// Compose exposes only Traefik. When running directly, ignore proxy headers.
	if l.trustProxy {
		if addr, err := netip.ParseAddr(r.Header.Get("X-Real-Ip")); err == nil {
			return addr.Unmap()
		}
	}
	peer, _ := netip.ParseAddrPort(r.RemoteAddr)
	return peer.Addr().Unmap()
}

func (l *limiter) retryAfter(ip netip.Addr, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.nextSweep) {
		for key, w := range l.clients {
			if !now.Before(w.until) {
				delete(l.clients, key)
			}
		}
		l.nextSweep = now.Add(time.Minute)
	}
	w, exists := l.clients[ip]
	if !exists && len(l.clients) >= maxClients {
		return l.nextSweep.Sub(now)
	}
	if !now.Before(w.until) {
		w = window{until: now.Add(time.Minute)}
	}
	if w.count >= l.limit {
		return w.until.Sub(now)
	}
	w.count++
	l.clients[ip] = w
	return 0
}

func (l *limiter) wrap(next http.Handler) http.Handler {
	if l.limit == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if wait := l.retryAfter(l.client(r), time.Now()); wait > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
				if r.URL.Path == "/api/v1/shorten" {
					writeAPIError(w, http.StatusTooManyRequests, "too many requests")
				} else {
					http.Error(w, "Слишком много запросов. Повторите через минуту.", http.StatusTooManyRequests)
				}
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
