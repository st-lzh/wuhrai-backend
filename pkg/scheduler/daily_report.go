package scheduler

import (
	"context"
	"fmt"
	"strings"

	"github.com/st-lzh/kubelet-wuhrai/pkg/lark"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"k8s.io/klog/v2"
)

// DailyReporter 早报生成器
type DailyReporter struct {
	collector  *Collector
	queryFunc  lark.QueryFunc
	larkClient *lark.Client
}

// NewDailyReporter 创建早报生成器
func NewDailyReporter(collector *Collector, queryFunc lark.QueryFunc, larkClient *lark.Client) *DailyReporter {
	return &DailyReporter{
		collector:  collector,
		queryFunc:  queryFunc,
		larkClient: larkClient,
	}
}

// Run 执行早报生成和推送
func (d *DailyReporter) Run(ctx context.Context, config *SchedulerConfig, hosts []*ssh.HostConfig) error {
	if len(hosts) == 0 {
		klog.Warning("[DailyReport] 没有配置监控主机，跳过早报生成")
		return nil
	}

	chatID := config.TargetChatID
	if chatID == "" {
		klog.Warning("[DailyReport] 未配置目标群聊 ID（targetChatId），跳过推送")
		return nil
	}

	klog.Infof("[DailyReport] 开始生成早报，监控 %d 台服务器", len(hosts))

	// 1. 采集所有服务器指标
	metrics := d.collector.CollectAll(ctx, hosts)
	if len(metrics) == 0 {
		klog.Warning("[DailyReport] 未采集到任何指标数据")
		return nil
	}

	// 2. 构建 LLM prompt，生成自然语言摘要
	llmSummary := d.generateSummary(ctx, metrics)

	// 3. 构建飞书早报卡片
	cardJSON := BuildDailyReportCard(metrics, llmSummary)

	// 4. 推送到飞书
	if err := d.larkClient.SendCardToChat(ctx, chatID, "", cardJSON); err != nil {
		klog.Errorf("[DailyReport] 推送早报到飞书失败: %v", err)
		return fmt.Errorf("推送早报失败: %w", err)
	}

	klog.Infof("[DailyReport] 早报已推送到飞书，包含 %d 台服务器数据", len(metrics))
	return nil
}

// generateSummary 使用 LLM 生成自然语言摘要
func (d *DailyReporter) generateSummary(ctx context.Context, metrics []*ServerMetrics) string {
	if d.queryFunc == nil {
		klog.V(2).Info("[DailyReport] queryFunc 未配置，跳过 LLM 摘要生成")
		return ""
	}

	prompt := buildDailyReportPrompt(metrics)

	result, err := d.queryFunc(ctx, prompt, nil)
	if err != nil {
		klog.Errorf("[DailyReport] LLM 生成摘要失败: %v", err)
		return ""
	}

	if result != nil && result.Data != "" {
		return strings.TrimSpace(result.Data)
	}

	return ""
}

// buildDailyReportPrompt 构建早报 LLM 提示词
func buildDailyReportPrompt(metrics []*ServerMetrics) string {
	var sb strings.Builder

	sb.WriteString("你是一个服务器运维助手。请根据以下服务器状态数据，生成一份简洁的中文早报摘要。\n")
	sb.WriteString("要求：\n")
	sb.WriteString("1. 总体概况（一句话总结所有服务器健康状态）\n")
	sb.WriteString("2. 异常或需关注的指标（如果有）\n")
	sb.WriteString("3. 建议操作（如果有）\n")
	sb.WriteString("格式：纯文本，不要代码块，不要使用 markdown 标记。简洁明了，不超过 200 字。\n\n")
	sb.WriteString("服务器数据：\n---\n")

	for _, m := range metrics {
		if m.Error != "" {
			sb.WriteString(fmt.Sprintf("[%s (%s)] 采集失败: %s\n", m.HostName, m.HostIP, m.Error))
			continue
		}
		sb.WriteString(fmt.Sprintf("[%s (%s)] CPU: %.1f%%, 内存: %.1f%%, 磁盘: %.1f%%",
			m.HostName, m.HostIP, m.CPUUsage, m.MemUsage, m.DiskUsage))
		if m.LoadAvg != "" {
			sb.WriteString(fmt.Sprintf(", 负载: %s", m.LoadAvg))
		}
		if m.Uptime != "" {
			sb.WriteString(fmt.Sprintf(", 运行时间: %s", m.Uptime))
		}
		sb.WriteString("\n")
	}

	sb.WriteString("---\n")

	return sb.String()
}
