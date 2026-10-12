// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 效果度量：对比一条 lesson 入库前 vs 入库后，同 skill_pattern (+ 可选 args_signature)
// 的失败率变化。这是 self-improving 的"自洽性证明"——光产 lesson 不够，要看下来真的减失败了。
//
// 用 lesson.CreatedAt 作为 cutoff（lesson 进库即开始被 LLM 注入到 prompt，所以从此刻起开始影响行为）。
// 对比窗口：
//   baseline = [cutoff - BaselineDays*24h, cutoff)
//   after    = [cutoff, now)
//
// 归一化到"每天失败次数"，避免窗口长度不等带来误判。
//
// Verdict 启发式：
//   - baseline 失败 < 3                          → inconclusive  (没有基线)
//   - after  观测天数 < 1                         → too_recent    (太早)
//   - reduction >= 30%                           → improved      ✅
//   - reduction 在 [-30%, 30%)                   → unchanged
//   - reduction < -30%                           → worsened      ⚠️

package improve

import (
	"context"
	"fmt"
	"math"
	"time"
)

// EffectivenessVerdict 是 lesson 效果的最终判定。
type EffectivenessVerdict string

const (
	VerdictImproved     EffectivenessVerdict = "improved"
	VerdictUnchanged    EffectivenessVerdict = "unchanged"
	VerdictWorsened     EffectivenessVerdict = "worsened"
	VerdictInconclusive EffectivenessVerdict = "inconclusive" // 缺基线
	VerdictTooRecent    EffectivenessVerdict = "too_recent"   // lesson 太新
)

// EffectivenessReport 度量结果。
type EffectivenessReport struct {
	LessonID      string    `json:"lesson_id"`
	SkillPattern  string    `json:"skill_pattern,omitempty"`
	ArgsSignature string    `json:"args_signature,omitempty"`
	ApprovedAt    time.Time `json:"approved_at"` // 实际是 lesson.CreatedAt

	BaselineDays int `json:"baseline_days"`
	AfterDays    int `json:"after_days"`

	FailureCountBefore int `json:"failure_count_before"`
	FailureCountAfter  int `json:"failure_count_after"`
	SuccessCountBefore int `json:"success_count_before"`
	SuccessCountAfter  int `json:"success_count_after"`

	// 归一化的每天失败次数
	FailuresPerDayBefore float64 `json:"failures_per_day_before"`
	FailuresPerDayAfter  float64 `json:"failures_per_day_after"`

	// 改善百分比；正 = 失败率下降。inconclusive 时为 0；NaN/Inf 已归零便于 JSON。
	ReductionPct float64 `json:"reduction_pct"`

	Verdict EffectivenessVerdict `json:"verdict"`
	Notes   string               `json:"notes,omitempty"`
}

// ComputeEffectiveness 对一条 lesson 做效果度量。
//
// 输入：
//   - cap          : Capturer，提供 outcomes 历史
//   - lesson       : 要度量的 lesson（必须非空，且 SkillPattern 非空——全局 lesson 无法度量）
//   - baselineDays : baseline 窗口（默认 7 天；<=0 → 7）
//
// 失败处理：
//   - cap 或 lesson 为 nil → 返回错误
//   - SkillPattern 为空（即全局 lesson）→ 返回 Inconclusive + Notes 说明
//   - 任何 cap.ReadSince 错误 → 返回错误
//
// 如果 ArgsSignature 非空，额外按 sig 精确过滤（更严格的 effectiveness）；否则只按 skill 模式。
func ComputeEffectiveness(ctx context.Context, cap *Capturer, lesson *Lesson, baselineDays int) (*EffectivenessReport, error) {
	if cap == nil {
		return nil, fmt.Errorf("ComputeEffectiveness: nil Capturer")
	}
	if lesson == nil {
		return nil, fmt.Errorf("ComputeEffectiveness: nil lesson")
	}
	if baselineDays <= 0 {
		baselineDays = 7
	}
	cutoff := lesson.CreatedAt
	if cutoff.IsZero() {
		return nil, fmt.Errorf("ComputeEffectiveness: lesson missing CreatedAt")
	}

	rep := &EffectivenessReport{
		LessonID:      lesson.ID,
		SkillPattern:  lesson.SkillPattern,
		ArgsSignature: lesson.ArgsSignature,
		ApprovedAt:    cutoff,
		BaselineDays:  baselineDays,
	}

	// 全局 lesson（SkillPattern 为空）→ 没法精确度量
	if lesson.SkillPattern == "" {
		rep.Verdict = VerdictInconclusive
		rep.Notes = "全局 lesson（skill_pattern 为空）无法按 skill 精确度量"
		return rep, nil
	}

	// 拉两段 outcome：baseline + after
	baselineStart := cutoff.AddDate(0, 0, -baselineDays)
	all, err := cap.ReadSince(baselineStart)
	if err != nil {
		return nil, fmt.Errorf("ComputeEffectiveness: read outcomes: %w", err)
	}

	now := time.Now()
	afterHours := now.Sub(cutoff).Hours()
	rep.AfterDays = int(afterHours / 24) // floor: 23h59min → 0 天
	if rep.AfterDays < 0 {
		rep.AfterDays = 0
	}

	for _, o := range all {
		// 按 skill 模式过滤
		if !lesson.matchSkill(o.SkillName) {
			continue
		}
		// 可选的 args_signature 过滤（更精确的子集）
		if lesson.ArgsSignature != "" && o.ArgsSignature != lesson.ArgsSignature {
			continue
		}
		isFail := o.Status == OutcomeFailure || o.Status == OutcomeError
		isSuccess := o.Status == OutcomeSuccess
		if o.Timestamp.Before(cutoff) {
			if isFail {
				rep.FailureCountBefore++
			} else if isSuccess {
				rep.SuccessCountBefore++
			}
		} else {
			if isFail {
				rep.FailureCountAfter++
			} else if isSuccess {
				rep.SuccessCountAfter++
			}
		}
	}

	// 归一化（避免窗口长度不一）
	if baselineDays > 0 {
		rep.FailuresPerDayBefore = float64(rep.FailureCountBefore) / float64(baselineDays)
	}
	if rep.AfterDays > 0 {
		rep.FailuresPerDayAfter = float64(rep.FailureCountAfter) / float64(rep.AfterDays)
	}

	// 判定
	switch {
	case rep.FailureCountBefore < 3:
		rep.Verdict = VerdictInconclusive
		rep.Notes = fmt.Sprintf("baseline 仅有 %d 次失败，样本太少（建议 >=3）", rep.FailureCountBefore)
	case rep.AfterDays < 1:
		rep.Verdict = VerdictTooRecent
		rep.Notes = "lesson 入库不足 1 天，待数据积累"
	default:
		// 计算 reduction
		if rep.FailuresPerDayBefore == 0 {
			// before 是 0 → 任何 after >0 都视为恶化（罕见）
			if rep.FailureCountAfter == 0 {
				rep.ReductionPct = 0
				rep.Verdict = VerdictUnchanged
			} else {
				rep.ReductionPct = -100
				rep.Verdict = VerdictWorsened
			}
		} else {
			delta := (rep.FailuresPerDayBefore - rep.FailuresPerDayAfter) / rep.FailuresPerDayBefore * 100
			if math.IsNaN(delta) || math.IsInf(delta, 0) {
				delta = 0
			}
			rep.ReductionPct = delta
			switch {
			case delta >= 30:
				rep.Verdict = VerdictImproved
			case delta <= -30:
				rep.Verdict = VerdictWorsened
			default:
				rep.Verdict = VerdictUnchanged
			}
		}
	}
	return rep, nil
}
