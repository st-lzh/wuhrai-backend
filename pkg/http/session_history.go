package http

import (
	"fmt"
	"strings"
)

const (
	maxConversationHistoryItems = 24
	maxConversationHistoryChars = 24000
	maxConversationMessageChars = 4000
)

// formatConversationHistory 对来自 BFF 的持久化历史做第二层边界校验与裁剪。
// 从末尾向前保留最近消息，确保长会话不会无限挤占模型上下文。
func formatConversationHistory(messages []ConversationMessage) string {
	if len(messages) == 0 {
		return ""
	}

	start := 0
	if len(messages) > maxConversationHistoryItems {
		start = len(messages) - maxConversationHistoryItems
	}

	formatted := make([]string, 0, len(messages)-start)
	total := 0
	for i := len(messages) - 1; i >= start; i-- {
		role := normalizeConversationRole(messages[i].Role)
		content := strings.TrimSpace(messages[i].Content)
		if role == "" || content == "" {
			continue
		}
		if len(content) > maxConversationMessageChars {
			content = content[:maxConversationMessageChars] + "\n...[历史消息已裁剪]"
		}
		line := fmt.Sprintf("### %s\n%s", role, content)
		if total+len(line) > maxConversationHistoryChars {
			break
		}
		formatted = append(formatted, line)
		total += len(line)
	}

	for left, right := 0, len(formatted)-1; left < right; left, right = left+1, right-1 {
		formatted[left], formatted[right] = formatted[right], formatted[left]
	}
	return strings.Join(formatted, "\n\n")
}

func normalizeConversationRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "user":
		return "用户"
	case "assistant", "ai":
		return "AI 助手"
	default:
		return ""
	}
}
