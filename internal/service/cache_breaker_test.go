package service

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestOnlyOneRecoveryProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var breaker cacheBreaker
		late, _ := breaker.allow()
		for range 3 {
			generation, ok := breaker.allow()
			assert.True(t, ok)
			breaker.record(t.Context(), generation, context.DeadlineExceeded)
		}
		// An old in-flight success must not shorten the cooldown.
		breaker.record(t.Context(), late, nil)
		_, ok := breaker.allow()
		assert.False(t, ok)
		time.Sleep(time.Second)

		var wg sync.WaitGroup
		probes := make(chan uint64, 32)
		for range cap(probes) {
			wg.Go(func() {
				if generation, allowed := breaker.allow(); allowed {
					probes <- generation
				}
			})
		}
		wg.Wait()
		if len(probes) != 1 {
			t.Fatalf("expected one probe, got %d", len(probes))
		}
		breaker.record(t.Context(), <-probes, context.DeadlineExceeded)
		_, ok = breaker.allow()
		assert.False(t, ok)
		time.Sleep(time.Second)

		ctx, cancel := context.WithCancel(t.Context())
		generation, ok := breaker.allow()
		assert.True(t, ok)
		cancel()
		breaker.record(ctx, generation, ctx.Err())

		// Another request may probe immediately after a client cancellation.
		generation, ok = breaker.allow()
		assert.True(t, ok)
		breaker.record(t.Context(), generation, ErrCacheMiss)
		for range 2 {
			generation, ok = breaker.allow()
			assert.True(t, ok)
			breaker.record(t.Context(), generation, context.DeadlineExceeded)
		}
		_, ok = breaker.allow()
		assert.True(t, ok)
	})
}

func TestCacheWriteFailuresBypassReadsAndWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const target = "https://example.com"
		dbWrite := new(MockStorageSetter)
		dbWrite.On("SetNewPair", mock.Anything, target, mock.Anything, Options{}).Return("abc", nil).Times(5)
		dbRead := new(MockStorageGetter)
		dbRead.On("GetURLFromCode", mock.Anything, "abc").Return(target, nil, nil).Once()
		writes := new(MockCacheSetter)
		writes.On("AddToCache", mock.Anything, "abc", target, (*time.Time)(nil)).Return(context.DeadlineExceeded).Times(3)
		writes.On("AddToCache", mock.Anything, "abc", target, (*time.Time)(nil)).Return(nil).Once()
		reads := new(MockCacheGetter)
		reads.On("GetFromCache", mock.Anything, "abc").Return(target, nil).Once()
		short := NewURLShortener(reads, writes, dbRead, dbWrite)
		shorten := func() {
			code, err := short.Set(t.Context(), target, Options{})
			assert.NoError(t, err)
			assert.Equal(t, "abc", code)
		}
		follow := func() {
			url, err := short.Get(t.Context(), "abc")
			assert.NoError(t, err)
			assert.Equal(t, target, url)
		}
		for range 4 {
			shorten()
		}
		follow()
		writes.AssertNumberOfCalls(t, "AddToCache", 3)
		reads.AssertNumberOfCalls(t, "GetFromCache", 0)
		time.Sleep(time.Second)
		shorten()
		follow()
		mock.AssertExpectationsForObjects(t, writes, reads, dbRead, dbWrite)
	})
}
