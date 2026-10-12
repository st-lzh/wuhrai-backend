// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package http

import (
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"golang.org/x/time/rate"
	"k8s.io/klog/v2"
)

// RateLimitConfig 控制 HTTP 限流。RPS=0 表示禁用限流。
type RateLimitConfig struct {
	// RPS 每秒允许的请求数（按 actor key 桶计算）。
	RPS float64
	// Burst 允许的瞬时突发数；通常设为 RPS 的 2-4 倍。
	Burst int
	// IdleTimeout 桶空闲多久后被回收，避免内存泄漏。默认 10 分钟。
	IdleTimeout time.Duration
}

// DefaultRateLimitConfig 返回一个生产合理的默认值：
// 每个 actor 每秒 10 个请求，瞬时突发 30。
func DefaultRateLimitConfig() *RateLimitConfig {
	return &RateLimitConfig{
		RPS:         10,
		Burst:       30,
		IdleTimeout: 10 * time.Minute,
	}
}

// rateLimiter 持有 per-actor 的 token bucket，按需创建，定期清理。
type rateLimiter struct {
	cfg     *RateLimitConfig
	mu      sync.Mutex
	buckets map[string]*bucketEntry
}

type bucketEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

func newRateLimiter(cfg *RateLimitConfig) *rateLimiter {
	if cfg == nil {
		cfg = DefaultRateLimitConfig()
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 10 * time.Minute
	}
	rl := &rateLimiter{
		cfg:     cfg,
		buckets: make(map[string]*bucketEntry),
	}
	go rl.cleanupLoop()
	return rl
}

// keyFor 计算限流 key。优先用 actor 身份，匿名则退化到 remote address。
func keyFor(r *http.Request) string {
	a := journal.ActorFromContext(r.Context())
	if a != nil && a.Method != journal.AuthMethodAnonymous && a.Subject != "" {
		// 同一个 subject + 不同 KeyID 视作同一限流 key（按用户限流而非按密钥）。
		return string(a.Method) + ":" + a.Subject
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return "anon:" + host
}

// allow 拿到（或创建）对应桶并尝试取令牌。
func (rl *rateLimiter) allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	entry, ok := rl.buckets[key]
	if !ok {
		entry = &bucketEntry{
			limiter: rate.NewLimiter(rate.Limit(rl.cfg.RPS), rl.cfg.Burst),
		}
		rl.buckets[key] = entry
	}
	entry.lastSeen = time.Now()
	return entry.limiter.Allow()
}

// cleanupLoop 周期清理空闲桶。
func (rl *rateLimiter) cleanupLoop() {
	tick := time.NewTicker(rl.cfg.IdleTimeout / 2)
	defer tick.Stop()
	for range tick.C {
		rl.cleanup()
	}
}

func (rl *rateLimiter) cleanup() {
	cutoff := time.Now().Add(-rl.cfg.IdleTimeout)
	rl.mu.Lock()
	defer rl.mu.Unlock()
	for k, e := range rl.buckets {
		if e.lastSeen.Before(cutoff) {
			delete(rl.buckets, k)
		}
	}
}

// rateLimitMiddleware 替代原占位实现：按 actor 限流。
// 配置在 s.agentConfig.RateLimitConfig 中；nil 或 RPS<=0 时整个中间件直通。
func (s *Server) rateLimitMiddleware(next http.Handler) http.Handler {
	var cfg *RateLimitConfig
	if s.agentConfig != nil {
		cfg = s.agentConfig.RateLimitConfig
	}
	if cfg == nil || cfg.RPS <= 0 {
		return next
	}
	rl := newRateLimiter(cfg)
	klog.Infof("[RateLimit] 已启用：RPS=%.1f burst=%d idleTimeout=%s", cfg.RPS, cfg.Burst, cfg.IdleTimeout)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 不限流 bypass paths
		if r.URL.Path == "/api/health" || r.URL.Path == "/api/version" {
			next.ServeHTTP(w, r)
			return
		}
		key := keyFor(r)
		if !rl.allow(key) {
			klog.V(2).Infof("[RateLimit] 429 key=%s path=%s", key, r.URL.Path)
			w.Header().Set("Retry-After", "1")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate_limited","message":"too many requests"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}
