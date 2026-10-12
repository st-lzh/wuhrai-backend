package ssh

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"golang.org/x/crypto/ssh"
	"k8s.io/klog/v2"
)

// Executor 单台 SSH 命令执行器
type Executor struct {
	pool *Pool
}

// NewExecutor 创建执行器
func NewExecutor(pool *Pool) *Executor {
	return &Executor{pool: pool}
}

// Execute 在远程服务器执行命令
func (e *Executor) Execute(ctx context.Context, host *HostConfig, opts *ExecOptions) *ExecResult {
	start := time.Now()
	result := &ExecResult{
		HostID:   host.ID,
		HostName: host.Name,
		HostIP:   host.IP,
		Command:  opts.Command,
	}

	// 设置命令超时
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 从连接池获取连接
	client, err := e.pool.Get(cmdCtx, host)
	if err != nil {
		result.Error = fmt.Sprintf("SSH连接失败: %v", err)
		result.ExitCode = -1
		result.Duration = time.Since(start).Milliseconds()
		klog.Warningf("[SSH Executor] 连接失败 %s@%s:%d: %v", host.Username, host.IP, host.Port, err)
		return result
	}

	// 创建 Session
	session, err := client.NewSession()
	if err != nil {
		result.Error = fmt.Sprintf("创建SSH会话失败: %v", err)
		result.ExitCode = -1
		result.Duration = time.Since(start).Milliseconds()
		return result
	}
	defer session.Close()

	// 设置环境变量
	for _, env := range opts.Env {
		// env 格式: "KEY=VALUE"
		for i := 0; i < len(env); i++ {
			if env[i] == '=' {
				session.Setenv(env[:i], env[i+1:])
				break
			}
		}
	}

	// 构造最终命令（含 workDir）
	command := opts.Command
	if opts.WorkDir != "" {
		command = fmt.Sprintf("cd %s && %s", opts.WorkDir, opts.Command)
	}

	// 捕获输出
	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr

	// 使用 goroutine + channel 实现超时控制
	done := make(chan error, 1)
	go func() {
		done <- session.Run(command)
	}()

	select {
	case <-cmdCtx.Done():
		// 超时，关闭 session 强制终止
		session.Signal(ssh.SIGKILL)
		result.Error = fmt.Sprintf("命令执行超时 (%v)", timeout)
		result.ExitCode = -1
		result.Stdout = stdout.String()
		result.Stderr = stderr.String()
	case err := <-done:
		result.Stdout = stdout.String()
		result.Stderr = stderr.String()
		if err != nil {
			// 尝试获取退出码
			if exitErr, ok := err.(*ssh.ExitError); ok {
				result.ExitCode = exitErr.ExitStatus()
				result.Error = exitErr.Error()
			} else {
				result.ExitCode = -1
				result.Error = err.Error()
			}
		} else {
			result.ExitCode = 0
		}
	}

	result.Duration = time.Since(start).Milliseconds()
	klog.V(2).Infof("[SSH Executor] 命令执行完成 %s@%s: exitCode=%d, duration=%dms",
		host.Username, host.IP, result.ExitCode, result.Duration)
	return result
}

// ExecuteWithRetry 带重试的命令执行
func (e *Executor) ExecuteWithRetry(ctx context.Context, host *HostConfig, opts *ExecOptions, retryCount int, retryDelay time.Duration) *ExecResult {
	var result *ExecResult

	for attempt := 0; attempt <= retryCount; attempt++ {
		if attempt > 0 {
			klog.V(2).Infof("[SSH Executor] 重试执行 (%d/%d): %s@%s", attempt, retryCount, host.Username, host.IP)
			select {
			case <-ctx.Done():
				return &ExecResult{
					HostID:   host.ID,
					HostName: host.Name,
					HostIP:   host.IP,
					Command:  opts.Command,
					Error:    "任务已取消",
					ExitCode: -1,
				}
			case <-time.After(retryDelay):
			}
		}

		result = e.Execute(ctx, host, opts)
		if result.ExitCode == 0 && result.Error == "" {
			return result
		}
	}

	return result
}
