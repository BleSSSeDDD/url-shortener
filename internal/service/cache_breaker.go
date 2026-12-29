package service

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	cacheFailureLimit = 3
	cacheCooldown     = time.Second
)

// After repeated Redis failures, let one request check recovery per cooldown.
type cacheBreaker struct {
	mu         sync.Mutex
	failures   int
	retryAt    time.Time
	probing    bool
	generation uint64
}

func (b *cacheBreaker) allow() (uint64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.retryAt.IsZero() {
		if b.probing || time.Now().Before(b.retryAt) {
			return 0, false
		}
		b.probing = true
	}
	return b.generation, true
}

func (b *cacheBreaker) record(ctx context.Context, generation uint64, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Ignore calls started before the breaker opened.
	if generation != b.generation {
		return
	}
	b.probing = false
	if err == nil || errors.Is(err, ErrCacheMiss) {
		b.failures = 0
		b.retryAt = time.Time{}
		return
	}
	if ctx.Err() != nil {
		return
	}
	b.failures++
	if b.failures >= cacheFailureLimit {
		b.generation++
		b.retryAt = time.Now().Add(cacheCooldown)
	}
}
