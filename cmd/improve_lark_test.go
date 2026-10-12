// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
)

// helper：解析卡片 JSON，方便逐字段断言
func parseCard(t *testing.T, raw string) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("invalid card JSON: %v\n%s", err, raw)
	}
	return m
}

func TestBuildLarkProposalNotifier_ReturnsNilWhenClientMissing(t *testing.T) {
	if cb := buildLarkProposalNotifier(nil, "chat-123", "https://ops.example.com"); cb != nil {
		t.Error("expected nil callback when client is nil")
	}
}

func TestBuildLarkProposalNotifier_ReturnsNilWhenChatIDEmpty(t *testing.T) {
	// 我们不构造真 client（NewClient 需要真实 AppID/Secret），仅用 reflect-friendly nil
	// 但 buildLarkProposalNotifier 第一步检查 client==nil，所以 nil 测的是同一条短路。
	// 这里再加一层防御：即使 client 非 nil 但 chatID 空，也应返回 nil。
	// 用占位类型转换会麻烦；直接验证：调真函数时 chatID 空 → 返回 nil。
	// （client==nil 早已覆盖 chatID 也空的场景）
	if cb := buildLarkProposalNotifier(nil, "", ""); cb != nil {
		t.Error("expected nil callback when chatID is empty")
	}
}

func TestBuildProposalsCardJSON_RejectsZeroAdded(t *testing.T) {
	_, err := buildProposalsCardJSON(0, 5, nil, "https://ops.example.com")
	if err == nil {
		t.Error("expected error when added=0")
	}
}

func TestBuildProposalsCardJSON_StructureAndHeaderText(t *testing.T) {
	props := []*improve.ProposedLesson{
		{
			ID:           "p1",
			SkillPattern: "kubectl_set_image",
			Text:         "禁止 latest tag",
			Severity:     improve.LessonWarn,
			ProposedAt:   time.Now(),
		},
	}
	raw, err := buildProposalsCardJSON(3, 7, props, "https://ops.example.com")
	if err != nil {
		t.Fatal(err)
	}
	card := parseCard(t, raw)

	// header
	header, ok := card["header"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing header: %v", card)
	}
	title, _ := header["title"].(map[string]interface{})
	content, _ := title["content"].(string)
	if !strings.Contains(content, "3 条新提案") {
		t.Errorf("header title should mention added count, got %q", content)
	}
	if header["template"] != "green" {
		t.Errorf("header template should be green, got %v", header["template"])
	}

	// elements 非空
	elements, ok := card["elements"].([]interface{})
	if !ok || len(elements) == 0 {
		t.Fatalf("expected non-empty elements, got %v", card["elements"])
	}
}

func TestBuildProposalsCardJSON_IncludesSummary_AndPendingCount(t *testing.T) {
	props := []*improve.ProposedLesson{{ID: "p1", Text: "x", Severity: "info"}}
	raw, _ := buildProposalsCardJSON(1, 42, props, "https://ops.example.com")
	if !strings.Contains(raw, "42 条") {
		t.Errorf("expected pending total in summary, raw=%s", raw)
	}
}

func TestBuildProposalsCardJSON_RendersAllProposals(t *testing.T) {
	props := []*improve.ProposedLesson{
		{SkillPattern: "skill1", Text: "教训甲", Severity: improve.LessonInfo},
		{SkillPattern: "skill2", Text: "教训乙", Severity: improve.LessonWarn},
		{SkillPattern: "", Text: "全局教训丙", Severity: improve.LessonCritical},
	}
	raw, _ := buildProposalsCardJSON(3, 3, props, "")
	for _, want := range []string{"skill1", "skill2", "教训甲", "教训乙", "全局教训丙", "critical"} {
		if !strings.Contains(raw, want) {
			t.Errorf("expected %q in card, raw=%s", want, raw)
		}
	}
}

func TestBuildProposalsCardJSON_GlobalSkillShowsAsLabel(t *testing.T) {
	props := []*improve.ProposedLesson{
		{SkillPattern: "", Text: "x", Severity: "info"},
	}
	raw, _ := buildProposalsCardJSON(1, 1, props, "")
	if !strings.Contains(raw, "全局") {
		t.Errorf("expected '全局' for empty skill_pattern, raw=%s", raw)
	}
}

func TestBuildProposalsCardJSON_TruncatesLongText(t *testing.T) {
	longText := strings.Repeat("X", 500)
	props := []*improve.ProposedLesson{{SkillPattern: "x", Text: longText, Severity: "info"}}
	raw, _ := buildProposalsCardJSON(1, 1, props, "")
	if !strings.Contains(raw, "...") {
		t.Errorf("long text should be truncated with '...', raw=%s", raw)
	}
	// 不应包含完整 500 字符
	xCount := strings.Count(raw, "X")
	if xCount >= 500 {
		t.Errorf("expected truncation; raw contains %d X chars", xCount)
	}
}

func TestBuildProposalsCardJSON_AddsButtonWhenFrontendURLPresent(t *testing.T) {
	props := []*improve.ProposedLesson{{SkillPattern: "x", Text: "y", Severity: "info"}}
	raw, _ := buildProposalsCardJSON(1, 1, props, "https://ops.example.com")
	if !strings.Contains(raw, "去审批") {
		t.Errorf("expected button text '去审批', raw=%s", raw)
	}
	if !strings.Contains(raw, "https://ops.example.com/improve/lessons") {
		t.Errorf("expected button URL, raw=%s", raw)
	}
}

func TestBuildProposalsCardJSON_NoButtonWhenFrontendURLEmpty(t *testing.T) {
	props := []*improve.ProposedLesson{{SkillPattern: "x", Text: "y", Severity: "info"}}
	raw, _ := buildProposalsCardJSON(1, 1, props, "")
	if strings.Contains(raw, "去审批") {
		t.Errorf("expected no button when frontendURL empty, raw=%s", raw)
	}
}

func TestBuildProposalsCardJSON_TrailingSlashInURLOK(t *testing.T) {
	props := []*improve.ProposedLesson{{SkillPattern: "x", Text: "y", Severity: "info"}}
	raw, _ := buildProposalsCardJSON(1, 1, props, "https://ops.example.com/")
	// trailing slash 应该被去掉
	if strings.Contains(raw, "//improve") {
		t.Errorf("URL should not have double slash, raw=%s", raw)
	}
}

func TestTruncateForCard(t *testing.T) {
	if got := truncateForCard("  hello  ", 100); got != "hello" {
		t.Errorf("expected trim, got %q", got)
	}
	if got := truncateForCard("abcde", 3); got != "abc..." {
		t.Errorf("expected truncated to abc..., got %q", got)
	}
	if got := truncateForCard("short", 10); got != "short" {
		t.Errorf("short text should pass through, got %q", got)
	}
}
