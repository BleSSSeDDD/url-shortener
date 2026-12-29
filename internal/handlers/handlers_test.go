package handlers

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

type failingGetter struct {
	err error
}

func (g failingGetter) Get(context.Context, string) (string, error) {
	return "", g.err
}

func TestRedirectLookupErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{sql.ErrNoRows, http.StatusNotFound},
		{context.DeadlineExceeded, http.StatusInternalServerError},
	} {
		s := shortenerServer{shortenerGetter: failingGetter{err: tc.err}}
		r := chi.NewRouter()
		r.Get("/r/{code}", s.redirectHandler)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/r/abc123", nil))
		if w.Code != tc.want {
			t.Errorf("lookup error %v: got %d, want %d", tc.err, w.Code, tc.want)
		}
	}
}

func TestValidateURL(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{"plain https", "https://example.com/path?x=1", false},
		{"plain http", "http://example.com", false},
		{"fragment without path", "https://example.com#pricing", false},
		{"query and fragment", "https://example.com/path?x=1#notes", false},
		{"relative fragment", "#pricing", true},
		{"control character in fragment", "https://example.com#price\n", true},
		{"no scheme", "example.com", true},
		{"disallowed scheme javascript", "javascript:alert(1)", true},
		{"disallowed scheme ftp", "ftp://example.com", true},
		{"scheme without host", "http://", true},
		{"port without host", "https://:443/path", true},
		{"unicode path at limit", "https://example.com/" + strings.Repeat("я", maxURLLength-len("https://example.com/")), false},
		{"garbage", "not a url", true},
		{"too long", "https://example.com/" + strings.Repeat("a", maxURLLength), true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateURL(tc.raw)
			if tc.wantErr && err == nil {
				t.Errorf("validateURL(%q): expected an error, got nil", tc.raw)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("validateURL(%q): unexpected error: %v", tc.raw, err)
			}
		})
	}
}
