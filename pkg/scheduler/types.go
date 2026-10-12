package scheduler

import (
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
)

// SchedulerConfig 调度器配置（从前端 API 获取）
type SchedulerConfig struct {
	Enabled             bool        `json:"enabled"`
	DailyReportEnabled  bool        `json:"dailyReportEnabled"`
	DailyReportCron     string      `json:"dailyReportCron"`     // 例如 "0 9 * * *"
	AlertMonitorEnabled bool        `json:"alertMonitorEnabled"`
	AlertMonitorCron    string      `json:"alertMonitorCron"`    // 例如 "*/5 * * * *"
	AlertRules          []AlertRule `json:"alertRules"`
	TargetChatID        string      `json:"targetChatId"`        // 飞书推送目标群聊 ID
	Hosts               []HostEntry `json:"hosts,omitempty"`     // 监控的主机列表
	CooldownMinutes     int         `json:"cooldownMinutes"`     // 告警冷却时间（分钟），默认 30
}

// HostEntry 调度器中的主机条目
type HostEntry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	KeyPath  string `json:"keyPath,omitempty"`
	AuthType string `json:"authType"` // "password" | "key"
}

// ToSSHHostConfig 转换为 ssh.HostConfig
func (h *HostEntry) ToSSHHostConfig() *ssh.HostConfig {
	return &ssh.HostConfig{
		ID:       h.ID,
		Name:     h.Name,
		IP:       h.IP,
		Port:     h.Port,
		Username: h.Username,
		Password: h.Password,
		KeyPath:  h.KeyPath,
		AuthType: h.AuthType,
	}
}

// AlertRule 告警规则
type AlertRule struct {
	Metric    string  `json:"metric"`    // "cpu" | "memory" | "disk" | "service"
	Operator  string  `json:"operator"`  // ">" | "<"
	Threshold float64 `json:"threshold"` // 阈值百分比，如 90.0
	Enabled   bool    `json:"enabled"`
}

// ServerMetrics 服务器指标采集结果
type ServerMetrics struct {
	HostIP    string  `json:"hostIp"`
	HostName  string  `json:"hostName"`
	CPUUsage  float64 `json:"cpuUsage"`  // 百分比
	MemUsage  float64 `json:"memUsage"`  // 百分比
	DiskUsage float64 `json:"diskUsage"` // 百分比（根分区）
	DiskTotal string  `json:"diskTotal"`
	DiskUsed  string  `json:"diskUsed"`
	Uptime    string  `json:"uptime"`
	LoadAvg   string  `json:"loadAvg"`
	RawOutput string  `json:"rawOutput"` // 原始命令输出（给 LLM 分析）
	Error     string  `json:"error,omitempty"`
}

// AlertEvent 告警事件
type AlertEvent struct {
	HostIP    string    `json:"hostIp"`
	HostName  string    `json:"hostName"`
	Metric    string    `json:"metric"`
	Value     float64   `json:"value"`
	Threshold float64   `json:"threshold"`
	Timestamp time.Time `json:"timestamp"`
}

// DefaultSchedulerConfig 返回默认调度器配置
func DefaultSchedulerConfig() *SchedulerConfig {
	return &SchedulerConfig{
		Enabled:             false,
		DailyReportEnabled:  true,
		DailyReportCron:     "0 9 * * *",
		AlertMonitorEnabled: true,
		AlertMonitorCron:    "*/5 * * * *",
		CooldownMinutes:     30,
		AlertRules: []AlertRule{
			{Metric: "cpu", Operator: ">", Threshold: 90, Enabled: true},
			{Metric: "memory", Operator: ">", Threshold: 90, Enabled: true},
			{Metric: "disk", Operator: ">", Threshold: 90, Enabled: true},
		},
	}
}

// CronTask 通用定时 AI 任务
type CronTask struct {
	ID          string `json:"id" yaml:"id"`
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	CronExpr    string `json:"cronExpr" yaml:"cronExpr"`
	Enabled     bool   `json:"enabled" yaml:"enabled"`
	Prompt      string `json:"prompt" yaml:"prompt"`
	HostFilter  string `json:"hostFilter,omitempty" yaml:"hostFilter,omitempty"`
	Timeout     int    `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Retries     int    `json:"retries,omitempty" yaml:"retries,omitempty"`
	NotifyChat  string `json:"notifyChat,omitempty" yaml:"notifyChat,omitempty"`
	CreatedAt   string `json:"createdAt,omitempty" yaml:"createdAt,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty" yaml:"updatedAt,omitempty"`
}

// CronTaskExecution 任务执行记录
type CronTaskExecution struct {
	ID        string `json:"id"`
	TaskID    string `json:"taskId"`
	TaskName  string `json:"taskName"`
	Status    string `json:"status"` // pending/running/success/failed
	StartTime string `json:"startTime"`
	EndTime   string `json:"endTime,omitempty"`
	Result    string `json:"result,omitempty"`
	Error     string `json:"error,omitempty"`
}

// CronTaskFile crontab.yaml 文件根结构
type CronTaskFile struct {
	Tasks []CronTask `json:"tasks" yaml:"tasks"`
}
