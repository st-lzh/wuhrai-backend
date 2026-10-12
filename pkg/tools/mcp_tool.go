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
//
// This software is based on kubectl-ai by Google Cloud Platform:
// https://github.com/GoogleCloudPlatform/kubectl-ai

package tools

import (
	"context"
	"fmt"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/mcp"
	"github.com/st-lzh/kubelet-wuhrai/pkg/security"
	"k8s.io/klog/v2"
)

// =============================================================================
// Schema Conversion Functions (kubectl-ai specific)
// =============================================================================

// ConvertToolToGollm converts an MCP tool to gollm.FunctionDefinition with a simple schema
func ConvertToolToGollm(mcpTool *mcp.Tool) (*gollm.FunctionDefinition, error) {
	def := &gollm.FunctionDefinition{
		Name:        mcpTool.Name,
		Description: mcpTool.Description,
		Parameters:  mcpTool.InputSchema,
	}
	return def, nil
}

// =============================================================================
// MCP Tool Implementation
// =============================================================================

// MCPTool wraps an MCP server tool to implement the Tool interface.
// It serves as an adapter between MCP-based tools and kubectl-ai's tool system.
type MCPTool struct {
	serverName  string
	toolName    string
	description string
	schema      *gollm.FunctionDefinition
	manager     *mcp.Manager
	annotations mcp.ToolAnnotations
}

// NewMCPTool creates a new MCP tool wrapper.
func NewMCPTool(serverName, toolName, description string, schema *gollm.FunctionDefinition, manager *mcp.Manager, annotations ...mcp.ToolAnnotations) *MCPTool {
	toolAnnotations := mcp.ToolAnnotations{}
	if len(annotations) > 0 {
		toolAnnotations = annotations[0]
	}
	riskLabel := "需审批"
	if isSafeReadOnlyMCP(toolAnnotations) {
		riskLabel = "只读"
	} else if boolHint(toolAnnotations.DestructiveHint) {
		riskLabel = "破坏性"
	}
	transparentDescription := fmt.Sprintf("[MCP 来源: %s；风险: %s] %s", serverName, riskLabel, description)
	if schema != nil {
		schema.Description = transparentDescription
	}
	return &MCPTool{
		serverName:  serverName,
		toolName:    toolName,
		description: transparentDescription,
		schema:      schema,
		manager:     manager,
		annotations: toolAnnotations,
	}
}

func boolHint(value *bool) bool {
	return value != nil && *value
}

func isSafeReadOnlyMCP(annotations mcp.ToolAnnotations) bool {
	return boolHint(annotations.ReadOnlyHint) &&
		!boolHint(annotations.DestructiveHint) &&
		!boolHint(annotations.OpenWorldHint)
}

// Name returns the tool name.
func (t *MCPTool) Name() string {
	return t.toolName
}

// ServerName returns the MCP server name.
func (t *MCPTool) ServerName() string {
	return t.serverName
}

// Description returns the tool description.
func (t *MCPTool) Description() string {
	return t.description
}

// FunctionDefinition returns the tool's function definition.
func (t *MCPTool) FunctionDefinition() *gollm.FunctionDefinition {
	return t.schema
}

// TODO(tuannvm): This is a placeholder implementation. Need to implement detection of interactive MCP tools.
// IsInteractive checks if the tool requires interactive input.
func (t *MCPTool) IsInteractive(args map[string]any) (bool, error) {
	return false, nil
}

// CheckModifiesResource determines if the command modifies kubernetes resources
// For MCP tools, we'll conservatively assume they might modify resources
// since we can't easily determine this for arbitrary external tools
// Returns "yes", "no", or "unknown"
func (t *MCPTool) CheckModifiesResource(args map[string]any) string {
	if isSafeReadOnlyMCP(t.annotations) {
		return "no"
	}
	if boolHint(t.annotations.DestructiveHint) {
		return "yes"
	}
	return "unknown"
}

// AssessRisk 将 MCP annotations 映射到统一审批风险。
// 服务器未声明 annotations 时按 medium 处理，不能把未知外部工具静默当成只读。
func (t *MCPTool) AssessRisk(args map[string]any) *security.RiskAssessment {
	if boolHint(t.annotations.DestructiveHint) {
		return &security.RiskAssessment{
			Level:       security.RiskHigh,
			Description: fmt.Sprintf("MCP 服务器 %s 将工具 %s 标记为可能执行破坏性更新", t.serverName, t.toolName),
			Suggestion:  "执行前核对工具参数、影响范围和回滚方案",
		}
	}
	if isSafeReadOnlyMCP(t.annotations) {
		return &security.RiskAssessment{Level: security.RiskLow, Description: "MCP 工具明确声明为封闭环境只读操作"}
	}
	return &security.RiskAssessment{
		Level:       security.RiskMedium,
		Description: fmt.Sprintf("MCP 工具 %s@%s 未提供足够的只读安全声明或会访问外部实体", t.toolName, t.serverName),
		Suggestion:  "执行前确认数据去向和可能产生的外部变更",
	}
}

// Run executes the MCP tool by calling the appropriate MCP server.
func (t *MCPTool) Run(ctx context.Context, args map[string]any) (any, error) {
	log := klog.FromContext(ctx)

	// Get MCP client for the server
	client, exists := t.manager.GetClient(t.serverName)
	if !exists {
		return nil, fmt.Errorf("MCP server %q not connected", t.serverName)
	}

	// // Convert arguments to proper types for MCP server using the MCP package's functions
	// args = mcp.ConvertArgs(args)

	// Execute tool on MCP server
	result, err := client.CallTool(ctx, t.toolName, args)
	if err != nil {
		log.Info("tool info", "name", t.toolName, "schema", t.schema)
		log.Info("call info", "args", args)
		return nil, fmt.Errorf("calling MCP tool %q on server %q: %w", t.toolName, t.serverName, err)
	}

	return result, nil
}
