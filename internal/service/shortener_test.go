package service

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// ============================================
// 1. Tests for generateShortenedURL
// ============================================

func TestGenerateShortenedUrl(t *testing.T) {
	tests := []struct {
		name  string
		check func(t *testing.T, got string)
	}{
		{
			name: "code length",
			check: func(t *testing.T, got string) {
				assert.Equal(t, CodeLength, len(got))
			},
		},
		{
			name: "characters from the charset",
			check: func(t *testing.T, got string) {
				for _, r := range got {
					assert.Contains(t, URLCharset, string(r))
				}
			},
		},
		{
			name: "codes differ",
			check: func(t *testing.T, got string) {
				got2 := generateShortenedURL()
				got3 := generateShortenedURL()
				assert.False(t, got == got2 && got2 == got3)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.check(t, generateShortenedURL())
		})
	}
}

// ============================================
// 2. Mocks
// ============================================

type MockCacheGetter struct {
	mock.Mock
}

func (m *MockCacheGetter) GetFromCache(ctx context.Context, code string) (string, error) {
	args := m.Called(ctx, code)
	return args.String(0), args.Error(1)
}

type MockCacheSetter struct {
	mock.Mock
}

func (m *MockCacheSetter) AddToCache(ctx context.Context, code, url string, expiresAt *time.Time) error {
	args := m.Called(ctx, code, url, expiresAt)
	return args.Error(0)
}

type MockStorageGetter struct {
	mock.Mock
}

func (m *MockStorageGetter) GetURLFromCode(ctx context.Context, code string) (string, *time.Time, error) {
	args := m.Called(ctx, code)
	expiresAt, _ := args.Get(1).(*time.Time)
	return args.String(0), expiresAt, args.Error(2)
}

func TestCancelOneRedirectKeepsSharedLookup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const target = "https://example.com"
		cache := new(MockCacheGetter)
		cache.On("GetFromCache", mock.Anything, "abc").Return("", ErrCacheMiss)
		refill := new(MockCacheSetter)
		refill.On("AddToCache", mock.Anything, "abc", target, (*time.Time)(nil)).Return(nil).Once()
		release := make(chan struct{})
		store := new(MockStorageGetter)
		store.On("GetURLFromCode", mock.Anything, "abc").Run(func(args mock.Arguments) {
			<-release
			assert.NoError(t, args.Get(0).(context.Context).Err())
		}).Return(target, nil, nil).Once()
		getter := NewURLShortener(cache, refill, store, nil)

		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			_, err := getter.Get(ctx, "abc")
			assert.ErrorIs(t, err, context.Canceled)
		}()
		synctest.Wait()
		go func() {
			url, err := getter.Get(t.Context(), "abc")
			assert.NoError(t, err)
			assert.Equal(t, target, url)
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		close(release)
		synctest.Wait()
		refill.AssertExpectations(t)
	})
}

type MockStorageSetter struct {
	mock.Mock
}

func (m *MockStorageSetter) SetNewPair(ctx context.Context, url, code string, opts Options) (string, error) {
	args := m.Called(ctx, url, code, opts)
	return args.String(0), args.Error(1)
}

// ============================================
// 3. Tests for Set
// ============================================

func TestSetNewURL(t *testing.T) {
	tests := []struct {
		name       string
		url        string
		mockCode   string
		mockError  error
		cacheError error
		wantError  bool
	}{
		{
			name:      "created successfully",
			url:       "https://example.com",
			mockCode:  "abc123",
			mockError: nil,
			wantError: false,
		},
		{
			name:       "redis failure keeps the stored link",
			url:        "https://example.com",
			mockCode:   "cached",
			cacheError: errors.New("unavailable"),
		},
		{
			name:      "database error",
			url:       "https://example.com",
			mockCode:  "",
			mockError: errors.New("db error"),
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockStorageSetter := new(MockStorageSetter)

			mockStorageSetter.On("SetNewPair", mock.Anything, tt.url, mock.AnythingOfType("string"), Options{}).
				Return(tt.mockCode, tt.mockError)

			// Stub out the remaining dependencies
			mockGetter := new(MockCacheGetter)
			mockSetter := new(MockCacheSetter)
			if !tt.wantError {
				mockSetter.On("AddToCache", mock.Anything, tt.mockCode, tt.url, (*time.Time)(nil)).Return(tt.cacheError).Once()
			}
			mockStorageGetter := new(MockStorageGetter)

			setter := NewURLShortener(
				mockGetter,
				mockSetter,
				mockStorageGetter,
				mockStorageSetter,
			)

			code, err := setter.Set(context.Background(), tt.url, Options{})

			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.mockCode, code)
			}

			mockSetter.AssertExpectations(t)
			mockStorageSetter.AssertExpectations(t)
		})
	}
}

// TestSetCodeCollisionRetries: on a generated code collision Set must produce
// a new code and retry instead of returning an empty string.
func TestSetCodeCollisionRetries(t *testing.T) {
	mockStorageSetter := new(MockStorageSetter)
	pgErr := &pq.Error{Code: pgerrcode.UniqueViolation}

	// The first attempt collides on the code primary key, the second succeeds.
	mockStorageSetter.On("SetNewPair", mock.Anything, "https://example.com", mock.AnythingOfType("string"), Options{}).
		Return("", pgErr).Once()
	mockStorageSetter.On("SetNewPair", mock.Anything, "https://example.com", mock.AnythingOfType("string"), Options{}).
		Return("abc123", nil).Once()

	cache := new(MockCacheSetter)
	cache.On("AddToCache", mock.Anything, "abc123", "https://example.com", (*time.Time)(nil)).Return(nil).Once()
	setter := NewURLShortener(new(MockCacheGetter), cache, new(MockStorageGetter), mockStorageSetter)

	code, err := setter.Set(context.Background(), "https://example.com", Options{})

	cache.AssertExpectations(t)
	assert.NoError(t, err)
	assert.Equal(t, "abc123", code)
	mockStorageSetter.AssertNumberOfCalls(t, "SetNewPair", 2)
	mockStorageSetter.AssertExpectations(t)
}

// TestSetCodeCollisionExhausted: when every attempt collides Set must return
// an error rather than an empty code with a nil error.
func TestSetCodeCollisionExhausted(t *testing.T) {
	mockStorageSetter := new(MockStorageSetter)
	pgErr := &pq.Error{Code: pgerrcode.UniqueViolation}

	mockStorageSetter.On("SetNewPair", mock.Anything, "https://example.com", mock.AnythingOfType("string"), Options{}).
		Return("", pgErr)

	setter := NewURLShortener(
		new(MockCacheGetter),
		new(MockCacheSetter),
		new(MockStorageGetter),
		mockStorageSetter,
	)

	code, err := setter.Set(context.Background(), "https://example.com", Options{})

	assert.Error(t, err)
	assert.Empty(t, code)
	mockStorageSetter.AssertNumberOfCalls(t, "SetNewPair", MaxAttempts)
}

// ============================================
// 4. Tests for Get
// ============================================

func TestGetURL(t *testing.T) {
	tests := []struct {
		name           string
		code           string
		cacheResult    string
		cacheError     error
		storageResult  string
		storageError   error
		expectedURL    string
		expectCacheAdd bool
		wantError      bool
	}{
		{
			name:           "from cache",
			code:           "abc123",
			cacheResult:    "https://example.com",
			cacheError:     nil,
			expectedURL:    "https://example.com",
			expectCacheAdd: false,
			wantError:      false,
		},
		{
			name:           "from database (cache miss)",
			code:           "abc123",
			cacheResult:    "",
			cacheError:     ErrCacheMiss,
			storageResult:  "https://example.com",
			storageError:   nil,
			expectedURL:    "https://example.com",
			expectCacheAdd: true,
			wantError:      false,
		},
		{
			name:          "redis timeout skips cache refill",
			code:          "abc123",
			cacheError:    context.DeadlineExceeded,
			storageResult: "https://example.com",
			expectedURL:   "https://example.com",
		},
		{
			name:           "not found",
			code:           "notfound",
			cacheResult:    "",
			cacheError:     ErrCacheMiss,
			storageResult:  "",
			storageError:   errors.New("not found"),
			expectedURL:    "",
			expectCacheAdd: false,
			wantError:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockGetter := new(MockCacheGetter)
			mockSetter := new(MockCacheSetter)
			mockStorageGetter := new(MockStorageGetter)
			mockStorageSetter := new(MockStorageSetter)

			mockGetter.On("GetFromCache", mock.Anything, tt.code).
				Return(tt.cacheResult, tt.cacheError)

			if tt.storageResult != "" || tt.storageError != nil {
				mockStorageGetter.On("GetURLFromCode", mock.Anything, tt.code).
					Return(tt.storageResult, nil, tt.storageError)
			}

			if tt.expectCacheAdd {
				mockSetter.On("AddToCache", mock.Anything, tt.code, tt.storageResult, (*time.Time)(nil)).
					Return(nil)
			}

			getter := NewURLShortener(
				mockGetter,
				mockSetter,
				mockStorageGetter,
				mockStorageSetter,
			)

			url, err := getter.Get(context.Background(), tt.code)

			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedURL, url)
			}

			mockGetter.AssertExpectations(t)
			mockStorageGetter.AssertExpectations(t)

			if tt.expectCacheAdd {
				mockSetter.AssertExpectations(t)
			}
		})
	}
}

func TestCustomCodeConflictIsNotRetried(t *testing.T) {
	opts := Options{CustomCode: "my-code"}
	db := new(MockStorageSetter)
	db.On("SetNewPair", mock.Anything, "https://example.com", "my-code", opts).Return("", &pq.Error{Code: pgerrcode.UniqueViolation}).Once()
	short := NewURLShortener(nil, nil, nil, db)
	code, err := short.Set(t.Context(), "https://example.com", opts)
	assert.ErrorIs(t, err, ErrCodeTaken)
	assert.Empty(t, code)
	db.AssertExpectations(t)
}

func TestRefillPreservesExpiry(t *testing.T) {
	const url = "https://example.com"
	expiresAt := time.Now().Add(5 * time.Second)
	get := new(MockCacheGetter)
	get.On("GetFromCache", mock.Anything, "short").Return("", ErrCacheMiss)
	store := new(MockStorageGetter)
	store.On("GetURLFromCode", mock.Anything, "short").Return(url, &expiresAt, nil)
	write := new(MockCacheSetter)
	write.On("AddToCache", mock.Anything, "short", url, &expiresAt).Return(nil).Once()
	short := NewURLShortener(get, write, store, nil)
	got, err := short.Get(t.Context(), "short")
	assert.NoError(t, err)
	assert.Equal(t, url, got)
	write.AssertExpectations(t)
}
