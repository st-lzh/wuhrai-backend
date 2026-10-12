// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package hosts

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseFactsOutput_Ubuntu(t *testing.T) {
	out := strings.Join([]string{
		`ID=ubuntu`,
		`VERSION_ID=22.04`,
		`KERNEL=5.15.0-91-generic`,
		`ARCH=x86_64`,
		`HOSTNAME=web-1`,
	}, "\n")
	f := ParseFactsOutput(out)
	if f.Distro != "ubuntu" || f.Family != "debian" || f.PackageMgr != "apt" {
		t.Errorf("ubuntu: %+v", f)
	}
	if f.Version != "22.04" || f.Arch != "x86_64" || f.Hostname != "web-1" {
		t.Errorf("ubuntu fields: %+v", f)
	}
	if f.ProbedAt.IsZero() {
		t.Errorf("ProbedAt should be set")
	}
}

func TestParseFactsOutput_Rocky(t *testing.T) {
	f := ParseFactsOutput(`ID=rocky
VERSION_ID=9.3
KERNEL=5.14.0-362
ARCH=aarch64
HOSTNAME=db-2
`)
	if f.Family != "rhel" || f.PackageMgr != "dnf" {
		t.Errorf("rocky should be rhel/dnf; got %+v", f)
	}
}

func TestParseFactsOutput_CentosUsesYum(t *testing.T) {
	f := ParseFactsOutput(`ID=centos
VERSION_ID=7
KERNEL=3.10
ARCH=x86_64
HOSTNAME=legacy
`)
	if f.Family != "rhel" || f.PackageMgr != "yum" {
		t.Errorf("centos7 should default to yum; got %+v", f)
	}
}

func TestParseFactsOutput_Alpine(t *testing.T) {
	f := ParseFactsOutput(`ID=alpine
VERSION_ID=3.19
KERNEL=6.6
ARCH=aarch64
HOSTNAME=edge
`)
	if f.Family != "alpine" || f.PackageMgr != "apk" {
		t.Errorf("alpine: %+v", f)
	}
}

func TestParseFactsOutput_Quoted(t *testing.T) {
	// /etc/os-release 实际值常带引号
	f := ParseFactsOutput(`ID="ubuntu"
VERSION_ID="22.04"
KERNEL=5.15.0
ARCH=x86_64
HOSTNAME=quoted-host
`)
	if f.Distro != "ubuntu" || f.Version != "22.04" {
		t.Errorf("quoted strip failed: %+v", f)
	}
}

func TestParseFactsOutput_Empty(t *testing.T) {
	f := ParseFactsOutput("")
	if f.Family != "other" || f.PackageMgr != "" {
		t.Errorf("empty should yield family=other/no pkgmgr; got %+v", f)
	}
}

func TestParseFactsOutput_IgnoresJunkLines(t *testing.T) {
	f := ParseFactsOutput(`some unrelated banner
ID=debian

KERNEL=6.1
nope no equals
ARCH=x86_64
HOSTNAME=b1
`)
	if f.Distro != "debian" || f.Family != "debian" || f.Kernel != "6.1" {
		t.Errorf("junk handling: %+v", f)
	}
}

// fakeProber 用 callCount 验证缓存命中时不再触发 RunOnHost。
type fakeProber struct {
	out      string
	stderr   string
	err      error
	calls    int32
	lastHost string
}

func (f *fakeProber) RunOnHost(ctx context.Context, hostName, cmd string) (string, string, error) {
	atomic.AddInt32(&f.calls, 1)
	f.lastHost = hostName
	return f.out, f.stderr, f.err
}

func newTestInventory(t *testing.T) *Inventory {
	t.Helper()
	body := `
hosts:
  - name: web-1
    ip: 10.0.0.1
  - name: db-1
    ip: 10.0.0.2
`
	inv, err := LoadFromFile(writeYAML(t, body))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return inv
}

func TestInventory_GetFactsCached_MissReturnsNil(t *testing.T) {
	inv := newTestInventory(t)
	if got := inv.GetFactsCached("web-1"); got != nil {
		t.Errorf("uncached should be nil; got %+v", got)
	}
}

func TestInventory_ProbeFacts_CachesResult(t *testing.T) {
	inv := newTestInventory(t)
	p := &fakeProber{out: `ID=ubuntu
VERSION_ID=22.04
KERNEL=5.15
ARCH=x86_64
HOSTNAME=web-1
`}
	f, err := inv.ProbeFacts(context.Background(), p, "web-1")
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if f.Distro != "ubuntu" {
		t.Errorf("probe distro wrong: %+v", f)
	}
	// 第二次应该走缓存，不再调用 prober
	again := inv.GetFactsCached("web-1")
	if again == nil || again.Distro != "ubuntu" {
		t.Errorf("cache lookup failed: %+v", again)
	}
	if got := atomic.LoadInt32(&p.calls); got != 1 {
		t.Errorf("probe should hit only once; got %d", got)
	}
}

func TestInventory_GetOrProbeFacts_UsesCacheOnSecondCall(t *testing.T) {
	inv := newTestInventory(t)
	p := &fakeProber{out: `ID=alpine
VERSION_ID=3.19
KERNEL=6.6
ARCH=aarch64
HOSTNAME=edge
`}
	for i := 0; i < 3; i++ {
		_, err := inv.GetOrProbeFacts(context.Background(), p, "web-1")
		if err != nil {
			t.Fatalf("iter %d: %v", i, err)
		}
	}
	if got := atomic.LoadInt32(&p.calls); got != 1 {
		t.Errorf("expected exactly 1 probe across 3 calls; got %d", got)
	}
}

func TestInventory_InvalidateFacts_TriggersReprobe(t *testing.T) {
	inv := newTestInventory(t)
	p := &fakeProber{out: `ID=ubuntu
VERSION_ID=22.04
KERNEL=5.15
ARCH=x86_64
HOSTNAME=web-1
`}
	if _, err := inv.GetOrProbeFacts(context.Background(), p, "web-1"); err != nil {
		t.Fatal(err)
	}
	inv.InvalidateFacts("web-1")
	if _, err := inv.GetOrProbeFacts(context.Background(), p, "web-1"); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&p.calls); got != 2 {
		t.Errorf("invalidate should force re-probe; got %d calls", got)
	}
}

func TestInventory_ProbeFacts_UnknownHostErrors(t *testing.T) {
	inv := newTestInventory(t)
	p := &fakeProber{}
	_, err := inv.ProbeFacts(context.Background(), p, "ghost")
	if err == nil || !strings.Contains(err.Error(), "未知主机") {
		t.Errorf("expected unknown-host error; got %v", err)
	}
}

func TestInventory_ProbeFacts_PropagatesProberError(t *testing.T) {
	inv := newTestInventory(t)
	p := &fakeProber{err: fmt.Errorf("ssh timeout")}
	_, err := inv.ProbeFacts(context.Background(), p, "web-1")
	if err == nil || !strings.Contains(err.Error(), "ssh timeout") {
		t.Errorf("error should bubble up; got %v", err)
	}
	// 失败时不写缓存
	if got := inv.GetFactsCached("web-1"); got != nil {
		t.Errorf("failed probe should not populate cache; got %+v", got)
	}
}

func TestFactsCacheTTL_Expiry(t *testing.T) {
	// 直接测试 factsCache：通过把 ttl 设短一点验证过期返回 nil
	c := newFactsCache(20 * time.Millisecond)
	c.put("h", OSFacts{Distro: "ubuntu", ProbedAt: time.Now()})
	if got := c.get("h"); got == nil {
		t.Fatalf("immediately after put should hit")
	}
	time.Sleep(40 * time.Millisecond)
	if got := c.get("h"); got != nil {
		t.Errorf("after TTL expiry should miss; got %+v", got)
	}
}
