package tools

import (
	"context"
	"strings"
	"testing"
)

func TestCustomToolUsesConfiguredEnvironmentAndWorkingDirectory(t *testing.T) {
	tool, err := NewCustomTool(CustomToolConfig{
		Name:             "runtime-test",
		Command:          "printf",
		Env:              map[string]string{"WUHR_TOOL_VALUE": "configured"},
		WorkingDirectory: t.TempDir(),
		TimeoutMS:        2_000,
	})
	if err != nil {
		t.Fatalf("NewCustomTool() error = %v", err)
	}

	resultValue, err := tool.Run(context.Background(), map[string]any{
		"command": "\"$WUHR_TOOL_VALUE:%s\" \"$PWD\"",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	result, ok := resultValue.(*ExecResult)
	if !ok {
		t.Fatalf("Run() result type = %T, want *ExecResult", resultValue)
	}
	if !strings.HasPrefix(result.Stdout, "configured:") || !strings.Contains(result.Stdout, tool.config.WorkingDirectory) {
		t.Fatalf("Run() stdout = %q, want configured env and working directory", result.Stdout)
	}
}

func TestCustomToolRejectsMissingCommandWithoutPanic(t *testing.T) {
	tool, err := NewCustomTool(CustomToolConfig{Name: "runtime-test", Command: "printf"})
	if err != nil {
		t.Fatalf("NewCustomTool() error = %v", err)
	}

	if _, err := tool.Run(context.Background(), map[string]any{}); err == nil {
		t.Fatal("Run() error = nil, want missing command error")
	}
}

func TestCustomToolHonorsTimeout(t *testing.T) {
	tool, err := NewCustomTool(CustomToolConfig{
		Name:      "runtime-test",
		Command:   "sleep",
		TimeoutMS: 10,
	})
	if err != nil {
		t.Fatalf("NewCustomTool() error = %v", err)
	}

	_, err = tool.Run(context.Background(), map[string]any{"command": "1"})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Run() error = %v, want timeout error", err)
	}
}
