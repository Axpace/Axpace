package directory_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/axpace/axpace/internal/config"
	"github.com/axpace/axpace/internal/directory"
	"github.com/axpace/axpace/internal/identity"
)

func TestDirectoryHealthStatsCORSAndRateLimit(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	ds, err := directory.Open(filepath.Join(t.TempDir(), "dir.db"), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	ds.SearchRatePerMin = 4 // burst = max(4/4, 1) = 1
	ds.RegisterRatePerMin = 4
	srv.Config.Handler = ds.Handler()

	// Health endpoint.
	resp, err := srv.Client().Get(srv.URL + directory.HealthPath)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("health status=%d cors=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	resp.Body.Close()

	// Stats endpoint.
	resp, err = srv.Client().Get(srv.URL + directory.StatsPath)
	if err != nil {
		t.Fatal(err)
	}
	var st directory.Stats
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if st.Service != "axpace-directory" || st.Hubs != 0 {
		t.Fatalf("stats = %+v", st)
	}

	// Rate limiting on /v1/search: burst=1 so rapid burst hits 429.
	hit429 := false
	for range 5 {
		r, err := srv.Client().Get(srv.URL + directory.SearchPath + "?q=art")
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode == http.StatusTooManyRequests {
			hit429 = true
		}
		r.Body.Close()
	}
	if !hit429 {
		t.Fatal("expected 429 Too Many Requests when exceeding SearchRatePerMin")
	}
}

func TestDirectorySSRFGuard(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	defer srv.Close()

	ds, err := directory.Open(filepath.Join(t.TempDir(), "dir.db"), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	ds.AllowHTTP = false
	ds.RegisterRatePerMin = -1
	srv.Config.Handler = ds.Handler()

	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	for _, badURL := range []string{
		"http://example.com",
		"https://localhost",
		"https://127.0.0.1",
		"https://192.168.1.50",
		"https://10.0.0.1",
	} {
		tok, _ := identity.SignToken(priv, srv.URL, "", time.Now())
		req, _ := http.NewRequest(http.MethodPost, srv.URL+directory.RegisterPath, strings.NewReader(`{"url":"`+badURL+`"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("url %q: status = %d, want 400", badURL, resp.StatusCode)
		}
	}
}

func TestDirectoryEffectiveURL(t *testing.T) {
	t.Setenv("AXPACE_DIRECTORY", "")
	if got := (config.Directory{}).EffectiveURL("https://directory.axpace.dev"); got != "https://directory.axpace.dev" {
		t.Fatalf("default = %q", got)
	}
	if got := (config.Directory{Disabled: true}).EffectiveURL("https://directory.axpace.dev"); got != "" {
		t.Fatalf("disabled = %q, want empty", got)
	}
	if got := (config.Directory{URL: "https://custom.example.com/"}).EffectiveURL("https://directory.axpace.dev"); got != "https://custom.example.com" {
		t.Fatalf("custom = %q", got)
	}
	t.Setenv("AXPACE_DIRECTORY", "off")
	if got := (config.Directory{URL: "https://custom.example.com"}).EffectiveURL("https://directory.axpace.dev"); got != "" {
		t.Fatalf("env off = %q, want empty", got)
	}
	t.Setenv("AXPACE_DIRECTORY", "https://override.example.com")
	if got := (config.Directory{Disabled: true}).EffectiveURL("https://directory.axpace.dev"); got != "https://override.example.com" {
		t.Fatalf("env override = %q", got)
	}
}

func TestDirectoryPrune(t *testing.T) {
	ds, err := directory.Open(filepath.Join(t.TempDir(), "dir.db"), "https://dir.example.com")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	n, err := ds.Prune(context.Background(), 24*time.Hour)
	if err != nil || n != 0 {
		t.Fatalf("Prune empty = %d, %v", n, err)
	}
}
