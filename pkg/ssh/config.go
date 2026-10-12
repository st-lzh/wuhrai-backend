// Package ssh 提供集中式 SSH 命令执行引擎。
// 支持单台/批量远程命令执行、连接池管理、并发控制。
// 设计理念：Agentless（类似 Ansible），中控机通过 SSH 远程执行命令。
package ssh

import (
	"golang.org/x/crypto/ssh"
	"time"
)

// TerminalModes 返回网络设备和服务器交互式 PTY 共用的安全终端参数。
// 暴露副本避免 network 包依赖连接池内部实现。
func TerminalModes() ssh.TerminalModes {
	return ssh.TerminalModes{
		ssh.ECHO:          0,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
}

// HostConfig 描述一台远程服务器的 SSH 连接信息。
// 对应前端 Prisma Server 模型，由前端查询数据库后传入。
type HostConfig struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	KeyPath  string `json:"keyPath,omitempty"`
	AuthType string `json:"authType"` // "password" | "key"

	// JumpHost 非 nil 时通过该跳板机连接 IP:Port。
	// 连接链：本地 → JumpHost → 目标。
	//
	// 当前只支持一级跳板（JumpHost.JumpHost 即便设置也会被忽略）；
	// 实际堡垒机部署中一级跳板足以覆盖绝大多数生产场景，多级嵌套
	// 易导致环检测和 timeout 计算复杂化，暂不开放。
	JumpHost *HostConfig `json:"jumpHost,omitempty"`
}

// ExecOptions 单条命令执行选项
type ExecOptions struct {
	Command string        `json:"command"`
	WorkDir string        `json:"workDir,omitempty"`
	Env     []string      `json:"env,omitempty"`
	Timeout time.Duration `json:"timeout"` // 单命令超时，默认 60 秒
}

// ExecResult SSH 命令执行结果
type ExecResult struct {
	HostID   string `json:"hostId"`
	HostName string `json:"hostName"`
	HostIP   string `json:"hostIp"`
	Command  string `json:"command"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exitCode"`
	Error    string `json:"error,omitempty"`
	Duration int64  `json:"duration"` // 毫秒
}

// PoolConfig SSH 连接池配置
type PoolConfig struct {
	MaxConnsPerHost     int           // 每台主机最大连接数，默认 5
	MaxIdleTime         time.Duration // 空闲连接最大存活时间，默认 5 分钟
	ConnectTimeout      time.Duration // 连接超时，默认 10 秒
	HealthCheckInterval time.Duration // 健康检查间隔，默认 30 秒
}

// DefaultPoolConfig 返回默认连接池配置
func DefaultPoolConfig() *PoolConfig {
	return &PoolConfig{
		MaxConnsPerHost:     5,
		MaxIdleTime:         5 * time.Minute,
		ConnectTimeout:      10 * time.Second,
		HealthCheckInterval: 30 * time.Second,
	}
}

// BatchCallback 批量执行过程中的实时回调（每台服务器执行完毕调用一次）
type BatchCallback func(result *ExecResult)

// BatchExecRequest 批量执行请求（HTTP API 使用）
type BatchExecRequest struct {
	Command        string        `json:"command"`
	Hosts          []*HostConfig `json:"hosts"`
	Forks          int           `json:"forks,omitempty"`          // 并发数，默认 10
	CmdTimeoutSec  int           `json:"cmdTimeoutSec,omitempty"`  // 单命令超时（秒），默认 60
	TaskTimeoutSec int           `json:"taskTimeoutSec,omitempty"` // 总任务超时（秒），默认 1800
	RetryCount     int           `json:"retryCount,omitempty"`     // 重试次数，默认 0
	RetryDelaySec  int           `json:"retryDelaySec,omitempty"`  // 重试间隔（秒），默认 5
}

// BatchExecResult 批量执行结果
type BatchExecResult struct {
	TaskID    string        `json:"taskId"`
	Status    string        `json:"status"` // "running" | "completed" | "partial" | "failed"
	Results   []*ExecResult `json:"results"`
	Summary   *BatchSummary `json:"summary"`
	StartTime time.Time     `json:"startTime"`
	EndTime   time.Time     `json:"endTime"`
}

// BatchSummary 批量执行摘要统计
type BatchSummary struct {
	Total   int `json:"total"`
	Success int `json:"success"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
}
