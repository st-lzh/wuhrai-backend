// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package http

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
)

// helper：写一个临时 API keys 文件并返回路径
func writeKeysFile(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "keys.yaml")
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatalf("write keys file: %v", err)
	}
	return p
}

// helper：构造一个 echo handler，把 actor 写到响应里供测试断言
func actorEchoHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := journal.ActorFromContext(r.Context())
		w.Header().Set("X-Actor-Subject", a.Subject)
		w.Header().Set("X-Actor-Method", string(a.Method))
		w.Header().Set("X-Actor-KeyID", a.KeyID)
		w.Header().Set("X-Actor-Roles", strings.Join(a.Roles, ","))
		w.Header().Set("X-Actor-Impersonated-By", a.ImpersonatedBy)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
}

func TestNewAuthMiddleware_DisabledPassesThrough(t *testing.T) {
	m, err := NewAuthMiddleware(&AuthConfig{Enabled: false})
	if err != nil {
		t.Fatalf("NewAuthMiddleware: %v", err)
	}
	h := m.Middleware(actorEchoHandler())
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/query", nil)
	h.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Errorf("expected 200 in disabled mode, got %d", rec.Code)
	}
	if got := rec.Header().Get("X-Actor-Method"); got != string(journal.AuthMethodAnonymous) {
		t.Errorf("expected anonymous actor, got %q", got)
	}
	if rec.Header().Get("X-Request-ID") == "" {
		t.Error("X-Request-ID should be set even in disabled mode")
	}
}

func TestNewAuthMiddleware_EnabledRequiresKeysOrOIDC(t *testing.T) {
	_, err := NewAuthMiddleware(&AuthConfig{Enabled: true})
	if err == nil {
		t.Fatal("expected error when enabled with no keys/OIDC")
	}
}

func TestAuthMiddleware_BypassPaths(t *testing.T) {
	keys := writeKeysFile(t, `keys:
  - id: ci
    secret: "ci-secret"
    subject: "ci@team"
`)
	m, err := NewAuthMiddleware(&AuthConfig{
		Enabled:     true,
		APIKeysFile: keys,
	})
	if err != nil {
		t.Fatalf("NewAuthMiddleware: %v", err)
	}
	h := m.Middleware(actorEchoHandler())

	for _, p := range []string{"/api/health", "/api/version"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", p, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Errorf("bypass path %s expected 200, got %d", p, rec.Code)
		}
		if rec.Header().Get("X-Actor-Method") != string(journal.AuthMethodAnonymous) {
			t.Errorf("bypass path %s should yield anonymous actor", p)
		}
	}
}

func TestAuthMiddleware_MissingCredentials401(t *testing.T) {
	keys := writeKeysFile(t, `keys:
  - id: ci
    secret: "ci-secret"
    subject: "ci@team"
`)
	m, _ := NewAuthMiddleware(&AuthConfig{Enabled: true, APIKeysFile: keys})
	h := m.Middleware(actorEchoHandler())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/query", nil)
	h.ServeHTTP(rec, req)

	if rec.Code != 401 {
		t.Errorf("expected 401 without credentials, got %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("WWW-Authenticate"), "Bearer") {
		t.Error("expected WWW-Authenticate header with Bearer scheme")
	}
}

func TestAuthMiddleware_APIKey_XAPIKeyHeader(t *testing.T) {
	keys := writeKeysFile(t, `keys:
  - id: ci
    secret: "ci-secret"
    subject: "ci@team"
  - id: ops
    secret: "ops-secret"
    subject: "ops-team"
`)
	m, _ := NewAuthMiddleware(&AuthConfig{Enabled: true, APIKeysFile: keys})
	h := m.Middleware(actorEchoHandler())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/query", nil)
	req.Header.Set("X-API-Key", "ops-secret")
	h.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("expected 200 with valid API key, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Actor-Subject") != "ops-team" {
		t.Errorf("expected subject ops-team, got %q", rec.Header().Get("X-Actor-Subject"))
	}
	if rec.Header().Get("X-Actor-KeyID") != "ops" {
		t.Errorf("expected keyId ops, got %q", rec.Header().Get("X-Actor-KeyID"))
	}
	if rec.Header().Get("X-Actor-Method") != string(journal.AuthMethodAPIKey) {
		t.Errorf("expected method api-key, got %q", rec.Header().Get("X-Actor-Method"))
	}
}

func TestAuthMiddleware_APIKey_BearerFallback(t *testing.T) {
	keys := writeKeysFile(t, `keys:
  - id: ci
    secret: "ci-secret"
    subject: "ci@team"
`)
	m, _ := NewAuthMiddleware(&AuthConfig{Enabled: true, APIKeysFile: keys})
	h := m.Middleware(actorEchoHandler())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/query", nil)
	req.Header.Set("Authorization", "Bearer ci-secret")
	h.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Errorf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Actor-Subject") != "ci@team" {
		t.Errorf("expected ci@team, got %q", rec.Header().Get("X-Actor-Subject"))
	}
}

func TestAuthMiddleware_BadAPIKey401(t *testing.T) {
	keys := writeKeysFile(t, `keys:
  - id: ci
    secret: "ci-secret"
    subject: "ci@team"
`)
	m, _ := NewAuthMiddleware(&AuthConfig{Enabled: true, APIKeysFile: keys})
	h := m.Middleware(actorEchoHandler())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/query", nil)
	req.Header.Set("X-API-Key", "wrong")
	h.ServeHTTP(rec, req)

	if rec.Code != 401 {
		t.Errorf("expected 401 for bad key, got %d", rec.Code)
	}
}

func TestAuthMiddleware_BearerJWTRejectedWithoutOIDC(t *testing.T) {
	keys := writeKeysFile(t, `keys:
  - id: ci
    secret: "ci-secret"
    subject: "ci@team"
`)
	m, _ := NewAuthMiddleware(&AuthConfig{Enabled: true, APIKeysFile: keys})
	h := m.Middleware(actorEchoHandler())

	// 三段式 JWT 看起来像 OIDC token，但没配 OIDC 应该被拒绝
	jwtish := "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.sig"
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/query", nil)
	req.Header.Set("Authorization", "Bearer "+jwtish)
	h.ServeHTTP(rec, req)

	if rec.Code != 401 {
		t.Errorf("expected 401 for JWT without OIDC, got %d", rec.Code)
	}
}

func TestAuthMiddleware_RequestIDPropagated(t *testing.T) {
	m, _ := NewAuthMiddleware(&AuthConfig{Enabled: false})
	var seenReqID string
	h := m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenReqID = journal.RequestIDFromContext(r.Context())
		w.WriteHeader(200)
	}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/health", nil)
	req.Header.Set("X-Request-ID", "trace-abc")
	h.ServeHTTP(rec, req)

	if seenReqID != "trace-abc" {
		t.Errorf("expected request id 'trace-abc' to propagate, got %q", seenReqID)
	}
	if rec.Header().Get("X-Request-ID") != "trace-abc" {
		t.Errorf("expected X-Request-ID echoed in response, got %q", rec.Header().Get("X-Request-ID"))
	}
}

func TestLoadAPIKeys_RejectsMissingFields(t *testing.T) {
	bad := writeKeysFile(t, `keys:
  - id: x
    secret: ""
    subject: "u"
`)
	if _, err := loadAPIKeys(bad); err == nil {
		t.Error("expected error on missing secret")
	}
}

// ---- X-Actor impersonation + roles ----

func TestAuthMiddleware_XActor_HonoredForAdminKey(t *testing.T) {
	keys := writeKeysFile(t, `keys:
  - id: frontend
    secret: "frontend-secret"
    subject: "frontend-bot"
    roles: ["admin"]
`)
	m, _ := NewAuthMiddleware(&AuthConfig{Enabled: true, APIKeysFile: keys})
	h := m.Middleware(actorEchoHandler())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/improve/lessons", nil)
	req.Header.Set("X-API-Key", "frontend-secret")
	req.Header.Set("X-Actor", "alice@team")
	h.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("want 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Actor-Subject"); got != "alice@team" {
		t.Errorf("expected subject overridden to alice@team, got %q", got)
	}
	if got := rec.Header().Get("X-Actor-Impersonated-By"); got != "frontend/frontend-bot" {
		t.Errorf("expected impersonated-by to record original key, got %q", got)
	}
	// 仍保留 admin role 信息
	if got := rec.Header().Get("X-Actor-Roles"); got != "admin" {
		t.Errorf("expected roles preserved, got %q", got)
	}
}

func TestAuthMiddleware_XActor_IgnoredForNonAdminKey(t *testing.T) {
	keys := writeKeysFile(t, `keys:
  - id: chat
    secret: "chat-secret"
    subject: "chat-bot"
    roles: ["chat"]
`)
	m, _ := NewAuthMiddleware(&AuthConfig{Enabled: true, APIKeysFile: keys})
	h := m.Middleware(actorEchoHandler())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/query", nil)
	req.Header.Set("X-API-Key", "chat-secret")
	req.Header.Set("X-Actor", "attacker")
	h.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if got := rec.Header().Get("X-Actor-Subject"); got != "chat-bot" {
		t.Errorf("non-admin must not be overridden; got %q", got)
	}
	if got := rec.Header().Get("X-Actor-Impersonated-By"); got != "" {
		t.Errorf("ImpersonatedBy should be empty, got %q", got)
	}
}

func TestAuthMiddleware_XActor_InvalidValueRejected(t *testing.T) {
	keys := writeKeysFile(t, `keys:
  - id: admin
    secret: "admin-secret"
    subject: "admin-bot"
    roles: ["admin"]
`)
	m, _ := NewAuthMiddleware(&AuthConfig{Enabled: true, APIKeysFile: keys})
	h := m.Middleware(actorEchoHandler())

	cases := []struct {
		name  string
		value string
	}{
		{"empty", ""},
		{"too long", strings.Repeat("x", 129)},
		{"control char", "alice\x00admin"},
		{"unicode", "用户"},
		{"tab", "alice\tadmin"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest("POST", "/api/v1/improve/lessons", nil)
			req.Header.Set("X-API-Key", "admin-secret")
			if c.value != "" {
				req.Header.Set("X-Actor", c.value)
			}
			h.ServeHTTP(rec, req)
			if rec.Code != 200 {
				t.Fatalf("want 200, got %d", rec.Code)
			}
			// Subject 应保持原 admin-bot
			if got := rec.Header().Get("X-Actor-Subject"); got != "admin-bot" {
				t.Errorf("invalid X-Actor %q should be ignored, got subject=%q", c.value, got)
			}
		})
	}
}

func TestAPIKey_HasRole(t *testing.T) {
	k := &APIKey{Roles: []string{"admin", "reader"}}
	if !k.HasRole("admin") {
		t.Error("want admin true")
	}
	if k.HasRole("write") {
		t.Error("want write false")
	}
	var nilKey *APIKey
	if nilKey.HasRole("any") {
		t.Error("nil key should not have any role")
	}
}

func TestLooksLikeJWT(t *testing.T) {
	cases := map[string]bool{
		"a.b.c":           true,
		"plain-secret":    false,
		"a.b":             false,
		"a.b.c.d":         false,
		"":                false,
		"..":              false,
		"abc..def":        false,
	}
	for in, want := range cases {
		if got := looksLikeJWT(in); got != want {
			t.Errorf("looksLikeJWT(%q) = %v, want %v", in, got, want)
		}
	}
}
