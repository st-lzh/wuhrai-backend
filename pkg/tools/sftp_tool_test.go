// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"strings"
	"testing"
)

func TestSFTPTool_RejectsInvalidAction(t *testing.T) {
	tool := NewSFTPTool()
	_, err := tool.Run(context.Background(), map[string]any{
		"action": "delete",
		"host":   "h1",
		"local":  "/tmp/x",
		"remote": "/tmp/y",
	})
	if err == nil || !strings.Contains(err.Error(), "action") {
		t.Errorf("expected action validation error; got %v", err)
	}
}

func TestSFTPTool_RejectsMissingArgs(t *testing.T) {
	tool := NewSFTPTool()
	_, err := tool.Run(context.Background(), map[string]any{
		"action": "upload",
		"host":   "",
		"local":  "x",
		"remote": "y",
	})
	if err == nil || !strings.Contains(err.Error(), "都不能为空") {
		t.Errorf("expected missing arg error; got %v", err)
	}
}

func TestSFTPTool_RequiresInventoryInContext(t *testing.T) {
	tool := NewSFTPTool()
	_, err := tool.Run(context.Background(), map[string]any{
		"action": "upload",
		"host":   "h1",
		"local":  "x.txt",
		"remote": "/tmp/x.txt",
	})
	if err == nil || !strings.Contains(err.Error(), "主机清单") {
		t.Errorf("expected inventory missing error; got %v", err)
	}
}

func TestSFTPTool_CheckModifiesResource(t *testing.T) {
	tool := NewSFTPTool()
	if tool.CheckModifiesResource(map[string]any{"action": "upload"}) != "yes" {
		t.Errorf("upload should be marked as modifying")
	}
	if tool.CheckModifiesResource(map[string]any{"action": "download"}) != "no" {
		t.Errorf("download should be marked as non-modifying")
	}
}

func TestResolveSandboxedLocal_RelativeAllowed(t *testing.T) {
	abs, err := resolveSandboxedLocal("/tmp/work", "logs/out.log")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if abs != "/tmp/work/logs/out.log" {
		t.Errorf("unexpected abs: %s", abs)
	}
}

func TestResolveSandboxedLocal_AbsInsideWorkDir(t *testing.T) {
	abs, err := resolveSandboxedLocal("/tmp/work", "/tmp/work/sub/x")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if abs != "/tmp/work/sub/x" {
		t.Errorf("unexpected abs: %s", abs)
	}
}

func TestResolveSandboxedLocal_BlocksEscape(t *testing.T) {
	_, err := resolveSandboxedLocal("/tmp/work", "../etc/passwd")
	if err == nil {
		t.Errorf("escape ../etc/passwd should be rejected")
	}
	_, err = resolveSandboxedLocal("/tmp/work", "/etc/passwd")
	if err == nil {
		t.Errorf("abs path outside workdir should be rejected")
	}
}

func TestResolveSandboxedLocal_CleansDotDot(t *testing.T) {
	abs, err := resolveSandboxedLocal("/tmp/work", "logs/../out.log")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if abs != "/tmp/work/out.log" {
		t.Errorf("unexpected abs: %s", abs)
	}
}
