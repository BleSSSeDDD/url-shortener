//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// baseURL points at the running stack. CI sets it through BASE_URL (Traefik on :80);
// locally it defaults to hitting the server directly on :8080.
func baseURL() string {
	if v := strings.TrimRight(os.Getenv("BASE_URL"), "/"); v != "" {
		return v
	}
	return "http://localhost:8080"
}

// noRedirectClient does not follow 3xx so the redirect itself can be inspected
// (status and Location header) instead of leaving for an external site.
func noRedirectClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type shortenResponse struct {
	ShortURL string `json:"short_url"`
	Code     string `json:"code"`
}

// shortenJSON shortens a url through the JSON API and returns the parsed response.
func shortenJSON(t *testing.T, target string) shortenResponse {
	t.Helper()

	body, err := json.Marshal(map[string]string{"url": target})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	resp, err := http.Post(baseURL()+"/api/v1/shorten", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/v1/shorten: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /api/v1/shorten: expected 201, got %d: %s", resp.StatusCode, raw)
	}

	var out shortenResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Code == "" {
		t.Fatal("response contains an empty code")
	}
	return out
}

func TestHealthEndpoints(t *testing.T) {
	t.Run("plain /health", func(t *testing.T) {
		resp, err := http.Get(baseURL() + "/health")
		if err != nil {
			t.Fatalf("GET /health: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		raw, _ := io.ReadAll(resp.Body)
		if strings.TrimSpace(string(raw)) != "OK" {
			t.Errorf("expected body OK, got %q", raw)
		}
	})

	t.Run("json /api/v1/health", func(t *testing.T) {
		resp, err := http.Get(baseURL() + "/api/v1/health")
		if err != nil {
			t.Fatalf("GET /api/v1/health: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		var out struct {
			Status string `json:"status"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if out.Status != "ok" {
			t.Errorf(`expected status "ok", got %q`, out.Status)
		}
	})
}

// TestShortenAndRedirect is the main scenario: shorten a link and verify that
// /r/{code} returns a 302 to the original url.
func TestShortenAndRedirect(t *testing.T) {
	const target = "https://example.com#redirect-check"

	res := shortenJSON(t, target)

	resp, err := noRedirectClient().Get(baseURL() + "/r/" + res.Code)
	if err != nil {
		t.Fatalf("GET /r/%s: %v", res.Code, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != target {
		t.Errorf("Location: expected %q, got %q", target, loc)
	}
}

// TestShortenIsIdempotent: the same url must always yield the same code
// (ON CONFLICT (url) in the database).
func TestShortenIsIdempotent(t *testing.T) {
	const target = "https://example.com/e2e/idempotent-check"

	first := shortenJSON(t, target)
	second := shortenJSON(t, target)

	if first.Code != second.Code {
		t.Errorf("the same url produced different codes: %q and %q", first.Code, second.Code)
	}
}

func TestConcurrentShorten(t *testing.T) {
	target := fmt.Sprintf("https://example.com/e2e/concurrent/%d", time.Now().UnixNano())
	var codes [24]string
	t.Run("requests", func(t *testing.T) {
		for i := range codes {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				codes[i] = shortenJSON(t, target).Code
			})
		}
	})
	for _, code := range codes {
		if code != codes[0] {
			t.Fatalf("concurrent requests returned different codes: %v", codes)
		}
	}
}

// TestShortenRejectsBadInput: the server must answer 400 on malformed input.
func TestShortenRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty url", `{"url":""}`},
		{"unsafe code", `{"url":"https://example.com","custom_code":"bad/code"}`},
		{"code too long", `{"url":"https://example.com","custom_code":"abcdefghijklmnopqrstuvwxyz1234567"}`},
		{"negative ttl", `{"url":"https://example.com","ttl_seconds":-1}`},
		{"zero ttl", `{"url":"https://example.com","ttl_seconds":0}`},
		{"ttl too long", `{"url":"https://example.com","ttl_seconds":31536001}`},
		{"broken json", `{"url":`},
		{"trailing data", `{"url":"https://example.com"} {}`},
		{"port without host", `{"url":"http://:8080/path"}`},
		{"javascript scheme", `{"url":"javascript:alert(1)"}`},
		{"no scheme", `{"url":"example.com"}`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp, err := http.Post(baseURL()+"/api/v1/shorten", "application/json", strings.NewReader(c.body))
			if err != nil {
				t.Fatalf("POST /api/v1/shorten: %v", err)
			}
			defer resp.Body.Close()

			if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
				t.Errorf("expected JSON error, got %q", resp.Header.Get("Content-Type"))
			}
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("expected 400, got %d", resp.StatusCode)
			}
		})
	}
}

// TestRedirectUnknownCodeReturns404: an unknown code must give 404, not a redirect.
func TestRedirectUnknownCodeReturns404(t *testing.T) {
	resp, err := noRedirectClient().Get(baseURL() + "/r/e2e-definitely-missing")
	if err != nil {
		t.Fatalf("GET /r/...: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404, got %d", resp.StatusCode)
	}
}

func TestCustomLink(t *testing.T) {
	code := fmt.Sprintf("e2e_%d", time.Now().UnixNano())
	target := "https://example.com/" + code
	form := url.Values{"url": {target}, "custom_code": {code}, "ttl_seconds": {"1"}}
	resp, err := http.PostForm(baseURL()+"/shorten", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	html, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(html), "/stats/"+code) {
		t.Fatalf("shorten returned %d %s", resp.StatusCode, html)
	}

	client := noRedirectClient()
	checkRedirect := func(want int) {
		t.Helper()
		resp, err := client.Get(baseURL() + "/r/" + code)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want || (want == http.StatusFound && resp.Header.Get("Location") != target) {
			t.Fatalf("redirect: got %d %s, expected %d", resp.StatusCode, resp.Header.Get("Location"), want)
		}
	}
	for method, want := range map[string]int{http.MethodHead: http.StatusFound, http.MethodPost: http.StatusMethodNotAllowed} {
		req, err := http.NewRequest(method, baseURL()+"/r/"+code, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s redirect: got %d, want %d", method, resp.StatusCode, want)
		}
	}
	checkRedirect(http.StatusFound)
	checkRedirect(http.StatusFound)

	conflict, err := http.Post(baseURL()+"/api/v1/shorten", "application/json", strings.NewReader(fmt.Sprintf(`{"url":"https://other.example.com","custom_code":%q}`, code)))
	if err != nil {
		t.Fatal(err)
	}
	defer conflict.Body.Close()
	if conflict.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate code: got %d", conflict.StatusCode)
	}
	plain := shortenJSON(t, target)
	if plain.Code == code || plain.Code != shortenJSON(t, target).Code {
		t.Fatal("custom code affected the permanent link")
	}

	deadline := time.Now().Add(15 * time.Second)
	for {
		stats, err := client.Get(baseURL() + "/api/v1/stats/" + code)
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Visits    int        `json:"visits"`
			Expired   bool       `json:"expired"`
			ExpiresAt *time.Time `json:"expires_at"`
		}
		err = json.NewDecoder(stats.Body).Decode(&result)
		stats.Body.Close()
		if err != nil || stats.StatusCode != http.StatusOK || result.ExpiresAt == nil {
			t.Fatalf("stats %d: %+v %v", stats.StatusCode, result, err)
		}
		if result.Expired && result.Visits == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected expired link and two visits, got %+v", result)
		}
		time.Sleep(150 * time.Millisecond)
	}
	checkRedirect(http.StatusNotFound)
	stats, err := client.Get(baseURL() + "/stats/" + code)
	if err != nil {
		t.Fatal(err)
	}
	defer stats.Body.Close()
	html, _ = io.ReadAll(stats.Body)
	if stats.StatusCode != http.StatusOK || !strings.Contains(string(html), "<dd>2</dd>") {
		t.Fatalf("statistics page returned %d %s", stats.StatusCode, html)
	}
}
