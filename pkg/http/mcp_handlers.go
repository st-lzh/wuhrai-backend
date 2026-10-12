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
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/mcp"
	"k8s.io/klog/v2"
)

// MCPServerInfo MCP服务器信息响应
type MCPServerInfo struct {
	Name        string            `json:"name"`
	Command     string            `json:"command"`
	Args        []string          `json:"args,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	URL         string            `json:"url,omitempty"`
	IsConnected bool              `json:"isConnected"`
	ToolsCount  int               `json:"toolsCount"`
	AvailableAt string            `json:"availableAt,omitempty"`
}

// MCPToolInfo MCP工具信息响应
type MCPToolInfo struct {
	Name             string                 `json:"name"`
	Description      string                 `json:"description,omitempty"`
	Server           string                 `json:"server"`
	InputSchema      map[string]interface{} `json:"inputSchema,omitempty"`
	Annotations      mcp.ToolAnnotations    `json:"annotations"`
	Transport        string                 `json:"transport,omitempty"`
	RiskLevel        string                 `json:"riskLevel"`
	RequiresApproval bool                   `json:"requiresApproval"`
}

// MCPTestConnectionRequest 测试MCP连接请求
type MCPTestConnectionRequest struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
}

// MCPTestConnectionResponse 测试MCP连接响应
type MCPTestConnectionResponse struct {
	Success      bool          `json:"success"`
	Message      string        `json:"message"`
	IsConnected  bool          `json:"isConnected"`
	ToolsFound   int           `json:"toolsFound"`
	Tools        []string      `json:"tools,omitempty"`
	ToolMetadata []MCPToolInfo `json:"toolMetadata,omitempty"`
	Error        string        `json:"error,omitempty"`
}

// MCPToolCallRequest MCP工具调用请求
type MCPToolCallRequest struct {
	Server    string                 `json:"server"`
	ToolName  string                 `json:"toolName"`
	Arguments map[string]interface{} `json:"arguments,omitempty"`
	Confirmed bool                   `json:"confirmed"`
}

func maskMCPEnvironment(env map[string]string) map[string]string {
	if len(env) == 0 {
		return nil
	}
	masked := make(map[string]string, len(env))
	for key := range env {
		masked[key] = "********"
	}
	return masked
}

func mcpToolInfo(tool mcp.Tool, server, transport string) MCPToolInfo {
	riskLevel := "medium"
	requiresApproval := true
	readOnly := tool.Annotations.ReadOnlyHint != nil && *tool.Annotations.ReadOnlyHint
	destructive := tool.Annotations.DestructiveHint != nil && *tool.Annotations.DestructiveHint
	openWorld := tool.Annotations.OpenWorldHint != nil && *tool.Annotations.OpenWorldHint
	if destructive {
		riskLevel = "high"
	} else if readOnly && !openWorld {
		riskLevel = "low"
		requiresApproval = false
	}

	info := MCPToolInfo{
		Name: tool.Name, Description: tool.Description, Server: server,
		Annotations: tool.Annotations, Transport: transport,
		RiskLevel: riskLevel, RequiresApproval: requiresApproval,
	}
	if tool.InputSchema != nil {
		schemaBytes, _ := json.Marshal(tool.InputSchema)
		_ = json.Unmarshal(schemaBytes, &info.InputSchema)
	}
	return info
}

// MCPToolCallResponse MCP工具调用响应
type MCPToolCallResponse struct {
	Success bool        `json:"success"`
	Result  interface{} `json:"result,omitempty"`
	Error   string      `json:"error,omitempty"`
}

// HandleListMCPServers 列出所有可用的MCP服务器
func (s *Server) HandleListMCPServers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.sendErrorResponse(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	klog.V(2).Info("📋 [MCP] 获取MCP服务器列表")

	ctx := r.Context()

	// 加载MCP配置
	mcpConfigPath, err := mcp.DefaultConfigPath()
	if err != nil {
		klog.Errorf("❌ [MCP] 获取配置路径失败: %v", err)
		s.sendErrorResponse(w, "Failed to get MCP config path", http.StatusInternalServerError)
		return
	}

	mcpConfig, err := mcp.LoadConfig(mcpConfigPath)
	if err != nil {
		klog.Errorf("❌ [MCP] 加载配置失败: %v", err)
		s.sendErrorResponse(w, "Failed to load MCP config", http.StatusInternalServerError)
		return
	}

	// 创建临时manager测试连接状态
	manager := mcp.NewManager(mcpConfig)
	defer manager.Close()

	// 尝试连接所有服务器
	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_ = manager.ConnectAll(connectCtx)

	// 构建响应
	servers := make([]MCPServerInfo, 0, len(mcpConfig.Servers))
	for _, serverCfg := range mcpConfig.Servers {
		serverInfo := MCPServerInfo{
			Name:    serverCfg.Name,
			Command: serverCfg.Command,
			Args:    serverCfg.Args,
			Env:     maskMCPEnvironment(serverCfg.Env),
			URL:     serverCfg.URL,
		}

		// 检查连接状态
		if client, ok := manager.GetClient(serverCfg.Name); ok {
			serverInfo.IsConnected = true

			// 获取工具列表
			toolsCtx, toolsCancel := context.WithTimeout(ctx, 5*time.Second)
			tools, err := client.ListTools(toolsCtx)
			toolsCancel()

			if err == nil {
				serverInfo.ToolsCount = len(tools)
			}
		}

		servers = append(servers, serverInfo)
	}

	klog.V(2).Infof("✅ [MCP] 返回 %d 个服务器配置", len(servers))

	s.sendJSONResponse(w, map[string]interface{}{
		"success": true,
		"data":    servers,
		"total":   len(servers),
	}, http.StatusOK)
}

// HandleTestMCPConnection 测试MCP服务器连接
func (s *Server) HandleTestMCPConnection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.sendErrorResponse(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req MCPTestConnectionRequest
	if err := s.parseJSONRequest(r, &req); err != nil {
		s.sendErrorResponse(w, "Invalid request format", http.StatusBadRequest)
		return
	}

	klog.V(2).Infof("🔌 [MCP] 测试连接: %s", req.Name)

	ctx := r.Context()

	// 创建临时MCP client配置
	clientConfig := mcp.ClientConfig{
		Name:    req.Name,
		Command: req.Command,
		Args:    req.Args,
		URL:     req.URL,
	}

	// 转换Env为slice格式
	if len(req.Env) > 0 {
		envSlice := make([]string, 0, len(req.Env))
		for k, v := range req.Env {
			envSlice = append(envSlice, fmt.Sprintf("%s=%s", k, v))
		}
		clientConfig.Env = envSlice
	}

	// 创建client并测试连接
	client := mcp.NewClient(clientConfig)

	connectCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	err := client.Connect(connectCtx)
	if err != nil {
		klog.Errorf("❌ [MCP] 连接失败 %s: %v", req.Name, err)
		s.sendJSONResponse(w, MCPTestConnectionResponse{
			Success:     false,
			Message:     "Connection failed",
			IsConnected: false,
			Error:       err.Error(),
		}, http.StatusOK)
		return
	}
	defer client.Close()

	// 尝试获取工具列表
	toolsCtx, toolsCancel := context.WithTimeout(ctx, 5*time.Second)
	defer toolsCancel()

	tools, err := client.ListTools(toolsCtx)
	if err != nil {
		klog.Warningf("⚠️ [MCP] 获取工具列表失败 %s: %v", req.Name, err)
		s.sendJSONResponse(w, MCPTestConnectionResponse{
			Success:     true,
			Message:     "Connected but failed to list tools",
			IsConnected: true,
			ToolsFound:  0,
			Error:       err.Error(),
		}, http.StatusOK)
		return
	}

	// 提取工具名称
	toolNames := make([]string, 0, len(tools))
	toolMetadata := make([]MCPToolInfo, 0, len(tools))
	transport := "stdio"
	if req.URL != "" {
		transport = "http"
	}
	for _, tool := range tools {
		toolNames = append(toolNames, tool.Name)
		toolMetadata = append(toolMetadata, mcpToolInfo(tool, req.Name, transport))
	}

	klog.V(2).Infof("✅ [MCP] 连接成功 %s, 发现 %d 个工具", req.Name, len(tools))

	s.sendJSONResponse(w, MCPTestConnectionResponse{
		Success:      true,
		Message:      fmt.Sprintf("Successfully connected and found %d tools", len(tools)),
		IsConnected:  true,
		ToolsFound:   len(tools),
		Tools:        toolNames,
		ToolMetadata: toolMetadata,
	}, http.StatusOK)
}

// HandleListMCPTools 获取所有MCP工具列表
func (s *Server) HandleListMCPTools(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.sendErrorResponse(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	klog.V(2).Info("🔧 [MCP] 获取MCP工具列表")

	ctx := r.Context()

	// 加载MCP配置
	mcpConfigPath, err := mcp.DefaultConfigPath()
	if err != nil {
		klog.Errorf("❌ [MCP] 获取配置路径失败: %v", err)
		s.sendErrorResponse(w, "Failed to get MCP config path", http.StatusInternalServerError)
		return
	}

	mcpConfig, err := mcp.LoadConfig(mcpConfigPath)
	if err != nil {
		klog.Errorf("❌ [MCP] 加载配置失败: %v", err)
		s.sendErrorResponse(w, "Failed to load MCP config", http.StatusInternalServerError)
		return
	}

	// 创建manager并连接
	manager := mcp.NewManager(mcpConfig)
	defer manager.Close()

	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := manager.ConnectAll(connectCtx); err != nil {
		klog.Warningf("⚠️ [MCP] 部分服务器连接失败: %v", err)
	}

	// 获取工具列表
	toolsCtx, toolsCancel := context.WithTimeout(ctx, 5*time.Second)
	defer toolsCancel()

	serverTools, err := manager.ListAvailableTools(toolsCtx)
	if err != nil {
		klog.Errorf("❌ [MCP] 获取工具列表失败: %v", err)
		s.sendErrorResponse(w, "Failed to list MCP tools", http.StatusInternalServerError)
		return
	}

	// 构建响应
	tools := make([]MCPToolInfo, 0)
	for serverName, toolList := range serverTools {
		for _, tool := range toolList {
			transport := "stdio"
			for _, configured := range mcpConfig.Servers {
				if configured.Name == serverName && configured.URL != "" {
					transport = "http"
					break
				}
			}
			tools = append(tools, mcpToolInfo(tool, serverName, transport))
		}
	}

	klog.V(2).Infof("✅ [MCP] 返回 %d 个工具", len(tools))

	s.sendJSONResponse(w, map[string]interface{}{
		"success": true,
		"data":    tools,
		"total":   len(tools),
	}, http.StatusOK)
}

// HandleCallMCPTool 调用MCP工具
func (s *Server) HandleCallMCPTool(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.sendErrorResponse(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req MCPToolCallRequest
	if err := s.parseJSONRequest(r, &req); err != nil {
		s.sendErrorResponse(w, "Invalid request format", http.StatusBadRequest)
		return
	}
	if !req.Confirmed {
		s.sendJSONResponse(w, MCPToolCallResponse{Success: false, Error: "MCP tool execution requires explicit confirmation"}, http.StatusConflict)
		return
	}

	klog.V(2).Infof("🚀 [MCP] 调用工具: %s/%s", req.Server, req.ToolName)

	ctx := r.Context()

	// 加载MCP配置
	mcpConfigPath, err := mcp.DefaultConfigPath()
	if err != nil {
		klog.Errorf("❌ [MCP] 获取配置路径失败: %v", err)
		s.sendErrorResponse(w, "Failed to get MCP config path", http.StatusInternalServerError)
		return
	}

	mcpConfig, err := mcp.LoadConfig(mcpConfigPath)
	if err != nil {
		klog.Errorf("❌ [MCP] 加载配置失败: %v", err)
		s.sendErrorResponse(w, "Failed to load MCP config", http.StatusInternalServerError)
		return
	}

	// 创建manager并连接
	manager := mcp.NewManager(mcpConfig)
	defer manager.Close()

	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := manager.ConnectAll(connectCtx); err != nil {
		klog.Errorf("❌ [MCP] 连接失败: %v", err)
		s.sendJSONResponse(w, MCPToolCallResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to connect to MCP servers: %v", err),
		}, http.StatusOK)
		return
	}

	// 获取指定服务器的client
	client, ok := manager.GetClient(req.Server)
	if !ok {
		klog.Errorf("❌ [MCP] 服务器未找到: %s", req.Server)
		s.sendJSONResponse(w, MCPToolCallResponse{
			Success: false,
			Error:   fmt.Sprintf("Server %s not found", req.Server),
		}, http.StatusOK)
		return
	}

	// 调用工具
	callCtx, callCancel := context.WithTimeout(ctx, 30*time.Second)
	defer callCancel()

	result, err := client.CallTool(callCtx, req.ToolName, req.Arguments)
	if err != nil {
		klog.Errorf("❌ [MCP] 工具调用失败 %s/%s: %v", req.Server, req.ToolName, err)
		s.sendJSONResponse(w, MCPToolCallResponse{
			Success: false,
			Error:   err.Error(),
		}, http.StatusOK)
		return
	}

	klog.V(2).Infof("✅ [MCP] 工具调用成功: %s/%s", req.Server, req.ToolName)

	s.sendJSONResponse(w, MCPToolCallResponse{
		Success: true,
		Result:  result,
	}, http.StatusOK)
}
