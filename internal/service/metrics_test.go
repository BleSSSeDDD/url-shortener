package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BleSSSeDDD/url-shortener/internal/metrics"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// TestGetRecordsCacheHitMiss checks that Get increments the right counter:
// hit on a cache hit and miss when the value comes from the database.
func TestGetRecordsCacheHitMiss(t *testing.T) {
	hit := metrics.CacheRequests.WithLabelValues("hit")
	miss := metrics.CacheRequests.WithLabelValues("miss")
	hitBefore := testutil.ToFloat64(hit)
	missBefore := testutil.ToFloat64(miss)

	// --- cache hit: cacheGetter returned a value with no error ---
	mg := new(MockCacheGetter)
	mg.On("GetFromCache", mock.Anything, "abc").Return("https://example.com", nil)
	getter := NewURLShortener(mg, new(MockCacheSetter), new(MockStorageGetter), new(MockStorageSetter))
	if _, err := getter.Get(context.Background(), "abc"); err != nil {
		t.Fatalf("hit: unexpected error %v", err)
	}
	if got := testutil.ToFloat64(hit) - hitBefore; got != 1 {
		t.Errorf("cache hit: expected +1, got +%v", got)
	}

	// --- cache miss: Redis had no value for the key ---
	mg2 := new(MockCacheGetter)
	mg2.On("GetFromCache", mock.Anything, "xyz").Return("", ErrCacheMiss)
	ms2 := new(MockCacheSetter)
	ms2.On("AddToCache", mock.Anything, "xyz", "https://go.dev", (*time.Time)(nil)).Return(nil)
	sg2 := new(MockStorageGetter)
	sg2.On("GetURLFromCode", mock.Anything, "xyz").Return("https://go.dev", nil, nil)
	getter2 := NewURLShortener(mg2, ms2, sg2, new(MockStorageSetter))
	if _, err := getter2.Get(context.Background(), "xyz"); err != nil {
		t.Fatalf("miss: unexpected error %v", err)
	}
	if got := testutil.ToFloat64(miss) - missBefore; got != 1 {
		t.Errorf("cache miss: expected +1, got +%v", got)
	}
}

func TestCacheTimeoutAndBypassMetrics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const target = "https://example.com"
		cache := new(MockCacheGetter)
		cache.On("GetFromCache", mock.Anything, "abc").Return("", context.DeadlineExceeded).Times(3)
		cache.On("GetFromCache", mock.Anything, "abc").Return(target, nil).Once()
		store := new(MockStorageGetter)
		store.On("GetURLFromCode", mock.Anything, "abc").Return(target, nil, nil).Times(4)
		getter := NewURLShortener(cache, new(MockCacheSetter), store, nil)

		count := func(result string) float64 {
			return testutil.ToFloat64(metrics.CacheRequests.WithLabelValues(result))
		}
		hits, misses, failures, bypasses := count("hit"), count("miss"), count("error"), count("bypass")
		for i := range 5 {
			if i == 4 {
				time.Sleep(time.Second)
			}
			url, err := getter.Get(t.Context(), "abc")
			assert.NoError(t, err)
			assert.Equal(t, target, url)
		}
		assert.Equal(t, 3.0, count("error")-failures)
		assert.Equal(t, 1.0, count("bypass")-bypasses)
		assert.Equal(t, 1.0, count("hit")-hits)
		assert.Equal(t, misses, count("miss"))
		cache.AssertExpectations(t)
		store.AssertExpectations(t)
	})
}
