package tools

import (
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/mcp"
	"github.com/st-lzh/kubelet-wuhrai/pkg/security"
)

func boolPointer(value bool) *bool { return &value }

func TestMCPToolRiskUsesAnnotations(t *testing.T) {
	tests := []struct {
		name        string
		annotations mcp.ToolAnnotations
		wantRisk    security.RiskLevel
		wantModify  string
	}{
		{
			name: "封闭环境只读工具",
			annotations: mcp.ToolAnnotations{
				ReadOnlyHint: boolPointer(true), DestructiveHint: boolPointer(false), OpenWorldHint: boolPointer(false),
			},
			wantRisk: security.RiskLow, wantModify: "no",
		},
		{
			name:        "破坏性工具",
			annotations: mcp.ToolAnnotations{DestructiveHint: boolPointer(true)},
			wantRisk:    security.RiskHigh, wantModify: "yes",
		},
		{
			name:        "未声明工具",
			annotations: mcp.ToolAnnotations{},
			wantRisk:    security.RiskMedium, wantModify: "unknown",
		},
		{
			name:        "访问外部实体的只读工具",
			annotations: mcp.ToolAnnotations{ReadOnlyHint: boolPointer(true), OpenWorldHint: boolPointer(true)},
			wantRisk:    security.RiskMedium, wantModify: "unknown",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tool := NewMCPTool("server-a", "tool-a", "测试", &gollm.FunctionDefinition{Name: "tool-a"}, nil, test.annotations)
			if got := tool.AssessRisk(nil).Level; got != test.wantRisk {
				t.Fatalf("风险等级=%s, want=%s", got, test.wantRisk)
			}
			if got := tool.CheckModifiesResource(nil); got != test.wantModify {
				t.Fatalf("资源变更=%s, want=%s", got, test.wantModify)
			}
		})
	}
}

func TestMCPToolDescriptionIncludesSourceAndRisk(t *testing.T) {
	def := &gollm.FunctionDefinition{Name: "read"}
	tool := NewMCPTool("filesystem", "read", "读取文件", def, nil, mcp.ToolAnnotations{
		ReadOnlyHint: boolPointer(true), OpenWorldHint: boolPointer(false),
	})
	if tool.Description() == "读取文件" || def.Description != tool.Description() {
		t.Fatalf("工具定义必须透明展示 MCP 来源和风险: %q", tool.Description())
	}
}
