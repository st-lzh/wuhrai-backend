// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License (the "License");
// you may not use this file except in compliance with the License.

package http

import (
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"k8s.io/klog/v2"
	"sigs.k8s.io/yaml"
)

// 暴露 journal 包的 actor 类型 + 常量为本包别名，便于现有 server.go 调用。
type Actor = journal.Actor
type AuthMethod = journal.AuthMethod

const (
	AuthMethodAPIKey    = journal.AuthMethodAPIKey
	AuthMethodOIDC      = journal.AuthMethodOIDC
	AuthMethodAnonymous = journal.AuthMethodAnonymous
)

// WithActor 是 journal.WithActor 的便捷转发。
func WithActor(ctx context.Context, a *Actor) context.Context {
	return journal.WithActor(ctx, a)
}

// ActorFromContext 是 journal.ActorFromContext 的便捷转发。
func ActorFromContext(ctx context.Context) *Actor {
	return journal.ActorFromContext(ctx)
}

// RequestIDFromContext 是 journal.RequestIDFromContext 的便捷转发。
func RequestIDFromContext(ctx context.Context) string {
	return journal.RequestIDFromContext(ctx)
}

// APIKey 是配置文件中的一项 API Key 条目。
type APIKey struct {
	ID      string `json:"id" yaml:"id"`
	Secret  string `json:"secret" yaml:"secret"`
	Subject string `json:"subject" yaml:"subject"`

	// Roles 是这个 API key 拥有的角色集合。常用值：
	//   admin   — 可以信任 X-Actor header（用于前端代理多用户场景）
	//   reader  — 只读 endpoint
	//   chat    — 仅聊天用 endpoint
	// 为空时不附带特殊权限（视为 chat-only）。
	Roles []string `json:"roles,omitempty" yaml:"roles,omitempty"`
}

// HasRole 检查 API key 是否拥有指定角色（大小写敏感）。
func (k *APIKey) HasRole(role string) bool {
	if k == nil {
		return false
	}
	for _, r := range k.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// apiKeysFile 是 API keys YAML 文件的顶层结构。
type apiKeysFile struct {
	Keys []APIKey `json:"keys" yaml:"keys"`
}

// AuthConfig 控制 HTTP 鉴权中间件的行为。
type AuthConfig struct {
	// Enabled 为 false 时整个中间件直通；用于本地开发。
	Enabled bool

	// APIKeysFile 是 YAML 文件路径；为空则只支持 OIDC。
	APIKeysFile string

	// OIDCIssuerURL 是 OIDC Provider 的 issuer URL（用于发现 JWKS）。
	OIDCIssuerURL string

	// OIDCClientID 是期望的 audience；如果设置，token 的 aud 必须包含这个值。
	OIDCClientID string

	// BypassPaths 是无需鉴权的路径；默认包含 /api/health 和 /api/version。
	BypassPaths []string
}

// AuthMiddleware 持有 API key 列表和 OIDC 验证器。线程安全。
type AuthMiddleware struct {
	cfg     *AuthConfig
	apiKeys []APIKey
	oidc    *oidcVerifier
}

// NewAuthMiddleware 加载 API keys 文件、（可选地）连接 OIDC issuer，
// 返回一个 ready-to-use 的中间件。如果 cfg.Enabled=false，返回一个直通的
// 中间件（仍会注入一个 anonymous actor）。
func NewAuthMiddleware(cfg *AuthConfig) (*AuthMiddleware, error) {
	if cfg == nil {
		cfg = &AuthConfig{Enabled: false}
	}
	m := &AuthMiddleware{cfg: cfg}

	if cfg.Enabled {
		if cfg.APIKeysFile != "" {
			keys, err := loadAPIKeys(cfg.APIKeysFile)
			if err != nil {
				return nil, fmt.Errorf("loading api keys file: %w", err)
			}
			m.apiKeys = keys
			klog.Infof("[Auth] 加载了 %d 个 API key", len(keys))
		}

		if cfg.OIDCIssuerURL != "" {
			v, err := newOIDCVerifier(cfg.OIDCIssuerURL, cfg.OIDCClientID)
			if err != nil {
				return nil, fmt.Errorf("initializing OIDC verifier: %w", err)
			}
			m.oidc = v
			klog.Infof("[Auth] OIDC 验证器已就绪: issuer=%s aud=%s", cfg.OIDCIssuerURL, cfg.OIDCClientID)
		}

		if len(m.apiKeys) == 0 && m.oidc == nil {
			return nil, errors.New("auth enabled but no API keys file and no OIDC issuer configured")
		}
	}

	return m, nil
}

// loadAPIKeys 从 YAML 文件读取 API keys 列表。
func loadAPIKeys(path string) ([]APIKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f apiKeysFile
	if err := yaml.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("parsing yaml: %w", err)
	}
	for i, k := range f.Keys {
		if k.ID == "" || k.Secret == "" || k.Subject == "" {
			return nil, fmt.Errorf("api key #%d missing id/secret/subject", i)
		}
	}
	return f.Keys, nil
}

// Middleware returns the http.Handler middleware function.
func (m *AuthMiddleware) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 注入 request ID（用于 audit / journal）。
		reqID := r.Header.Get("X-Request-ID")
		if reqID == "" {
			reqID = newRequestID()
		}
		w.Header().Set("X-Request-ID", reqID)
		ctx := journal.WithRequestID(r.Context(), reqID)

		// 鉴权关闭：注入 anonymous actor（携带 remote addr + request id）。
		if !m.cfg.Enabled {
			actor := &Actor{
				Subject:    "anonymous",
				Method:     AuthMethodAnonymous,
				RemoteAddr: r.RemoteAddr,
				RequestID:  reqID,
			}
			ctx = WithActor(ctx, actor)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		// Bypass：/api/health, /api/version 等。
		if m.isBypassPath(r.URL.Path) {
			actor := &Actor{
				Subject:    "anonymous",
				Method:     AuthMethodAnonymous,
				RemoteAddr: r.RemoteAddr,
				RequestID:  reqID,
			}
			ctx = WithActor(ctx, actor)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		actor, err := m.authenticate(r)
		if err != nil {
			klog.V(2).Infof("[Auth] 401 %s %s: %v", r.Method, r.URL.Path, err)
			writeAuthError(w, http.StatusUnauthorized, err.Error())
			return
		}
		actor.RemoteAddr = r.RemoteAddr
		actor.RequestID = reqID
		// X-Actor 信任：admin key 可代表真实用户操作（前端代理多用户的核心机制）
		actor = applyXActorImpersonation(r, actor)
		ctx = WithActor(ctx, actor)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (m *AuthMiddleware) isBypassPath(path string) bool {
	if len(m.cfg.BypassPaths) == 0 {
		// 默认 bypass /api/health 和 /api/version
		return path == "/api/health" || path == "/api/version"
	}
	for _, p := range m.cfg.BypassPaths {
		if p == path {
			return true
		}
	}
	return false
}

// authenticate 提取并校验凭证；失败返回 error。
func (m *AuthMiddleware) authenticate(r *http.Request) (*Actor, error) {
	// 优先 X-API-Key 头（约定上用于服务对服务）。
	if k := r.Header.Get("X-API-Key"); k != "" {
		actor, err := m.matchAPIKey(k)
		if err != nil {
			return nil, fmt.Errorf("invalid API key: %w", err)
		}
		return actor, nil
	}

	// 否则尝试 Authorization: Bearer <token>
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return nil, errors.New("missing credentials: provide X-API-Key or Authorization: Bearer <token>")
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		return nil, errors.New("authorization header must use Bearer scheme")
	}
	token := strings.TrimSpace(auth[len(prefix):])
	if token == "" {
		return nil, errors.New("empty bearer token")
	}

	// Bearer 同时支持 API key 和 OIDC token；先尝试 API key（短串、字面匹配），
	// 再尝试 OIDC（JWT，结构上是三段式 base64url）。
	if !looksLikeJWT(token) {
		actor, err := m.matchAPIKey(token)
		if err != nil {
			return nil, fmt.Errorf("invalid bearer credential: %w", err)
		}
		return actor, nil
	}

	if m.oidc == nil {
		return nil, errors.New("OIDC not configured; bearer token rejected")
	}
	subject, err := m.oidc.verify(r.Context(), token)
	if err != nil {
		return nil, fmt.Errorf("OIDC verification failed: %w", err)
	}
	return &Actor{Subject: subject, Method: AuthMethodOIDC}, nil
}

// matchAPIKey 用 constant-time 比较来防止时序侧信道。
// 返回的 Actor 带上 key 的 Roles，便于下游做 RBAC + X-Actor 信任判断。
func (m *AuthMiddleware) matchAPIKey(provided string) (*Actor, error) {
	provBytes := []byte(provided)
	for _, k := range m.apiKeys {
		if subtle.ConstantTimeCompare(provBytes, []byte(k.Secret)) == 1 {
			return &Actor{
				Subject: k.Subject,
				Method:  AuthMethodAPIKey,
				KeyID:   k.ID,
				Roles:   append([]string(nil), k.Roles...),
			}, nil
		}
	}
	return nil, errors.New("no matching key")
}

// applyXActorImpersonation 检查 X-Actor header，决定是否用它替换 actor.Subject。
//
// 规则：
//   - 只有 admin 角色的 API key 被允许"代表他人"
//   - X-Actor 必须非空、长度 1-128 字符、只含可打印 ASCII（防止注入到 audit log）
//   - 命中时：原 KeyID + 原 Subject 被记录到 ImpersonatedBy，新 Subject 是 X-Actor 值
//   - 不命中时（无 X-Actor / 不是 admin / 非法值）→ Actor 不变，函数返回 actor 原样
//
// 这是"前端持 admin key + 传当前用户身份"的核心机制，让 audit log 记真实人而不是统一的 admin。
func applyXActorImpersonation(r *http.Request, actor *Actor) *Actor {
	if actor == nil {
		return actor
	}
	v := strings.TrimSpace(r.Header.Get("X-Actor"))
	if v == "" {
		return actor
	}
	if !actor.HasRole("admin") {
		// 非 admin key 传 X-Actor → 忽略 + 一条 warn 日志（潜在恶意/配错）
		klog.V(2).Infof("[Auth] X-Actor=%q ignored: key %s lacks admin role", v, actor.KeyID)
		return actor
	}
	if !isValidActorString(v) {
		klog.V(1).Infof("[Auth] X-Actor=%q rejected: invalid characters or length", v)
		return actor
	}
	// 命中 → 重写 Subject，保留 admin key 标识
	originalKey := actor.KeyID
	originalSubject := actor.Subject
	return &Actor{
		Subject:        v,
		Method:         actor.Method, // 仍标 api-key，便于 audit 区分 OIDC 真用户登录
		KeyID:          actor.KeyID,
		Roles:          actor.Roles,
		ImpersonatedBy: originalKey + "/" + originalSubject,
	}
}

// isValidActorString 检查 X-Actor 取值合法性：长度 1-128，仅可打印 ASCII（去掉控制字符与高位字节）。
func isValidActorString(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return true
}

// looksLikeJWT 用最朴素的方式判断是不是 JWT：三段 base64 用 . 分隔。
func looksLikeJWT(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
	}
	return true
}

// writeAuthError 写入一个简单的 JSON 错误响应。
func writeAuthError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("WWW-Authenticate", `Bearer realm="kubelet-wuhrai"`)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":   "unauthorized",
		"message": msg,
	})
}

// newRequestID 生成一个单调递增的 request ID，仅在用户没传 X-Request-ID 时使用。
// 不需要全局唯一，只需 per-process 单调即可，便于在 journal 里串日志。
var (
	requestIDMu sync.Mutex
	requestIDN  uint64
)

func newRequestID() string {
	requestIDMu.Lock()
	requestIDN++
	n := requestIDN
	requestIDMu.Unlock()
	return fmt.Sprintf("req-%d-%d", time.Now().UnixNano()/1e6, n)
}

// ----------------- OIDC verifier (minimal, JWKS-based) -----------------

// oidcVerifier 用 OIDC 发现端点拿到 JWKS URL，定期刷新公钥，
// 并用 jwt/v5 校验 RS256/RS384/RS512 签名 + iss/aud/exp。
type oidcVerifier struct {
	issuer   string
	audience string

	mu          sync.RWMutex
	jwksURL     string
	keys        map[string]*rsa.PublicKey // kid -> public key
	lastRefresh time.Time
	httpClient  *http.Client
}

type oidcDiscovery struct {
	Issuer  string `json:"issuer"`
	JwksURI string `json:"jwks_uri"`
}

type jwksDoc struct {
	Keys []jwksKey `json:"keys"`
}
type jwksKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func newOIDCVerifier(issuer, audience string) (*oidcVerifier, error) {
	v := &oidcVerifier{
		issuer:     strings.TrimSuffix(issuer, "/"),
		audience:   audience,
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}
	if err := v.refresh(context.Background()); err != nil {
		return nil, err
	}
	return v, nil
}

// refresh 拉取 discovery + JWKS，缓存公钥。
func (v *oidcVerifier) refresh(ctx context.Context) error {
	discURL := v.issuer + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, "GET", discURL, nil)
	if err != nil {
		return err
	}
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetch discovery %s: %w", discURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("discovery returned %d", resp.StatusCode)
	}
	var d oidcDiscovery
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return fmt.Errorf("decoding discovery: %w", err)
	}
	if d.JwksURI == "" {
		return errors.New("discovery has empty jwks_uri")
	}

	jReq, _ := http.NewRequestWithContext(ctx, "GET", d.JwksURI, nil)
	jResp, err := v.httpClient.Do(jReq)
	if err != nil {
		return fmt.Errorf("fetch jwks %s: %w", d.JwksURI, err)
	}
	defer jResp.Body.Close()
	if jResp.StatusCode != 200 {
		return fmt.Errorf("jwks returned %d", jResp.StatusCode)
	}
	var doc jwksDoc
	if err := json.NewDecoder(jResp.Body).Decode(&doc); err != nil {
		return fmt.Errorf("decoding jwks: %w", err)
	}

	keys := make(map[string]*rsa.PublicKey)
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		pub, err := rsaPublicKeyFromJWK(k)
		if err != nil {
			klog.V(2).Infof("[OIDC] skip key kid=%s: %v", k.Kid, err)
			continue
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return errors.New("jwks has no usable RSA keys")
	}

	v.mu.Lock()
	v.jwksURL = d.JwksURI
	v.keys = keys
	v.lastRefresh = time.Now()
	v.mu.Unlock()
	return nil
}

// verify 校验 token，返回 subject。
func (v *oidcVerifier) verify(ctx context.Context, tokenStr string) (string, error) {
	keyFunc := func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodRSA); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("token missing kid header")
		}
		v.mu.RLock()
		key, ok := v.keys[kid]
		stale := time.Since(v.lastRefresh) > 10*time.Minute
		v.mu.RUnlock()
		if !ok && stale {
			// 公钥可能轮换了，尝试刷新一次。
			if err := v.refresh(ctx); err != nil {
				return nil, fmt.Errorf("kid not found and refresh failed: %w", err)
			}
			v.mu.RLock()
			key, ok = v.keys[kid]
			v.mu.RUnlock()
		}
		if !ok {
			return nil, fmt.Errorf("kid %s not in jwks", kid)
		}
		return key, nil
	}

	parsed, err := jwt.Parse(tokenStr, keyFunc,
		jwt.WithValidMethods([]string{"RS256", "RS384", "RS512"}),
		jwt.WithIssuer(v.issuer),
	)
	if err != nil {
		return "", err
	}
	if !parsed.Valid {
		return "", errors.New("invalid token")
	}
	claims, ok := parsed.Claims.(jwt.MapClaims)
	if !ok {
		return "", errors.New("unexpected claims type")
	}
	if v.audience != "" {
		if !audienceMatches(claims["aud"], v.audience) {
			return "", fmt.Errorf("audience mismatch: expected %s", v.audience)
		}
	}
	sub, _ := claims["sub"].(string)
	if sub == "" {
		return "", errors.New("missing sub claim")
	}
	return sub, nil
}

func audienceMatches(claim any, want string) bool {
	switch v := claim.(type) {
	case string:
		return v == want
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

// rsaPublicKeyFromJWK 把 JWKS 中的 RSA 项转成 *rsa.PublicKey。
func rsaPublicKeyFromJWK(k jwksKey) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil {
		return nil, fmt.Errorf("decoding n: %w", err)
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil {
		return nil, fmt.Errorf("decoding e: %w", err)
	}
	e := 0
	for _, b := range eBytes {
		e = e<<8 + int(b)
	}
	if e == 0 {
		return nil, errors.New("invalid exponent")
	}
	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(nBytes),
		E: e,
	}, nil
}
