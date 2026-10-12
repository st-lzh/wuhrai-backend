// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.
//
// 上下文压缩策略（harness engineering · compaction）
// ----------------------------------------------------------------------
// 演进历史：
//
//   Phase 1：只做"触发判定 + 信号事件"，不真正改写历史。
//   Phase 2（当前）：触发后实际剪枝 currChatContent —— 即"待发送本轮内容"
//     - 选最大的 FunctionCallResult 字段做 head/tail 截断 + 标记
//     - 不删条目（保 ID 配对）；不动 query；保留 PreservePrefixItems 个早期条目
//     - 报告写 journal "compaction-applied"；剪不动则写 "compaction-stalled"
//
//   待办（未来 phase）：跨轮历史压缩。当前 Compact() 只作用于"即将随本次
//   Send 一起入 history 的新内容"。已经入 history 的旧 tool result 由各
//   provider 持有（gollm.Chat 实现），需要新增 RewriteHistory 能力才能修，
//   牵动 12 个 provider 适配，留到有真实长会话评测样本后再做。
//
//   关于 prompt cache：本仓库支持的 12 个 provider（DeepSeek/OpenAI/Qwen/
//   Gemini 等）均使用"自动前缀缓存"，不接受 Anthropic 风格的 cache_control
//   显式标记。我们能做的是保证 system prompt + tools list 在会话内稳定，
//   compaction 不去触碰最早的若干条目，让前缀命中缓存。

package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"k8s.io/klog/v2"
)

// CompactionPolicy 决定何时触发上下文压缩
type CompactionPolicy struct {
	// MaxContextTokens 模型的上下文上限（如 GPT-4 Turbo: 128k, Claude 3.5: 200k）
	// 0 或负值表示不启用 compaction（noop policy）
	MaxContextTokens int
	// Threshold 比例阈值（0..1），超过即触发；典型值 0.75
	Threshold float64
	// PreservePrefixItems 保护 currChatContent 前 N 条不被剪枝。
	// 默认 1：保护用户原始 query；遇到 system prompt 在头部时建议设为 2。
	PreservePrefixItems int
	// CompactRatio 触发后实际剪到 ThresholdTokens * CompactRatio。
	// 默认 0.7 —— 剪过头容易反弹，留点头部空间。0..1 间，0 视为 0.7。
	CompactRatio float64
}

// DefaultCompactionPolicy 给一个保守默认值。
// 64k 是大多数生产模型（GPT-4 Turbo / Claude 3 / DeepSeek 等）能稳定支持的。
func DefaultCompactionPolicy() CompactionPolicy {
	return CompactionPolicy{
		MaxContextTokens:    64000,
		Threshold:           0.75,
		PreservePrefixItems: 1,
		CompactRatio:        0.7,
	}
}

// Enabled 当 policy 配置为非零值时启用
func (p CompactionPolicy) Enabled() bool {
	return p.MaxContextTokens > 0 && p.Threshold > 0
}

// Decision 一次压缩决策的结果
type Decision struct {
	ShouldCompact    bool   `json:"should_compact"`
	EstimatedTokens  int    `json:"estimated_tokens"`
	ThresholdTokens  int    `json:"threshold_tokens"`
	MaxContextTokens int    `json:"max_context_tokens"`
	Reason           string `json:"reason,omitempty"`
}

// Decide 给定当前估算 token 数，返回是否需要触发压缩
func (p CompactionPolicy) Decide(estimatedTokens int) Decision {
	d := Decision{
		EstimatedTokens:  estimatedTokens,
		MaxContextTokens: p.MaxContextTokens,
	}
	if !p.Enabled() {
		d.Reason = "compaction policy disabled"
		return d
	}
	d.ThresholdTokens = int(float64(p.MaxContextTokens) * p.Threshold)
	if estimatedTokens >= d.ThresholdTokens {
		d.ShouldCompact = true
		d.Reason = "estimated tokens reached threshold"
	}
	return d
}

// EmitDecision 把一次压缩决策写入 journal，供评测和埋点分析。
// Phase 1 只信号、不动作；Phase 2 起调用方在 ShouldCompact=true 时调用 Compact()。
func EmitDecision(ctx context.Context, recorder journal.Recorder, d Decision) {
	if recorder == nil {
		return
	}
	recorder.Write(ctx, &journal.Event{
		Timestamp: time.Now(),
		Action:    "compaction-decision",
		Payload:   d,
	})
	if d.ShouldCompact {
		klog.Warningf("⚠️ [Compaction] estimated_tokens=%d threshold=%d max=%d",
			d.EstimatedTokens, d.ThresholdTokens, d.MaxContextTokens)
	}
}

// CompactionReport 描述一次 Compact 操作的实际剪枝结果，写入 journal
type CompactionReport struct {
	BeforeTokens  int      `json:"before_tokens"`
	AfterTokens   int      `json:"after_tokens"`
	ItemsTouched  int      `json:"items_touched"`
	TruncatedKeys []string `json:"truncated_keys,omitempty"`
	// Stalled 为 true 表示 Compact 想剪但找不到可剪字段
	// （所有 FunctionCallResult 字符串字段都已比 truncate 后还短，
	// 或全部条目落在 PreservePrefixItems 保护区内）。这是"压缩失效"信号，
	// 通常意味着真正的瓶颈在跨轮历史，需要 RewriteHistory 能力。
	Stalled bool `json:"stalled,omitempty"`
}

// truncateMarker 替换长字符串字段时插入的占位符；用 [...] 让模型一眼识别
const truncateMarker = "...[truncated by compactor]..."

// keepHeadChars / keepTailChars 截断后保留的头尾字符数（保留语义边界）
const (
	keepHeadChars = 600
	keepTailChars = 200
)

// Compact 对一组 chat content（即将发送给 LLM 的本轮消息）做"原地"剪枝。
//
// 设计取舍：
//   - 只剪 FunctionCallResult.Result 中的字符串字段（kubectl/bash 输出大头）
//   - 不动 query 字符串（保留用户问题完整性）
//   - 不删条目（保留 ID 配对，避免 LLM 端报错）
//   - 单字段太长时保留头尾 + 中间标注，比直接 truncate 更利于 LLM 理解
//   - 跳过前 preservePrefix 条目，让 provider 的自动前缀缓存有更稳定的命中点
//   - 多次循环逐步剪，直到达到 targetTokens 或所有字段都剪过
//
// 返回新切片（不改原 contents）和报告；report.Stalled=true 表示无字段可剪。
//
// 注意：本函数等价于 CompactWithPrefix(..., 0) —— 不保护任何前缀。
// 生产路径（conversation.go）走 CompactWithPrefix，由 CompactionPolicy
// 显式传入保护数。
func Compact(contents []any, targetTokens int) ([]any, CompactionReport) {
	return CompactWithPrefix(contents, targetTokens, 0)
}

// CompactWithPrefix 与 Compact 同，但显式控制保护的前缀长度。
// preservePrefix < 0 视为 0；>= len(contents) 时整段不动。
func CompactWithPrefix(contents []any, targetTokens, preservePrefix int) ([]any, CompactionReport) {
	if preservePrefix < 0 {
		preservePrefix = 0
	}
	out := make([]any, len(contents))
	copy(out, contents)
	report := CompactionReport{
		BeforeTokens: EstimateContents(contents),
	}

	if EstimateContents(out) <= targetTokens {
		report.AfterTokens = report.BeforeTokens
		return out, report
	}

	const maxPasses = 10
	for pass := 0; pass < maxPasses; pass++ {
		if EstimateContents(out) <= targetTokens {
			break
		}
		bestIdx := -1
		var bestKey string
		bestLen := keepHeadChars + keepTailChars + len(truncateMarker)

		for i := preservePrefix; i < len(out); i++ {
			fcr, ok := out[i].(gollm.FunctionCallResult)
			if !ok {
				continue
			}
			for k, v := range fcr.Result {
				s, ok := v.(string)
				if !ok {
					continue
				}
				if len(s) > bestLen {
					bestLen = len(s)
					bestIdx = i
					bestKey = k
				}
			}
		}
		if bestIdx < 0 {
			break
		}

		fcr := out[bestIdx].(gollm.FunctionCallResult)
		newResult := make(map[string]any, len(fcr.Result))
		for k, v := range fcr.Result {
			newResult[k] = v
		}
		original := newResult[bestKey].(string)
		newResult[bestKey] = truncateString(original)
		newResult["_compacted"] = fmt.Sprintf("field %q was %d chars, truncated", bestKey, len(original))
		out[bestIdx] = gollm.FunctionCallResult{
			ID:     fcr.ID,
			Name:   fcr.Name,
			Result: newResult,
		}
		report.ItemsTouched++
		report.TruncatedKeys = append(report.TruncatedKeys, fmt.Sprintf("%s.%s", fcr.Name, bestKey))
	}

	report.AfterTokens = EstimateContents(out)
	if report.AfterTokens > targetTokens && report.ItemsTouched == 0 {
		report.Stalled = true
	}
	return out, report
}

// truncateString 保留头尾 + 中间标注；若原文本短于 head+tail+marker，原样返回
func truncateString(s string) string {
	if len(s) <= keepHeadChars+keepTailChars+len(truncateMarker) {
		return s
	}
	head := s[:keepHeadChars]
	tail := s[len(s)-keepTailChars:]
	return head + "\n\n" + truncateMarker + "\n\n" + tail
}

// EmitCompactionReport 把实际剪枝结果写入 journal。
// Stalled=true 时改写 action 为 compaction-stalled —— 是观测信号：
// 当前轮已无可剪字段，但 token 仍然超阈，需要跨轮历史压缩能力。
func EmitCompactionReport(ctx context.Context, recorder journal.Recorder, r CompactionReport) {
	if recorder == nil {
		return
	}
	action := "compaction-applied"
	if r.Stalled {
		action = "compaction-stalled"
	}
	recorder.Write(ctx, &journal.Event{
		Timestamp: time.Now(),
		Action:    action,
		Payload:   r,
	})
	if r.Stalled {
		klog.Warningf("⚠️ [Compaction] stalled: %d tokens > target, no compactable field in current turn (history rewrite not yet supported)",
			r.AfterTokens)
		return
	}
	klog.Infof("✂️  [Compaction] %d → %d tokens, touched %d field(s): %v",
		r.BeforeTokens, r.AfterTokens, r.ItemsTouched, r.TruncatedKeys)
}
