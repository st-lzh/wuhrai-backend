// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package hosts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeYAML 把内容落到临时 inventory 文件
func writeYAML(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "hosts.yaml")
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatalf("write yaml: %v", err)
	}
	return p
}

func TestLoadFromFile_NoJumpHost(t *testing.T) {
	p := writeYAML(t, `
hosts:
  - name: web1
    ip: 10.0.0.1
    username: deploy
    authType: key
    keyPath: /etc/key.pem
`)
	inv, err := LoadFromFile(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(inv.AllHosts()) != 1 {
		t.Fatalf("expected 1 host, got %d", len(inv.AllHosts()))
	}
	if len(inv.JumpHosts()) != 0 {
		t.Errorf("expected 0 jumphosts, got %d", len(inv.JumpHosts()))
	}
	cfg, err := inv.ResolveSSHHostConfig(inv.AllHosts()[0])
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if cfg.JumpHost != nil {
		t.Error("direct host should have nil JumpHost")
	}
}

func TestLoadFromFile_WithJumpHost(t *testing.T) {
	p := writeYAML(t, `
defaults:
  username: deploy
  authType: key
  keyPath: /etc/key.pem
jumphosts:
  - name: bastion-prod
    ip: 1.2.3.4
    port: 2222
hosts:
  - name: db1
    ip: 10.0.0.5
    jumpHost: bastion-prod
`)
	inv, err := LoadFromFile(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(inv.JumpHosts()) != 1 {
		t.Fatalf("expected 1 jumphost, got %d", len(inv.JumpHosts()))
	}
	cfg, err := inv.ResolveSSHHostConfig(inv.AllHosts()[0])
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if cfg.JumpHost == nil {
		t.Fatal("expected resolved JumpHost, got nil")
	}
	if cfg.JumpHost.IP != "1.2.3.4" || cfg.JumpHost.Port != 2222 {
		t.Errorf("jumphost wrong: %+v", cfg.JumpHost)
	}
	// defaults 必须传到 jumphost
	if cfg.JumpHost.Username != "deploy" || cfg.JumpHost.AuthType != "key" {
		t.Errorf("jumphost defaults not applied: %+v", cfg.JumpHost)
	}
}

func TestResolveSSHHostConfig_MissingJumpHost(t *testing.T) {
	// 用 lenient 模式：本测试验证运行期 Resolve 的兜底报错，
	// 而不是 P1-13 引入的严格 schema 校验在加载期就拦截。
	p := writeYAML(t, `
hosts:
  - name: db1
    ip: 10.0.0.5
    username: deploy
    authType: key
    keyPath: /etc/key.pem
    jumpHost: nonexistent
`)
	inv, err := LoadFromFileLenient(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	_, err = inv.ResolveSSHHostConfig(inv.AllHosts()[0])
	if err == nil {
		t.Fatal("expected error for missing jumphost reference")
	}
	if !strings.Contains(err.Error(), "nonexistent") {
		t.Errorf("error should mention the missing jumphost name, got %v", err)
	}
}

func TestToSSHHostConfigsWithJumpHost(t *testing.T) {
	p := writeYAML(t, `
defaults:
  username: deploy
  authType: key
  keyPath: /etc/key.pem
jumphosts:
  - name: bastion-a
    ip: 1.1.1.1
hosts:
  - name: db1
    ip: 10.0.0.5
    jumpHost: bastion-a
  - name: web1
    ip: 10.0.0.10
`)
	inv, err := LoadFromFile(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	cfgs := inv.ToSSHHostConfigsWithJumpHost()
	if len(cfgs) != 2 {
		t.Fatalf("expected 2 configs, got %d", len(cfgs))
	}
	// db1: 有 jumphost
	var db1, web1 *struct{ jh bool }
	for _, c := range cfgs {
		switch c.Name {
		case "db1":
			if c.JumpHost == nil {
				t.Error("db1 should have JumpHost")
			}
			db1 = &struct{ jh bool }{jh: c.JumpHost != nil}
		case "web1":
			if c.JumpHost != nil {
				t.Error("web1 should NOT have JumpHost")
			}
			web1 = &struct{ jh bool }{jh: c.JumpHost != nil}
		}
	}
	if db1 == nil || web1 == nil {
		t.Errorf("missing entries: db1=%v web1=%v", db1, web1)
	}
}

func TestNewInventoryBuildsRequestScopedInventory(t *testing.T) {
	inv, err := NewInventory([]HostEntry{
		{Name: "prod-a", IP: "10.0.0.1", Labels: map[string]string{"selected": "true"}},
		{Name: "prod-b", IP: "10.0.0.2", Port: 2222, Username: "ops"},
	})
	if err != nil {
		t.Fatalf("构造动态清单失败: %v", err)
	}

	all := inv.AllHosts()
	if len(all) != 2 {
		t.Fatalf("期望 2 台主机，实际 %d", len(all))
	}
	if all[0].Port != 22 || all[0].Username != "root" || all[0].AuthType != "password" {
		t.Fatalf("默认连接参数未应用: %+v", all[0])
	}
	if all[1].Port != 2222 || all[1].Username != "ops" {
		t.Fatalf("显式连接参数被错误覆盖: %+v", all[1])
	}
}

func TestNewInventoryRejectsDuplicateNames(t *testing.T) {
	_, err := NewInventory([]HostEntry{
		{Name: "duplicate", IP: "10.0.0.1"},
		{Name: "duplicate", IP: "10.0.0.2"},
	})
	if err == nil {
		t.Fatal("动态清单应拒绝重名主机")
	}
}

func TestJumpHost_NoChainedNesting(t *testing.T) {
	// 一个 jumphost 的 jumpHost 字段被强制忽略；不允许多级嵌套。
	// 用 lenient 模式：本测试验证运行期 Resolve 把嵌套 jumpHost 剥离，
	// 而不是 P1-13 严格 schema 校验直接拦下。
	p := writeYAML(t, `
jumphosts:
  - name: outer
    ip: 1.1.1.1
    username: jump
    authType: key
    keyPath: /etc/key.pem
  - name: inner
    ip: 2.2.2.2
    username: jump
    authType: key
    keyPath: /etc/key.pem
    jumpHost: outer
hosts:
  - name: target
    ip: 3.3.3.3
    username: deploy
    authType: key
    keyPath: /etc/key.pem
    jumpHost: inner
`)
	inv, err := LoadFromFileLenient(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	cfg, err := inv.ResolveSSHHostConfig(inv.AllHosts()[0])
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if cfg.JumpHost == nil {
		t.Fatal("expected JumpHost to be set")
	}
	if cfg.JumpHost.IP != "2.2.2.2" {
		t.Errorf("jumphost should be inner (2.2.2.2), got %s", cfg.JumpHost.IP)
	}
	// 多级嵌套被剥离 → inner.JumpHost 必须是 nil
	if cfg.JumpHost.JumpHost != nil {
		t.Errorf("nested JumpHost should be stripped, got %+v", cfg.JumpHost.JumpHost)
	}
}

func TestFindByNameAndLabel_StillWork(t *testing.T) {
	// 改动不能破坏现有 FindByName / FindByLabel
	p := writeYAML(t, `
hosts:
  - name: web1
    ip: 10.0.0.10
    username: deploy
    authType: key
    keyPath: /etc/key.pem
    labels:
      env: prod
      role: web
`)
	inv, err := LoadFromFile(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := inv.FindByName("web1"); got == nil || got.IP != "10.0.0.10" {
		t.Errorf("FindByName broken, got %+v", got)
	}
	if got := inv.FindByLabel("env", "prod"); len(got) != 1 {
		t.Errorf("FindByLabel broken, got %d hits", len(got))
	}
}
