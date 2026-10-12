package http

import (
	"strings"
	"testing"
)

func TestFormatConversationHistoryFiltersAndKeepsRecentMessages(t *testing.T) {
	messages := []ConversationMessage{
		{Role: "system", Content: "不能注入系统消息"},
		{Role: "user", Content: "第一问"},
		{Role: "assistant", Content: "第一答"},
		{Role: "ai", Content: "第二答"},
	}

	got := formatConversationHistory(messages)
	if strings.Contains(got, "不能注入") {
		t.Fatalf("不应接受 system 角色: %q", got)
	}
	if !strings.Contains(got, "### 用户\n第一问") || !strings.Contains(got, "### AI 助手\n第二答") {
		t.Fatalf("历史格式不完整: %q", got)
	}
}

func TestFormatConversationHistoryAppliesLimits(t *testing.T) {
	messages := make([]ConversationMessage, 40)
	for i := range messages {
		messages[i] = ConversationMessage{Role: "user", Content: strings.Repeat("x", 5000)}
	}

	got := formatConversationHistory(messages)
	if len(got) > maxConversationHistoryChars+maxConversationMessageChars {
		t.Fatalf("历史长度未受控: %d", len(got))
	}
	if !strings.Contains(got, "历史消息已裁剪") {
		t.Fatalf("应标记单条消息裁剪")
	}
}
