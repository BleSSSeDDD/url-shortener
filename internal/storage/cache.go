package storage

import (
	"context"
	"errors"
	"time"

	"github.com/BleSSSeDDD/url-shortener/internal/service"
	"github.com/go-redis/redis/v8"
)

// TTL and timeout used for Redis requests.
const (
	RedisTimeout = 50 * time.Millisecond
	RedisTTL     = 60 * time.Second
)

type cache struct {
	rdb *redis.Client
}

// NewCache builds the cache reader.
func NewCache(rdb *redis.Client) (service.CacheGetter, service.CacheSetter) {
	newCache := &cache{rdb: rdb}
	return newCache, newCache
}

// AddToCache stores a url/code pair in the cache.
func (cache *cache) AddToCache(parentCtx context.Context, code, url string, expiresAt *time.Time) error {
	ctx, cancel := context.WithTimeout(parentCtx, RedisTimeout)
	defer cancel()

	if expiresAt != nil && time.Until(*expiresAt) <= RedisTTL {
		// An absolute deadline keeps network delays from extending the link's life.
		return cache.rdb.Do(ctx, "SET", code, url, "PXAT", expiresAt.UnixMilli()).Err()
	}
	return cache.rdb.Set(ctx, code, url, RedisTTL).Err()
}

func (cache *cache) GetFromCache(parentCtx context.Context, code string) (url string, err error) {
	ctx, cancel := context.WithTimeout(parentCtx, RedisTimeout)
	defer cancel()

	url, err = cache.rdb.Get(ctx, code).Result()
	if errors.Is(err, redis.Nil) {
		return "", service.ErrCacheMiss
	}
	return url, err
}
