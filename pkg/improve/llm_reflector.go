// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// LLMReflector：让 LLM 把"同 args 签名反复失败"的事件总结成"人话教训"。
//
// 与 DeterministicReflector 的区别：
//   - Deterministic：模板拼接 "skill=X 失败 N 次，错误特征：<stderr 头>"
//     优点：零依赖、可离线、便宜；缺点：千篇一律、运维看了没启发
//   - LLM：调 gollm.Client 让模型读 N 条失败、产 JSON {text, severity, trigger}
//     优点：教训"可读 + 可操作"；缺点：依赖外部 API、慢、贵、可能出错
//
// 设计：单个 group 失败时，LLM 不阻塞其他 group。对每个 group：
//   1) 调 LLM 拿 JSON
//   2) JSON 解析 / 字段校验
//   3) 任一步失败 → 调 Fallback Reflector 起草同一组的兜底 lesson；都失败才丢
// 这样运维 review 时永远会拿到 N 条提案（要么 LLM 写的、要么模板写的），
// 不会因为 LLM 抽风导致整轮反思空跑。

package improve

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s.io/klog/v2"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
)

// LLMReflector 用 LLM 起草教训文本。
type LLMReflector struct {
	// Client 是 gollm 客户端；nil 直接报错（构造时校验更安全）。
	Client gollm.Client

	// Model 是要用的模型名（如 "deepseek-chat" / "gpt-4o-mini"）。
	Model string

	// MinFailures 同 DeterministicReflector：同 args 签名失败少于这么多次时不起草。默认 2。
	MinFailures int

	// MaxEventsPerGroup 给 LLM 的每组最多发送多少条 outcome（防 prompt 过长）。默认 5。
	MaxEventsPerGroup int

	// PerCallTimeout 单组 LLM 调用超时。默认 30s。
	PerCallTimeout time.Duration

	// Fallback 当 LLM 调用或解析失败时，对该组退化到 Fallback.Reflect()。
	// 通常传入 &DeterministicReflector{}。nil → 失败的组直接丢。
	Fallback Reflector
}

// Reflect 实现 Reflector 接口。
func (r *LLMReflector) Reflect(ctx context.Context, outcomes []*Outcome) ([]*ProposedLesson, error) {
	if r.Client == nil {
		return nil, fmt.Errorf("LLMReflector: nil Client")
	}
	if r.Model == "" {
		return nil, fmt.Errorf("LLMReflector: empty Model")
	}
	minFails := r.MinFailures
	if minFails <= 0 {
		minFails = 2
	}
	maxEvents := r.MaxEventsPerGroup
	if maxEvents <= 0 {
		maxEvents = 5
	}
	timeout := r.PerCallTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	// 分组（与 DeterministicReflector 一致）
	groups := map[string][]*Outcome{}
	for _, o := range outcomes {
		if o.Status != OutcomeFailure && o.Status != OutcomeError {
			continue
		}
		groups[o.ArgsSignature] = append(groups[o.ArgsSignature], o)
	}

	var props []*ProposedLesson
	for sig, fails := range groups {
		if len(fails) < minFails {
			continue
		}
		sort.Slice(fails, func(i, j int) bool { return fails[i].Timestamp.After(fails[j].Timestamp) })

		// 调 LLM 起草
		callCtx, cancel := context.WithTimeout(ctx, timeout)
		drafted, err := r.draftOneLesson(callCtx, sig, fails, maxEvents)
		cancel()
		if err != nil {
			klog.V(1).Infof("[LLMReflector] LLM 起草失败 sig=%s err=%v；退化到 fallback", sig, err)
			// 退化
			if r.Fallback != nil {
				fallback, ferr := r.Fallback.Reflect(ctx, fails)
				if ferr == nil && len(fallback) > 0 {
					// Fallback 已经填好 SkillPattern/ArgsSignature/Severity 等；直接附加
					props = append(props, fallback...)
					continue
				}
				klog.Warningf("[LLMReflector] fallback 也失败 sig=%s err=%v", sig, ferr)
			}
			continue
		}
		props = append(props, drafted)
	}
	return props, nil
}

// llmLessonOutput 是期待 LLM 返回的 JSON schema。
// 注意：text/severity/trigger 必填；severity 必须是 info|warn|critical。
type llmLessonOutput struct {
	Text     string `json:"text"`
	Severity string `json:"severity"`
	Trigger  string `json:"trigger"`
}

// draftOneLesson 对一组失败调一次 LLM；解析返回的 JSON；组装 ProposedLesson。
func (r *LLMReflector) draftOneLesson(ctx context.Context, sig string, fails []*Outcome, maxEvents int) (*ProposedLesson, error) {
	if len(fails) == 0 {
		return nil, fmt.Errorf("empty fails")
	}
	latest := fails[0]
	// 截前 N 条，避免 prompt 过长
	if len(fails) > maxEvents {
		fails = fails[:maxEvents]
	}

	prompt := buildLLMReflectPrompt(sig, latest.SkillName, fails)

	resp, err := r.Client.GenerateCompletion(ctx, &gollm.CompletionRequest{
		Model:  r.Model,
		Prompt: prompt,
	})
	if err != nil {
		return nil, fmt.Errorf("LLM call: %w", err)
	}
	text := resp.Response()
	parsed, err := parseLLMLessonJSON(text)
	if err != nil {
		return nil, fmt.Errorf("parse LLM output: %w (raw=%s)", err, truncateForLog(text, 200))
	}

	// 字段归一化
	sev := LessonSeverity(strings.ToLower(strings.TrimSpace(parsed.Severity)))
	switch sev {
	case LessonInfo, LessonWarn, LessonCritical:
		// ok
	default:
		sev = LessonWarn // LLM 没给合法 severity 时默认 warn
	}

	ids := make([]string, 0, len(fails))
	for _, f := range fails {
		ids = append(ids, f.Timestamp.UTC().Format(time.RFC3339Nano))
	}

	return &ProposedLesson{
		SkillPattern:       latest.SkillName,
		ArgsSignature:      sig,
		Trigger:            strings.TrimSpace(parsed.Trigger),
		Text:               strings.TrimSpace(parsed.Text),
		Severity:           sev,
		Source:             LessonSourceReflection,
		EvidenceOutcomeIDs: ids,
	}, nil
}

// buildLLMReflectPrompt 构造给 LLM 的 prompt；要求严格的 JSON 输出。
func buildLLMReflectPrompt(sig, skillName string, fails []*Outcome) string {
	var sb strings.Builder
	sb.WriteString("你是一个资深运维工程师，正在为同事写『教训卡片』，要求短而有操作性。\n\n")
	sb.WriteString(fmt.Sprintf("背景：skill=%s 在相同参数下连续失败 %d 次。\n", skillName, len(fails)))
	sb.WriteString(fmt.Sprintf("args_signature=%s（同 args 多次失败可视为同一类问题）\n\n", sig))
	sb.WriteString("最近失败事件：\n")
	for i, f := range fails {
		sb.WriteString(fmt.Sprintf("--- 事件 %d ---\n", i+1))
		sb.WriteString(fmt.Sprintf("时间：%s\n", f.Timestamp.Format(time.RFC3339)))
		sb.WriteString(fmt.Sprintf("exit_code：%d\n", f.ExitCode))
		if f.Error != "" {
			sb.WriteString(fmt.Sprintf("工具错误：%s\n", truncateForLog(f.Error, 300)))
		}
		if f.StderrTail != "" {
			sb.WriteString(fmt.Sprintf("stderr 尾部：%s\n", truncateForLog(f.StderrTail, 500)))
		}
		if len(f.Args) > 0 {
			if b, _ := json.Marshal(f.Args); len(b) > 0 {
				sb.WriteString(fmt.Sprintf("args：%s\n", truncateForLog(string(b), 200)))
			}
		}
		sb.WriteString("\n")
	}
	sb.WriteString(`请输出一条教训。要求：
1. 用中文，简洁；text 字段不超过 200 字；
2. 重点是『下次怎么避坑』而不是复述错误；
3. 如果失败原因清晰（如 ImagePullBackOff / 超时 / 权限），明确写出避坑动作；
4. 如果原因不清楚，建议先做某种诊断步骤；
5. severity 三选一：critical (高危必须遵守) / warn (常见问题应注意) / info (参考即可)；
6. trigger 用一句话写『什么情况会触发』，给下次会话看；
7. 严格输出 JSON，不要 markdown 代码块包裹。

JSON schema：
{
  "text": "教训本身，详见上面要求",
  "severity": "info|warn|critical",
  "trigger": "什么时候适用"
}
`)
	return sb.String()
}

// parseLLMLessonJSON 容忍 LLM 偶尔会包 markdown ``` 代码块，截取第一段 JSON。
func parseLLMLessonJSON(s string) (*llmLessonOutput, error) {
	s = strings.TrimSpace(s)
	// 截 markdown 包裹
	if strings.HasPrefix(s, "```") {
		// 去掉第一行 ```... 和末尾 ```
		if idx := strings.Index(s, "\n"); idx > 0 {
			s = s[idx+1:]
		}
		if idx := strings.LastIndex(s, "```"); idx > 0 {
			s = s[:idx]
		}
		s = strings.TrimSpace(s)
	}
	// 截到第一个 { 和最后一个 }（更宽容）
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		s = s[start : end+1]
	}
	var out llmLessonOutput
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.Text) == "" {
		return nil, fmt.Errorf("LLM output empty text")
	}
	return &out, nil
}

func truncateForLog(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "...(truncated)"
}
