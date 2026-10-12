package scheduler

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// BuildDailyReportCard 构建早报飞书卡片 JSON
func BuildDailyReportCard(metrics []*ServerMetrics, llmSummary string) string {
	now := time.Now().Format("2006-01-02")

	// 统计健康状况
	total := len(metrics)
	normalCount := 0
	abnormalCount := 0
	errorCount := 0
	for _, m := range metrics {
		if m.Error != "" {
			errorCount++
		} else if m.CPUUsage > 90 || m.MemUsage > 90 || m.DiskUsage > 90 {
			abnormalCount++
		} else {
			normalCount++
		}
	}

	// 选择 header 颜色
	headerTemplate := "green"
	if abnormalCount > 0 || errorCount > 0 {
		headerTemplate = "yellow"
	}
	if errorCount > total/2 || abnormalCount > total/2 {
		headerTemplate = "red"
	}

	// 构建概况字段
	summaryText := fmt.Sprintf("**服务器总数:** %d  |  **正常:** %d  |  **异常:** %d  |  **采集失败:** %d",
		total, normalCount, abnormalCount, errorCount)

	var elements []interface{}

	// 概况区域
	elements = append(elements, map[string]interface{}{
		"tag": "div",
		"text": map[string]interface{}{
			"content": summaryText,
			"tag":     "lark_md",
		},
	})

	// 分隔线
	elements = append(elements, map[string]interface{}{
		"tag": "hr",
	})

	// 各服务器指标摘要
	var detailLines []string
	for _, m := range metrics {
		if m.Error != "" {
			detailLines = append(detailLines, fmt.Sprintf("**%s** (%s): 采集失败 - %s", m.HostName, m.HostIP, m.Error))
			continue
		}
		status := "🟢"
		if m.CPUUsage > 90 || m.MemUsage > 90 || m.DiskUsage > 90 {
			status = "🔴"
		} else if m.CPUUsage > 70 || m.MemUsage > 70 || m.DiskUsage > 70 {
			status = "🟡"
		}
		detailLines = append(detailLines, fmt.Sprintf("%s **%s** (%s): CPU %.1f%% | 内存 %.1f%% | 磁盘 %.1f%% | 负载 %s",
			status, m.HostName, m.HostIP, m.CPUUsage, m.MemUsage, m.DiskUsage, m.LoadAvg))
	}

	if len(detailLines) > 0 {
		elements = append(elements, map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"content": strings.Join(detailLines, "\n"),
				"tag":     "lark_md",
			},
		})
	}

	// LLM 分析摘要
	if llmSummary != "" {
		elements = append(elements, map[string]interface{}{
			"tag": "hr",
		})
		elements = append(elements, map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**🤖 AI 分析摘要:**\n\n%s", llmSummary),
				"tag":     "lark_md",
			},
		})
	}

	// 底部备注
	elements = append(elements, map[string]interface{}{
		"tag": "note",
		"elements": []interface{}{
			map[string]interface{}{
				"content": "Wuhr AI Ops · 智能运维助手 · 定时早报",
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
				"content": fmt.Sprintf("📊 服务器早报 — %s", now),
				"tag":     "plain_text",
			},
		},
		"elements": elements,
	}

	b, _ := json.Marshal(card)
	return string(b)
}

// BuildAlertCard 构建告警飞书卡片 JSON
func BuildAlertCard(event *AlertEvent, llmDescription string) string {
	metricName := getMetricDisplayName(event.Metric)
	timestampStr := event.Timestamp.Format("15:04:05")

	var fields []map[string]interface{}

	fields = append(fields, map[string]interface{}{
		"is_short": true,
		"text": map[string]interface{}{
			"content": fmt.Sprintf("**🖥 服务器:** %s (%s)", event.HostName, event.HostIP),
			"tag":     "lark_md",
		},
	})

	fields = append(fields, map[string]interface{}{
		"is_short": true,
		"text": map[string]interface{}{
			"content": fmt.Sprintf("**⏰ 时间:** %s", timestampStr),
			"tag":     "lark_md",
		},
	})

	fields = append(fields, map[string]interface{}{
		"is_short": true,
		"text": map[string]interface{}{
			"content": fmt.Sprintf("**📊 指标:** %s", metricName),
			"tag":     "lark_md",
		},
	})

	fields = append(fields, map[string]interface{}{
		"is_short": true,
		"text": map[string]interface{}{
			"content": fmt.Sprintf("**📈 当前值:** %.1f%% (阈值: %.0f%%)", event.Value, event.Threshold),
			"tag":     "lark_md",
		},
	})

	var elements []interface{}

	// 信息字段
	elements = append(elements, map[string]interface{}{
		"tag":    "div",
		"fields": fields,
	})

	// LLM 描述
	if llmDescription != "" {
		elements = append(elements, map[string]interface{}{
			"tag": "hr",
		})
		elements = append(elements, map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**🤖 AI 分析:**\n\n%s", llmDescription),
				"tag":     "lark_md",
			},
		})
	}

	// 底部备注
	elements = append(elements, map[string]interface{}{
		"tag": "note",
		"elements": []interface{}{
			map[string]interface{}{
				"content": "Wuhr AI Ops · 智能运维助手 · 异常告警",
				"tag":     "lark_md",
			},
		},
	})

	card := map[string]interface{}{
		"config": map[string]interface{}{
			"wide_screen_mode": true,
		},
		"header": map[string]interface{}{
			"template": "red",
			"title": map[string]interface{}{
				"content": fmt.Sprintf("🚨 服务器告警 — %s", metricName),
				"tag":     "plain_text",
			},
		},
		"elements": elements,
	}

	b, _ := json.Marshal(card)
	return string(b)
}

// BuildMultiAlertCard 构建多条告警的聚合卡片
func BuildMultiAlertCard(events []*AlertEvent, llmDescription string) string {
	if len(events) == 0 {
		return ""
	}
	if len(events) == 1 {
		return BuildAlertCard(events[0], llmDescription)
	}

	var alertLines []string
	for _, e := range events {
		metricName := getMetricDisplayName(e.Metric)
		alertLines = append(alertLines, fmt.Sprintf("🔴 **%s** (%s): %s %.1f%% (阈值 %.0f%%)",
			e.HostName, e.HostIP, metricName, e.Value, e.Threshold))
	}

	var elements []interface{}

	elements = append(elements, map[string]interface{}{
		"tag": "div",
		"text": map[string]interface{}{
			"content": strings.Join(alertLines, "\n"),
			"tag":     "lark_md",
		},
	})

	if llmDescription != "" {
		elements = append(elements, map[string]interface{}{
			"tag": "hr",
		})
		elements = append(elements, map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**🤖 AI 分析:**\n\n%s", llmDescription),
				"tag":     "lark_md",
			},
		})
	}

	elements = append(elements, map[string]interface{}{
		"tag": "note",
		"elements": []interface{}{
			map[string]interface{}{
				"content": "Wuhr AI Ops · 智能运维助手 · 异常告警",
				"tag":     "lark_md",
			},
		},
	})

	card := map[string]interface{}{
		"config": map[string]interface{}{
			"wide_screen_mode": true,
		},
		"header": map[string]interface{}{
			"template": "red",
			"title": map[string]interface{}{
				"content": fmt.Sprintf("🚨 服务器告警 — %d 项异常", len(events)),
				"tag":     "plain_text",
			},
		},
		"elements": elements,
	}

	b, _ := json.Marshal(card)
	return string(b)
}

// getMetricDisplayName 获取指标的中文显示名称
func getMetricDisplayName(metric string) string {
	switch metric {
	case "cpu":
		return "CPU使用率"
	case "memory":
		return "内存使用率"
	case "disk":
		return "磁盘使用率"
	case "service":
		return "服务状态"
	default:
		return metric
	}
}

// BuildCronTaskResultCard 构建自定义定时任务执行结果的飞书卡片
func BuildCronTaskResultCard(task CronTask, exec CronTaskExecution) string {
	headerTemplate := "green"
	statusText := "执行成功"
	if exec.Status == "failed" {
		headerTemplate = "red"
		statusText = "执行失败"
	}

	var elements []interface{}

	// 任务信息
	infoText := fmt.Sprintf("**任务名称:** %s\n**任务 ID:** %s\n**状态:** %s\n**开始时间:** %s",
		task.Name, task.ID, statusText, exec.StartTime)
	if exec.EndTime != "" {
		infoText += fmt.Sprintf("\n**结束时间:** %s", exec.EndTime)
	}
	if task.Description != "" {
		infoText += fmt.Sprintf("\n**描述:** %s", task.Description)
	}

	elements = append(elements, map[string]interface{}{
		"tag": "div",
		"text": map[string]interface{}{
			"content": infoText,
			"tag":     "lark_md",
		},
	})

	elements = append(elements, map[string]interface{}{
		"tag": "hr",
	})

	// Prompt
	promptText := task.Prompt
	if len(promptText) > 200 {
		promptText = promptText[:200] + "..."
	}
	elements = append(elements, map[string]interface{}{
		"tag": "div",
		"text": map[string]interface{}{
			"content": fmt.Sprintf("**📝 执行提示词:**\n%s", promptText),
			"tag":     "lark_md",
		},
	})

	// 结果或错误
	if exec.Status == "success" && exec.Result != "" {
		resultText := exec.Result
		if len(resultText) > 500 {
			resultText = resultText[:500] + "\n\n...(结果已截断)"
		}
		elements = append(elements, map[string]interface{}{
			"tag": "hr",
		})
		elements = append(elements, map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**🤖 AI 执行结果:**\n\n%s", resultText),
				"tag":     "lark_md",
			},
		})
	}

	if exec.Status == "failed" && exec.Error != "" {
		elements = append(elements, map[string]interface{}{
			"tag": "hr",
		})
		elements = append(elements, map[string]interface{}{
			"tag": "div",
			"text": map[string]interface{}{
				"content": fmt.Sprintf("**❌ 错误信息:**\n%s", exec.Error),
				"tag":     "lark_md",
			},
		})
	}

	// 底部备注
	elements = append(elements, map[string]interface{}{
		"tag": "note",
		"elements": []interface{}{
			map[string]interface{}{
				"content": "Wuhr AI Ops · 智能运维助手 · 定时任务",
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
				"content": fmt.Sprintf("⏰ 定时任务 — %s — %s", task.Name, statusText),
				"tag":     "plain_text",
			},
		},
		"elements": elements,
	}

	b, _ := json.Marshal(card)
	return string(b)
}
