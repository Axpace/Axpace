package platform_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/axpace/axpace/internal/platform"
)

func TestPlatformRateLimitAndProxyClientIP(t *testing.T) {
	ps, err := platform.Open(platform.Config{
		URL:            "https://api.axpace.app",
		WebURL:         "https://axpace.app",
		DataDir:        t.TempDir(),
		AllowHTTP:      true,
		AllowDevAuth:   true,
		ClientIPHeader: "Fly-Client-IP",
		AuthRatePerMin: 4, // burst = 1
		OrderRatePerMin: 4,
		APIRatePerMin:  4,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	h := ps.Handler()

	// First request from client A succeeds (or hits validation), second hits 429 immediately.
	req1 := httptest.NewRequest(http.MethodGet, "/api/auth/providers", nil)
	req1.RemoteAddr = "172.19.0.10:50000"
	req1.Header.Set("Fly-Client-IP", "198.51.100.1")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first request status = %d, want 200", rec1.Code)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/auth/providers", nil)
	req2.RemoteAddr = "172.19.0.10:50001"
	req2.Header.Set("Fly-Client-IP", "198.51.100.1")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("second request from same Fly-Client-IP status = %d, want 429", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429")
	}

	// Different Fly-Client-IP from trusted private proxy gets its own bucket.
	req3 := httptest.NewRequest(http.MethodGet, "/api/auth/providers", nil)
	req3.RemoteAddr = "172.19.0.10:50002"
	req3.Header.Set("Fly-Client-IP", "198.51.100.2")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("different Fly-Client-IP status = %d, want 200", rec3.Code)
	}

	// Direct public peer cannot spoof Fly-Client-IP to bypass rate limit.
	reqPub1 := httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(`{}`))
	reqPub1.RemoteAddr = "203.0.113.55:40000"
	reqPub1.Header.Set("Fly-Client-IP", "198.51.100.10")
	recPub1 := httptest.NewRecorder()
	h.ServeHTTP(recPub1, reqPub1)
	if recPub1.Code != http.StatusUnauthorized {
		t.Fatalf("first public order status = %d, want 401", recPub1.Code)
	}

	reqPub2 := httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(`{}`))
	reqPub2.RemoteAddr = "203.0.113.55:40001"
	reqPub2.Header.Set("Fly-Client-IP", "198.51.100.11") // spoofed header must be ignored
	recPub2 := httptest.NewRecorder()
	h.ServeHTTP(recPub2, reqPub2)
	if recPub2.Code != http.StatusTooManyRequests {
		t.Fatalf("second public order with spoofed header status = %d, want 429", recPub2.Code)
	}
}
