// Package service holds the URL shortening business logic.
package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math/big"
	"time"

	"github.com/BleSSSeDDD/url-shortener/internal/handlers"
	"github.com/BleSSSeDDD/url-shortener/internal/metrics"
	"github.com/jackc/pgerrcode"
	"github.com/lib/pq"
	"golang.org/x/sync/singleflight"
)

// ErrCacheMiss means the cache responded but has no entry for the code.
var ErrCacheMiss = errors.New("cache miss")

type CacheGetter interface {
	GetFromCache(ctx context.Context, code string) (string, error)
}

type CacheSetter interface {
	AddToCache(ctx context.Context, code string, url string) error
}

type StorageGetter interface {
	GetURLFromCode(ctx context.Context, code string) (originalURL string, err error)
}

type StorageSetter interface {
	SetNewPair(ctx context.Context, url string, code string) (string, error)
}

// Parameters used to build unique short codes.
const (
	CodeLength  = 6
	MaxAttempts = 10
	URLCharset  = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
)

type urlShortener struct {
	cacheGetter   CacheGetter
	cacheSetter   CacheSetter
	storageGetter StorageGetter
	storageSetter StorageSetter
	group         singleflight.Group
	breaker       cacheBreaker
}

// NewURLShortener builds a URLShortener and returns a pointer to it.
func NewURLShortener(cacheGetter CacheGetter, cacheSetter CacheSetter, storageGetter StorageGetter, storageSetter StorageSetter) (handlers.URLShortenerGetter, handlers.URLShortenerSetter) {
	short := &urlShortener{cacheGetter: cacheGetter, cacheSetter: cacheSetter, storageGetter: storageGetter, storageSetter: storageSetter}
	return short, short
}

// Generates a random six-character string.
func generateShortenedURL() string {
	res := make([]byte, CodeLength)

	for i := 0; i < CodeLength; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(URLCharset))))
		if err != nil {
			log.Printf("failed to generate a cryptographically secure sequence: %v", err)
			res[i] = URLCharset[0]
			continue
		}
		res[i] = URLCharset[n.Int64()]
	}

	return string(res)
}

// Takes: the original URL.
//
// Returns: the short code and an error.
//
// Generates codes until one is unique, stores the pair and returns the code.
//
// If the URL is already stored, the existing code is returned instead.
func (u *urlShortener) Set(ctx context.Context, url string) (shortenedURL string, err error) {
	// Generate a code and try to store the pair. On a primary key collision
	// on code, generate another one until the attempts are exhausted.
	for i := 0; i < MaxAttempts; i++ {
		code := generateShortenedURL()

		resultCode, seterr := u.storageSetter.SetNewPair(ctx, url, code)
		if seterr == nil {
			// Best effort only: the link is already durable in PostgreSQL.
			u.cacheURL(ctx, resultCode, url)
			metrics.URLsShortenedTotal.Inc()
			return resultCode, nil
		}

		var pgErr *pq.Error
		if errors.As(seterr, &pgErr) && pgErr.Code == pgerrcode.UniqueViolation {
			// The generated code collided with an existing one, so try again.
			continue
		}

		// Retrying will not fix any other error.
		return "", seterr
	}

	return "", fmt.Errorf("failed to generate a unique code in %d attempts", MaxAttempts)
}

func (u *urlShortener) cacheURL(ctx context.Context, code, url string) {
	if ctx.Err() != nil {
		return
	}
	generation, ok := u.breaker.allow()
	if !ok {
		return
	}
	err := u.cacheSetter.AddToCache(ctx, code, url)
	u.breaker.record(ctx, generation, err)
	if err != nil {
		log.Printf("failed to cache shortened URL: %v", err)
	}
}

// Returns the stored URL, or an empty string and an error when it is absent.
func (u *urlShortener) Get(ctx context.Context, shortCode string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	refill := false
	if generation, ok := u.breaker.allow(); ok {
		url, err := u.cacheGetter.GetFromCache(ctx, shortCode)
		u.breaker.record(ctx, generation, err)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		switch {
		case err == nil:
			metrics.CacheRequests.WithLabelValues("hit").Inc()
			return url, nil
		case errors.Is(err, ErrCacheMiss):
			metrics.CacheRequests.WithLabelValues("miss").Inc()
			refill = true
		default:
			metrics.CacheRequests.WithLabelValues("error").Inc()
		}
	} else {
		metrics.CacheRequests.WithLabelValues("bypass").Inc()
	}

	result := u.group.DoChan(shortCode, func() (any, error) {
		// A disconnected client must not cancel the lookup for other redirects.
		lookup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		url, dbErr := u.storageGetter.GetURLFromCode(lookup, shortCode)
		if dbErr != nil {
			return "", dbErr
		}
		// Only refill a healthy cache, once per group of concurrent requests.
		if refill {
			u.cacheURL(lookup, shortCode, url)
		}
		return url, nil
	})

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-result:
		if res.Err != nil {
			return "", res.Err
		}
		url, ok := res.Val.(string)
		if !ok {
			return "", errors.New("invalid URL lookup result")
		}
		return url, nil
	}
}
