// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package improve

import (
	"context"
	"fmt"
	"strings"
)

// RecallOptions 控制一次主动检索的行为。
type RecallOptions struct {
	TopK          int
	MinSimilarity float32
}

// DefaultRecallOptions 是大多数调用的合理默认：TopK=5，不设相似度阈值。
func DefaultRecallOptions() RecallOptions {
	return RecallOptions{TopK: 5, MinSimilarity: 0}
}

// RecallForSkill 是 Recall 的便捷封装：根据 (skill, args, freeText, scope) 检索
// 并直接 FormatForPrompt 出可粘贴到 system prompt 的 markdown 段。
//
// 空 store 或无命中 → 返回 ""。
// store==nil → 返回 ""（功能未启用）。
func RecallForSkill(ctx context.Context, store *LessonStore, skillName string, args map[string]any, freeText, project, cluster string, opts RecallOptions) string {
	if store == nil {
		return ""
	}
	if opts.TopK <= 0 {
		opts = DefaultRecallOptions()
	}
	sig := ""
	if len(args) > 0 {
		sig = ArgsSignature(skillName, args)
	}
	res, err := store.Search(ctx, SearchQuery{
		SkillName:     skillName,
		ArgsSignature: sig,
		FreeText:      freeText,
		Project:       project,
		Cluster:       cluster,
		TopK:          opts.TopK,
		MinSimilarity: opts.MinSimilarity,
	})
	if err != nil || len(res) == 0 {
		return ""
	}
	return FormatForPrompt(res)
}

// LessonFromOutcome 是 self-improving 的另一头：把一次失败 outcome 转写成 lesson 草稿。
// 适用场景：
//   - A 阶段失败时主动产出（store.Add 即时入库，作为下次 recall 的素材）
//   - C 阶段反思时由 LLM 二次起草后再调本函数标准化结构
//
// 注意：这里产出的 lesson Severity=warn / Source=skill-failure / SkillPattern=精确名 /
// ArgsSignature=outcome.ArgsSignature；调用方可按需调整再 Add。
//
// 教训文本（Text）默认拼装：
//
//	"上次 skill={SkillName} 失败（exit={ExitCode}）。错误片段：{stderr 头 500 字}。"
//
// Trigger 为：
//
//	"args_signature={ArgsSignature[:8]} (注入时间: {Timestamp})"
//
// 调用方可以再覆写 Text/Trigger 让教训更"教育性"。
func LessonFromOutcome(o *Outcome) *Lesson {
	if o == nil {
		return nil
	}
	stderrHead := o.StderrTail
	if len(stderrHead) > 500 {
		stderrHead = stderrHead[:500] + "..."
	}
	text := fmt.Sprintf("上次 skill=%s 失败（exit=%d）。错误片段：%s",
		o.SkillName, o.ExitCode, strings.TrimSpace(stderrHead))
	if o.Error != "" {
		text += fmt.Sprintf(" 工具错误：%s。", o.Error)
	}
	trigger := fmt.Sprintf("args_signature=%s", o.ArgsSignature)

	return &Lesson{
		SkillPattern:  o.SkillName,
		ArgsSignature: o.ArgsSignature,
		Trigger:       trigger,
		Text:          text,
		Severity:      LessonWarn,
		Source:        LessonSourceFailure,
	}
}
