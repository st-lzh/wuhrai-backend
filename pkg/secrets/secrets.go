// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// Package secrets 提供统一的凭据解析层，避免明文密码 / 私钥路径出现在
// hosts.yaml / 配置文件 / 命令行中。
//
// URI 形式：
//
//	secret://<backend>/<path>
//
// 示例：
//
//	secret://env/PROD_DB_PASSWORD            ← 从环境变量读
//	secret://file//etc/kubelet-wuhrai/keys/prod.pem  ← 读明文文件（与现有 KeyPath 行为兼容）
//	secret://local/prod-ssh-key              ← 从本地加密 vault 解密读
//	secret://vault/secret/data/prod#password ← 从 HashiCorp Vault 读（接口预留，未实装）
//
// 调用方判断字符串是否以 "secret://" 开头：
//   - 是：调用 secrets.Default().Resolve(ctx, uri)
//   - 否：当作明文使用，向后兼容
package secrets

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
)

// URIPrefix 是 secret 引用统一前缀。
const URIPrefix = "secret://"

// Backend 描述一个 secret 后端。
type Backend interface {
	Name() string
	// Resolve 接收 URI 中 backend 名称之后的剩余部分（如 "PROD_DB_PASSWORD"
	// 或 "/etc/keys/prod.pem"），返回解析出的明文。
	Resolve(ctx context.Context, ref string) (string, error)
}

// Resolver 是注册多个 backend 的中心。
//
// 默认在 init() 注册 env / file / local / vault 四个后端；调用方也可以注入测试用的
// fake backend。
type Resolver struct {
	mu       sync.RWMutex
	backends map[string]Backend
}

// NewResolver 返回一个空的 Resolver；通常通过 Default() 复用全局实例。
func NewResolver() *Resolver {
	return &Resolver{backends: map[string]Backend{}}
}

// Register 注册或替换一个 backend。重名后注册者覆盖前者，便于测试 mock。
func (r *Resolver) Register(b Backend) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.backends[b.Name()] = b
}

// Backend 按名字查找；找不到返回 nil。
func (r *Resolver) Backend(name string) Backend {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.backends[name]
}

// IsURI 判断字符串是否带 secret:// 前缀（且非纯前缀）。
func IsURI(s string) bool {
	t := strings.TrimSpace(s)
	return len(t) > len(URIPrefix) && strings.HasPrefix(t, URIPrefix)
}

// ParseURI 把 "secret://<backend>/<rest>" 拆成 (backend, rest)。
//
// rest 部分原样返回（不去掉前导 /），让 file backend 拿到的是 "/etc/...".
func ParseURI(uri string) (backend, ref string, err error) {
	if !IsURI(uri) {
		return "", "", fmt.Errorf("非 secret URI: %s", uri)
	}
	// url.Parse 会把 secret://env/X 解析为 host=env path=/X。
	u, err := url.Parse(strings.TrimSpace(uri))
	if err != nil {
		return "", "", fmt.Errorf("解析 secret URI 失败 %s: %w", uri, err)
	}
	if u.Host == "" {
		return "", "", fmt.Errorf("secret URI 缺少 backend 名: %s", uri)
	}
	// url.Parse 后 u.Path 总是带一个前导 /（来自 host 后那个分隔符）。
	// 一律 strip 一个 /，得到 backend 真正关心的 ref。
	ref = strings.TrimPrefix(u.Path, "/")
	if u.RawQuery != "" {
		ref += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		ref += "#" + u.Fragment
	}
	if ref == "" {
		return "", "", fmt.Errorf("secret URI 缺少 ref: %s", uri)
	}
	// file backend 要求绝对路径：原 URI 形如 secret://file//etc/...，
	// strip 后开头还得是 /。
	if u.Host == "file" && (ref == "" || ref[0] != '/') {
		return "", "", fmt.Errorf("file backend 需要绝对路径（用 secret://file//abs/path 形式）: %s", uri)
	}
	return u.Host, ref, nil
}

// Resolve 解析单个 secret URI。如果传入的不是 URI（不含 secret://），原样返回。
//
// 这一约定让 SSH config 等调用方可以无脑调用 Resolve()，不用 if/else。
func (r *Resolver) Resolve(ctx context.Context, uri string) (string, error) {
	if !IsURI(uri) {
		return uri, nil
	}
	backendName, ref, err := ParseURI(uri)
	if err != nil {
		return "", err
	}
	b := r.Backend(backendName)
	if b == nil {
		return "", fmt.Errorf("未注册的 secret backend: %s", backendName)
	}
	return b.Resolve(ctx, ref)
}

var (
	defaultOnce sync.Once
	defaultRes  *Resolver
)

// Default 返回全局共享的 Resolver。首次调用时会自动注册 env / file / local / vault。
//
// local backend 启动时会从 KUBELET_WUHRAI_SECRETS_KEY_FILE 与 KUBELET_WUHRAI_SECRETS_DIR
// 读取配置；缺失时延迟到首次 Resolve 才报错，便于在不使用 secret:// 的部署中无感跳过。
func Default() *Resolver {
	defaultOnce.Do(func() {
		defaultRes = NewResolver()
		defaultRes.Register(&envBackend{})
		defaultRes.Register(&fileBackend{})
		defaultRes.Register(newLocalBackendFromEnv())
		defaultRes.Register(&vaultBackend{})
	})
	return defaultRes
}
