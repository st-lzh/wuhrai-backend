package security

import (
	"regexp"
	"strings"

	"k8s.io/klog/v2"
)

// RiskLevel 风险等级
type RiskLevel string

const (
	RiskLow      RiskLevel = "low"      // 安全，直接执行
	RiskMedium   RiskLevel = "medium"   // 需注意，触发审批
	RiskHigh     RiskLevel = "high"     // 高风险，必须审批
	RiskCritical RiskLevel = "critical" // 极度危险，强烈建议拒绝
)

// RiskAssessment 风险评估结果
type RiskAssessment struct {
	Level       RiskLevel `json:"level"`
	Description string    `json:"description"` // 中文风险描述
	Pattern     string    `json:"pattern"`     // 匹配到的正则模式
	Suggestion  string    `json:"suggestion"`  // 安全替代建议
}

// riskPattern 定义一条风险匹配规则
type riskPattern struct {
	regex       *regexp.Regexp
	level       RiskLevel
	description string
	suggestion  string
}

// riskLevelPriority 风险等级优先级（数值越大越危险）
var riskLevelPriority = map[RiskLevel]int{
	RiskLow:      0,
	RiskMedium:   1,
	RiskHigh:     2,
	RiskCritical: 3,
}

// highRiskPatterns 所有风险匹配规则（启动时编译正则）
var highRiskPatterns []riskPattern

func init() {
	rawPatterns := []struct {
		pattern     string
		level       RiskLevel
		description string
		suggestion  string
	}{
		// === Critical 级别 ===
		{`rm\s+(-[a-zA-Z]*f[a-zA-Z]*\s+.*\/|.*-rf\s)`, RiskCritical, "递归强制删除文件", "建议先用 ls 确认目标文件"},
		{`rm\s+-rf\s+/\s*$`, RiskCritical, "删除根目录所有文件", "极度危险，禁止执行"},
		{`mkfs\b`, RiskCritical, "格式化磁盘", "请确认目标磁盘设备"},
		{`dd\s+if=`, RiskCritical, "磁盘低级写入", "确认 of= 目标设备正确"},
		{`>\s*/dev/(sd|hd|nvme|vd)`, RiskCritical, "覆盖磁盘设备", ""},
		{`:\(\)\s*\{\s*:\|:&\s*\}\s*;:`, RiskCritical, "Fork 炸弹", ""},

		// === High 级别 ===
		{`(?i)DROP\s+(TABLE|DATABASE|INDEX)`, RiskHigh, "删除数据库表/库/索引", "建议先 SHOW TABLES 确认"},
		{`(?i)TRUNCATE\s+TABLE`, RiskHigh, "清空数据库表", "建议先 SELECT COUNT 确认"},
		{`(?i)DELETE\s+FROM\s+\w+\s*$`, RiskHigh, "无条件删除表数据", "建议加 WHERE 条件或先 SELECT 预览"},
		{`chmod\s+(-R\s+)?777`, RiskHigh, "开放全部权限", "建议使用 chmod 755 或更精确权限"},
		{`kill\s+-9`, RiskHigh, "强制终止进程", "建议先用 kill (SIGTERM) 优雅终止"},
		{`kill\s+-KILL`, RiskHigh, "强制终止进程", "建议先用 kill (SIGTERM) 优雅终止"},
		{`killall\s+-9`, RiskHigh, "强制终止所有同名进程", "建议先确认受影响进程"},
		{`find\s+.*-delete`, RiskHigh, "批量删除文件", "建议先不带 -delete 预览结果"},
		{`find\s+.*-exec\s+rm`, RiskHigh, "批量删除文件", "建议先不带 -exec rm 预览文件列表"},
		{`xargs\s+rm`, RiskHigh, "批量删除文件", "建议先不带 rm 预览列表"},
		{`truncate\s+-s\s*0`, RiskHigh, "清空文件内容", ""},
		{`>\s*/etc/`, RiskHigh, "覆盖系统配置文件", "建议先备份原文件"},
		{`iptables\s+-F`, RiskHigh, "清空防火墙规则", "可能导致网络中断，建议先保存规则"},
		{`iptables\s+-X`, RiskHigh, "删除防火墙自定义链", ""},
		{`systemctl\s+(stop|disable|mask)\s`, RiskHigh, "停止/禁用系统服务", "确认服务名称正确"},
		{`shutdown|reboot|poweroff`, RiskHigh, "关机/重启系统", ""},
		{`init\s+[0-6]`, RiskHigh, "切换运行级别", ""},
		{`fdisk\s+/dev/`, RiskHigh, "磁盘分区操作", ""},
		{`parted\s+/dev/`, RiskHigh, "磁盘分区操作", ""},
		{`swapoff\s+-a`, RiskHigh, "关闭所有交换分区", ""},
		{`umount\s+-f`, RiskHigh, "强制卸载文件系统", ""},
		{`crontab\s+-r`, RiskHigh, "删除所有定时任务", "建议用 crontab -l 先查看"},

		// === Medium 级别 ===
		{`sudo\s+`, RiskMedium, "使用 sudo 提权执行", ""},
		{`su\s+-`, RiskMedium, "切换到其他用户", ""},
		{`curl\s+.*\|\s*(sh|bash)`, RiskMedium, "从网络下载并执行脚本", "建议先下载文件审查内容再执行"},
		{`wget\s+.*&&\s*(sh|bash)`, RiskMedium, "下载并执行脚本", "建议先下载文件审查再执行"},
		{`pip\s+install`, RiskMedium, "安装 Python 包", ""},
		{`npm\s+install\s+(-g|--global)`, RiskMedium, "全局安装 npm 包", ""},
		{`docker\s+rm\s+-f`, RiskMedium, "强制删除容器", "建议先 docker stop"},
		{`docker\s+system\s+prune`, RiskMedium, "清理 Docker 资源", "会删除未使用的镜像/容器/网络"},
		{`docker\s+volume\s+prune`, RiskMedium, "清理 Docker 卷", "可能丢失数据"},
		{`docker\s+image\s+prune\s+-a`, RiskMedium, "删除所有未使用镜像", ""},
		{`useradd|userdel|usermod`, RiskMedium, "用户管理操作", ""},
		{`groupadd|groupdel`, RiskMedium, "用户组管理操作", ""},
		{`passwd\b`, RiskMedium, "修改密码", ""},
		{`mount\s+`, RiskMedium, "挂载文件系统", ""},
		{`apt\s+(remove|purge|autoremove)`, RiskMedium, "卸载软件包", ""},
		{`yum\s+(remove|erase)`, RiskMedium, "卸载软件包", ""},
		{`dnf\s+(remove|erase)`, RiskMedium, "卸载软件包", ""},
		{`systemctl\s+restart\s`, RiskMedium, "重启系统服务", "可能导致短暂中断"},
	}

	for _, rp := range rawPatterns {
		compiled, err := regexp.Compile(rp.pattern)
		if err != nil {
			klog.Errorf("❌ [RiskAssessor] 编译正则失败: pattern=%s, error=%v", rp.pattern, err)
			continue
		}
		highRiskPatterns = append(highRiskPatterns, riskPattern{
			regex:       compiled,
			level:       rp.level,
			description: rp.description,
			suggestion:  rp.suggestion,
		})
	}
	klog.Infof("✅ [RiskAssessor] 已加载 %d 条风险检测规则", len(highRiskPatterns))
}

// AssessCommandRisk 评估命令的风险等级
// 遍历所有规则，返回匹配到的最高风险等级
func AssessCommandRisk(command string) *RiskAssessment {
	command = strings.TrimSpace(command)
	if command == "" {
		return &RiskAssessment{Level: RiskLow}
	}

	var highestAssessment *RiskAssessment
	highestPriority := -1

	for _, pattern := range highRiskPatterns {
		if pattern.regex.MatchString(command) {
			priority := riskLevelPriority[pattern.level]
			if priority > highestPriority {
				highestPriority = priority
				highestAssessment = &RiskAssessment{
					Level:       pattern.level,
					Description: pattern.description,
					Pattern:     pattern.regex.String(),
					Suggestion:  pattern.suggestion,
				}
			}
		}
	}

	if highestAssessment != nil {
		klog.V(2).Infof("⚠️ [RiskAssessor] 命令风险检测: level=%s, desc=%s, command=%s",
			highestAssessment.Level, highestAssessment.Description, command)
		return highestAssessment
	}

	return &RiskAssessment{Level: RiskLow}
}

// IsHighRisk 判断是否为高风险或以上（需要审批）
func (a *RiskAssessment) IsHighRisk() bool {
	return a.Level == RiskHigh || a.Level == RiskCritical
}

// NeedsApproval 判断是否需要审批（medium 及以上）
func (a *RiskAssessment) NeedsApproval() bool {
	return a.Level == RiskMedium || a.Level == RiskHigh || a.Level == RiskCritical
}
