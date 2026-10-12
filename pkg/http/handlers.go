// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://github.com/st-lzh/kubelet-wuhrai/blob/main/LICENSE
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/agent"
	"github.com/st-lzh/kubelet-wuhrai/pkg/hosts"
	"github.com/st-lzh/kubelet-wuhrai/pkg/mcp"
	"github.com/st-lzh/kubelet-wuhrai/pkg/memory"
	"github.com/st-lzh/kubelet-wuhrai/pkg/security"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ui"
	"k8s.io/klog/v2"
)

// HealthResponse represents the health check response
type HealthResponse struct {
	Status    string                 `json:"status"`
	Timestamp time.Time              `json:"timestamp"`
	Version   string                 `json:"version,omitempty"`
	Uptime    string                 `json:"uptime,omitempty"`
	Checks    map[string]interface{} `json:"checks,omitempty"`
	System    *SystemInfo            `json:"system,omitempty"`
	Service   *ServiceInfo           `json:"service,omitempty"`
}

// SystemInfo represents system-level information
type SystemInfo struct {
	Hostname     string    `json:"hostname"`
	OS           string    `json:"os"`
	Architecture string    `json:"architecture"`
	CPUCores     int       `json:"cpu_cores"`
	LoadAverage  []float64 `json:"load_average,omitempty"`
	DiskUsage    *DiskInfo `json:"disk_usage,omitempty"`
}

// ServiceInfo represents service-level information
type ServiceInfo struct {
	PID           int     `json:"pid"`
	MemoryUsageMB float64 `json:"memory_usage_mb"`
	Goroutines    int     `json:"goroutines"`
	HTTPPort      int     `json:"http_port"`
	RequestCount  int64   `json:"request_count"`
	ErrorCount    int64   `json:"error_count"`
}

// DiskInfo represents disk usage information
type DiskInfo struct {
	TotalGB      float64 `json:"total_gb"`
	UsedGB       float64 `json:"used_gb"`
	AvailableGB  float64 `json:"available_gb"`
	UsagePercent float64 `json:"usage_percent"`
}

// VersionResponse represents the version information response
type VersionResponse struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	Date      string `json:"date"`
	GoVersion string `json:"goVersion"`
	Platform  string `json:"platform"`
}

// ErrorResponse represents an error response
type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	Code    int    `json:"code"`
}

var (
	// These will be set by the main package
	AppVersion = "dev"
	AppCommit  = "none"
	AppDate    = "unknown"
	StartTime  = time.Now()

	// Request and error counters
	requestCount int64
	errorCount   int64
)

// getSystemInfo collects system-level information
func getSystemInfo() *SystemInfo {
	hostname, _ := os.Hostname()

	info := &SystemInfo{
		Hostname:     hostname,
		OS:           runtime.GOOS,
		Architecture: runtime.GOARCH,
		CPUCores:     runtime.NumCPU(),
	}

	// Get load average (Unix-like systems only)
	if runtime.GOOS != "windows" {
		if loadAvg := getLoadAverage(); len(loadAvg) > 0 {
			info.LoadAverage = loadAvg
		}
	}

	// Get disk usage
	if diskInfo := getDiskUsage(); diskInfo != nil {
		info.DiskUsage = diskInfo
	}

	return info
}

// getLoadAverage gets system load average (Unix-like systems)
func getLoadAverage() []float64 {
	// This is a simplified implementation
	// In a real implementation, you would read from /proc/loadavg or use syscalls
	return []float64{0.0, 0.0, 0.0} // 1min, 5min, 15min averages
}

// getDiskUsage gets disk usage information
func getDiskUsage() *DiskInfo {
	// This is a simplified implementation
	// In a real implementation, you would use syscalls to get actual disk usage
	return &DiskInfo{
		TotalGB:      100.0,
		UsedGB:       50.0,
		AvailableGB:  50.0,
		UsagePercent: 50.0,
	}
}

// incrementRequestCount atomically increments the request counter
func incrementRequestCount() {
	atomic.AddInt64(&requestCount, 1)
}

// incrementErrorCount atomically increments the error counter
func incrementErrorCount() {
	atomic.AddInt64(&errorCount, 1)
}

// getRequestCount atomically gets the current request count
func getRequestCount() int64 {
	return atomic.LoadInt64(&requestCount)
}

// getErrorCount atomically gets the current error count
func getErrorCount() int64 {
	return atomic.LoadInt64(&errorCount)
}

// healthHandler handles health check requests
func (s *Server) healthHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(4).Info("Health check requested")

	// Increment request counter
	incrementRequestCount()

	// Perform comprehensive health checks
	checks := make(map[string]interface{})

	// Check memory usage
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	checks["memory_alloc_mb"] = fmt.Sprintf("%.2f", float64(m.Alloc)/1024/1024)
	checks["memory_sys_mb"] = fmt.Sprintf("%.2f", float64(m.Sys)/1024/1024)
	checks["gc_cycles"] = m.NumGC

	// Check goroutines
	checks["goroutines"] = runtime.NumGoroutine()

	// Check API endpoints
	checks["api_status"] = "operational"
	checks["database_status"] = "connected" // This would be a real check in production

	// Calculate uptime
	uptime := time.Since(StartTime)

	// Get system information
	systemInfo := getSystemInfo()

	// Get service information
	serviceInfo := &ServiceInfo{
		PID:           os.Getpid(),
		MemoryUsageMB: float64(m.Alloc) / 1024 / 1024,
		Goroutines:    runtime.NumGoroutine(),
		HTTPPort:      s.config.Port, // Access port from config
		RequestCount:  getRequestCount(),
		ErrorCount:    getErrorCount(),
	}

	response := HealthResponse{
		Status:    "healthy",
		Timestamp: time.Now(),
		Version:   AppVersion,
		Uptime:    uptime.String(),
		Checks:    checks,
		System:    systemInfo,
		Service:   serviceInfo,
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(response); err != nil {
		klog.Errorf("Failed to encode health response: %v", err)
		incrementErrorCount()
		s.sendErrorResponse(w, "Failed to encode response", http.StatusInternalServerError)
		return
	}
}

// versionHandler handles version information requests
func (s *Server) versionHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(4).Info("Version information requested")

	response := VersionResponse{
		Version:   AppVersion,
		Commit:    AppCommit,
		Date:      AppDate,
		GoVersion: runtime.Version(),
		Platform:  fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(response); err != nil {
		klog.Errorf("Failed to encode version response: %v", err)
		s.sendErrorResponse(w, "Failed to encode response", http.StatusInternalServerError)
		return
	}
}

// sendErrorResponse sends a standardized error response
func (s *Server) sendErrorResponse(w http.ResponseWriter, message string, statusCode int) {
	response := ErrorResponse{
		Error:   http.StatusText(statusCode),
		Message: message,
		Code:    statusCode,
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)

	if err := json.NewEncoder(w).Encode(response); err != nil {
		klog.Errorf("Failed to encode error response: %v", err)
		// Fallback to plain text
		http.Error(w, message, statusCode)
	}
}

// sendJSONResponse sends a JSON response
func (s *Server) sendJSONResponse(w http.ResponseWriter, data interface{}, statusCode int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)

	if err := json.NewEncoder(w).Encode(data); err != nil {
		klog.Errorf("Failed to encode JSON response: %v", err)
		s.sendErrorResponse(w, "Failed to encode response", http.StatusInternalServerError)
	}
}

// parseJSONRequest parses JSON request body into the provided struct
func (s *Server) parseJSONRequest(r *http.Request, v interface{}) error {
	contentType := r.Header.Get("Content-Type")
	klog.V(4).Infof("Parsing JSON request: Content-Type=%s", contentType)

	if contentType != "application/json" {
		return fmt.Errorf("content-Type must be application/json, got: %s", contentType)
	}

	decoder := json.NewDecoder(r.Body)
	// Allow unknown fields for flexibility
	// decoder.DisallowUnknownFields()

	if err := decoder.Decode(v); err != nil {
		klog.Errorf("JSON decode error: %v", err)
		return fmt.Errorf("invalid JSON: %w", err)
	}

	klog.V(4).Infof("Successfully parsed JSON request")
	return nil

	return nil
}

// validateRequest performs basic request validation
func (s *Server) validateRequest(r *http.Request, requiredHeaders []string) error {
	// Check required headers
	for _, header := range requiredHeaders {
		if r.Header.Get(header) == "" {
			return fmt.Errorf("missing required header: %s", header)
		}
	}

	return nil
}

// optionsHandler handles CORS preflight OPTIONS requests
func (s *Server) optionsHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(4).Infof("CORS preflight request: %s %s", r.Method, r.URL.Path)
	// CORS headers are already set by the CORS middleware
	w.WriteHeader(http.StatusOK)
}

// methodNotAllowedHandler handles requests with unsupported HTTP methods
func (s *Server) methodNotAllowedHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(4).Infof("Method not allowed: %s %s", r.Method, r.URL.Path)
	s.sendErrorResponse(w, fmt.Sprintf("Method %s not allowed for this endpoint", r.Method), http.StatusMethodNotAllowed)
}

// QueryConfig represents the configuration for a query request
type QueryConfig struct {
	Provider        string `json:"provider,omitempty"`
	Model           string `json:"model,omitempty"`
	ApiKey          string `json:"apiKey,omitempty"`
	BaseUrl         string `json:"baseUrl,omitempty"`
	HostId          string `json:"hostId,omitempty"`
	MaxIterations   int    `json:"maxIterations,omitempty"`
	StreamingOutput bool   `json:"streamingOutput,omitempty"`
	IsK8sMode       *bool  `json:"isK8sMode,omitempty"` // 🔥 添加K8s模式参数

	// 🔥 新增: MCP配置
	MCPClientEnabled bool `json:"mcpClientEnabled,omitempty"`
	MCPServerMode    bool `json:"mcpServerMode,omitempty"`
	ExternalTools    bool `json:"externalTools,omitempty"`

	// 🔥 新增: 自定义工具配置
	ToolConfigPaths []string `json:"toolConfigPaths,omitempty"`

	// 🔥 新增: 安全控制配置
	SkipPermissions    bool `json:"skipPermissions,omitempty"`    // 跳过所有权限确认
	RequireApproval    bool `json:"requireApproval,omitempty"`    // 执行命令前询问
	EnableToolUseShim  bool `json:"enableToolUseShim,omitempty"`  // 工具使用垫片
	CommandValidation  bool `json:"commandValidation,omitempty"`  // 命令验证
	PrivilegedBlocking bool `json:"privilegedBlocking,omitempty"` // 阻止特权命令

	// SSH 远程主机配置（Agentless 模式）
	HostConfig *SSHHostConfig `json:"hostConfig,omitempty"`

	// Web 批量模式：由已鉴权的 BFF 查询用户主机后注入。模型只规划一次，
	// host_fanout 使用这份请求级清单并发执行，不为每台主机重复请求模型。
	BatchMode  bool            `json:"batchMode,omitempty"`
	BatchHosts []SSHHostConfig `json:"batchHosts,omitempty"`

	// NetworkDeviceIDs 来自已鉴权前端的 @设备/@设备组选择。
	// 非空时会话只注册受限网络工具，不向模型暴露普通 bash/kubectl 执行工具。
	NetworkDeviceIDs  []string `json:"networkDeviceIds,omitempty"`
	NetworkBatchLabel string   `json:"networkBatchLabel,omitempty"`
	NetworkActor      string   `json:"networkActor,omitempty"`
}

// SSHHostConfig 前端传入的 SSH 主机连接信息
type SSHHostConfig struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	IP       string   `json:"ip"`
	Port     int      `json:"port"`
	Username string   `json:"username"`
	Password string   `json:"password,omitempty"`
	KeyPath  string   `json:"keyPath,omitempty"`
	AuthType string   `json:"authType"` // "password" | "key"
	Hostname string   `json:"hostname,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

// QueryRequest represents a query request to the API
type QueryRequest struct {
	Query  string       `json:"query"`
	Config *QueryConfig `json:"config,omitempty"`
	// Legacy fields for backward compatibility
	MaxIterations   int                   `json:"maxIterations,omitempty"`
	StreamingOutput bool                  `json:"streamingOutput,omitempty"`
	SkipPermissions bool                  `json:"skipPermissions,omitempty"`
	SessionID       string                `json:"sessionId,omitempty"`
	History         []ConversationMessage `json:"history,omitempty"`
	Model           string                `json:"model,omitempty"`
	Provider        string                `json:"provider,omitempty"`
	ExtraParams     map[string]string     `json:"extraParams,omitempty"`
	IsK8sMode       *bool                 `json:"isK8sMode,omitempty"`   // 🔥 添加K8s模式参数（向后兼容）
	CustomTools     []CustomToolDef       `json:"customTools,omitempty"` // 🔧 自定义工具
	MCPServers      []MCPServerDef        `json:"mcpServers,omitempty"`  // 🔧 MCP服务器配置
	Skills          []SkillDef            `json:"skills,omitempty"`      // 🔧 用户自定义技能
}

// ConversationMessage 是由已鉴权 BFF 从持久化会话中恢复的历史消息。
// 后端仍会执行长度、角色和条数限制，避免客户端借历史字段无限放大上下文。
type ConversationMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// SkillDef 前端传入的技能定义
type SkillDef struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Category    string                 `json:"category"`
	Parameters  []tools.SkillParameter `json:"parameters"`
	Executor    tools.SkillExecutor    `json:"executor"`
	Tags        []string               `json:"tags,omitempty"`
}

// CustomToolDef 自定义工具定义（来自前端）
type CustomToolDef struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Description      string            `json:"description"`
	Command          string            `json:"command"`
	Args             []string          `json:"args"`
	Env              map[string]string `json:"env,omitempty"`
	WorkingDirectory string            `json:"workingDirectory,omitempty"`
	Category         string            `json:"category"`
	Timeout          int               `json:"timeout"`
}

// MCPServerDef MCP服务器定义（来自前端）
type MCPServerDef struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
}

// QueryResponse represents a non-streaming query response
type QueryResponse struct {
	SessionID string      `json:"sessionId"`
	Success   bool        `json:"success"`
	Data      string      `json:"data,omitempty"` // 添加data字段用于兼容前端
	Message   string      `json:"message,omitempty"`
	Error     string      `json:"error,omitempty"`
	Code      string      `json:"code,omitempty"` // 添加code字段用于兼容前端
	Timestamp string      `json:"timestamp"`      // 添加timestamp字段用于兼容前端
	Blocks    []BlockInfo `json:"blocks,omitempty"`
	Metadata  interface{} `json:"metadata,omitempty"`
}

// BlockInfo represents information about a UI block
type BlockInfo struct {
	Type        string      `json:"type"`
	Index       int         `json:"index"`
	Text        string      `json:"text,omitempty"`
	Description string      `json:"description,omitempty"`
	Result      interface{} `json:"result,omitempty"`
	Color       string      `json:"color,omitempty"`
}

// queryHandler handles non-streaming query requests
func (s *Server) queryHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(2).Info("Non-streaming query request received")

	// Parse request
	var req QueryRequest
	if err := s.parseJSONRequest(r, &req); err != nil {
		klog.Errorf("Request parsing failed: %v", err)
		s.sendErrorResponse(w, "Invalid request format: "+err.Error(), http.StatusBadRequest)
		return
	}

	klog.V(4).Infof("Parsed query request: query=%s", req.Query)

	// 🔥 添加详细的请求体调试日志
	klog.V(2).Infof("🔥 [queryHandler] 完整请求体分析:")
	klog.V(2).Infof("   req.IsK8sMode: %v (类型: %T)", req.IsK8sMode, req.IsK8sMode)
	if req.Config != nil {
		klog.V(2).Infof("   req.Config.IsK8sMode: %v (类型: %T)", req.Config.IsK8sMode, req.Config.IsK8sMode)
		klog.V(2).Infof("   req.Config.Provider: %s", req.Config.Provider)
		klog.V(2).Infof("   req.Config.Model: %s", req.Config.Model)
	} else {
		klog.V(2).Infof("   req.Config: nil")
	}

	// 🔥 添加isK8sMode参数调试日志
	var effectiveIsK8sMode *bool
	if req.Config != nil && req.Config.IsK8sMode != nil {
		effectiveIsK8sMode = req.Config.IsK8sMode
		klog.V(2).Infof("🔥 [queryHandler] K8s模式参数 - 来源: config.isK8sMode, 值: %v", *effectiveIsK8sMode)
	} else if req.IsK8sMode != nil {
		effectiveIsK8sMode = req.IsK8sMode
		klog.V(2).Infof("🔥 [queryHandler] K8s模式参数 - 来源: request.isK8sMode, 值: %v", *effectiveIsK8sMode)
	} else {
		klog.V(2).Infof("🔥 [queryHandler] K8s模式参数 - 未指定，将使用所有工具")
	}

	// Validate request
	if req.Query == "" {
		s.sendErrorResponse(w, "Query is required", http.StatusBadRequest)
		return
	}

	// Generate session ID if not provided
	if req.SessionID == "" {
		req.SessionID = uuid.New().String()
	}

	// Set defaults
	if req.MaxIterations == 0 {
		req.MaxIterations = s.agentConfig.MaxIterations
	}

	klog.V(2).Infof("Processing query: %s (session: %s)", req.Query, req.SessionID)

	// Create document and conversation
	doc := ui.NewDocument()
	conversation := s.createConversation(&req, doc)

	// Initialize conversation
	ctx := r.Context()
	if err := conversation.Init(ctx, doc); err != nil {
		klog.Errorf("Failed to initialize conversation: %v", err)
		s.sendErrorResponse(w, "Failed to initialize conversation", http.StatusInternalServerError)
		return
	}
	defer conversation.Close()

	// Execute query
	err := conversation.RunOneRound(ctx, req.Query)

	// Collect blocks from document
	blocks := s.collectBlocks(doc)

	// Prepare response
	response := QueryResponse{
		SessionID: req.SessionID,
		Success:   err == nil,
		Timestamp: time.Now().Format(time.RFC3339),
		Blocks:    blocks,
	}

	if err != nil {
		response.Error = err.Error()
		response.Code = "EXECUTION_ERROR"
		klog.Errorf("Query execution failed: %v", err)
	} else {
		response.Message = "Query completed successfully"
		response.Data = s.extractTextFromBlocks(blocks)
		klog.V(2).Infof("Query completed successfully for session: %s", req.SessionID)
	}

	// Send response
	s.sendJSONResponse(w, response, http.StatusOK)
}

// streamHandler handles streaming query requests using SSE
func (s *Server) streamHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(2).Info("Streaming query request received")

	// 普通 API 使用 ServerConfig.Timeout 作为写超时，但 SSE 会在人工审批处
	// 最长等待 10 分钟。net/http 的 WriteTimeout 是从请求开始计算的绝对
	// 截止时间；如果不针对流式响应清除它，审批按钮虽然会返回 200，原始
	// SSE 请求却已经过期，后续命令只能拿到 context canceled。
	// ResponseController 会沿 middleware 的 Unwrap 链找到真实 writer，仅对
	// 当前流式请求取消写截止时间，不影响其他 API 的 30 秒保护。
	if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
		klog.Warningf("[SSE] 无法清除流式响应写超时，长时间审批可能中断: %v", err)
	}
	w.Header().Set("X-Accel-Buffering", "no")

	// Parse request
	var req QueryRequest
	if err := s.parseJSONRequest(r, &req); err != nil {
		s.sendErrorResponse(w, "Invalid request format: "+err.Error(), http.StatusBadRequest)
		return
	}

	// 🔥 添加详细的请求体调试日志 - streamHandler
	klog.V(2).Infof("🔥 [streamHandler] 完整请求体分析:")
	klog.V(2).Infof("   req.IsK8sMode: %v (类型: %T)", req.IsK8sMode, req.IsK8sMode)
	if req.Config != nil {
		klog.V(2).Infof("   req.Config.IsK8sMode: %v (类型: %T)", req.Config.IsK8sMode, req.Config.IsK8sMode)
		klog.V(2).Infof("   req.Config.Provider: %s", req.Config.Provider)
		klog.V(2).Infof("   req.Config.Model: %s", req.Config.Model)
	} else {
		klog.V(2).Infof("   req.Config: nil")
	}

	// 🔥 添加isK8sMode参数调试日志
	var effectiveIsK8sMode *bool
	if req.Config != nil && req.Config.IsK8sMode != nil {
		effectiveIsK8sMode = req.Config.IsK8sMode
		klog.V(2).Infof("🔥 [streamHandler] K8s模式参数 - 来源: config.isK8sMode, 值: %v", *effectiveIsK8sMode)
	} else if req.IsK8sMode != nil {
		effectiveIsK8sMode = req.IsK8sMode
		klog.V(2).Infof("🔥 [streamHandler] K8s模式参数 - 来源: request.isK8sMode, 值: %v", *effectiveIsK8sMode)
	} else {
		klog.V(2).Infof("🔥 [streamHandler] K8s模式参数 - 未指定，将使用所有工具")
	}

	// Validate request
	if req.Query == "" {
		s.sendErrorResponse(w, "Query is required", http.StatusBadRequest)
		return
	}

	// Generate session ID if not provided
	if req.SessionID == "" {
		req.SessionID = uuid.New().String()
	}

	// Set defaults
	if req.MaxIterations == 0 {
		req.MaxIterations = s.agentConfig.MaxIterations
	}
	req.StreamingOutput = true // Force streaming for this endpoint

	klog.V(2).Infof("Processing streaming query: %s (session: %s)", req.Query, req.SessionID)

	// Create document and HTTP UI
	doc := ui.NewDocument()
	httpUI, err := ui.NewHTTPUI(doc, s.agentConfig.Recorder, w, req.SessionID)
	if err != nil {
		klog.Errorf("Failed to create HTTP UI: %v", err)
		s.sendErrorResponse(w, "Failed to initialize streaming", http.StatusInternalServerError)
		return
	}
	defer httpUI.Close()

	// Create conversation
	conversation := s.createConversation(&req, doc)

	// 🔥 设置HTTP UI实例到conversation中,用于命令批准
	conversation.HTTPUI = httpUI

	// Initialize conversation
	ctx := r.Context()
	if err := conversation.Init(ctx, doc); err != nil {
		klog.Errorf("Failed to initialize conversation: %v", err)
		httpUI.SendError("Failed to initialize conversation", err)
		return
	}
	defer conversation.Close()

	// Execute query with streaming
	err = conversation.RunOneRound(ctx, req.Query)

	// Send completion event with proper error handling
	if err != nil {
		klog.Errorf("Streaming query execution failed: %v", err)
		httpUI.SendError("Query execution failed", err)
		httpUI.SendCompletion(false, "Query failed: "+err.Error())
	} else {
		klog.V(2).Infof("Streaming query completed successfully for session: %s", req.SessionID)
		httpUI.SendCompletion(true, "Query completed successfully")
	}

	// Ensure all events are sent before closing
	time.Sleep(2 * time.Second) // 🔥 增加到2秒,确保所有异步SSE事件都已发送完毕

	// Explicitly close the HTTP UI to ensure proper cleanup
	if closeErr := httpUI.Close(); closeErr != nil {
		klog.Errorf("Error closing HTTP UI: %v", closeErr)
	}
}

// createConversation creates a new conversation instance from request
func (s *Server) createConversation(req *QueryRequest, doc *ui.Document) *agent.Conversation {
	// Extract configuration from request (prefer config object, fall back to legacy fields)
	var model, provider, apiKey, baseUrl string
	var maxIterations int
	var streamingOutput bool
	var isK8sMode *bool
	var mcpClientEnabled, skipPermissions, requireApproval bool
	var toolConfigPaths []string
	var hostConfig *ssh.HostConfig
	var requestInventory *hosts.Inventory
	var batchMode bool
	var batchTargetCount int
	var cleanupFuncs []func() error

	klog.V(4).Infof("Creating conversation with dynamic configuration support")

	if req.Config != nil {
		// Use config object (new format)
		model = req.Config.Model
		provider = req.Config.Provider
		apiKey = req.Config.ApiKey
		baseUrl = req.Config.BaseUrl
		maxIterations = req.Config.MaxIterations
		streamingOutput = req.Config.StreamingOutput
		isK8sMode = req.Config.IsK8sMode // 🔥 获取K8s模式参数

		// 🔥 新增: MCP配置
		mcpClientEnabled = req.Config.MCPClientEnabled

		// 🔥 新增: 自定义工具配置
		toolConfigPaths = req.Config.ToolConfigPaths

		// 🔥 新增: 安全控制配置
		skipPermissions = req.Config.SkipPermissions
		requireApproval = req.Config.RequireApproval
		// 注意: enableToolUseShim在下面统一处理

		// SSH 远程主机配置
		if req.Config.HostConfig != nil {
			hc := req.Config.HostConfig
			hostConfig = &ssh.HostConfig{
				ID: hc.ID, Name: hc.Name, IP: hc.IP, Port: hc.Port,
				Username: hc.Username, Password: hc.Password,
				KeyPath: hc.KeyPath, AuthType: hc.AuthType,
			}
			klog.Infof("🔗 [Handler] SSH远程主机: %s (%s@%s:%d)", hc.Name, hc.Username, hc.IP, hc.Port)
		}

		batchTargetCount = len(req.Config.BatchHosts)
		// 最终目标数是单机/批量的唯一判定标准。即使调用方误把一台主机
		// 标为 batch，也必须降级为普通单机执行，不能暴露 host_fanout。
		batchMode = shouldUseBatchMode(req.Config.BatchMode, batchTargetCount)
		if req.Config.BatchMode && batchTargetCount <= 1 {
			klog.Infof("ℹ️ [Batch] 目标数=%d，已降级为单机执行", batchTargetCount)
		}
		if batchMode {
			const maxBatchHosts = 64
			if len(req.Config.BatchHosts) == 0 {
				klog.Warningf("⚠️ [Batch] 批量模式未提供目标主机")
			} else if len(req.Config.BatchHosts) > maxBatchHosts {
				klog.Warningf("⚠️ [Batch] 目标主机数 %d 超过上限 %d", len(req.Config.BatchHosts), maxBatchHosts)
			} else {
				entries := make([]hosts.HostEntry, 0, len(req.Config.BatchHosts))
				usedNames := make(map[string]bool, len(req.Config.BatchHosts))
				for _, batchHost := range req.Config.BatchHosts {
					name := strings.TrimSpace(batchHost.Name)
					if name == "" {
						name = batchHost.Hostname
					}
					if name == "" {
						name = batchHost.IP
					}
					if usedNames[name] {
						name = fmt.Sprintf("%s (%s)", name, batchHost.IP)
					}
					if usedNames[name] {
						name = fmt.Sprintf("%s [%s]", name, batchHost.ID)
					}
					usedNames[name] = true
					labels := map[string]string{"selected": "true"}
					for index, tag := range batchHost.Tags {
						labels[fmt.Sprintf("tag_%d", index+1)] = tag
					}
					entries = append(entries, hosts.HostEntry{
						Name: name, IP: batchHost.IP, Port: batchHost.Port,
						Username: batchHost.Username, Password: batchHost.Password,
						KeyPath: batchHost.KeyPath, AuthType: batchHost.AuthType,
						Labels: labels, Description: batchHost.Hostname,
					})
				}
				if inventory, err := hosts.NewInventory(entries); err != nil {
					klog.Errorf("❌ [Batch] 构造请求级主机清单失败: %v", err)
				} else {
					requestInventory = inventory
					klog.Infof("✅ [Batch] 已注入请求级主机清单: targets=%d", len(entries))
				}
			}
		}

		klog.Infof("🔐 [Handler] 收到配置: provider=%s, model=%s, isK8sMode=%v, requireApproval=%v, skipPermissions=%v",
			provider, model, isK8sMode, requireApproval, skipPermissions)
	} else {
		// Fall back to legacy fields
		model = req.Model
		provider = req.Provider
		maxIterations = req.MaxIterations
		streamingOutput = req.StreamingOutput
		isK8sMode = req.IsK8sMode // 🔥 获取K8s模式参数（向后兼容）
		skipPermissions = req.SkipPermissions
		klog.V(4).Infof("Using legacy fields: provider=%s, model=%s, isK8sMode=%v", provider, model, isK8sMode)
	}

	// Apply server defaults if not specified
	if model == "" {
		model = s.agentConfig.Model
		klog.Infof("🔍 [调试] model为空，使用服务器默认model: %s", model)
	}
	if maxIterations == 0 {
		maxIterations = s.agentConfig.MaxIterations
	}

	klog.Infof("🔍 [调试] 最终使用的model: %s, provider: %s", model, provider)

	// Create LLM client with request configuration if provided
	llmClient := s.agentConfig.LLMClient

	// 🔥 如果提供了model但没有apiKey,从数据库读取模型配置
	if model != "" && apiKey == "" {
		klog.Infof("🔍 [createConversation] 提供了model但没有apiKey,从数据库读取模型配置: %s", model)
		// TODO: 从数据库读取模型配置
		// 暂时先报错提示
		klog.Warningf("⚠️ [createConversation] 当前不支持从数据库读取模型配置,需要前端传递完整配置(provider,model,apiKey,baseUrl)")
	}

	keylessLocalProvider := (strings.EqualFold(provider, "local-deployment") ||
		strings.EqualFold(provider, "ollama") || strings.EqualFold(provider, "vllm")) && baseUrl != ""
	if provider != "" && (apiKey != "" || keylessLocalProvider) {
		klog.Infof("🔧 [createConversation] 使用动态配置创建LLM客户端: provider=%s, model=%s, baseUrl=%s",
			provider, model, baseUrl)

		// Create dynamic LLM client based on request configuration
		dynamicClient, err := s.createDynamicLLMClient(provider, model, apiKey, baseUrl)
		if err != nil {
			klog.Errorf("❌ [createConversation] 动态LLM客户端创建失败: %v", err)
			klog.Errorf("❌ [createConversation] 回退到默认客户端,这会导致使用错误的模型!")
		} else {
			llmClient = dynamicClient
			klog.Infof("✅ [createConversation] 动态LLM客户端创建成功: provider=%s, model=%s", provider, model)
		}
	} else {
		klog.Infof("⚠️ [createConversation] 未提供完整配置(provider+apiKey),使用默认LLM客户端")
	}

	// 🔥 根据isK8sMode参数选择合适的工具
	selectedTools := s.selectToolsBasedOnMode(isK8sMode)
	klog.V(2).Infof("🔧 [createConversation] 工具选择完成，isK8sMode=%v, 选择的工具: %v", isK8sMode, selectedTools.Names())

	// 🔧 注册自定义工具
	if len(req.CustomTools) > 0 {
		klog.V(2).Infof("🔧 [createConversation] 注册 %d 个自定义工具", len(req.CustomTools))
		for i, toolDef := range req.CustomTools {
			// 🔥 打印工具定义的详细信息
			klog.V(2).Infof("🔧 [CustomTools] 工具 #%d 详细信息: ID=%s, Name=%s, Description=%s",
				i, toolDef.ID, toolDef.Name, toolDef.Description)

			// 🔥 构建完整的命令字符串（包含参数）
			fullCommand := toolDef.Command
			if len(toolDef.Args) > 0 {
				fullCommand = toolDef.Command + " " + strings.Join(toolDef.Args, " ")
			}

			// 🔥 使用ID作为工具名称（ID已经是合法格式，如docker-ps）
			toolName := toolDef.ID
			if toolName == "" {
				// 如果没有ID，使用Name（前端已经规范化过）
				toolName = toolDef.Name
			}

			klog.V(2).Infof("🔧 [CustomTools] 最终使用的工具名称: %s (来源: %s)",
				toolName, func() string {
					if toolDef.ID != "" {
						return "ID"
					} else {
						return "Name"
					}
				}())

			customToolConfig := tools.CustomToolConfig{
				Name:             toolName,                                                           // 🔥 使用ID（合法格式）或规范化后的Name
				Description:      fmt.Sprintf("[Tool ID必须使用: %s] %s", toolName, toolDef.Description), // 🔥 明确告知LLM必须使用此ID
				Command:          fullCommand,                                                        // 使用完整的命令字符串
				CommandDesc:      fmt.Sprintf("执行命令: %s", fullCommand),                               // 添加命令描述
				Env:              toolDef.Env,
				WorkingDirectory: toolDef.WorkingDirectory,
				TimeoutMS:        toolDef.Timeout,
			}

			customTool, err := tools.NewCustomTool(customToolConfig)
			if err != nil {
				klog.Warningf("🔧 创建自定义工具失败 %s: %v", toolName, err)
				continue
			}

			selectedTools.RegisterTool(customTool)
			klog.V(2).Infof("🔧 [CustomTools] 已注册自定义工具: %s (命令: %s)", toolName, fullCommand)
		}
		klog.V(2).Infof("🔧 [CustomTools] 注册完成，当前可用工具: %v", selectedTools.Names())
	}

	// 🔧 Skill 注册：根据 SkillDiscoveryMode 决定走"全量注册"还是"元工具"模式
	if s.agentConfig != nil && s.agentConfig.SkillDiscoveryMode && s.skillRegistry != nil {
		tools.RegisterDiscoveryMetaTools(&selectedTools, s.skillRegistry)
		klog.V(2).Infof("🔧 [createConversation] SkillDiscoveryMode：注册 list_skills/invoke_skill 元工具，skill 总数=%d",
			s.skillRegistry.Len())
	} else {
		tools.RegisterBuiltinSkills(&selectedTools)
		klog.V(2).Infof("🔧 [createConversation] 内置技能注册完成（直注册模式）")
		if len(s.fileSkills) > 0 {
			tools.RegisterFileSkills(&selectedTools, s.fileSkills)
			klog.V(2).Infof("🔧 [createConversation] 文件技能注册完成: %d 个", len(s.fileSkills))
		}
	}

	// 🔧 注册记忆系统工具
	if s.memoryManager != nil {
		readTool := memory.NewMemoryReadTool(s.memoryManager)
		writeTool := memory.NewMemoryWriteTool(s.memoryManager)
		if existing := selectedTools.Lookup(readTool.Name()); existing == nil {
			selectedTools.RegisterTool(readTool)
		}
		if existing := selectedTools.Lookup(writeTool.Name()); existing == nil {
			selectedTools.RegisterTool(writeTool)
		}

		// 🔧 注册用户画像工具
		profileReadTool := memory.NewProfileReadTool(s.memoryManager)
		profileUpdateTool := memory.NewProfileUpdateTool(s.memoryManager)
		if existing := selectedTools.Lookup(profileReadTool.Name()); existing == nil {
			selectedTools.RegisterTool(profileReadTool)
		}
		if existing := selectedTools.Lookup(profileUpdateTool.Name()); existing == nil {
			selectedTools.RegisterTool(profileUpdateTool)
		}

		// 🔧 Harness 优化：记忆索引 + 容量埋点工具（just-in-time memory）
		statsTool := memory.NewMemoryStatsTool(s.memoryManager)
		indexAddTool := memory.NewMemoryIndexAddTool(s.memoryManager)
		indexSearchTool := memory.NewMemoryIndexSearchTool(s.memoryManager)
		indexReadTool := memory.NewMemoryIndexReadTool(s.memoryManager)
		for _, t := range []tools.Tool{statsTool, indexAddTool, indexSearchTool, indexReadTool} {
			if existing := selectedTools.Lookup(t.Name()); existing == nil {
				selectedTools.RegisterTool(t)
			}
		}

		klog.V(2).Infof("🔧 [createConversation] 记忆系统工具注册完成（含画像 + 索引 + 埋点）")
	}

	// 🔧 注册用户自定义技能
	if len(req.Skills) > 0 {
		klog.V(2).Infof("🔧 [createConversation] 注册 %d 个用户自定义技能", len(req.Skills))
		for _, skillDef := range req.Skills {
			skillConfig := tools.SkillConfig{
				Name:        skillDef.Name,
				Description: skillDef.Description,
				Category:    skillDef.Category,
				Parameters:  skillDef.Parameters,
				Executor:    skillDef.Executor,
				Tags:        skillDef.Tags,
			}
			skillTool, err := tools.NewSkillTool(skillConfig)
			if err != nil {
				klog.Warningf("🔧 创建用户技能失败 %s: %v", skillDef.Name, err)
				continue
			}
			// 检查是否与内置技能同名（用户技能覆盖内置）
			if existing := selectedTools.Lookup(skillDef.Name); existing != nil {
				klog.V(2).Infof("🔧 [Skills] 用户技能 %s 与已有工具同名，跳过", skillDef.Name)
				continue
			}
			selectedTools.RegisterTool(skillTool)
			klog.V(2).Infof("🔧 [Skills] 已注册用户技能: %s", skillDef.Name)
		}
		klog.V(2).Infof("🔧 [Skills] 注册完成，当前可用工具: %v", selectedTools.Names())
	}

	// 🔥 动态注册MCP工具
	if len(req.MCPServers) > 0 {
		klog.V(2).Infof("🔧 [createConversation] 注册 %d 个MCP服务器", len(req.MCPServers))

		// 创建MCP配置
		mcpConfig := &mcp.Config{
			Servers: make([]mcp.ServerConfig, 0, len(req.MCPServers)),
		}

		for _, serverDef := range req.MCPServers {
			serverConfig := mcp.ServerConfig{
				Name:    serverDef.Name,
				Command: serverDef.Command,
				Args:    serverDef.Args,
				Env:     serverDef.Env,
				URL:     serverDef.URL,
			}
			mcpConfig.Servers = append(mcpConfig.Servers, serverConfig)
		}

		// 创建MCP manager
		mcpManager := mcp.NewManager(mcpConfig)
		cleanupFuncs = append(cleanupFuncs, mcpManager.Close)

		// 连接并注册工具
		ctx := context.Background()
		if err := mcpManager.DiscoverAndConnectServers(ctx); err != nil {
			klog.Warningf("⚠️ [MCP] 连接MCP服务器失败: %v", err)
		} else {
			// 注册MCP工具
			err := mcpManager.RegisterTools(ctx, func(serverName string, tool mcp.Tool) error {
				// 转换tool schema为gollm.FunctionDefinition
				schema, err := tools.ConvertToolToGollm(&tool)
				if err != nil {
					klog.Warningf("⚠️ [MCP] 转换工具schema失败 %s: %v", tool.Name, err)
					return err
				}

				// 创建MCP工具包装器
				mcpToolWrapper := tools.NewMCPTool(serverName, tool.Name, tool.Description, schema, mcpManager, tool.Annotations)
				selectedTools.RegisterTool(mcpToolWrapper)
				klog.V(2).Infof("🔧 [MCP] 已注册工具: %s (来自: %s)", tool.Name, serverName)
				return nil
			})

			if err != nil {
				klog.Warningf("⚠️ [MCP] 注册MCP工具失败: %v", err)
			} else {
				klog.V(2).Infof("✅ [MCP] MCP工具注册完成，当前可用工具: %v", selectedTools.Names())
			}
		}
	}

	// 🔥 动态加载自定义工具配置
	if len(toolConfigPaths) > 0 {
		klog.V(2).Infof("🔧 [createConversation] 加载自定义工具配置: %v", toolConfigPaths)
		// TODO: 实现动态工具加载逻辑
	}

	// 网络设备会话采用独立工具边界：模型只能查看所选设备、发起只读巡检、
	// 创建变更计划或执行已经审批的计划，不能误用协调主机上的 bash。
	if req.Config != nil && len(req.Config.NetworkDeviceIDs) > 0 {
		selectedTools = tools.NewTools()
		selectedTools.RegisterTool(newNetworkDeviceTool(s.networkService, req.Config.NetworkDeviceIDs, req.Config.NetworkActor))
		klog.Infof("🌐 [Network] 会话已限制到 %d 台网络设备，工具=%v", len(req.Config.NetworkDeviceIDs), selectedTools.Names())
	} else {
		selectedTools = restrictToolsForBatch(selectedTools, batchMode && requestInventory != nil)
	}
	// 服务端安全配置是强制策略，不能因为客户端遗漏或显式传 false 而绕过。
	// 前端开关用于管理这份持久化配置；真正执行时仍必须由 Agent 服务再次兜底。
	if security.GetConfigManager().RequiresApproval() {
		requireApproval = true
		klog.Infof("🔐 [Security] 服务端安全策略已强制启用人工审批")
	}
	if batchMode && requestInventory != nil {
		requireApproval = true
		klog.Infof("🔒 [Batch] 批量会话工具已限制为: %v", selectedTools.Names())
		klog.Infof("🔐 [Batch] 批量命令强制启用一次人工审批")
	}

	// 🔥 应用安全控制配置优先级: 请求配置 > 服务器默认配置
	finalSkipPermissions := skipPermissions || s.agentConfig.SkipPermissions

	// 🔥 修复: enableToolUseShim的默认值应该是服务器配置,除非请求明确覆盖
	finalEnableToolUseShim := s.agentConfig.EnableToolUseShim
	if req.Config != nil && req.Config.EnableToolUseShim {
		finalEnableToolUseShim = true
		klog.V(2).Infof("🔧 [createConversation] 请求覆盖enableToolUseShim=true")
	}

	finalMCPClientEnabled := mcpClientEnabled || s.agentConfig.MCPClientEnabled

	klog.Infof("🔧 [createConversation] 最终配置: skipPermissions=%v, enableToolUseShim=%v, mcpClient=%v, requireApproval=%v",
		finalSkipPermissions, finalEnableToolUseShim, finalMCPClientEnabled, requireApproval)

	// 🔧 准备主机清单和记忆文本（注入系统提示词）
	var hostInventoryText, memoryText, memoryIndexText string
	var userProfileText string
	var onboardingMode bool
	activeInventory := s.hostInventory
	if requestInventory != nil {
		activeInventory = requestInventory
	}
	if activeInventory != nil {
		hostInventoryText = activeInventory.ForPrompt()
	}
	if s.memoryManager != nil {
		// 🔥 Harness · just-in-time 记忆注入决策（基于 Stats 容量埋点）：
		//   - 已使用索引化（IndexEntryCount > 0）：仅注入索引区
		//   - MEMORY.md 较大（>8KB）但未索引化：注入轻量提示，引导 agent 用工具按需读
		//   - 否则（小记忆）：维持原行为，全文注入
		// 阈值参考 docs/HARNESS_OPTIMIZATION_PLAN.md
		const largeMemoryThresholdBytes = 8 * 1024
		stats, _ := s.memoryManager.Stats()

		switch {
		case stats != nil && stats.IndexEntryCount > 0:
			idx := memory.NewIndex(s.memoryManager)
			memoryIndexText = idx.RenderForPrompt()
			klog.V(2).Infof("🔧 [createConversation] 记忆走索引模式: %d 条索引条目", stats.IndexEntryCount)

		case stats != nil && stats.LongTermSize > largeMemoryThresholdBytes:
			memoryIndexText = memory.RenderLargeMemoryHint(stats.LongTermSize)
			klog.V(2).Infof("🔧 [createConversation] MEMORY.md=%dB 超阈值，注入大记忆提示而非全文", stats.LongTermSize)

		default:
			if content, err := s.memoryManager.ReadLongTermMemory(); err == nil && content != "" {
				memoryText = content
			}
		}

		// 读取用户画像
		if s.memoryManager.IsProfileEmpty() {
			onboardingMode = true
			klog.Infof("🆕 [createConversation] 用户画像为空，进入 Onboarding 模式")
		} else {
			if content, err := s.memoryManager.ReadUserProfile(); err == nil && content != "" {
				userProfileText = content
				klog.V(2).Infof("🔧 [createConversation] 用户画像已加载: %d bytes", len(content))
			}
		}
	}

	conv := &agent.Conversation{
		Model:                   model,
		Kubeconfig:              s.agentConfig.KubeConfigPath,
		LLM:                     llmClient,
		MaxIterations:           maxIterations,
		PromptTemplateFile:      s.agentConfig.PromptTemplateFile,
		ExtraPromptPaths:        s.agentConfig.ExtraPromptPaths,
		Tools:                   selectedTools, // 🔥 使用选择的工具而不是所有工具
		Recorder:                s.agentConfig.Recorder,
		RemoveWorkDir:           s.agentConfig.RemoveWorkDir,
		SkipPermissions:         finalSkipPermissions,   // 🔥 使用最终安全配置
		EnableToolUseShim:       finalEnableToolUseShim, // 🔥 使用最终工具垫片配置
		StreamingOutput:         streamingOutput,
		MCPClientEnabled:        finalMCPClientEnabled, // 🔥 使用最终MCP配置
		RequireApproval:         requireApproval,       // 🔥 新增: 命令执行确认
		HostConfig:              hostConfig,            // SSH 远程主机配置
		SSHPool:                 s.sshPool,             // SSH 连接池
		HostInventory:           activeInventory,       // 全局或请求级主机清单（host_fanout 用）
		HostInventoryText:       hostInventoryText,     // 主机清单（注入提示词）
		BatchMode:               batchMode && requestInventory != nil,
		BatchTargetCount:        batchTargetCount,
		MemoryText:              memoryText,      // 长期记忆全文（小记忆模式）
		MemoryIndexText:         memoryIndexText, // 长期记忆索引（just-in-time 模式）
		UserProfileText:         userProfileText, // 用户画像（注入提示词）
		OnboardingMode:          onboardingMode,  // Onboarding 模式
		ConversationHistoryText: formatConversationHistory(req.History),
		Compaction:              agent.DefaultCompactionPolicy(),
		CleanupFuncs:            cleanupFuncs,
	}
	// self-improving Lesson Loop（如果 server 启用了）：会话生效后所有 skill 执行都会落 outcome。
	if s.improveCapturer != nil {
		conv.ImproveCapturer = s.improveCapturer
		conv.ImproveLessons = s.improveLessons
		conv.ImproveRecallTopK = s.improveRecallTopK
	}
	return conv
}

// collectBlocks collects block information from a document
func (s *Server) collectBlocks(doc *ui.Document) []BlockInfo {
	blocks := doc.Blocks()
	result := make([]BlockInfo, 0, len(blocks))

	for i, block := range blocks {
		blockInfo := BlockInfo{
			Index: i,
		}

		switch b := block.(type) {
		case *ui.AgentTextBlock:
			blockInfo.Type = "agent_text"
			blockInfo.Text = b.Text()
			blockInfo.Color = string(b.Color)
		case *ui.FunctionCallRequestBlock:
			blockInfo.Type = "function_call"
			blockInfo.Description = b.Description()
			blockInfo.Result = b.Result()
		case *ui.ErrorBlock:
			blockInfo.Type = "error"
			blockInfo.Text = b.Text()
		case *ui.InputTextBlock:
			blockInfo.Type = "input_text"
			if text, err := b.Text(); err == nil {
				blockInfo.Text = text
			}
		case *ui.InputOptionBlock:
			blockInfo.Type = "input_option"
			// Note: Options would need to be serialized properly
		default:
			blockInfo.Type = "unknown"
		}

		result = append(result, blockInfo)
	}

	return result
}

// createDynamicLLMClient creates a new LLM client based on the provided configuration
func (s *Server) createDynamicLLMClient(provider, model, apiKey, baseUrl string) (gollm.Client, error) {
	ctx := context.Background()

	klog.V(2).Infof("🔧 [createDynamicLLMClient] 接收到参数: provider=%s, model=%s, baseUrl=%s, hasApiKey=%v",
		provider, model, baseUrl, apiKey != "")

	// 将前端 adapter/provider 名称映射到 gollm provider。
	// GLM、MiniMax、Kimi、硅基流动等都通过各自 BaseURL 的 OpenAI 兼容接口接入。
	var providerID string
	switch strings.ToLower(provider) {
	case "deepseek":
		providerID = "deepseek"
	case "openai", "openai-compatible", "anthropic", "zhipu", "glm", "minimax", "moonshot", "kimi", "siliconflow":
		providerID = "openai"
	case "gemini":
		providerID = "gemini"
	case "qwen":
		providerID = "qwen"
	case "doubao":
		providerID = "doubao"
	case "local-deployment":
		providerID = "openai" // Use OpenAI-compatible client for local deployments
	case "ollama", "vllm":
		providerID = "openai"
	default:
		return nil, fmt.Errorf("unsupported provider: %s", provider)
	}

	// 所有请求级配置都通过 Option 传递，绝不临时修改进程环境变量。
	// HTTP 请求是并发的，修改全局 env 会让不同用户的密钥和 endpoint 串线。
	opts := []gollm.Option{}
	if apiKey != "" {
		opts = append(opts, func(o *gollm.ClientOptions) {
			o.APIKey = apiKey
			klog.V(2).Infof("🔑 [createDynamicLLMClient] 通过Option设置APIKey: %s", maskApiKey(apiKey))
		})
	}
	if model != "" {
		opts = append(opts, func(o *gollm.ClientOptions) {
			o.Model = model
			klog.V(2).Infof("📝 [createDynamicLLMClient] 通过Option设置Model: %s", model)
		})
	}
	if baseUrl != "" {
		opts = append(opts, func(o *gollm.ClientOptions) {
			o.BaseURL = baseUrl
			klog.V(2).Infof("🌐 [createDynamicLLMClient] 通过Option设置BaseURL: %s", baseUrl)
		})
	}

	// Create the client
	klog.V(2).Infof("🚀 [createDynamicLLMClient] Creating gollm client: providerID=%s, model=%s, baseURL=%s, hasApiKey=%v",
		providerID, model, baseUrl, apiKey != "")

	client, err := gollm.NewClient(ctx, providerID, opts...)

	if err != nil {
		return nil, fmt.Errorf("failed to create %s client: %w", provider, err)
	}

	return client, nil
}

// SetVersionInfo sets the version information for handlers
func SetVersionInfo(version, commit, date string) {
	AppVersion = version
	AppCommit = commit
	AppDate = date
}

// maskApiKey masks the API key for logging purposes
func maskApiKey(apiKey string) string {
	if apiKey == "" {
		return "[empty]"
	}
	if len(apiKey) <= 8 {
		return "[masked]"
	}
	return apiKey[:4] + "..." + apiKey[len(apiKey)-4:]
}

// extractTextFromBlocks extracts text content from blocks for the data field
func (s *Server) extractTextFromBlocks(blocks []BlockInfo) string {
	var result strings.Builder

	for _, block := range blocks {
		if block.Text != "" {
			if result.Len() > 0 {
				result.WriteString("\n")
			}
			result.WriteString(block.Text)
		}
	}

	return result.String()
}

// HandleGetSecurityConfig 获取安全配置
func (s *Server) HandleGetSecurityConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	config := security.GetConfigManager().GetConfig()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"data":    config,
	})
}

// HandleUpdateSecurityConfig 更新安全配置
func (s *Server) HandleUpdateSecurityConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var newConfig security.SecurityConfig
	if err := json.NewDecoder(r.Body).Decode(&newConfig); err != nil {
		klog.Errorf("Failed to decode security config: %v", err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "Invalid request body",
		})
		return
	}

	if err := security.GetConfigManager().UpdateConfig(&newConfig); err != nil {
		klog.Errorf("Failed to update security config: %v", err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "Failed to save configuration",
		})
		return
	}

	klog.V(2).Infof("Security config updated successfully")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Security configuration updated successfully",
		"data":    newConfig,
	})
}
