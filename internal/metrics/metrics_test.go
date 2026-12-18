package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRegistryExpositionAndMerge(t *testing.T) {
	r1 := NewRegistry()
	c := r1.NewCounterVec("axpace_test_requests_total", "Test requests\nwith newline", "endpoint", "status")
	c.With("/v1/search", "200").Inc()
	c.With("/v1/search", "200").Add(2)

	g := r1.NewGauge("axpace_test_gauge", "A gauge")
	g.Set(42)

	h := r1.NewHistogramVec("axpace_test_duration_seconds", "Latency", []string{"op"}, 0.1, 1.0)
	h.With("proxy").Observe(0.05)
	h.With("proxy").Observe(0.5)

	r2 := NewRegistry()
	r2.NewFuncGauge("axpace_test_dynamic", "Dynamic value", func() float64 { return 7 })
	RegisterRuntime(r2, "testsvc", time.Now().Add(-10*time.Second))

	root := NewRegistry()
	root.Merge(r1)
	root.Merge(r2)

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	root.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != ContentType {
		t.Fatalf("Content-Type = %q, want %q", ct, ContentType)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`# HELP axpace_test_requests_total Test requests\nwith newline`,
		`# TYPE axpace_test_requests_total counter`,
		`axpace_test_requests_total{endpoint="/v1/search",status="200"} 3`,
		`axpace_test_gauge 42`,
		`axpace_test_duration_seconds_bucket{op="proxy",le="0.1"} 1`,
		`axpace_test_duration_seconds_bucket{op="proxy",le="1"} 2`,
		`axpace_test_duration_seconds_bucket{op="proxy",le="+Inf"} 2`,
		`axpace_test_duration_seconds_sum{op="proxy"} 0.55`,
		`axpace_test_duration_seconds_count{op="proxy"} 2`,
		`axpace_test_dynamic 7`,
		`axpace_uptime_seconds{service="testsvc"}`,
		`axpace_go_goroutines `,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in metrics output:\n%s", want, body)
		}
	}
}

func TestProtectHandler(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	t.Run("no token allows loopback only", func(t *testing.T) {
		h := ProtectHandler(okHandler, "")

		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("loopback status = %d, want 200", rec.Code)
		}

		reqRemote := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		reqRemote.RemoteAddr = "203.0.113.10:12345"
		recRemote := httptest.NewRecorder()
		h.ServeHTTP(recRemote, reqRemote)
		if recRemote.Code != http.StatusForbidden {
			t.Fatalf("remote status = %d, want 403", recRemote.Code)
		}
	})

	t.Run("with token enforces bearer auth", func(t *testing.T) {
		h := ProtectHandler(okHandler, "secret-token")

		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.RemoteAddr = "203.0.113.10:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("missing token status = %d, want 401", rec.Code)
		}

		reqGood := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		reqGood.RemoteAddr = "203.0.113.10:12345"
		reqGood.Header.Set("Authorization", "Bearer secret-token")
		recGood := httptest.NewRecorder()
		h.ServeHTTP(recGood, reqGood)
		if recGood.Code != http.StatusOK {
			t.Fatalf("valid token status = %d, want 200", recGood.Code)
		}
	})
}
