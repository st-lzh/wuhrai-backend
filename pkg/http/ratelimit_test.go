// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package http

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
)

// noopHandler 200 OK，用于压测中间件。
func noopHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}

func TestRateLimiter_AllowsUpToBurst(t *testing.T) {
	rl := newRateLimiter(&RateLimitConfig{RPS: 1, Burst: 5, IdleTimeout: time.Minute})
	allowed := 0
	for i := 0; i < 10; i++ {
		if rl.allow("user-a") {
			allowed++
		}
	}
	if allowed != 5 {
		t.Errorf("expected 5 allowed (burst), got %d", allowed)
	}
}

func TestRateLimiter_PerActorIsolation(t *testing.T) {
	rl := newRateLimiter(&RateLimitConfig{RPS: 1, Burst: 3, IdleTimeout: time.Minute})
	// 把 user-a 的桶用光
	for i := 0; i < 5; i++ {
		rl.allow("user-a")
	}
	// user-b 应该不受影响
	for i := 0; i < 3; i++ {
		if !rl.allow("user-b") {
			t.Errorf("user-b request %d should be allowed, was throttled", i)
		}
	}
}

func TestRateLimiter_KeyForUsesActor(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/query", nil)
	ctx := journal.WithActor(r.Context(), &journal.Actor{
		Subject: "alice",
		Method:  journal.AuthMethodAPIKey,
		KeyID:   "ci-runner",
	})
	r = r.WithContext(ctx)
	got := keyFor(r)
	want := "api-key:alice"
	if got != want {
		t.Errorf("keyFor: got %q, want %q", got, want)
	}
}

func TestRateLimiter_KeyForFallsBackToRemoteAddr(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/query", nil)
	r.RemoteAddr = "203.0.113.5:9999"
	got := keyFor(r)
	if got != "anon:203.0.113.5" {
		t.Errorf("keyFor anonymous: got %q, want anon:203.0.113.5", got)
	}
}

func TestRateLimitMiddleware_DisabledWhenRPSZero(t *testing.T) {
	s := &Server{agentConfig: &AgentConfig{RateLimitConfig: nil}}
	h := s.rateLimitMiddleware(noopHandler())
	for i := 0; i < 1000; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/query", nil)
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("disabled limiter should pass all; req %d got %d", i, rec.Code)
		}
	}
}

func TestRateLimitMiddleware_BypassesHealthAndVersion(t *testing.T) {
	s := &Server{agentConfig: &AgentConfig{
		RateLimitConfig: &RateLimitConfig{RPS: 1, Burst: 1, IdleTimeout: time.Minute},
	}}
	h := s.rateLimitMiddleware(noopHandler())

	for _, p := range []string{"/api/health", "/api/version"} {
		// 即便瞬时大量请求，bypass 路径也不会被限流
		for i := 0; i < 50; i++ {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("GET", p, nil)
			h.ServeHTTP(rec, req)
			if rec.Code != 200 {
				t.Errorf("bypass %s req %d got %d", p, i, rec.Code)
			}
		}
	}
}

func TestRateLimitMiddleware_ReturnsTooManyRequests(t *testing.T) {
	s := &Server{agentConfig: &AgentConfig{
		RateLimitConfig: &RateLimitConfig{RPS: 1, Burst: 2, IdleTimeout: time.Minute},
	}}
	h := s.rateLimitMiddleware(noopHandler())

	makeReq := func() int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/query", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		// 注入 actor 让 key 稳定
		ctx := journal.WithActor(req.Context(), &journal.Actor{
			Subject: "tester", Method: journal.AuthMethodAPIKey,
		})
		req = req.WithContext(ctx)
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	// 前两个请求应该 200（burst=2）
	if got := makeReq(); got != 200 {
		t.Errorf("req 1: expected 200, got %d", got)
	}
	if got := makeReq(); got != 200 {
		t.Errorf("req 2: expected 200, got %d", got)
	}
	// 第三个请求应该 429
	if got := makeReq(); got != 429 {
		t.Errorf("req 3: expected 429, got %d", got)
	}
}

func TestRateLimiter_CleanupRemovesIdleBuckets(t *testing.T) {
	rl := newRateLimiter(&RateLimitConfig{RPS: 1, Burst: 1, IdleTimeout: 50 * time.Millisecond})
	rl.allow("user-x")
	if len(rl.buckets) != 1 {
		t.Fatalf("expected 1 bucket, got %d", len(rl.buckets))
	}
	time.Sleep(80 * time.Millisecond)
	rl.cleanup()
	if len(rl.buckets) != 0 {
		t.Errorf("expected idle bucket evicted, got %d remaining", len(rl.buckets))
	}
}
