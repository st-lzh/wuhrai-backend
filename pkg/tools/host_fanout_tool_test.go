// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/pkg/hosts"
)

// 构造一个不依赖 SSH 连接的 inventory：dry_run 路径不需要真正连主机。
func newTestInventory(t *testing.T) *hosts.Inventory {
	t.Helper()
	yamlData := `
hosts:
  - name: web-1
    ip: 10.0.0.1
    labels: {env: prod, tier: web}
  - name: web-2
    ip: 10.0.0.2
    labels: {env: prod, tier: web}
  - name: api-1
    ip: 10.0.0.3
    labels: {env: prod, tier: api}
  - name: db-1
    ip: 10.0.0.4
    labels: {env: prod, tier: db}
  - name: dev-1
    ip: 10.0.0.5
    labels: {env: dev, tier: web}
defaults:
  username: ubuntu
  authType: key
  keyPath: /tmp/x
`
	tmp := t.TempDir() + "/hosts.yaml"
	if err := writeFile(tmp, yamlData); err != nil {
		t.Fatalf("write tmp inventory: %v", err)
	}
	inv, err := hosts.LoadFromFile(tmp)
	if err != nil {
		t.Fatalf("load inventory: %v", err)
	}
	return inv
}

func writeFile(path, body string) error {
	return os.WriteFile(path, []byte(body), 0o644)
}

func TestHostFanoutTool_NoInventory(t *testing.T) {
	tool := NewHostFanoutTool()
	_, err := tool.Run(context.Background(), map[string]any{
		"selector": "env=prod",
		"command":  "uptime",
	})
	if err == nil {
		t.Fatalf("expected error when inventory missing")
	}
	if !strings.Contains(err.Error(), "未注入主机清单") {
		t.Errorf("error message should mention missing inventory; got: %v", err)
	}
}

func TestHostFanoutTool_NoMatchReturnsEmpty(t *testing.T) {
	tool := NewHostFanoutTool()
	inv := newTestInventory(t)
	ctx := context.WithValue(context.Background(), InventoryKey, inv)
	res, err := tool.Run(ctx, map[string]any{
		"selector": "env=staging",
		"command":  "uptime",
		"dry_run":  true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	r := res.(*HostFanoutResult)
	if r.Status != "no_match" {
		t.Errorf("expected status no_match, got %q", r.Status)
	}
	if r.Summary.Total != 0 {
		t.Errorf("expected total=0, got %d", r.Summary.Total)
	}
}

func TestHostFanoutTool_DryRunListsMatchedHosts(t *testing.T) {
	tool := NewHostFanoutTool()
	inv := newTestInventory(t)
	ctx := context.WithValue(context.Background(), InventoryKey, inv)
	res, err := tool.Run(ctx, map[string]any{
		"selector": "env=prod,tier!=db",
		"command":  "uptime",
		"dry_run":  true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	r := res.(*HostFanoutResult)
	if r.Status != "dry_run" {
		t.Errorf("expected status=dry_run, got %q", r.Status)
	}
	if r.Summary.Total != 3 {
		t.Errorf("expected 3 hosts (web-1/web-2/api-1); got %d", r.Summary.Total)
	}
	if !r.DryRun {
		t.Errorf("DryRun flag should be true")
	}
	for _, h := range r.Results {
		if !strings.Contains(h.Stdout, "would execute") {
			t.Errorf("dry-run stdout should contain 'would execute'; got %q", h.Stdout)
		}
	}
}

func TestHostFanoutTool_DryRunMatchesAllWhenSelectorEmpty(t *testing.T) {
	tool := NewHostFanoutTool()
	inv := newTestInventory(t)
	ctx := context.WithValue(context.Background(), InventoryKey, inv)
	res, err := tool.Run(ctx, map[string]any{
		"command": "uptime",
		"dry_run": true,
	})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	r := res.(*HostFanoutResult)
	if r.Summary.Total != 5 {
		t.Errorf("empty selector should fan out to all 5 hosts; got %d", r.Summary.Total)
	}
}

func TestHostFanoutTool_RejectsEmptyCommand(t *testing.T) {
	tool := NewHostFanoutTool()
	inv := newTestInventory(t)
	ctx := context.WithValue(context.Background(), InventoryKey, inv)
	_, err := tool.Run(ctx, map[string]any{
		"selector": "env=prod",
	})
	if err == nil {
		t.Fatalf("expected error when command empty")
	}
}

func TestHostFanoutTool_CheckModifiesResource(t *testing.T) {
	tool := NewHostFanoutTool()
	if tool.CheckModifiesResource(map[string]any{"command": "uptime"}) != "yes" {
		t.Errorf("non-dry-run should report yes")
	}
	if tool.CheckModifiesResource(map[string]any{"command": "uptime", "dry_run": true}) != "no" {
		t.Errorf("dry-run should report no")
	}
}
