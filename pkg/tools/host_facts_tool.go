// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"fmt"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/hosts"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
)

const HostFactsToolName = "host_facts"

func init() {
	RegisterTool(NewHostFactsTool())
}

// HostFactsTool 暴露 P1-6 的 OSFacts 探测能力给 LLM。
//
// 行为：
//   - 入参 selector 同 host_fanout（K8s label selector）。
//   - 命中的每台主机：先查 inventory facts 缓存，缺失则发一条静默 SSH 探测脚本（FactsProbeCommand）。
//   - 输出每台主机的 distro / version / family / package_mgr / kernel / arch 与 cache 命中标识。
//
// 用途：
//   - LLM 在 chooseSkill / 写 shell 之前，可以先问"目标机的包管理器是什么"再决定 apt vs yum。
//   - 触发缓存写入：后续真正执行 skill 时模板里 `{{.facts.packageMgr}}` 类的引用可直接命中。
type HostFactsTool struct{}

func NewHostFactsTool() *HostFactsTool { return &HostFactsTool{} }

func (t *HostFactsTool) Name() string { return HostFactsToolName }

func (t *HostFactsTool) Description() string {
	return "探测主机的操作系统画像（distro/version/family/package_mgr/kernel/arch）。" +
		"按 K8s label selector 选中若干主机；命中缓存的直接返回，否则发一条静默 SSH 探测脚本。" +
		"用于：1) 让 LLM 在写 shell 命令前知道用 apt 还是 yum；2) 提前预热 facts 缓存供后续 skill 使用。"
}

func (t *HostFactsTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        HostFactsToolName,
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type:     gollm.TypeObject,
			Required: []string{},
			Properties: map[string]*gollm.Schema{
				"selector": {Type: gollm.TypeString, Description: "K8s 风格 label selector；空字符串 = 全部主机"},
				"refresh":  {Type: gollm.TypeBoolean, Description: "true 时忽略缓存强制重新探测；默认 false"},
				"timeout":  {Type: gollm.TypeInteger, Description: "单台探测超时秒数；默认 15，硬上限 120"},
			},
		},
	}
}

func (t *HostFactsTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }

// CheckModifiesResource facts 探测纯只读：不算破坏性操作，不走审批。
func (t *HostFactsTool) CheckModifiesResource(args map[string]any) string { return "no" }

// HostFactsEntry 单台主机的 facts 结果。
type HostFactsEntry struct {
	Host       string `json:"host"`
	IP         string `json:"ip"`
	Distro     string `json:"distro,omitempty"`
	Version    string `json:"version,omitempty"`
	Family     string `json:"family,omitempty"`
	Kernel     string `json:"kernel,omitempty"`
	Arch       string `json:"arch,omitempty"`
	PackageMgr string `json:"packageMgr,omitempty"`
	CacheHit   bool   `json:"cacheHit"`
	Error      string `json:"error,omitempty"`
}

// HostFactsResult 总结输出。
type HostFactsResult struct {
	Selector string           `json:"selector"`
	Total    int              `json:"total"`
	OK       int              `json:"ok"`
	Failed   int              `json:"failed"`
	Refresh  bool             `json:"refresh"`
	Results  []HostFactsEntry `json:"results"`
}

func (t *HostFactsTool) Run(ctx context.Context, args map[string]any) (any, error) {
	invRaw := ctx.Value(InventoryKey)
	if invRaw == nil {
		return nil, fmt.Errorf("host_facts 不可用：context 中未注入 inventory")
	}
	inv, ok := invRaw.(*hosts.Inventory)
	if !ok || inv == nil {
		return nil, fmt.Errorf("host_facts 不可用：context 中 inventory 类型错误")
	}
	selector, _ := args["selector"].(string)
	refresh, _ := args["refresh"].(bool)
	timeoutSec := readPositiveInt(args, "timeout", 15, 120)

	matched, err := inv.Filter(selector)
	if err != nil {
		return nil, fmt.Errorf("selector 解析失败: %w", err)
	}
	if len(matched) == 0 {
		return &HostFactsResult{Selector: selector, Total: 0}, nil
	}

	res := &HostFactsResult{
		Selector: selector,
		Total:    len(matched),
		Refresh:  refresh,
		Results:  make([]HostFactsEntry, 0, len(matched)),
	}

	// 构造 prober；如果 SSH pool 不可用，仅当所有 host 都已经缓存命中时才能成功。
	pool, _ := ctx.Value(SSHPoolKey).(*ssh.Pool)
	prober := newSSHFactsProber(inv, pool, time.Duration(timeoutSec)*time.Second)

	for _, h := range matched {
		entry := HostFactsEntry{Host: h.Name, IP: h.IP}

		if refresh {
			inv.InvalidateFacts(h.Name)
		}

		if cached := inv.GetFactsCached(h.Name); cached != nil {
			fillEntry(&entry, cached, true)
			res.OK++
			res.Results = append(res.Results, entry)
			continue
		}

		if pool == nil {
			entry.Error = "缓存未命中且 context 缺 SSH 连接池，无法探测"
			res.Failed++
			res.Results = append(res.Results, entry)
			continue
		}

		facts, err := inv.ProbeFacts(ctx, prober, h.Name)
		if err != nil {
			entry.Error = err.Error()
			res.Failed++
			res.Results = append(res.Results, entry)
			continue
		}
		fillEntry(&entry, facts, false)
		res.OK++
		res.Results = append(res.Results, entry)
	}
	return res, nil
}

func fillEntry(e *HostFactsEntry, f *hosts.OSFacts, cacheHit bool) {
	e.Distro = f.Distro
	e.Version = f.Version
	e.Family = f.Family
	e.Kernel = f.Kernel
	e.Arch = f.Arch
	e.PackageMgr = f.PackageMgr
	e.CacheHit = cacheHit
}

// sshFactsProber 把 ssh.Executor + Inventory 适配到 hosts.FactsProber。
//
// 它知道怎么把 host 名 → ssh.HostConfig（含 jumphost / defaults），然后调用 executor 跑探测脚本。
type sshFactsProber struct {
	inv     *hosts.Inventory
	pool    *ssh.Pool
	timeout time.Duration
}

func newSSHFactsProber(inv *hosts.Inventory, pool *ssh.Pool, timeout time.Duration) *sshFactsProber {
	return &sshFactsProber{inv: inv, pool: pool, timeout: timeout}
}

func (p *sshFactsProber) RunOnHost(ctx context.Context, hostName, cmd string) (string, string, error) {
	if p.pool == nil {
		return "", "", fmt.Errorf("sshFactsProber: pool 为空")
	}
	h := p.inv.FindByName(hostName)
	if h == nil {
		return "", "", fmt.Errorf("inventory 中没有 host %q", hostName)
	}
	cfg, err := p.inv.ResolveSSHHostConfig(*h)
	if err != nil {
		return "", "", fmt.Errorf("解析 host %s 失败: %w", hostName, err)
	}
	exec := ssh.NewExecutor(p.pool)
	r := exec.Execute(ctx, cfg, &ssh.ExecOptions{
		Command: cmd,
		Timeout: p.timeout,
	})
	if r.Error != "" {
		return r.Stdout, r.Stderr, fmt.Errorf("%s", r.Error)
	}
	if r.ExitCode != 0 {
		// stdout 可能仍含可解析的 KEY=VALUE 行；让上层 parser 自行宽容处理。
		return r.Stdout, r.Stderr, fmt.Errorf("探测脚本退出码 %d", r.ExitCode)
	}
	return r.Stdout, r.Stderr, nil
}
