package scheduler

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/lark"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"k8s.io/klog/v2"
)

// AlertMonitor 告警监控器
type AlertMonitor struct {
	collector   *Collector
	queryFunc   lark.QueryFunc
	larkClient  *lark.Client
	cooldowns   map[string]time.Time // key: "hostIP:metric"
	cooldownTTL time.Duration
	mu          sync.Mutex
}

// NewAlertMonitor 创建告警监控器
func NewAlertMonitor(collector *Collector, queryFunc lark.QueryFunc, larkClient *lark.Client, cooldownTTL time.Duration) *AlertMonitor {
	return &AlertMonitor{
		collector:   collector,
		queryFunc:   queryFunc,
		larkClient:  larkClient,
		cooldowns:   make(map[string]time.Time),
		cooldownTTL: cooldownTTL,
	}
}

// Run 执行一轮告警检查
func (a *AlertMonitor) Run(ctx context.Context, config *SchedulerConfig, hosts []*ssh.HostConfig) error {
	if len(hosts) == 0 {
		return nil
	}

	chatID := config.TargetChatID
	if chatID == "" {
		klog.V(2).Info("[AlertMonitor] 未配置目标群聊 ID，跳过告警推送")
		return nil
	}

	// 获取启用的告警规则
	enabledRules := make([]AlertRule, 0)
	for _, rule := range config.AlertRules {
		if rule.Enabled {
			enabledRules = append(enabledRules, rule)
		}
	}
	if len(enabledRules) == 0 {
		return nil
	}

	// 采集指标
	metrics := a.collector.CollectAll(ctx, hosts)
	if len(metrics) == 0 {
		return nil
	}

	// 清理过期的 cooldown
	a.cleanupCooldowns()

	// 检查告警
	var alertEvents []*AlertEvent
	for _, m := range metrics {
		if m.Error != "" {
			continue
		}
		for _, rule := range enabledRules {
			value := getMetricValue(m, rule.Metric)
			if shouldAlert(value, rule.Operator, rule.Threshold) {
				// 检查 cooldown
				cooldownKey := fmt.Sprintf("%s:%s", m.HostIP, rule.Metric)
				if a.isInCooldown(cooldownKey) {
					klog.V(3).Infof("[AlertMonitor] 告警冷却中，跳过: %s", cooldownKey)
					continue
				}

				event := &AlertEvent{
					HostIP:    m.HostIP,
					HostName:  m.HostName,
					Metric:    rule.Metric,
					Value:     value,
					Threshold: rule.Threshold,
					Timestamp: time.Now(),
				}
				alertEvents = append(alertEvents, event)

				// 设置 cooldown
				a.setCooldown(cooldownKey)
			}
		}
	}

	if len(alertEvents) == 0 {
		klog.V(3).Info("[AlertMonitor] 本轮检查无告警")
		return nil
	}

	klog.Infof("[AlertMonitor] 检测到 %d 条告警", len(alertEvents))

	// 使用 LLM 生成告警描述
	llmDescription := a.generateAlertDescription(ctx, alertEvents, metrics)

	// 构建卡片并推送
	var cardJSON string
	if len(alertEvents) == 1 {
		cardJSON = BuildAlertCard(alertEvents[0], llmDescription)
	} else {
		cardJSON = BuildMultiAlertCard(alertEvents, llmDescription)
	}

	if err := a.larkClient.SendCardToChat(ctx, chatID, "", cardJSON); err != nil {
		klog.Errorf("[AlertMonitor] 推送告警到飞书失败: %v", err)
		return fmt.Errorf("推送告警失败: %w", err)
	}

	klog.Infof("[AlertMonitor] 告警已推送到飞书，共 %d 条", len(alertEvents))
	return nil
}

// generateAlertDescription 使用 LLM 生成告警描述
func (a *AlertMonitor) generateAlertDescription(ctx context.Context, events []*AlertEvent, metrics []*ServerMetrics) string {
	if a.queryFunc == nil {
		return ""
	}

	prompt := buildAlertPrompt(events, metrics)

	result, err := a.queryFunc(ctx, prompt, nil)
	if err != nil {
		klog.Errorf("[AlertMonitor] LLM 生成告警描述失败: %v", err)
		return ""
	}

	if result != nil && result.Data != "" {
		return strings.TrimSpace(result.Data)
	}

	return ""
}

// buildAlertPrompt 构建告警 LLM 提示词
func buildAlertPrompt(events []*AlertEvent, metrics []*ServerMetrics) string {
	var sb strings.Builder

	sb.WriteString("你是一个服务器运维助手。以下服务器出现指标异常，请用简洁的中文描述告警情况并给出建议。\n")
	sb.WriteString("要求：\n")
	sb.WriteString("1. 描述异常情况\n")
	sb.WriteString("2. 分析可能原因\n")
	sb.WriteString("3. 给出处理建议\n")
	sb.WriteString("格式：纯文本，不超过 150 字。\n\n")
	sb.WriteString("告警信息：\n")

	for _, e := range events {
		metricName := getMetricDisplayName(e.Metric)
		sb.WriteString(fmt.Sprintf("- %s (%s): %s 当前 %.1f%%，阈值 %.0f%%\n",
			e.HostName, e.HostIP, metricName, e.Value, e.Threshold))
	}

	// 附加相关服务器的完整指标供参考
	sb.WriteString("\n相关服务器完整指标：\n")
	alertHosts := make(map[string]bool)
	for _, e := range events {
		alertHosts[e.HostIP] = true
	}
	for _, m := range metrics {
		if alertHosts[m.HostIP] && m.Error == "" {
			sb.WriteString(fmt.Sprintf("[%s] CPU: %.1f%%, 内存: %.1f%%, 磁盘: %.1f%%",
				m.HostIP, m.CPUUsage, m.MemUsage, m.DiskUsage))
			if m.LoadAvg != "" {
				sb.WriteString(fmt.Sprintf(", 负载: %s", m.LoadAvg))
			}
			sb.WriteString("\n")
		}
	}

	return sb.String()
}

// getMetricValue 从指标数据中获取指定指标的值
func getMetricValue(m *ServerMetrics, metric string) float64 {
	switch metric {
	case "cpu":
		return m.CPUUsage
	case "memory":
		return m.MemUsage
	case "disk":
		return m.DiskUsage
	default:
		return 0
	}
}

// shouldAlert 判断是否应该告警
func shouldAlert(value float64, operator string, threshold float64) bool {
	switch operator {
	case ">":
		return value > threshold
	case "<":
		return value < threshold
	case ">=":
		return value >= threshold
	case "<=":
		return value <= threshold
	default:
		return value > threshold
	}
}

// isInCooldown 检查是否在冷却期
func (a *AlertMonitor) isInCooldown(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	lastAlert, exists := a.cooldowns[key]
	if !exists {
		return false
	}
	return time.Since(lastAlert) < a.cooldownTTL
}

// setCooldown 设置冷却期
func (a *AlertMonitor) setCooldown(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cooldowns[key] = time.Now()
}

// cleanupCooldowns 清理过期的冷却记录
func (a *AlertMonitor) cleanupCooldowns() {
	a.mu.Lock()
	defer a.mu.Unlock()

	for key, ts := range a.cooldowns {
		if time.Since(ts) > a.cooldownTTL*2 {
			delete(a.cooldowns, key)
		}
	}
}
