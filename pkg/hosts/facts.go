// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package hosts

import (
	"bufio"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// OSFacts 描述远端主机的操作系统/包管理器画像。
// 它由一条短脚本探测 /etc/os-release + uname 得到，结果缓存到内存里供后续 skill 使用。
//
// 这是 P1-6 的产物：让 skill 模板能根据 PackageMgr 分支 apt/yum/apk，
// 让 Agent 能在 chooseSkill 阶段过滤"只跑 debian"的 skill。
type OSFacts struct {
	Hostname   string    `json:"hostname,omitempty"`   // uname -n
	Distro     string    `json:"distro,omitempty"`     // os-release ID (ubuntu / centos / alpine)
	Version    string    `json:"version,omitempty"`    // os-release VERSION_ID
	Family     string    `json:"family,omitempty"`     // debian | rhel | alpine | arch | suse | other
	Kernel     string    `json:"kernel,omitempty"`     // uname -r
	Arch       string    `json:"arch,omitempty"`       // uname -m
	PackageMgr string    `json:"packageMgr,omitempty"` // apt | yum | dnf | apk | pacman | zypper | ""
	ProbedAt   time.Time `json:"probedAt"`
}

// FactsProbeCommand 是被发送到远端执行的探测脚本。
//
// 设计取舍：
//   - 不依赖 lsb_release（很多最小化镜像没有），只用 /etc/os-release + uname。
//   - 用 printf 而不是 echo，避免不同 shell 的换行差异。
//   - 所有输出都是 KEY=VALUE 形式，单行；便于 ParseFactsOutput 用 bufio.Scanner 解析。
//   - `. /etc/os-release` 失败时（极少数情况）字段保持空，下游用 family="other" 兜底。
const FactsProbeCommand = `. /etc/os-release 2>/dev/null; ` +
	`printf "ID=%s\nVERSION_ID=%s\nKERNEL=%s\nARCH=%s\nHOSTNAME=%s\n" ` +
	`"${ID:-}" "${VERSION_ID:-}" "$(uname -r 2>/dev/null)" "$(uname -m 2>/dev/null)" "$(uname -n 2>/dev/null)"`

// ParseFactsOutput 把 FactsProbeCommand 的 stdout 解析成 OSFacts。
// 容忍空字段；解析失败的行被忽略，不报错。
func ParseFactsOutput(stdout string) OSFacts {
	f := OSFacts{ProbedAt: time.Now()}
	scanner := bufio.NewScanner(strings.NewReader(stdout))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := line[:eq]
		val := strings.Trim(line[eq+1:], `"' `)
		switch key {
		case "ID":
			f.Distro = strings.ToLower(val)
		case "VERSION_ID":
			f.Version = val
		case "KERNEL":
			f.Kernel = val
		case "ARCH":
			f.Arch = val
		case "HOSTNAME":
			f.Hostname = val
		}
	}
	f.Family = familyOf(f.Distro)
	f.PackageMgr = pkgMgrOf(f.Family, f.Distro)
	return f
}

// familyOf 把 distro ID 折叠成 family，方便 skill 分支判断。
func familyOf(distro string) string {
	switch distro {
	case "ubuntu", "debian", "raspbian", "linuxmint", "kali", "deepin", "uos":
		return "debian"
	case "centos", "rhel", "redhat", "rocky", "almalinux", "fedora", "ol", "oracle", "amzn", "amazon":
		return "rhel"
	case "alpine":
		return "alpine"
	case "arch", "manjaro", "endeavouros":
		return "arch"
	case "opensuse", "opensuse-leap", "opensuse-tumbleweed", "sles", "suse":
		return "suse"
	default:
		return "other"
	}
}

// pkgMgrOf 给出推荐的包管理器命令名，便于 skill 模板里 `{{if eq .facts.packageMgr "apt"}}` 之类的分支。
func pkgMgrOf(family, distro string) string {
	switch family {
	case "debian":
		return "apt"
	case "rhel":
		// fedora / rocky9 / RHEL8+ 默认是 dnf，但 yum 在大多数发行版上仍是软链
		switch distro {
		case "fedora", "rocky", "almalinux":
			return "dnf"
		}
		return "yum"
	case "alpine":
		return "apk"
	case "arch":
		return "pacman"
	case "suse":
		return "zypper"
	default:
		return ""
	}
}

// FactsProber 是 facts 探测器需要的最小接口。
// 真实环境下传入 ssh.Executor；测试里可以 mock。
type FactsProber interface {
	// RunOnHost 在 host 上执行 cmd，返回 stdout、stderr、err。
	RunOnHost(ctx context.Context, hostName, cmd string) (stdout string, stderr string, err error)
}

// factsCache 缓存 host -> OSFacts，避免每次都 SSH 探测。
type factsCache struct {
	mu  sync.RWMutex
	m   map[string]*OSFacts
	ttl time.Duration
}

func newFactsCache(ttl time.Duration) *factsCache {
	return &factsCache{
		m:   make(map[string]*OSFacts),
		ttl: ttl,
	}
}

func (c *factsCache) get(name string) *OSFacts {
	c.mu.RLock()
	defer c.mu.RUnlock()
	f, ok := c.m[name]
	if !ok {
		return nil
	}
	if c.ttl > 0 && time.Since(f.ProbedAt) > c.ttl {
		return nil
	}
	// 拷贝一份，避免外部修改污染缓存
	cp := *f
	return &cp
}

func (c *factsCache) put(name string, f OSFacts) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := f
	c.m[name] = &cp
}

// invalidate 让缓存的某条 facts 立即失效（host 被替换 / OS 升级时调用）。
func (c *factsCache) invalidate(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, name)
}

// FactsTTL 是默认的 OS facts 缓存有效期。OS 升级是低频事件，1 小时够用；
// 真正在升级 OS 的人应显式调用 InvalidateFacts 强刷。
const FactsTTL = 1 * time.Hour

// GetFactsCached 返回缓存中的 facts；不存在或过期返回 nil。
// 调用方应自己决定要不要 ProbeFacts（探测带 SSH 往返成本）。
func (inv *Inventory) GetFactsCached(name string) *OSFacts {
	inv.factsOnce.Do(inv.initFactsCache)
	return inv.facts.get(name)
}

// ProbeFacts 同步探测一台主机的 OSFacts；成功后写入缓存。
// 不命中缓存或要强刷时使用；hot path 上建议先 GetFactsCached 再决定要不要 probe。
func (inv *Inventory) ProbeFacts(ctx context.Context, prober FactsProber, name string) (*OSFacts, error) {
	if prober == nil {
		return nil, fmt.Errorf("facts prober 为空")
	}
	inv.factsOnce.Do(inv.initFactsCache)
	if h := inv.FindByName(name); h == nil {
		return nil, fmt.Errorf("未知主机 %q（不在 inventory 中）", name)
	}
	stdout, _, err := prober.RunOnHost(ctx, name, FactsProbeCommand)
	if err != nil {
		return nil, fmt.Errorf("facts 探测失败 %s: %w", name, err)
	}
	f := ParseFactsOutput(stdout)
	inv.facts.put(name, f)
	cp := f
	return &cp, nil
}

// GetOrProbeFacts 先查缓存，未命中就 probe。最常用入口。
func (inv *Inventory) GetOrProbeFacts(ctx context.Context, prober FactsProber, name string) (*OSFacts, error) {
	if f := inv.GetFactsCached(name); f != nil {
		return f, nil
	}
	return inv.ProbeFacts(ctx, prober, name)
}

// InvalidateFacts 让某台主机的 facts 失效；OS 升级后或排查问题时手动调用。
func (inv *Inventory) InvalidateFacts(name string) {
	inv.factsOnce.Do(inv.initFactsCache)
	inv.facts.invalidate(name)
}

// initFactsCache 第一次访问时懒初始化（避免修改 Inventory 构造函数签名）。
func (inv *Inventory) initFactsCache() {
	inv.facts = newFactsCache(FactsTTL)
}
