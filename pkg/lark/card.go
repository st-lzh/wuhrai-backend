package lark

import (
	"encoding/json"
	"fmt"
	"strings"
)

// CardMessage 飞书交互卡片消息
type CardMessage struct {
	Title    string // 卡片标题
	Status   string // "success" | "error" | "running"
	Server   string // 目标服务器
	Command  string // 执行的命令
	Output   string // 命令输出
	Duration string // 执行耗时
	ToolName string // 使用的 Skill 名称
	Query    string // 原始用户查询
}

// BuildCard 构建飞书交互卡片 JSON
func (m *CardMessage) BuildCard() string {
	// 选择颜色主题
	var headerTemplate string
	var statusIcon string
	switch m.Status {
	case "success":
		headerTemplate = "green"
		statusIcon = "✅"
	case "error":
		headerTemplate = "red"
		statusIcon = "❌"
	case "running":
		headerTemplate = "blue"
		statusIcon = "⏳"
	default:
		headerTemplate = "grey"
		statusIcon = "ℹ️"
	}

	title := fmt.Sprintf("%s %s", statusIcon, m.Title)

	// 构建信息字段
	var fields []map[string]interface{}

	if m.Server != "" {
		fields = append(fields, map[string]interface{}{
			"is_short": true,
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**🖥 服务器:** %s", m.Server),
				"tag":     "lark_md",
			},
		})
	}

	if m.ToolName != "" {
		fields = append(fields, map[string]interface{}{
			"is_short": true,
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**🔧 技能:** %s", m.ToolName),
				"tag":     "lark_md",
			},
		})
	}

	if m.Command != "" {
		fields = append(fields, map[string]interface{}{
			"is_short": false,
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**📋 命令:**\n```\n%s\n```", m.Command),
				"tag":     "lark_md",
			},
		})
	}

	if m.Duration != "" {
		fields = append(fields, map[string]interface{}{
			"is_short": true,
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**⏱ 耗时:** %s", m.Duration),
				"tag":     "lark_md",
			},
		})
	}

	// 构建元素列表
	var elements []interface{}

	// 信息字段区域
	if len(fields) > 0 {
		elements = append(elements, map[string]interface{}{
			"tag":    "div",
			"fields": fields,
		})
	}

	// 分隔线
	if m.Output != "" {
		elements = append(elements, map[string]interface{}{
			"tag": "hr",
		})
	}

	// 输出内容
	if m.Output != "" {
		output := truncateOutput(m.Output, 2000) // 飞书卡片有长度限制
		elements = append(elements, map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**执行结果:**\n```\n%s\n```", output),
				"tag":     "lark_md",
			},
		})
	}

	// 底部备注
	elements = append(elements, map[string]interface{}{
		"tag": "note",
		"elements": []interface{}{
			map[string]interface{}{
				"content": "Wuhr AI Ops · 智能运维助手",
				"tag":     "lark_md",
			},
		},
	})

	card := map[string]interface{}{
		"config": map[string]interface{}{
			"wide_screen_mode": true,
		},
		"header": map[string]interface{}{
			"template": headerTemplate,
			"title": map[string]interface{}{
				"content": title,
				"tag":     "plain_text",
			},
		},
		"elements": elements,
	}

	b, _ := json.Marshal(card)
	return string(b)
}

// BuildProcessingCard 构建"处理中"卡片
func BuildProcessingCard(query string) string {
	// 简化版：只显示查询内容
	elements := []interface{}{
		map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**📝 您的指令:** %s\n\n正在分析并执行，请稍候...", query),
				"tag":     "lark_md",
			},
		},
		map[string]interface{}{
			"tag": "note",
			"elements": []interface{}{
				map[string]interface{}{
					"content": "Wuhr AI Ops · 智能运维助手",
					"tag":     "lark_md",
				},
			},
		},
	}

	card := map[string]interface{}{
		"config": map[string]interface{}{
			"wide_screen_mode": true,
		},
		"header": map[string]interface{}{
			"template": "blue",
			"title": map[string]interface{}{
				"content": "⏳ 正在处理您的请求...",
				"tag":     "plain_text",
			},
		},
		"elements": elements,
	}

	b, _ := json.Marshal(card)
	return string(b)
}

// BuildErrorCard 构建错误卡片
func BuildErrorCard(title, errorMsg string) string {
	elements := []interface{}{
		map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**错误信息:**\n%s", errorMsg),
				"tag":     "lark_md",
			},
		},
		map[string]interface{}{
			"tag": "note",
			"elements": []interface{}{
				map[string]interface{}{
					"content": "Wuhr AI Ops · 智能运维助手",
					"tag":     "lark_md",
				},
			},
		},
	}

	card := map[string]interface{}{
		"config": map[string]interface{}{
			"wide_screen_mode": true,
		},
		"header": map[string]interface{}{
			"template": "red",
			"title": map[string]interface{}{
				"content": "❌ " + title,
				"tag":     "plain_text",
			},
		},
		"elements": elements,
	}

	b, _ := json.Marshal(card)
	return string(b)
}

// BuildTextResultCard 从纯文本结果构建卡片
func BuildTextResultCard(query, result, server, duration string, err error) string {
	if err != nil {
		return BuildErrorCard("命令执行失败", err.Error())
	}

	msg := &CardMessage{
		Title:    "命令执行成功",
		Status:   "success",
		Server:   server,
		Output:   result,
		Duration: duration,
		Query:    query,
	}
	return msg.BuildCard()
}

// BuildApprovalCard 构造一张含"同意 / 拒绝"按钮的审批卡片。
//
// 两个按钮配置为 jump_url 跳转：用户点击后浏览器打开 webhook URL，
// 服务端收到带 token 的 GET 请求即视为对应响应。这种方式不需要 Lark
// 的 interactive callback 配置，部署最简单。
func BuildApprovalCard(approvalID, tool, command, description, approveURL, rejectURL string) string {
	headerTitle := "🛡 命令审批请求"
	if tool != "" {
		headerTitle = fmt.Sprintf("🛡 %s 待审批", tool)
	}

	cmdDisplay := command
	if len(cmdDisplay) > 1500 {
		cmdDisplay = cmdDisplay[:1500] + "\n... (已截断)"
	}

	elements := []interface{}{
		map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"tag":     "lark_md",
				"content": fmt.Sprintf("**Skill / 工具:** %s\n**审批 ID:** `%s`", tool, approvalID),
			},
		},
	}
	if description != "" {
		elements = append(elements, map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"tag":     "lark_md",
				"content": fmt.Sprintf("**说明:**\n%s", description),
			},
		})
	}
	elements = append(elements,
		map[string]interface{}{"tag": "hr"},
		map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"tag":     "lark_md",
				"content": fmt.Sprintf("**待执行命令:**\n```\n%s\n```", cmdDisplay),
			},
		},
		map[string]interface{}{
			"tag": "action",
			"actions": []interface{}{
				map[string]interface{}{
					"tag":  "button",
					"type": "primary",
					"text": map[string]interface{}{"tag": "plain_text", "content": "✅ 同意执行"},
					"url":  approveURL,
				},
				map[string]interface{}{
					"tag":  "button",
					"type": "danger",
					"text": map[string]interface{}{"tag": "plain_text", "content": "❌ 拒绝"},
					"url":  rejectURL,
				},
			},
		},
		map[string]interface{}{
			"tag": "note",
			"elements": []interface{}{
				map[string]interface{}{
					"tag":     "lark_md",
					"content": "Wuhr AI Ops · 异步审批 · 10 分钟内未响应自动拒绝",
				},
			},
		},
	)

	card := map[string]interface{}{
		"config": map[string]interface{}{"wide_screen_mode": true},
		"header": map[string]interface{}{
			"template": "orange",
			"title":    map[string]interface{}{"tag": "plain_text", "content": headerTitle},
		},
		"elements": elements,
	}

	b, _ := json.Marshal(card)
	return string(b)
}

// truncateOutput 截断过长的输出
func truncateOutput(output string, maxLen int) string {
	if len(output) <= maxLen {
		return output
	}
	// 按行截断，保留前半和后半
	lines := strings.Split(output, "\n")
	if len(lines) <= 20 {
		return output[:maxLen] + "\n... (输出已截断)"
	}

	// 保留前10行和后5行
	var result strings.Builder
	for i := 0; i < 10 && i < len(lines); i++ {
		result.WriteString(lines[i])
		result.WriteString("\n")
	}
	result.WriteString(fmt.Sprintf("\n... (省略 %d 行) ...\n\n", len(lines)-15))
	for i := len(lines) - 5; i < len(lines); i++ {
		result.WriteString(lines[i])
		result.WriteString("\n")
	}
	return result.String()
}
