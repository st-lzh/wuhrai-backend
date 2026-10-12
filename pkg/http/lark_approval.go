// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package http

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/approval"
	"github.com/st-lzh/kubelet-wuhrai/pkg/lark"
	"k8s.io/klog/v2"
)

const (
	// larkApprovalPath 是 Lark 审批回调的 HTTP 路径。
	larkApprovalPath = "/api/approvals/lark/respond"

	// larkCardSendTimeout 控制单次推送卡片的硬超时；防止 Lark API 抖动卡住 hook。
	larkCardSendTimeout = 10 * time.Second
)

// registerLarkApproval 在 server 上挂 Lark 异步审批的 webhook 路由 + approval hook。
//
// 仅当 LarkApprovalConfig 配置完整且 larkClient 已初始化时才注册。
func (s *Server) registerLarkApproval() {
	cfg := s.agentConfig.LarkApprovalConfig
	if cfg == nil {
		return
	}
	if cfg.ChatID == "" || cfg.SharedToken == "" || cfg.CallbackBaseURL == "" {
		klog.Warning("🛡 [LarkApproval] 配置不完整（chatID/token/callbackBaseURL 缺一），跳过启用")
		return
	}
	if len(cfg.SharedToken) < 32 {
		klog.Warning("🛡 [LarkApproval] sharedToken 长度 < 32，安全性不足，跳过启用")
		return
	}
	if s.larkClient == nil {
		klog.Warning("🛡 [LarkApproval] LarkClient 未初始化，跳过启用")
		return
	}

	// HTTP endpoint：用户从 Lark 卡片按钮跳转过来时命中。
	api := s.router.PathPrefix("/api").Subrouter()
	api.HandleFunc("/approvals/lark/respond", s.handleLarkApprovalRespond).Methods("GET")

	// approval hook：每次 RequestApproval 时被异步调用，往 Lark 推送卡片。
	approval.GetManager().RegisterRequestHook(func(p *approval.PendingApproval) {
		s.sendLarkApprovalCard(p)
	})

	klog.Infof("🛡 [LarkApproval] 已启用，chat=%s callback=%s", cfg.ChatID, cfg.CallbackBaseURL+larkApprovalPath)
}

// sendLarkApprovalCard 给 Lark 群推一张含 approve/reject 按钮的卡片。
//
// 按钮 URL 形如：
//
//	<base>/api/approvals/lark/respond?id=<id>&action=approve&token=<shared>
//
// 用户点按钮 → 浏览器跳转 → 服务端校验 token + action 后 RespondToApproval。
func (s *Server) sendLarkApprovalCard(p *approval.PendingApproval) {
	cfg := s.agentConfig.LarkApprovalConfig
	approveURL := buildLarkRespondURL(cfg.CallbackBaseURL, p.ID, "approve", cfg.SharedToken)
	rejectURL := buildLarkRespondURL(cfg.CallbackBaseURL, p.ID, "reject", cfg.SharedToken)

	cardJSON := lark.BuildApprovalCard(
		p.ID,
		p.Tool,
		p.Command,
		p.Description,
		approveURL,
		rejectURL,
	)

	ctx, cancel := context.WithTimeout(context.Background(), larkCardSendTimeout)
	defer cancel()

	if err := s.larkClient.SendCardToChat(ctx, cfg.ChatID, "", cardJSON); err != nil {
		klog.Errorf("🛡 [LarkApproval] 推送审批卡片失败 id=%s: %v", p.ID, err)
		return
	}
	klog.Infof("🛡 [LarkApproval] 已推送卡片 id=%s tool=%s", p.ID, p.Tool)
}

// handleLarkApprovalRespond 处理 Lark 卡片按钮点击带来的 GET 请求。
func (s *Server) handleLarkApprovalRespond(w http.ResponseWriter, r *http.Request) {
	cfg := s.agentConfig.LarkApprovalConfig
	if cfg == nil {
		http.Error(w, "lark approval not configured", http.StatusServiceUnavailable)
		return
	}

	q := r.URL.Query()
	id := q.Get("id")
	action := q.Get("action")
	token := q.Get("token")

	// 常量时间比较，避免 token 被时序攻击枚举。
	if subtle.ConstantTimeCompare([]byte(token), []byte(cfg.SharedToken)) != 1 {
		klog.Warningf("🛡 [LarkApproval] token 校验失败 id=%s remote=%s", id, r.RemoteAddr)
		http.Error(w, "invalid token", http.StatusForbidden)
		return
	}
	if id == "" {
		http.Error(w, "missing approval id", http.StatusBadRequest)
		return
	}

	var approved bool
	var humanLabel string
	switch strings.ToLower(action) {
	case "approve", "approved", "yes":
		approved = true
		humanLabel = "已同意"
	case "reject", "rejected", "no":
		approved = false
		humanLabel = "已拒绝"
	default:
		http.Error(w, "action must be approve or reject", http.StatusBadRequest)
		return
	}

	reason := fmt.Sprintf("Lark 审批回调 (action=%s, remote=%s)", action, r.RemoteAddr)
	if err := approval.GetManager().RespondToApproval(id, approved, reason); err != nil {
		// 大概率是已超时被自动清理，或被另一通道（CLI / SSE）抢答。
		klog.Warningf("🛡 [LarkApproval] respond 失败 id=%s: %v", id, err)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":    false,
			"id":    id,
			"error": err.Error(),
		})
		return
	}

	klog.Infof("🛡 [LarkApproval] 已记录响应 id=%s approved=%v", id, approved)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w,
		`<!doctype html><html><body style="font-family:sans-serif;text-align:center;padding-top:60px">
<h2>%s</h2><p>审批 ID: <code>%s</code></p>
<p style="color:#888">本页面可以关闭。</p>
</body></html>`, humanLabel, id)
}

// buildLarkRespondURL 把 base + 参数拼成最终回调 URL。
//
// 抽出来便于单测验证 query 参数 escape 行为。
func buildLarkRespondURL(base, id, action, token string) string {
	base = strings.TrimRight(base, "/")
	q := url.Values{}
	q.Set("id", id)
	q.Set("action", action)
	q.Set("token", token)
	return fmt.Sprintf("%s%s?%s", base, larkApprovalPath, q.Encode())
}
