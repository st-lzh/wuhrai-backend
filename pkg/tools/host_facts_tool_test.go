// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/pkg/hosts"
)

// 这个测试不真正起 SSH，只验证：
//  1. 当 inventory facts 缓存已有数据时，host_facts 直接返回 cache 命中，不需要 SSH pool。
//  2. selector 解析失败 / inventory 缺失等错误路径被正确报出。
//
// SSH 探测路径在 pkg/hosts/facts_test.go 用 fakeProber 已经覆盖。

func newInventoryWithLabels(t *testing.T) *hosts.Inventory {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "hosts.yaml")
	body := `
hosts:
  - name: web-1
    ip: 10.0.0.1
    labels: {env: prod, tier: web}
  - name: web-2
    ip: 10.0.0.2
    labels: {env: prod, tier: web}
  - name: db-1
    ip: 10.0.0.3
    labels: {env: prod, tier: db}
`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	inv, err := hosts.LoadFromFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

// primeFacts 走 inventory 公共 API 把 fake facts 塞进缓存。
// 用 fakeProber 触发 ProbeFacts 是最干净的方式（不动 inventory 内部 mutex）。
func primeFacts(t *testing.T, inv *hosts.Inventory, name, stdout string) {
	t.Helper()
	p := &factsProberStub{out: stdout}
	if _, err := inv.ProbeFacts(context.Background(), p, name); err != nil {
		t.Fatalf("prime facts for %s: %v", name, err)
	}
}

type factsProberStub struct {
	out string
}

func (s *factsProberStub) RunOnHost(ctx context.Context, hostName, cmd string) (string, string, error) {
	return s.out, "", nil
}

func TestHostFactsTool_CacheHitWithoutSSHPool(t *testing.T) {
	inv := newInventoryWithLabels(t)
	primeFacts(t, inv, "web-1", `ID=ubuntu
VERSION_ID=22.04
KERNEL=5.15
ARCH=x86_64
HOSTNAME=web-1
`)
	primeFacts(t, inv, "web-2", `ID=ubuntu
VERSION_ID=22.04
KERNEL=5.15
ARCH=x86_64
HOSTNAME=web-2
`)

	ctx := context.WithValue(context.Background(), InventoryKey, inv)
	tool := NewHostFactsTool()

	res, err := tool.Run(ctx, map[string]any{"selector": "tier=web"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	r := res.(*HostFactsResult)
	if r.Total != 2 || r.OK != 2 || r.Failed != 0 {
		t.Errorf("summary wrong: %+v", r)
	}
	for _, e := range r.Results {
		if !e.CacheHit {
			t.Errorf("expected cache hit for %s, got %+v", e.Host, e)
		}
		if e.PackageMgr != "apt" {
			t.Errorf("expected apt for %s; got %q", e.Host, e.PackageMgr)
		}
	}
}

func TestHostFactsTool_MissAndNoPool_RecordsError(t *testing.T) {
	inv := newInventoryWithLabels(t)
	ctx := context.WithValue(context.Background(), InventoryKey, inv)
	tool := NewHostFactsTool()

	res, err := tool.Run(ctx, map[string]any{"selector": "tier=web"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	r := res.(*HostFactsResult)
	if r.Total != 2 || r.OK != 0 || r.Failed != 2 {
		t.Errorf("expected all failed (no pool, no cache); got %+v", r)
	}
	for _, e := range r.Results {
		if !strings.Contains(e.Error, "缺 SSH") {
			t.Errorf("expected pool-missing error for %s; got %q", e.Host, e.Error)
		}
	}
}

func TestHostFactsTool_NoInventoryInCtx(t *testing.T) {
	tool := NewHostFactsTool()
	_, err := tool.Run(context.Background(), map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "inventory") {
		t.Errorf("expected inventory-missing error; got %v", err)
	}
}

func TestHostFactsTool_BadSelector(t *testing.T) {
	inv := newInventoryWithLabels(t)
	ctx := context.WithValue(context.Background(), InventoryKey, inv)
	tool := NewHostFactsTool()
	// "env in (" 缺右括号 → 选择器解析必报错
	_, err := tool.Run(ctx, map[string]any{"selector": "env in ("})
	if err == nil {
		t.Errorf("expected selector parse error")
	}
}

func TestHostFactsTool_EmptySelectorReturnsAll(t *testing.T) {
	inv := newInventoryWithLabels(t)
	primeFacts(t, inv, "web-1", `ID=ubuntu
VERSION_ID=22.04
KERNEL=5.15
ARCH=x86_64
HOSTNAME=web-1
`)
	primeFacts(t, inv, "web-2", `ID=ubuntu
VERSION_ID=22.04
KERNEL=5.15
ARCH=x86_64
HOSTNAME=web-2
`)
	primeFacts(t, inv, "db-1", `ID=centos
VERSION_ID=7
KERNEL=3.10
ARCH=x86_64
HOSTNAME=db-1
`)
	ctx := context.WithValue(context.Background(), InventoryKey, inv)
	tool := NewHostFactsTool()
	res, err := tool.Run(ctx, map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	r := res.(*HostFactsResult)
	if r.Total != 3 || r.OK != 3 {
		t.Errorf("expected all 3 hosts cached; got %+v", r)
	}
	var sawApt, sawYum bool
	for _, e := range r.Results {
		if e.PackageMgr == "apt" {
			sawApt = true
		}
		if e.PackageMgr == "yum" {
			sawYum = true
		}
	}
	if !sawApt || !sawYum {
		t.Errorf("expected both apt and yum families in results; got %+v", r)
	}
}

func TestHostFactsTool_RefreshFlagInvalidates(t *testing.T) {
	inv := newInventoryWithLabels(t)
	primeFacts(t, inv, "web-1", `ID=ubuntu
VERSION_ID=22.04
KERNEL=5.15
ARCH=x86_64
HOSTNAME=web-1
`)
	ctx := context.WithValue(context.Background(), InventoryKey, inv)
	tool := NewHostFactsTool()

	// refresh=true 但没有 pool → cache 被 invalidate 后必然失败
	res, err := tool.Run(ctx, map[string]any{"selector": "name in (web-1)", "refresh": true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	r := res.(*HostFactsResult)
	if r.OK != 0 || r.Failed != 1 {
		// 这里也允许 0 host：如果 selector 不支持 name 字段就会匹配 0 台。
		// 我们想验证的是 "refresh=true 时即使有缓存也会再走一次 probe 路径"，
		// 所以下面用更稳的写法：直接传 selector="tier=web" 命中两台。
		t.Logf("不匹配 selector 时 Total=%d；下面用 tier=web 重测", r.Total)
	}

	res, err = tool.Run(ctx, map[string]any{"selector": "tier=web", "refresh": true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	r = res.(*HostFactsResult)
	if r.OK != 0 {
		t.Errorf("refresh=true 且无 pool → 应该全部 failed；got %+v", r)
	}
	// cache 应该被清掉
	if inv.GetFactsCached("web-1") != nil {
		t.Errorf("refresh 应该 invalidate web-1 缓存")
	}
}
