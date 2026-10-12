package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
	"k8s.io/klog/v2"
)

// CustomToolDefinition 自定义工具定义
type CustomToolDefinition struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	Env         map[string]string `json:"env"`
	IsActive    bool              `json:"isActive"`
}

// CustomToolsConfigResponse 自定义工具配置响应
type CustomToolsConfigResponse struct {
	Enabled bool                   `json:"enabled"`
	Tools   []CustomToolDefinition `json:"tools"`
}

// CustomToolTestRequest 是管理面发起的真实工具测试。这里故意使用 argv，
// 不经过 shell 拼接，避免工具参数被解释成额外管道或重定向。
type CustomToolTestRequest struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Command          string            `json:"command"`
	Args             []string          `json:"args"`
	Env              map[string]string `json:"env"`
	WorkingDirectory string            `json:"workingDirectory"`
	Timeout          int               `json:"timeout"`
}

const maxCustomToolTestOutput = 64 * 1024

func truncateCustomToolOutput(value string) (string, bool) {
	if len(value) <= maxCustomToolTestOutput {
		return value, false
	}
	return value[:maxCustomToolTestOutput] + "\n...[output truncated]", true
}

// HandleGetCustomTools 获取自定义工具配置
func (s *Server) HandleGetCustomTools(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	klog.V(2).Infof("获取自定义工具配置")

	// 返回默认配置（从前端传递过来的工具定义）
	response := CustomToolsConfigResponse{
		Enabled: true,
		Tools:   []CustomToolDefinition{},
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data":    response,
	})
}

// HandleRegisterCustomTool 注册自定义工具
func (s *Server) HandleRegisterCustomTool(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var toolDef CustomToolDefinition
	if err := json.NewDecoder(r.Body).Decode(&toolDef); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	klog.V(2).Infof("注册自定义工具: %s", toolDef.Name)

	// 创建自定义工具配置
	toolConfig := tools.CustomToolConfig{
		Name:        toolDef.Name,
		Description: toolDef.Description,
		Command:     toolDef.Command,
	}

	// 创建工具实例
	customTool, err := tools.NewCustomTool(toolConfig)
	if err != nil {
		klog.Errorf("创建自定义工具失败: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	// 注册工具
	tools.RegisterTool(customTool)

	klog.V(2).Infof("自定义工具 %s 注册成功", toolDef.Name)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Custom tool registered successfully",
		"data":    toolDef,
	})
}

// HandleTestCustomTool 在运行 Agent 的同一台服务器上执行一次真实命令测试。
// 调用方必须使用受保护 API key，并通过 X-Actor 提供实际操作人；命令结果会进入
// systemd journal，前端同时保存结构化审计记录。
func (s *Server) HandleTestCustomTool(w http.ResponseWriter, r *http.Request) {
	actor := strings.TrimSpace(r.Header.Get("X-Actor"))
	if actor == "" {
		s.sendErrorResponse(w, "X-Actor is required", http.StatusBadRequest)
		return
	}

	var req CustomToolTestRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		s.sendErrorResponse(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}

	req.Command = strings.TrimSpace(req.Command)
	if req.Name == "" || req.Command == "" {
		s.sendErrorResponse(w, "tool name and command are required", http.StatusBadRequest)
		return
	}
	if strings.ContainsAny(req.Command, "\r\n\x00") || len(req.Args) > 64 {
		s.sendErrorResponse(w, "invalid command or too many arguments", http.StatusBadRequest)
		return
	}
	for key, value := range req.Env {
		if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "=\x00\r\n") || strings.ContainsRune(value, '\x00') {
			s.sendErrorResponse(w, "invalid environment variable", http.StatusBadRequest)
			return
		}
	}

	timeout := time.Duration(req.Timeout) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if timeout > 2*time.Minute {
		timeout = 2 * time.Minute
	}

	workDir := strings.TrimSpace(req.WorkingDirectory)
	if workDir == "" {
		workDir = "/tmp"
	} else {
		workDir = filepath.Clean(workDir)
		if !filepath.IsAbs(workDir) {
			s.sendErrorResponse(w, "workingDirectory must be an absolute path", http.StatusBadRequest)
			return
		}
		info, err := os.Stat(workDir)
		if err != nil || !info.IsDir() {
			s.sendErrorResponse(w, "workingDirectory does not exist or is not a directory", http.StatusBadRequest)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, req.Command, req.Args...)
	cmd.Dir = workDir
	cmd.Env = os.Environ()
	keys := make([]string, 0, len(req.Env))
	for key := range req.Env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		cmd.Env = append(cmd.Env, key+"="+req.Env[key])
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	startedAt := time.Now()
	klog.Infof("[custom-tool-test] actor=%s tool=%s command=%q args=%q", actor, req.Name, req.Command, req.Args)
	err := cmd.Run()
	duration := time.Since(startedAt)

	exitCode := 0
	if err != nil {
		exitCode = -1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
	}
	stdoutText, stdoutTruncated := truncateCustomToolOutput(stdout.String())
	stderrText, stderrTruncated := truncateCustomToolOutput(stderr.String())
	timedOut := ctx.Err() == context.DeadlineExceeded
	success := err == nil && !timedOut

	klog.Infof("[custom-tool-test] actor=%s tool=%s success=%v exitCode=%d duration=%s timedOut=%v", actor, req.Name, success, exitCode, duration, timedOut)
	w.Header().Set("Content-Type", "application/json")
	status := http.StatusOK
	if !success {
		status = http.StatusUnprocessableEntity
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": success,
		"data": map[string]interface{}{
			"toolId":           req.ID,
			"toolName":         req.Name,
			"command":          req.Command,
			"args":             req.Args,
			"workingDirectory": workDir,
			"exitCode":         exitCode,
			"stdout":           stdoutText,
			"stderr":           stderrText,
			"outputTruncated":  stdoutTruncated || stderrTruncated,
			"timedOut":         timedOut,
			"executionTimeMs":  duration.Milliseconds(),
			"actor":            actor,
		},
		"error": func() string {
			if err == nil {
				return ""
			}
			return err.Error()
		}(),
	})
}
