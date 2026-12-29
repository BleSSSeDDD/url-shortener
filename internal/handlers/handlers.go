// Package handlers contains the HTTP layer of the service.
package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BleSSSeDDD/url-shortener/internal/analytics"
	"github.com/BleSSSeDDD/url-shortener/internal/service"
	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// maxURLLength matches VARCHAR(500) in the database schema.
const maxURLLength = 500
const maxTTL = 365 * 24 * 60 * 60

var validCode = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

// validateURL reports whether s is a well-formed http(s) URL of acceptable length.
func validateURL(raw string) error {
	if utf8.RuneCountInString(raw) > maxURLLength {
		return fmt.Errorf("URL is longer than %d characters", maxURLLength)
	}

	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return errors.New("URL contains control characters")
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("malformed URL: %w", err)
	}

	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("disallowed scheme %q: only http and https are accepted", parsed.Scheme)
	}

	if parsed.Hostname() == "" {
		return errors.New("URL has no host")
	}

	return nil
}

// URLShortenerGetter is the read side of the shortening business logic.
type URLShortenerGetter interface {
	Get(ctx context.Context, shortCode string) (originalURL string, err error)
}

// URLShortenerSetter creates a link with an optional custom code and deadline.
type URLShortenerSetter interface {
	Set(ctx context.Context, url string, opts service.Options) (string, error)
}

type Analytics interface {
	Record(code string)
	Stats(ctx context.Context, code string) (analytics.Stats, error)
}

// NewShortenerServer wires the business logic into the HTTP layer.
func NewShortenerServer(getter URLShortenerGetter, setter URLShortenerSetter, tracker Analytics, limit int, trustProxy bool) ShortenerServer {
	return &shortenerServer{
		shortenerGetter: getter, shortenerSetter: setter, tracker: tracker,
		limiter: limiter{clients: make(map[netip.Addr]window), limit: limit, trustProxy: trustProxy},
	}
}

// ShortenerServer is kept as an interface so the server can be mocked in tests.
type ShortenerServer interface {
	Start() error
	Shutdown(shutdownCtx context.Context) error
}

// ShortenerServer wraps URLShortener together with server-level concerns that are
// unrelated to the business logic itself.
type shortenerServer struct {
	shortenerGetter URLShortenerGetter
	shortenerSetter URLShortenerSetter
	server          *http.Server
	metricsServer   *http.Server
	templates       *template.Template
	tracker         Analytics
	limiter         limiter
}

func (s *shortenerServer) shortenHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}

	req := ShortenRequest{URL: r.FormValue("url"), CustomCode: r.FormValue("custom_code")}
	if raw := r.FormValue("ttl_seconds"); raw != "" {
		ttl, err := strconv.Atoi(raw)
		if err != nil {
			http.Error(w, "invalid ttl_seconds", http.StatusBadRequest)
			return
		}
		req.TTLSeconds = &ttl
	}
	data, status, message := s.create(r, req)
	if status != http.StatusCreated {
		http.Error(w, message, status)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "shorten.html", data); err != nil {
		log.Printf("failed to render shorten.html: %v", err)
	}
}

func (s *shortenerServer) defaultHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	if err := s.templates.ExecuteTemplate(w, "index.html", nil); err != nil {
		log.Printf("failed to render index.html: %v", err)
	}
}

func (s *shortenerServer) healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)

	if _, err := w.Write([]byte("OK")); err != nil {
		log.Printf("failed to write healthcheck response: %v", err)
	}
}

func (s *shortenerServer) redirectHandler(w http.ResponseWriter, r *http.Request) {
	shortCode := chi.URLParam(r, "code")
	if !validCode.MatchString(shortCode) {
		http.NotFound(w, r)
		return
	}

	originalURL, err := s.shortenerGetter.Get(r.Context(), shortCode)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Printf("failed to look up short code: %v", err)
		http.Error(w, "Server error", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, originalURL, http.StatusFound)
	if r.Method == http.MethodGet {
		s.tracker.Record(shortCode)
	}
}

func (s *shortenerServer) apiRootHandler(w http.ResponseWriter, _ *http.Request) {
	response := APIResponse{
		Service:       "URL Shortener API",
		Versions:      []string{"v1"},
		Latest:        "v1",
		Documentation: "/api/v1",
	}

	w.Header().Set("Content-Type", "application/json")

	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Printf("failed to encode JSON: %v", err)
	}
}

func (s *shortenerServer) apiV1RootHandler(w http.ResponseWriter, _ *http.Request) {
	response := APIV1Response{
		Version: "v1",
		Status:  "active",
		Endpoints: []EndpointInfo{
			{Path: "/health", Method: "GET", Description: "Health check"},
			{Path: "/shorten", Method: "POST", Description: "Create short URL with optional custom_code and ttl_seconds"},
			{Path: "/stats/{code}", Method: "GET", Description: "Visit counts and expiry"},
		},
	}
	w.Header().Set("Content-Type", "application/json")

	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Printf("failed to encode JSON: %v", err)
	}
}

func (s *shortenerServer) healthAPIHandler(w http.ResponseWriter, _ *http.Request) {
	response := HealthResponse{
		Status:  "ok",
		Service: "url-shortener",
		Version: "v1",
	}

	w.Header().Set("Content-Type", "application/json")

	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Printf("failed to encode JSON: %v", err)
	}
}

func writeAPIError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]string{"error": message}); err != nil {
		log.Printf("failed to encode API error: %v", err)
	}
}

func (s *shortenerServer) shortenAPIHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "only POST allowed")
		return
	}

	var req ShortenRequest
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&req); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeAPIError(w, http.StatusBadRequest, "invalid json")
		return
	}

	response, status, message := s.create(r, req)
	if status != http.StatusCreated {
		writeAPIError(w, status, message)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)

	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Printf("failed to encode JSON: %v", err)
	}
}

func (s *shortenerServer) create(r *http.Request, req ShortenRequest) (ShortenResponse, int, string) {
	var result ShortenResponse
	if err := validateURL(req.URL); err != nil {
		return result, http.StatusBadRequest, "invalid url"
	}
	if req.CustomCode != "" && !validCode.MatchString(req.CustomCode) {
		return result, http.StatusBadRequest, "custom_code must contain 1-32 letters, digits, hyphens or underscores"
	}
	opts := service.Options{CustomCode: req.CustomCode}
	if req.TTLSeconds != nil {
		if *req.TTLSeconds <= 0 || *req.TTLSeconds > maxTTL {
			return result, http.StatusBadRequest, "ttl_seconds must be between 1 and 31536000"
		}
		deadline := time.Now().UTC().Add(time.Duration(*req.TTLSeconds) * time.Second)
		opts.ExpiresAt = &deadline
	}
	code, err := s.shortenerSetter.Set(r.Context(), req.URL, opts)
	if errors.Is(err, service.ErrCodeTaken) {
		return result, http.StatusConflict, "code already taken"
	}
	if err != nil {
		log.Printf("failed to create URL: %v", err)
		return result, http.StatusInternalServerError, "server error"
	}
	scheme := "http"
	if r.TLS != nil || (s.limiter.trustProxy && r.Header.Get("X-Forwarded-Proto") == "https") {
		scheme = "https"
	}
	result = ShortenResponse{
		ShortURL:  fmt.Sprintf("%s://%s/r/%s", scheme, r.Host, code),
		Code:      code,
		ExpiresAt: opts.ExpiresAt,
	}
	return result, http.StatusCreated, ""
}

func (s *shortenerServer) statsHandler(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")
	api := strings.HasPrefix(r.URL.Path, "/api/")
	w.Header().Set("Cache-Control", "no-store")
	var stats analytics.Stats
	err := sql.ErrNoRows
	if validCode.MatchString(code) {
		stats, err = s.tracker.Stats(r.Context(), code)
	}
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, sql.ErrNoRows) {
			status = http.StatusNotFound
		} else {
			log.Printf("failed to load stats: %v", err)
		}
		if api {
			writeAPIError(w, status, http.StatusText(status))
		} else {
			http.Error(w, http.StatusText(status), status)
		}
		return
	}
	if api {
		w.Header().Set("Content-Type", "application/json")
		err = json.NewEncoder(w).Encode(stats)
	} else {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		err = s.templates.ExecuteTemplate(w, "stats.html", stats)
	}
	if err != nil {
		log.Printf("failed to render stats: %v", err)
	}
}

// Start runs the server on port 8080 and returns any error it fails with.
func (s *shortenerServer) Start() error {
	tmpl, err := template.ParseGlob("./templates/*.html")
	if err != nil {
		return fmt.Errorf("parse HTML templates: %w", err)
	}
	s.templates = tmpl

	r := chi.NewRouter()

	r.Use(Metrics)

	// static assets
	fileServer := http.FileServer(http.Dir("./static"))
	r.Handle("/static/*", http.StripPrefix("/static/", fileServer))

	// api general
	r.Get("/api", s.apiRootHandler)

	// api v1
	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/", s.apiV1RootHandler)
		r.Get("/health", s.healthAPIHandler)
		r.With(s.limiter.wrap).Post("/shorten", s.shortenAPIHandler)
		r.Get("/stats/{code}", s.statsHandler)
	})

	// html
	r.HandleFunc("/", s.defaultHandler)
	r.With(s.limiter.wrap).HandleFunc("/shorten", s.shortenHandler)
	r.Get("/stats/{code}", s.statsHandler)
	r.Get("/r/{code}", s.redirectHandler)
	r.Head("/r/{code}", s.redirectHandler)
	r.Get("/health", s.healthHandler)

	s.server = &http.Server{
		Addr:              ":8080",
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}

	// A dedicated server for metrics on internal port 9100. The port is not
	// published outside, so /metrics is reachable only by Prometheus over the
	// internal network and no longer needs to be hidden at the traefik level.
	s.metricsServer = &http.Server{
		Addr:              ":9100",
		Handler:           promhttp.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := s.metricsServer.ListenAndServe(); err != nil &&
			!errors.Is(err, http.ErrServerClosed) {
			log.Printf("metrics server stopped with error: %v", err)
		}
	}()

	return s.server.ListenAndServe()
}

func (s *shortenerServer) Shutdown(shutdownCtx context.Context) error {
	if s.metricsServer != nil {
		if err := s.metricsServer.Shutdown(shutdownCtx); err != nil {
			log.Printf("failed to shut down metrics server: %v", err)
		}
	}

	if s.server == nil {
		return nil
	}

	return s.server.Shutdown(shutdownCtx)
}
