// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package improve

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// ---- 通用 fixture：建一个 Capturer 并塞 N 条 outcome ----

func newEffFixture(t *testing.T) *Capturer {
	t.Helper()
	c, err := NewCapturer(filepath.Join(t.TempDir(), "outcomes"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// seedOutcome 写一条带时间戳的 outcome（绕过 capturer 的 now 钩子）
func seedOutcome(t *testing.T, c *Capturer, skill, sig string, ts time.Time, status OutcomeStatus) {
	t.Helper()
	exitCode := 0
	if status == OutcomeFailure || status == OutcomeError {
		exitCode = 1
	}
	o := &Outcome{
		Timestamp:     ts,
		SkillName:     skill,
		ArgsSignature: sig,
		ExitCode:      exitCode,
		Status:        status,
		StderrTail:    "",
	}
	if err := c.Capture(context.Background(), o); err != nil {
		t.Fatal(err)
	}
}

// ---- 边界 ----

func TestComputeEffectiveness_NilArgs(t *testing.T) {
	if _, err := ComputeEffectiveness(context.Background(), nil, &Lesson{}, 7); err == nil {
		t.Error("expected error on nil capturer")
	}
	c := newEffFixture(t)
	if _, err := ComputeEffectiveness(context.Background(), c, nil, 7); err == nil {
		t.Error("expected error on nil lesson")
	}
}

func TestComputeEffectiveness_MissingCreatedAt(t *testing.T) {
	c := newEffFixture(t)
	_, err := ComputeEffectiveness(context.Background(), c, &Lesson{SkillPattern: "x"}, 7)
	if err == nil {
		t.Error("expected error on missing CreatedAt")
	}
}

func TestComputeEffectiveness_GlobalLesson_Inconclusive(t *testing.T) {
	c := newEffFixture(t)
	rep, err := ComputeEffectiveness(context.Background(), c, &Lesson{
		ID:        "l1",
		CreatedAt: time.Now().Add(-24 * time.Hour),
		// 注意：SkillPattern 为空
	}, 7)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Verdict != VerdictInconclusive {
		t.Errorf("global lesson should be inconclusive, got %q", rep.Verdict)
	}
}

// ---- Improved 场景：approve 前每天 4 次失败，approve 后每天 0 次 ----

func TestComputeEffectiveness_Improved(t *testing.T) {
	c := newEffFixture(t)
	cutoff := time.Now().Add(-3 * 24 * time.Hour) // lesson 3 天前进库

	// baseline 窗：approve 前 7 天，4 次/天 共 28 次
	for d := 1; d <= 7; d++ {
		for i := 0; i < 4; i++ {
			ts := cutoff.AddDate(0, 0, -d).Add(time.Duration(i) * time.Hour)
			seedOutcome(t, c, "kubectl_set_image", "sig1", ts, OutcomeFailure)
		}
	}
	// after 窗：approve 后 3 天，0 次失败
	// （什么都不写）

	rep, err := ComputeEffectiveness(context.Background(), c, &Lesson{
		ID:           "l1",
		CreatedAt:    cutoff,
		SkillPattern: "kubectl_set_image",
	}, 7)
	if err != nil {
		t.Fatal(err)
	}
	if rep.FailureCountBefore != 28 {
		t.Errorf("want 28 baseline failures, got %d", rep.FailureCountBefore)
	}
	if rep.FailureCountAfter != 0 {
		t.Errorf("want 0 after failures, got %d", rep.FailureCountAfter)
	}
	if rep.Verdict != VerdictImproved {
		t.Errorf("want improved verdict, got %q (reduction=%.1f%%)", rep.Verdict, rep.ReductionPct)
	}
	if rep.ReductionPct < 99 {
		t.Errorf("want ~100%% reduction, got %.1f", rep.ReductionPct)
	}
}

// ---- Worsened 场景：approve 后失败率显著上升 ----

func TestComputeEffectiveness_Worsened(t *testing.T) {
	c := newEffFixture(t)
	cutoff := time.Now().Add(-2 * 24 * time.Hour)

	// baseline 7 天里仅 7 次失败（每天 1 次）
	for d := 1; d <= 7; d++ {
		seedOutcome(t, c, "x", "s", cutoff.AddDate(0, 0, -d), OutcomeFailure)
	}
	// after 2 天每天 5 次失败（共 10 次）
	for d := 0; d < 2; d++ {
		for i := 0; i < 5; i++ {
			seedOutcome(t, c, "x", "s",
				cutoff.AddDate(0, 0, d).Add(time.Duration(i)*time.Hour), OutcomeFailure)
		}
	}
	rep, err := ComputeEffectiveness(context.Background(), c, &Lesson{
		ID: "l", CreatedAt: cutoff, SkillPattern: "x",
	}, 7)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Verdict != VerdictWorsened {
		t.Errorf("want worsened, got %q (red=%.1f%%, before/d=%.2f, after/d=%.2f)",
			rep.Verdict, rep.ReductionPct, rep.FailuresPerDayBefore, rep.FailuresPerDayAfter)
	}
}

// ---- Unchanged 场景：失败率基本持平 ----

func TestComputeEffectiveness_Unchanged(t *testing.T) {
	c := newEffFixture(t)
	cutoff := time.Now().Add(-7 * 24 * time.Hour)

	// baseline 7d × 2/d = 14 次
	for d := 1; d <= 7; d++ {
		for i := 0; i < 2; i++ {
			seedOutcome(t, c, "x", "s",
				cutoff.AddDate(0, 0, -d).Add(time.Duration(i)*time.Hour), OutcomeFailure)
		}
	}
	// after 7d × 2/d = 14 次
	for d := 0; d < 7; d++ {
		for i := 0; i < 2; i++ {
			seedOutcome(t, c, "x", "s",
				cutoff.AddDate(0, 0, d).Add(time.Duration(i)*time.Hour), OutcomeFailure)
		}
	}
	rep, _ := ComputeEffectiveness(context.Background(), c, &Lesson{
		ID: "l", CreatedAt: cutoff, SkillPattern: "x",
	}, 7)
	if rep.Verdict != VerdictUnchanged {
		t.Errorf("want unchanged, got %q (red=%.1f%%)", rep.Verdict, rep.ReductionPct)
	}
}

// ---- Inconclusive：baseline 样本太少 ----

func TestComputeEffectiveness_InconclusiveSmallBaseline(t *testing.T) {
	c := newEffFixture(t)
	cutoff := time.Now().Add(-2 * 24 * time.Hour)
	// baseline 只 2 次失败
	for i := 0; i < 2; i++ {
		seedOutcome(t, c, "x", "s", cutoff.AddDate(0, 0, -1).Add(time.Duration(i)*time.Hour), OutcomeFailure)
	}
	rep, _ := ComputeEffectiveness(context.Background(), c, &Lesson{
		ID: "l", CreatedAt: cutoff, SkillPattern: "x",
	}, 7)
	if rep.Verdict != VerdictInconclusive {
		t.Errorf("want inconclusive, got %q", rep.Verdict)
	}
}

// ---- TooRecent：lesson 太新 ----

func TestComputeEffectiveness_TooRecent(t *testing.T) {
	c := newEffFixture(t)
	cutoff := time.Now().Add(-30 * time.Minute) // 半小时前
	// 足够的 baseline
	for d := 1; d <= 7; d++ {
		for i := 0; i < 2; i++ {
			seedOutcome(t, c, "x", "s",
				cutoff.AddDate(0, 0, -d).Add(time.Duration(i)*time.Hour), OutcomeFailure)
		}
	}
	rep, _ := ComputeEffectiveness(context.Background(), c, &Lesson{
		ID: "l", CreatedAt: cutoff, SkillPattern: "x",
	}, 7)
	if rep.Verdict != VerdictTooRecent {
		t.Errorf("want too_recent, got %q (after_days=%d)", rep.Verdict, rep.AfterDays)
	}
}

// ---- ArgsSignature 精确过滤 ----

func TestComputeEffectiveness_ArgsSignatureFilters(t *testing.T) {
	c := newEffFixture(t)
	cutoff := time.Now().Add(-3 * 24 * time.Hour)

	// baseline 里两种 sig 各 4 次（共 8 次）
	for d := 1; d <= 7; d++ {
		seedOutcome(t, c, "x", "target-sig", cutoff.AddDate(0, 0, -d), OutcomeFailure)
		seedOutcome(t, c, "x", "other-sig", cutoff.AddDate(0, 0, -d), OutcomeFailure)
	}
	// 不带 ArgsSignature 过滤 → 计 14 次（7 天 × 2 sig）
	rep1, _ := ComputeEffectiveness(context.Background(), c, &Lesson{
		ID: "l", CreatedAt: cutoff, SkillPattern: "x",
	}, 7)
	if rep1.FailureCountBefore != 14 {
		t.Errorf("without sig filter want 14, got %d", rep1.FailureCountBefore)
	}
	// 带 ArgsSignature 过滤 → 仅 target-sig 7 次
	rep2, _ := ComputeEffectiveness(context.Background(), c, &Lesson{
		ID: "l", CreatedAt: cutoff, SkillPattern: "x", ArgsSignature: "target-sig",
	}, 7)
	if rep2.FailureCountBefore != 7 {
		t.Errorf("with sig filter want 7, got %d", rep2.FailureCountBefore)
	}
}

// ---- glob skill pattern ----

func TestComputeEffectiveness_GlobMatchesMultipleSkills(t *testing.T) {
	c := newEffFixture(t)
	cutoff := time.Now().Add(-3 * 24 * time.Hour)
	for d := 1; d <= 7; d++ {
		seedOutcome(t, c, "helm_upgrade", "s", cutoff.AddDate(0, 0, -d), OutcomeFailure)
		seedOutcome(t, c, "helm_rollback", "s", cutoff.AddDate(0, 0, -d), OutcomeFailure)
		seedOutcome(t, c, "kubectl_scale", "s", cutoff.AddDate(0, 0, -d), OutcomeFailure) // 不应被计
	}
	rep, _ := ComputeEffectiveness(context.Background(), c, &Lesson{
		ID: "l", CreatedAt: cutoff, SkillPattern: "helm_*",
	}, 7)
	if rep.FailureCountBefore != 14 {
		t.Errorf("glob helm_* should match helm_upgrade + helm_rollback = 14, got %d", rep.FailureCountBefore)
	}
}

// ---- Success 计数 ----

func TestComputeEffectiveness_TracksSuccess(t *testing.T) {
	c := newEffFixture(t)
	cutoff := time.Now().Add(-2 * 24 * time.Hour)

	// baseline：4 失败 + 5 成功
	for d := 1; d <= 7; d++ {
		for i := 0; i < 4; i++ {
			seedOutcome(t, c, "x", "s", cutoff.AddDate(0, 0, -d).Add(time.Duration(i)*time.Hour), OutcomeFailure)
		}
	}
	for d := 1; d <= 5; d++ {
		seedOutcome(t, c, "x", "s", cutoff.AddDate(0, 0, -d).Add(12*time.Hour), OutcomeSuccess)
	}
	// after：1 失败 + 10 成功
	seedOutcome(t, c, "x", "s", cutoff.Add(time.Hour), OutcomeFailure)
	for i := 0; i < 10; i++ {
		seedOutcome(t, c, "x", "s", cutoff.Add(time.Duration(i+2)*time.Hour), OutcomeSuccess)
	}
	rep, _ := ComputeEffectiveness(context.Background(), c, &Lesson{
		ID: "l", CreatedAt: cutoff, SkillPattern: "x",
	}, 7)
	if rep.SuccessCountBefore != 5 || rep.SuccessCountAfter != 10 {
		t.Errorf("success tracking wrong: before=%d after=%d", rep.SuccessCountBefore, rep.SuccessCountAfter)
	}
}
