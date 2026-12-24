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
func (cache *cache) AddToCache(parentCtx context.Context, code string, url string) error {
	ctx, cancel := context.WithTimeout(parentCtx, RedisTimeout)
	defer cancel()

	if err := cache.rdb.Set(ctx, code, url, RedisTTL).Err(); err != nil {
		return err
	}

	return nil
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
