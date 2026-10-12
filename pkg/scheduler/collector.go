package scheduler

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"k8s.io/klog/v2"
)

// metricsCommand 一条复合命令获取所有服务器指标
const metricsCommand = `echo "===CPU===" && top -bn1 | head -5 && echo "===MEM===" && free -m && echo "===DISK===" && df -h / && echo "===LOAD===" && uptime && echo "===UPTIME===" && cat /proc/uptime 2>/dev/null || uptime`

// Collector 服务器指标采集器
type Collector struct {
	sshPool *ssh.Pool
}

// NewCollector 创建指标采集器
func NewCollector(sshPool *ssh.Pool) *Collector {
	return &Collector{sshPool: sshPool}
}

// CollectAll 并发采集所有服务器指标
func (c *Collector) CollectAll(ctx context.Context, hosts []*ssh.HostConfig) []*ServerMetrics {
	if len(hosts) == 0 {
		return nil
	}

	batch := ssh.NewBatchExecutor(c.sshPool)
	req := &ssh.BatchExecRequest{
		Command:       metricsCommand,
		Hosts:         hosts,
		Forks:         10,
		CmdTimeoutSec: 30,
	}

	klog.V(2).Infof("[Scheduler] 开始采集 %d 台服务器指标", len(hosts))
	startTime := time.Now()

	result := batch.ExecuteBatch(ctx, req, nil)

	klog.V(2).Infof("[Scheduler] 指标采集完成: 成功=%d, 失败=%d, 耗时=%v",
		result.Summary.Success, result.Summary.Failed, time.Since(startTime))

	metrics := make([]*ServerMetrics, 0, len(result.Results))
	for _, r := range result.Results {
		m := parseMetrics(r)
		metrics = append(metrics, m)
	}

	return metrics
}

// parseMetrics 从 SSH 执行结果中解析服务器指标
func parseMetrics(result *ssh.ExecResult) *ServerMetrics {
	m := &ServerMetrics{
		HostIP:   result.HostIP,
		HostName: result.HostName,
	}

	if result.Error != "" {
		m.Error = result.Error
		return m
	}

	output := result.Stdout
	m.RawOutput = output

	// 解析 CPU 使用率
	m.CPUUsage = parseCPU(output)

	// 解析内存使用率
	m.MemUsage = parseMemory(output)

	// 解析磁盘使用率
	m.DiskUsage, m.DiskTotal, m.DiskUsed = parseDisk(output)

	// 解析负载
	m.LoadAvg = parseLoadAvg(output)

	// 解析运行时间
	m.Uptime = parseUptime(output)

	return m
}

// parseCPU 从 top 输出中解析 CPU 使用率
func parseCPU(output string) float64 {
	section := extractSection(output, "===CPU===", "===MEM===")
	if section == "" {
		return 0
	}

	// top 输出格式: %Cpu(s):  5.9 us,  1.2 sy,  0.0 ni, 92.3 id, ...
	// CPU 使用率 = 100 - idle
	re := regexp.MustCompile(`(\d+\.?\d*)\s*(id|idle)`)
	matches := re.FindStringSubmatch(section)
	if len(matches) >= 2 {
		idle, err := strconv.ParseFloat(matches[1], 64)
		if err == nil {
			return 100.0 - idle
		}
	}

	// 备用匹配: Cpu(s): xx.x%us
	re2 := regexp.MustCompile(`Cpu.*?:\s*(\d+\.?\d*)\s*%?\s*us`)
	matches2 := re2.FindStringSubmatch(section)
	if len(matches2) >= 2 {
		us, err := strconv.ParseFloat(matches2[1], 64)
		if err == nil {
			return us
		}
	}

	return 0
}

// parseMemory 从 free 输出中解析内存使用率
func parseMemory(output string) float64 {
	section := extractSection(output, "===MEM===", "===DISK===")
	if section == "" {
		return 0
	}

	// free -m 输出格式:
	//               total        used        free      shared  buff/cache   available
	// Mem:          15884        5234        1023         432        9626       10036
	lines := strings.Split(section, "\n")
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "Mem:") {
			fields := strings.Fields(line)
			if len(fields) >= 3 {
				total, err1 := strconv.ParseFloat(fields[1], 64)
				used, err2 := strconv.ParseFloat(fields[2], 64)
				if err1 == nil && err2 == nil && total > 0 {
					return (used / total) * 100.0
				}
			}
		}
	}

	return 0
}

// parseDisk 从 df 输出中解析磁盘使用率
func parseDisk(output string) (usage float64, total string, used string) {
	section := extractSection(output, "===DISK===", "===LOAD===")
	if section == "" {
		return 0, "", ""
	}

	// df -h / 输出格式:
	// Filesystem      Size  Used Avail Use% Mounted on
	// /dev/sda1        50G   32G   18G  64% /
	lines := strings.Split(section, "\n")
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) >= 5 && strings.Contains(fields[len(fields)-1], "/") {
			// 查找 Use% 列（包含 % 的字段）
			for _, f := range fields {
				if strings.HasSuffix(f, "%") {
					pct := strings.TrimSuffix(f, "%")
					v, err := strconv.ParseFloat(pct, 64)
					if err == nil {
						usage = v
					}
				}
			}
			if len(fields) >= 4 {
				total = fields[1]
				used = fields[2]
			}
			break
		}
	}

	return usage, total, used
}

// parseLoadAvg 从 uptime 输出中解析负载
func parseLoadAvg(output string) string {
	section := extractSection(output, "===LOAD===", "===UPTIME===")
	if section == "" {
		section = extractSection(output, "===LOAD===", "")
	}

	// uptime 输出: ... load average: 0.52, 0.58, 0.59
	re := regexp.MustCompile(`load average:\s*(.+)`)
	matches := re.FindStringSubmatch(section)
	if len(matches) >= 2 {
		return strings.TrimSpace(matches[1])
	}
	return ""
}

// parseUptime 解析系统运行时间
func parseUptime(output string) string {
	section := extractSection(output, "===UPTIME===", "")
	if section == "" {
		// 尝试从 ===LOAD=== 的 uptime 输出解析
		section = extractSection(output, "===LOAD===", "===UPTIME===")
	}

	// /proc/uptime: 3912345.67 7654321.01 (第一个数字是秒)
	re := regexp.MustCompile(`^(\d+)`)
	matches := re.FindStringSubmatch(strings.TrimSpace(section))
	if len(matches) >= 2 {
		secs, err := strconv.ParseFloat(matches[1], 64)
		if err == nil {
			return formatUptime(secs)
		}
	}

	// 备用: 从 uptime 输出中提取 "up XX days"
	re2 := regexp.MustCompile(`up\s+(.+?),\s*\d+\s+user`)
	matches2 := re2.FindStringSubmatch(section)
	if len(matches2) >= 2 {
		return strings.TrimSpace(matches2[1])
	}

	return ""
}

// formatUptime 将秒数格式化为可读的运行时间
func formatUptime(seconds float64) string {
	d := time.Duration(seconds) * time.Second
	days := int(d.Hours() / 24)
	hours := int(d.Hours()) % 24

	if days > 0 {
		return fmt.Sprintf("%d days %d hours", days, hours)
	}
	return fmt.Sprintf("%d hours", hours)
}

// extractSection 从输出中提取两个标记之间的内容
func extractSection(output, startMarker, endMarker string) string {
	startIdx := strings.Index(output, startMarker)
	if startIdx == -1 {
		return ""
	}
	startIdx += len(startMarker)

	if endMarker == "" {
		return strings.TrimSpace(output[startIdx:])
	}

	endIdx := strings.Index(output[startIdx:], endMarker)
	if endIdx == -1 {
		return strings.TrimSpace(output[startIdx:])
	}

	return strings.TrimSpace(output[startIdx : startIdx+endIdx])
}
