package mcp

import (
	"testing"

	protocol "github.com/mark3labs/mcp-go/mcp"
)

func TestConvertMCPToolsPreservesAnnotations(t *testing.T) {
	readOnly := true
	destructive := false
	converted, err := convertMCPToolsToTools([]protocol.Tool{{
		Name:        "read_file",
		InputSchema: protocol.ToolInputSchema{Type: "object", Properties: map[string]any{}},
		Annotations: protocol.ToolAnnotation{ReadOnlyHint: &readOnly, DestructiveHint: &destructive},
	}})
	if err != nil {
		t.Fatalf("转换失败: %v", err)
	}
	if len(converted) != 1 || converted[0].Annotations.ReadOnlyHint == nil || !*converted[0].Annotations.ReadOnlyHint {
		t.Fatalf("readOnlyHint 未保留: %#v", converted)
	}
}
