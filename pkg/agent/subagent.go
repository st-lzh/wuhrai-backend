// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.
//
// 子 agent / delegate 工具（harness engineering · context isolation）
// ----------------------------------------------------------------------
// 设计动机（参考 Anthropic 子 agent 模式）：
//   主 agent 决策；脏活下放给子 agent；子 agent 在独立 context 中
//   "蒸馏"出 1000-2000 token 的结论回传，避免大日志/大输出污染主 context。
//
// 本实现是受控的"单次蒸馏"模式（不嵌入完整 ReAct 循环），原因：
//   1. 工程复杂度可控：不引入工具图、不嵌套调用，便于评测对比
//   2. 覆盖 80% 高价值场景：把大段 kubectl/log 输出 → 关键结论
//   3. 避免"为子 agent 而子 agent"过度设计；后续如有需要可再加
//      `delegate_react` 之类的多轮版本
//
// 典型调用：
//   主 agent 跑 `kubectl describe pod ...` 得到 30k 字符
//   → 调用 delegate(input=output, question="找出 Events 里的 ERROR")
//   → 子 agent 用 GenerateCompletion 直接答："Pod 因 OOMKilled 被驱逐，
//     原因是 memory limit 256Mi 超过 ..."
//   → 主 agent 收到 ~200 token 摘要，节省 ~10x token

package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"k8s.io/klog/v2"
)

// DelegateTool 是一个"子 agent"工具：用独立 LLM 调用蒸馏大段输入。
//
// 与父 conversation 共享 LLM 客户端，但**不共享 chat 历史**——
// 每次 Run 都用 GenerateCompletion 起新调用，结果不污染父 context。
type DelegateTool struct {
	// LLM 父 conversation 持有的客户端；DelegateTool 不负责其生命周期
	LLM gollm.Client
	// Model 子调用使用的模型；建议比父 agent 更便宜（如父用 Opus，子用 Haiku）
	Model string
	// Recorder 复用父的 journal recorder，便于评测
	Recorder journal.Recorder
}

// NewDelegateTool 构造 delegate 工具
func NewDelegateTool(llm gollm.Client, model string, recorder journal.Recorder) *DelegateTool {
	return &DelegateTool{LLM: llm, Model: model, Recorder: recorder}
}

func (t *DelegateTool) Name() string { return "delegate" }

func (t *DelegateTool) Description() string {
	return "Delegate analysis of a large input (verbose tool output, long log, multi-K8s-resource dump) to a sub-agent that returns ONLY a distilled answer — typically a few hundred tokens. Use this whenever a tool produced 5KB+ of output but you only need a specific fact or summary from it. Saves context by keeping the bulky text out of the main conversation."
}

func (t *DelegateTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        "delegate",
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"input": {
					Type:        gollm.TypeString,
					Description: "The bulky raw text to analyze (e.g. full kubectl describe / journalctl output). Will not be saved to main context.",
				},
				"question": {
					Type:        gollm.TypeString,
					Description: "What you want the sub-agent to extract or conclude. Be specific — e.g. 'find the OOMKilled event and its memory limit' or 'list all 5xx requests with timestamps'.",
				},
				"return_format": {
					Type:        gollm.TypeString,
					Description: "Optional. How to format the answer: 'short_answer' (default), 'bullet_list', 'json', or freeform instruction.",
				},
				"max_chars": {
					Type:        gollm.TypeInteger,
					Description: "Optional. Hard cap on the sub-agent's output length (default 2000). Smaller is better for context budget.",
				},
			},
			Required: []string{"input", "question"},
		},
	}
}

func (t *DelegateTool) Run(ctx context.Context, args map[string]any) (any, error) {
	input, _ := args["input"].(string)
	question, _ := args["question"].(string)
	returnFormat, _ := args["return_format"].(string)
	maxChars := 2000
	switch v := args["max_chars"].(type) {
	case int:
		if v > 0 {
			maxChars = v
		}
	case float64:
		if v > 0 {
			maxChars = int(v)
		}
	}

	if input == "" || question == "" {
		return map[string]any{"error": "both 'input' and 'question' are required"}, nil
	}
	if t.LLM == nil {
		return map[string]any{"error": "delegate tool: LLM client not configured"}, nil
	}

	if returnFormat == "" {
		returnFormat = "short_answer"
	}

	prompt := fmt.Sprintf(
		`You are a sub-agent in a "context isolation" pattern. Your job is to read the INPUT below and answer the QUESTION concisely. Return ONLY the answer — no preamble, no restating the question, no chain-of-thought. Hard limit: %d characters.

QUESTION:
%s

RETURN_FORMAT:
%s

INPUT:
<<<
%s
>>>

ANSWER:`,
		maxChars, question, returnFormat, input,
	)

	inputTokens := EstimateTokens(input)
	startedAt := time.Now()
	if t.Recorder != nil {
		t.Recorder.Write(ctx, &journal.Event{
			Timestamp: startedAt,
			Action:    "delegate-request",
			Payload: map[string]any{
				"question":          question,
				"return_format":     returnFormat,
				"input_chars":       len(input),
				"input_tokens_est":  inputTokens,
				"max_chars":         maxChars,
				"model":             t.Model,
			},
		})
	}

	resp, err := t.LLM.GenerateCompletion(ctx, &gollm.CompletionRequest{
		Model:  t.Model,
		Prompt: prompt,
	})
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}

	answer := resp.Response()
	// 双保险：硬截断防止子 agent 没遵守
	if len(answer) > maxChars {
		answer = answer[:maxChars] + "...[hard-cut by delegate]"
	}

	answerTokens := EstimateTokens(answer)
	durationMs := time.Since(startedAt).Milliseconds()

	if t.Recorder != nil {
		t.Recorder.Write(ctx, &journal.Event{
			Timestamp: time.Now(),
			Action:    "delegate-response",
			Payload: map[string]any{
				"input_tokens_est":  inputTokens,
				"answer_tokens_est": answerTokens,
				"savings_ratio":     float64(inputTokens-answerTokens) / float64(maxInt(inputTokens, 1)),
				"duration_ms":       durationMs,
			},
		})
	}
	klog.Infof("📦 [Delegate] question=%q input=%dt → answer=%dt (saved %dt) in %dms",
		question, inputTokens, answerTokens, inputTokens-answerTokens, durationMs)

	return map[string]any{
		"answer":            answer,
		"input_tokens_est":  inputTokens,
		"answer_tokens_est": answerTokens,
	}, nil
}

func (t *DelegateTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *DelegateTool) CheckModifiesResource(args map[string]any) string { return "no" }

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
