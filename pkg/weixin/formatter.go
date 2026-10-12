package weixin

import (
	"fmt"
	"strings"
	"time"
)

const (
	// 微信文本消息最大长度（保守估计）
	maxTextLength = 4000
	// 输出截断标记
	truncatedMark = "\n...(输出已截断)"
)

// FormatQueryResult 将 AI 查询结果格式化为微信文本消息（移动端优化）
func FormatQueryResult(result *QueryResult, query string, duration time.Duration) string {
	var sb strings.Builder

	// 状态行 + 耗时
	if result.Success {
		sb.WriteString(fmt.Sprintf("✅ 执行成功 · %s\n", formatDuration(duration)))
	} else {
		sb.WriteString(fmt.Sprintf("❌ 执行失败 · %s\n", formatDuration(duration)))
	}

	// 查询信息区（紧凑格式）
	if query != "" {
		sb.WriteString(fmt.Sprintf("\n▸ %s\n", query))
	}

	// 元信息（一行展示，用分隔符）
	var meta []string
	if result.Server != "" {
		meta = append(meta, result.Server)
	}
	if result.ToolName != "" {
		meta = append(meta, result.ToolName)
	}
	if len(meta) > 0 {
		sb.WriteString(fmt.Sprintf("▸ %s\n", strings.Join(meta, " · ")))
	}
	if result.Command != "" {
		sb.WriteString(fmt.Sprintf("▸ $ %s\n", result.Command))
	}

	// 执行结果
	if result.Success && result.Data != "" {
		sb.WriteString("\n── 输出 ──────────\n")
		sb.WriteString(truncateOutput(result.Data))
		sb.WriteString("\n──────────────────\n")
	} else if !result.Success && result.Error != "" {
		sb.WriteString("\n── 错误 ──────────\n")
		sb.WriteString(truncateOutput(result.Error))
		sb.WriteString("\n──────────────────\n")
	}

	sb.WriteString("\nWuhr AI")

	return sb.String()
}

// FormatProcessing 构建"正在处理"提示消息（移动端优化）
func FormatProcessing(query string) string {
	return fmt.Sprintf("⏳ 正在处理...\n\n▸ %s\n\n请稍候", query)
}

// FormatError 构建错误消息
func FormatError(title, detail string) string {
	return fmt.Sprintf("❌ %s\n\n%s\n\nWuhr AI", title, detail)
}

// FormatPermissionDenied 构建权限不足消息
func FormatPermissionDenied() string {
	return "🚫 权限不足\n\n您没有使用此机器人的权限，请联系管理员。"
}

// FormatUnsupportedMessage 构建不支持的消息类型提示
func FormatUnsupportedMessage() string {
	return "📝 目前仅支持文本消息，请发送文字指令。"
}

// FormatApprovalRequest 构建审批请求消息（移动端优化）
func FormatApprovalRequest(command, toolName, riskLevel, riskDesc string) string {
	var levelIcon string
	switch riskLevel {
	case "critical":
		levelIcon = "🔴"
	case "high":
		levelIcon = "🟠"
	default:
		levelIcon = "🟡"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("%s 检测到风险命令\n", levelIcon))
	sb.WriteString(fmt.Sprintf("\n▸ $ %s\n", command))
	if toolName != "" {
		sb.WriteString(fmt.Sprintf("▸ 工具: %s\n", toolName))
	}
	if riskDesc != "" {
		sb.WriteString(fmt.Sprintf("▸ 风险: %s\n", riskDesc))
	}
	sb.WriteString("\n回复 Y 执行 / N 取消")
	return sb.String()
}

// truncateOutput 截断超长输出
func truncateOutput(text string) string {
	if len(text) <= maxTextLength {
		return text
	}
	return text[:maxTextLength] + truncatedMark
}

// formatDuration 格式化执行时间
func formatDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%.1fmin", d.Minutes())
}
