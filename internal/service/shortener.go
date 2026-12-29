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

	"github.com/BleSSSeDDD/url-shortener/internal/metrics"
	"github.com/jackc/pgerrcode"
	"github.com/lib/pq"
	"golang.org/x/sync/singleflight"
)

// ErrCacheMiss means the cache responded but has no entry for the code.
var ErrCacheMiss = errors.New("cache miss")
var ErrCodeTaken = errors.New("code already taken")

type Options struct {
	CustomCode string
	ExpiresAt  *time.Time
}

type CacheGetter interface {
	GetFromCache(ctx context.Context, code string) (string, error)
}

type CacheSetter interface {
	AddToCache(ctx context.Context, code, url string, expiresAt *time.Time) error
}

type StorageGetter interface {
	GetURLFromCode(ctx context.Context, code string) (originalURL string, expiresAt *time.Time, err error)
}

type StorageSetter interface {
	SetNewPair(ctx context.Context, url, code string, opts Options) (string, error)
}

// Parameters used to build unique short codes.
const (
	CodeLength  = 6
	MaxAttempts = 10
	URLCharset  = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
)

type URLShortener struct {
	cacheGetter   CacheGetter
	cacheSetter   CacheSetter
	storageGetter StorageGetter
	storageSetter StorageSetter
	group         singleflight.Group
	breaker       cacheBreaker
}

// NewURLShortener builds a URLShortener and returns a pointer to it.
func NewURLShortener(cacheGetter CacheGetter, cacheSetter CacheSetter, storageGetter StorageGetter, storageSetter StorageSetter) *URLShortener {
	return &URLShortener{cacheGetter: cacheGetter, cacheSetter: cacheSetter, storageGetter: storageGetter, storageSetter: storageSetter}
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

// Set reuses the permanent short code only for links without options.
func (u *URLShortener) Set(ctx context.Context, url string, opts Options) (string, error) {
	for range MaxAttempts {
		code := opts.CustomCode
		if code == "" {
			code = generateShortenedURL()
		}
		resultCode, seterr := u.storageSetter.SetNewPair(ctx, url, code, opts)
		if seterr == nil {
			// Best effort only: the link is already durable in PostgreSQL.
			u.cacheURL(ctx, resultCode, url, opts.ExpiresAt)
			metrics.URLsShortenedTotal.Inc()
			return resultCode, nil
		}

		var pgErr *pq.Error
		if errors.As(seterr, &pgErr) && pgErr.Code == pgerrcode.UniqueViolation {
			if opts.CustomCode != "" {
				return "", ErrCodeTaken
			}
			continue
		}

		// Retrying will not fix any other error.
		return "", seterr
	}

	return "", fmt.Errorf("failed to generate a unique code in %d attempts", MaxAttempts)
}

func (u *URLShortener) cacheURL(ctx context.Context, code, url string, expiresAt *time.Time) {
	if ctx.Err() != nil {
		return
	}
	generation, ok := u.breaker.allow()
	if !ok {
		return
	}
	err := u.cacheSetter.AddToCache(ctx, code, url, expiresAt)
	u.breaker.record(ctx, generation, err)
	if err != nil {
		log.Printf("failed to cache shortened URL: %v", err)
	}
}

// Returns the stored URL, or an empty string and an error when it is absent.
func (u *URLShortener) Get(ctx context.Context, shortCode string) (string, error) {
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
		url, expiresAt, dbErr := u.storageGetter.GetURLFromCode(lookup, shortCode)
		if dbErr != nil {
			return "", dbErr
		}
		// Only refill a healthy cache, once per group of concurrent requests.
		if refill {
			u.cacheURL(lookup, shortCode, url, expiresAt)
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
