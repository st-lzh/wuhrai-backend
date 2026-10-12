// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package journal

import "context"

// AuthMethod 表示一次请求通过哪种凭证认证。
// 提取到 journal 包是为了让 pkg/http (鉴权层) 写入、pkg/tools (审计层) 读取，
// 而无需双向 import。
type AuthMethod string

const (
	AuthMethodAPIKey    AuthMethod = "api-key"
	AuthMethodOIDC      AuthMethod = "oidc"
	AuthMethodAnonymous AuthMethod = "anonymous"
)

// Actor 表示一次请求或操作的发起方身份。
type Actor struct {
	Subject    string     `json:"subject"`
	Method     AuthMethod `json:"method"`
	KeyID      string     `json:"keyId,omitempty"`
	RemoteAddr string     `json:"remoteAddr,omitempty"`
	RequestID  string     `json:"requestId,omitempty"`

	// Roles 是凭证（API key 等）声明的角色集合。
	//   admin    — 信任 X-Actor header，可以代表其他用户操作
	//   reader   — 仅只读
	//   chat     — 仅聊天用
	Roles []string `json:"roles,omitempty"`

	// ImpersonatedBy 当 Subject 被 X-Actor 重写时，记录原始 KeyID + 原始 Subject。
	// 用于审计：能看到"alice 通过 admin-key=frontend-1 调了 approve"。
	ImpersonatedBy string `json:"impersonatedBy,omitempty"`
}

// HasRole 返回 actor 是否带有给定角色。
func (a *Actor) HasRole(role string) bool {
	if a == nil {
		return false
	}
	for _, r := range a.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// String 返回可读的 actor 标识，用于日志/审计。
func (a *Actor) String() string {
	if a == nil {
		return "anonymous"
	}
	if a.KeyID != "" {
		return string(a.Method) + "/" + a.Subject + "(" + a.KeyID + ")"
	}
	return string(a.Method) + "/" + a.Subject
}

// 私有的、独立类型的 context key，避免和 context.go 中的 contextKey (string) 重复，
// 也避免与外部 key 碰撞。
type actorCtxKey struct{}
type requestIDCtxKey struct{}

var (
	actorContextKey     = actorCtxKey{}
	requestIDContextKey = requestIDCtxKey{}
)

// WithActor 把 actor 注入 ctx。
func WithActor(ctx context.Context, a *Actor) context.Context {
	return context.WithValue(ctx, actorContextKey, a)
}

// ActorFromContext 从 ctx 提取 actor。如果不存在，返回 anonymous actor，
// 调用方无需 nil 检查。
func ActorFromContext(ctx context.Context) *Actor {
	if v, ok := ctx.Value(actorContextKey).(*Actor); ok && v != nil {
		return v
	}
	return &Actor{Subject: "anonymous", Method: AuthMethodAnonymous}
}

// WithRequestID 把 request ID 注入 ctx。
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDContextKey, id)
}

// RequestIDFromContext 从 ctx 提取 request ID；不存在返回 ""。
func RequestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDContextKey).(string); ok {
		return v
	}
	return ""
}
