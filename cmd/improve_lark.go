// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 把 auto-reflect 的 OnNewProposals 回调接到飞书通知。
//
// main.go 在 server.larkClient 和 improvePipe.AutoReflect 都就绪后调
//   buildLarkProposalNotifier(client, chatID, frontendURL)
// 得到一个 NewProposalsCallback，再 SetOnNewProposals。
//
// 这层故意不放进 pkg/improve，避免该包依赖 pkg/lark（保持 pkg/improve 是底层、无 IM 耦合）。

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"k8s.io/klog/v2"

	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
	"github.com/st-lzh/kubelet-wuhrai/pkg/lark"
)

// buildLarkProposalNotifier 返回一个 NewProposalsCallback：
// 当 auto-reflect 产新提案时，往 chatID 发一张卡片，列最新 N 条提案 +
// 一个"去审批"按钮（链接到 frontendURL + /improve/lessons）。
//
// client 为 nil 或 chatID 为空 → 返回 nil（调用方应跳过 SetOnNewProposals）。
// frontendURL 为空 → 卡片仍可发，但不带跳转按钮。
//
// 失败安全：发送失败仅 klog；不抛 error 给 scheduler。
func buildLarkProposalNotifier(client *lark.Client, chatID, frontendURL string) improve.NewProposalsCallback {
	if client == nil || chatID == "" {
		return nil
	}
	return func(added, totalPending int, newest []*improve.ProposedLesson) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cardJSON, err := buildProposalsCardJSON(added, totalPending, newest, frontendURL)
		if err != nil {
			klog.Warningf("[improve-lark] 构建卡片失败：%v", err)
			return
		}
		if err := client.SendCardToChat(ctx, chatID, "", cardJSON); err != nil {
			klog.Warningf("[improve-lark] 推送飞书卡片失败：chat=%s err=%v", chatID, err)
			return
		}
		klog.V(2).Infof("[improve-lark] 已推送 %d 条新提案到 chat=%s", added, chatID)
	}
}

// buildProposalsCardJSON 构造飞书 interactive card JSON。
// 卡片结构：header（绿色提示 N 条新提案）→ 摘要文本 → 每条提案一段 markdown → 跳转按钮。
//
// 暴露为函数（非 method）便于单测：不依赖任何 lark.Client。
func buildProposalsCardJSON(added, totalPending int, newest []*improve.ProposedLesson, frontendURL string) (string, error) {
	if added <= 0 {
		// 防御性：不应该被调到，但确保不发空卡
		return "", fmt.Errorf("added must be > 0")
	}

	// header
	title := fmt.Sprintf("🆕 自动反思发现 %d 条新提案", added)
	header := map[string]interface{}{
		"template": "green",
		"title": map[string]interface{}{
			"tag":     "plain_text",
			"content": title,
		},
	}

	// elements
	var elements []map[string]interface{}

	// 摘要
	summary := fmt.Sprintf("**📋 待审批总数**：%d 条\n**🕐 时间**：%s",
		totalPending, time.Now().Format("2006-01-02 15:04:05"))
	elements = append(elements, map[string]interface{}{
		"tag": "div",
		"text": map[string]interface{}{
			"tag":     "lark_md",
			"content": summary,
		},
	})
	elements = append(elements, map[string]interface{}{"tag": "hr"})

	// 每条提案
	for i, p := range newest {
		body := truncateForCard(p.Text, 200)
		skill := p.SkillPattern
		if skill == "" {
			skill = "全局"
		}
		md := fmt.Sprintf("**%d. [%s] `%s`**\n%s",
			i+1, p.Severity, skill, body)
		elements = append(elements, map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"tag":     "lark_md",
				"content": md,
			},
		})
	}

	// 跳转按钮
	if frontendURL != "" {
		url := strings.TrimRight(frontendURL, "/") + "/improve/lessons"
		elements = append(elements, map[string]interface{}{
			"tag": "action",
			"actions": []map[string]interface{}{
				{
					"tag":  "button",
					"type": "primary",
					"text": map[string]interface{}{
						"tag":     "plain_text",
						"content": "🔍 去审批",
					},
					"url": url,
				},
			},
		})
	}

	card := map[string]interface{}{
		"config": map[string]interface{}{
			"wide_screen_mode": true,
		},
		"header":   header,
		"elements": elements,
	}
	b, err := json.Marshal(card)
	if err != nil {
		return "", fmt.Errorf("marshal card: %w", err)
	}
	return string(b), nil
}

// truncateForCard 把单条 lesson text 截到 max（飞书卡片不宜过长）。
func truncateForCard(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
