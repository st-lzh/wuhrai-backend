package ssh

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"k8s.io/klog/v2"
)

// BatchExecutor 批量并发执行器
type BatchExecutor struct {
	executor *Executor
}

// NewBatchExecutor 创建批量执行器
func NewBatchExecutor(pool *Pool) *BatchExecutor {
	return &BatchExecutor{
		executor: NewExecutor(pool),
	}
}

// ExecuteBatch 批量并发执行命令
// forks: 并发数（通过 buffered channel 控制）
// callback: 每台主机执行完毕后的回调（用于 SSE 实时推送）
func (b *BatchExecutor) ExecuteBatch(
	ctx context.Context,
	req *BatchExecRequest,
	callback BatchCallback,
) *BatchExecResult {
	taskID := uuid.New().String()
	start := time.Now()

	result := &BatchExecResult{
		TaskID:    taskID,
		Status:    "running",
		Results:   make([]*ExecResult, 0, len(req.Hosts)),
		Summary:   &BatchSummary{Total: len(req.Hosts)},
		StartTime: start,
	}

	// 设置默认值
	forks := req.Forks
	if forks <= 0 {
		forks = 10
	}
	cmdTimeout := time.Duration(req.CmdTimeoutSec) * time.Second
	if cmdTimeout == 0 {
		cmdTimeout = 60 * time.Second
	}
	taskTimeout := time.Duration(req.TaskTimeoutSec) * time.Second
	if taskTimeout == 0 {
		taskTimeout = 30 * time.Minute
	}
	retryCount := req.RetryCount
	retryDelay := time.Duration(req.RetryDelaySec) * time.Second
	if retryDelay == 0 {
		retryDelay = 5 * time.Second
	}

	klog.V(2).Infof("[Batch] 开始批量执行: taskId=%s, hosts=%d, forks=%d, cmdTimeout=%v",
		taskID, len(req.Hosts), forks, cmdTimeout)

	// 使用 context 控制总任务超时
	taskCtx, taskCancel := context.WithTimeout(ctx, taskTimeout)
	defer taskCancel()

	// 并发控制信号量
	sem := make(chan struct{}, forks)
	var wg sync.WaitGroup
	var mu sync.Mutex // 保护 result.Results 和 Summary

	for _, host := range req.Hosts {
		wg.Add(1)
		go func(h *HostConfig) {
			defer wg.Done()

			// 获取并发令牌
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-taskCtx.Done():
				mu.Lock()
				skippedResult := &ExecResult{
					HostID:   h.ID,
					HostName: h.Name,
					HostIP:   h.IP,
					Command:  req.Command,
					Error:    "任务超时，已跳过",
					ExitCode: -1,
				}
				result.Results = append(result.Results, skippedResult)
				result.Summary.Skipped++
				mu.Unlock()
				if callback != nil {
					callback(skippedResult)
				}
				return
			}

			// 执行命令
			opts := &ExecOptions{
				Command: req.Command,
				Timeout: cmdTimeout,
			}

			var execResult *ExecResult
			if retryCount > 0 {
				execResult = b.executor.ExecuteWithRetry(taskCtx, h, opts, retryCount, retryDelay)
			} else {
				execResult = b.executor.Execute(taskCtx, h, opts)
			}

			// 汇总结果
			mu.Lock()
			result.Results = append(result.Results, execResult)
			if execResult.ExitCode == 0 && execResult.Error == "" {
				result.Summary.Success++
			} else {
				result.Summary.Failed++
			}
			mu.Unlock()

			// 回调通知
			if callback != nil {
				callback(execResult)
			}
		}(host)
	}

	wg.Wait()
	result.EndTime = time.Now()

	// 设置最终状态
	if result.Summary.Failed == 0 && result.Summary.Skipped == 0 {
		result.Status = "completed"
	} else if result.Summary.Success == 0 {
		result.Status = "failed"
	} else {
		result.Status = "partial"
	}

	klog.V(2).Infof("[Batch] 批量执行完成: taskId=%s, status=%s, success=%d, failed=%d, skipped=%d, duration=%v",
		taskID, result.Status, result.Summary.Success, result.Summary.Failed, result.Summary.Skipped,
		result.EndTime.Sub(result.StartTime))

	return result
}

// TestConnection 测试 SSH 连接
func TestConnection(ctx context.Context, pool *Pool, host *HostConfig) *ExecResult {
	start := time.Now()
	result := &ExecResult{
		HostID:   host.ID,
		HostName: host.Name,
		HostIP:   host.IP,
		Command:  "echo 'connection test'",
	}

	client, err := pool.Get(ctx, host)
	if err != nil {
		result.Error = fmt.Sprintf("连接失败: %v", err)
		result.ExitCode = -1
		result.Duration = time.Since(start).Milliseconds()
		return result
	}

	session, err := client.NewSession()
	if err != nil {
		result.Error = fmt.Sprintf("创建会话失败: %v", err)
		result.ExitCode = -1
		result.Duration = time.Since(start).Milliseconds()
		return result
	}
	defer session.Close()

	output, err := session.CombinedOutput("echo 'SSH connection successful' && uname -a")
	if err != nil {
		result.Error = err.Error()
		result.ExitCode = -1
	} else {
		result.Stdout = string(output)
		result.ExitCode = 0
	}

	result.Duration = time.Since(start).Milliseconds()
	return result
}
