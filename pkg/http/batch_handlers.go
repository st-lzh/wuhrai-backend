package http

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"k8s.io/klog/v2"
)

// batchExecuteHandler 批量执行命令（SSE 实时返回）
func (s *Server) batchExecuteHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(2).Info("批量执行请求已接收")

	var req ssh.BatchExecRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.sendErrorResponse(w, "请求格式无效: "+err.Error(), http.StatusBadRequest)
		return
	}

	if req.Command == "" {
		s.sendErrorResponse(w, "command 不能为空", http.StatusBadRequest)
		return
	}
	if len(req.Hosts) == 0 {
		s.sendErrorResponse(w, "hosts 不能为空", http.StatusBadRequest)
		return
	}

	// 设置 SSE 响应头
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, ok := w.(http.Flusher)
	if !ok {
		s.sendErrorResponse(w, "服务器不支持流式响应", http.StatusInternalServerError)
		return
	}

	// 创建批量执行器
	batchExecutor := ssh.NewBatchExecutor(s.sshPool)

	// 发送开始事件
	startEvent := map[string]interface{}{
		"type":  "batch_start",
		"total": len(req.Hosts),
	}
	writeSSEEvent(w, flusher, startEvent)

	// 执行批量命令，每台主机完成后通过回调推送 SSE 事件
	result := batchExecutor.ExecuteBatch(r.Context(), &req, func(execResult *ssh.ExecResult) {
		hostEvent := map[string]interface{}{
			"type":     "host_result",
			"hostId":   execResult.HostID,
			"hostName": execResult.HostName,
			"hostIp":   execResult.HostIP,
			"command":  execResult.Command,
			"stdout":   execResult.Stdout,
			"stderr":   execResult.Stderr,
			"exitCode": execResult.ExitCode,
			"error":    execResult.Error,
			"duration": execResult.Duration,
		}
		writeSSEEvent(w, flusher, hostEvent)
	})

	// 发送完成事件
	completeEvent := map[string]interface{}{
		"type":    "batch_complete",
		"taskId":  result.TaskID,
		"status":  result.Status,
		"summary": result.Summary,
	}
	writeSSEEvent(w, flusher, completeEvent)
}

// sshTestHandler 测试 SSH 连接
func (s *Server) sshTestHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(2).Info("SSH 连接测试请求")

	var host ssh.HostConfig
	if err := json.NewDecoder(r.Body).Decode(&host); err != nil {
		s.sendErrorResponse(w, "请求格式无效: "+err.Error(), http.StatusBadRequest)
		return
	}

	if host.IP == "" || host.Username == "" {
		s.sendErrorResponse(w, "ip 和 username 不能为空", http.StatusBadRequest)
		return
	}
	if host.Port == 0 {
		host.Port = 22
	}

	result := ssh.TestConnection(r.Context(), s.sshPool, &host)

	success := result.ExitCode == 0 && result.Error == ""
	s.sendJSONResponse(w, map[string]interface{}{
		"success":  success,
		"message":  fmt.Sprintf("连接 %s@%s:%d %s", host.Username, host.IP, host.Port, func() string { if success { return "成功" } else { return "失败" } }()),
		"result":   result,
		"duration": result.Duration,
	}, http.StatusOK)
}

// sshPoolStatsHandler 获取连接池统计
func (s *Server) sshPoolStatsHandler(w http.ResponseWriter, r *http.Request) {
	stats := s.sshPool.Stats()
	s.sendJSONResponse(w, map[string]interface{}{
		"success": true,
		"data":    stats,
	}, http.StatusOK)
}

// writeSSEEvent 写入一条 SSE 事件
func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, data interface{}) {
	jsonBytes, err := json.Marshal(data)
	if err != nil {
		klog.Errorf("[SSE] JSON 编码失败: %v", err)
		return
	}
	fmt.Fprintf(w, "data: %s\n\n", jsonBytes)
	flusher.Flush()
}
