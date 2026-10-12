// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/hosts"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"k8s.io/klog/v2"
)

const HostFanoutToolName = "host_fanout"

func init() {
	RegisterTool(NewHostFanoutTool())
}

// HostFanoutTool 让 LLM 按 K8s 风格 label selector 选中 inventory 中的若干主机，
// 并发执行同一条 shell 命令。返回聚合 summary + 每台主机的输出片段。
//
// 用途示例：
//   - selector="env=prod,role=web"  command="systemctl restart nginx"
//   - selector="tier in (web,api)"   command="uptime"
type HostFanoutTool struct{}

// NewHostFanoutTool 构造 host_fanout 工具。inventory 与 SSH pool 通过 context 注入（InventoryKey, SSHPoolKey）。
func NewHostFanoutTool() *HostFanoutTool {
	return &HostFanoutTool{}
}

func (t *HostFanoutTool) Name() string { return HostFanoutToolName }

func (t *HostFanoutTool) Description() string {
	return "在主机清单中按 label selector 选中若干主机，并并发执行同一条 shell 命令。" +
		"selector 语法同 Kubernetes label selector（key=value / key!=value / key in (a,b) / key notin (a,b)，多子句逗号 AND）。" +
		"返回聚合 summary 与每台主机的 stdout/stderr 片段。" +
		"⚠️ 与单机 bash 工具不同：本工具明确并发执行，请仅用于幂等或显式批量场景。"
}

func (t *HostFanoutTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        HostFanoutToolName,
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type:     gollm.TypeObject,
			Required: []string{"command"},
			Properties: map[string]*gollm.Schema{
				"selector": {Type: gollm.TypeString, Description: "K8s 风格 label selector，例如 env=prod,role!=db；空字符串表示所有主机"},
				"command":  {Type: gollm.TypeString, Description: "要在每台主机上执行的 shell 命令"},
				"forks":    {Type: gollm.TypeInteger, Description: "并发数；默认 10，硬上限 64"},
				"timeout":  {Type: gollm.TypeInteger, Description: "单条命令超时秒数；默认 480（8 分钟），硬上限 1800"},
				"retry":    {Type: gollm.TypeInteger, Description: "失败重试次数；默认 0"},
				"dry_run":  {Type: gollm.TypeBoolean, Description: "true 时仅返回将执行的主机列表与命令，不真正连接"},
			},
		},
	}
}

func (t *HostFanoutTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }

// CheckModifiesResource fan-out 命令默认按破坏性处理：除非明确 dry_run，否则标记 yes。
func (t *HostFanoutTool) CheckModifiesResource(args map[string]any) string {
	if v, ok := args["dry_run"].(bool); ok && v {
		return "no"
	}
	return "yes"
}

// HostFanoutResult 是 fan-out 结果。
type HostFanoutResult struct {
	Selector string                `json:"selector"`
	Command  string                `json:"command"`
	Status   string                `json:"status"`
	Summary  HostFanoutSummary     `json:"summary"`
	Results  []HostFanoutHostEntry `json:"results"`
	DryRun   bool                  `json:"dryRun,omitempty"`
}

// HostFanoutSummary 聚合 counters。
type HostFanoutSummary struct {
	Total   int `json:"total"`
	Success int `json:"success"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
}

// HostFanoutHostEntry 每台主机的执行结果（stdout/stderr 截断到 4KiB 以免炸上下文）。
type HostFanoutHostEntry struct {
	Host     string `json:"host"`
	IP       string `json:"ip,omitempty"`
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
	Error    string `json:"error,omitempty"`
	Duration int64  `json:"durationMs,omitempty"`
}

func (t *HostFanoutTool) Run(ctx context.Context, args map[string]any) (any, error) {
	selectorStr, _ := args["selector"].(string)
	command, _ := args["command"].(string)
	if strings.TrimSpace(command) == "" {
		return nil, fmt.Errorf("command 不能为空")
	}

	forks := readPositiveInt(args, "forks", 10, 64)
	timeoutSec := readPositiveInt(args, "timeout", int(defaultCommandTimeout/time.Second), 1800)
	retry := readPositiveInt(args, "retry", 0, 10)
	dryRun, _ := args["dry_run"].(bool)

	inv, ok := ctx.Value(InventoryKey).(*hosts.Inventory)
	if !ok || inv == nil {
		return nil, fmt.Errorf("host_fanout 不可用：未注入主机清单（请通过 --hosts-file 启动 agent）")
	}

	matched, err := inv.Filter(selectorStr)
	if err != nil {
		return nil, fmt.Errorf("解析 selector 失败: %w", err)
	}
	if len(matched) == 0 {
		return &HostFanoutResult{
			Selector: selectorStr,
			Command:  command,
			Status:   "no_match",
			Summary:  HostFanoutSummary{Total: 0},
			Results:  []HostFanoutHostEntry{},
			DryRun:   dryRun,
		}, nil
	}

	// 解析每台主机的 SSH 配置（含 jumphost 链）。
	hostCfgs := make([]*ssh.HostConfig, 0, len(matched))
	for _, h := range matched {
		cfg, err := inv.ResolveSSHHostConfig(h)
		if err != nil {
			klog.Warningf("[host_fanout] 跳过主机 %s: %v", h.Name, err)
			continue
		}
		hostCfgs = append(hostCfgs, cfg)
	}
	if len(hostCfgs) == 0 {
		return nil, fmt.Errorf("匹配到 %d 台主机但全部无法解析 SSH 配置（jumphost 引用错误？）", len(matched))
	}

	res := &HostFanoutResult{
		Selector: selectorStr,
		Command:  command,
		Summary:  HostFanoutSummary{Total: len(hostCfgs)},
		Results:  make([]HostFanoutHostEntry, 0, len(hostCfgs)),
		DryRun:   dryRun,
	}

	if dryRun {
		res.Status = "dry_run"
		for _, c := range hostCfgs {
			res.Results = append(res.Results, HostFanoutHostEntry{
				Host:     c.Name,
				IP:       c.IP,
				ExitCode: 0,
				Stdout:   "[dry-run] would execute: " + command,
			})
		}
		return res, nil
	}

	pool, ok := ctx.Value(SSHPoolKey).(*ssh.Pool)
	if !ok || pool == nil {
		return nil, fmt.Errorf("host_fanout 不可用：context 中未注入 SSH 连接池")
	}
	executor := ssh.NewBatchExecutor(pool)

	batchReq := &ssh.BatchExecRequest{
		Command:        command,
		Hosts:          hostCfgs,
		Forks:          forks,
		CmdTimeoutSec:  timeoutSec,
		TaskTimeoutSec: timeoutSec * 2,
		RetryCount:     retry,
	}
	batchRes := executor.ExecuteBatch(ctx, batchReq, nil)

	res.Status = batchRes.Status
	res.Summary.Success = batchRes.Summary.Success
	res.Summary.Failed = batchRes.Summary.Failed
	res.Summary.Skipped = batchRes.Summary.Skipped

	for _, r := range batchRes.Results {
		res.Results = append(res.Results, HostFanoutHostEntry{
			Host:     r.HostName,
			IP:       r.HostIP,
			ExitCode: r.ExitCode,
			Stdout:   truncateFanout(r.Stdout, 4096),
			Stderr:   truncateFanout(r.Stderr, 4096),
			Error:    r.Error,
			Duration: r.Duration,
		})
	}
	sort.Slice(res.Results, func(i, j int) bool {
		if res.Results[i].Host == res.Results[j].Host {
			return res.Results[i].IP < res.Results[j].IP
		}
		return res.Results[i].Host < res.Results[j].Host
	})
	return res, nil
}

// readPositiveInt 读取 args 里的整数；范围 (0, hardMax]，越界回退默认值。
func readPositiveInt(args map[string]any, key string, def, hardMax int) int {
	v, ok := args[key]
	if !ok {
		return def
	}
	var x int
	switch t := v.(type) {
	case float64:
		x = int(t)
	case int:
		x = t
	case int64:
		x = int(t)
	default:
		return def
	}
	if x <= 0 || x > hardMax {
		return def
	}
	return x
}

func truncateFanout(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n...(truncated)..."
}
