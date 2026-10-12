// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package agent

import (
	"strings"
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
)

func TestCompactionPolicyDisabled(t *testing.T) {
	p := CompactionPolicy{}
	if p.Enabled() {
		t.Error("zero policy should be disabled")
	}
	d := p.Decide(1_000_000)
	if d.ShouldCompact {
		t.Error("disabled policy should never compact")
	}
}

func TestCompactionPolicyBelowThreshold(t *testing.T) {
	p := DefaultCompactionPolicy()
	d := p.Decide(1000)
	if d.ShouldCompact {
		t.Errorf("should not compact at 1k tokens with 64k window, got %+v", d)
	}
	if d.ThresholdTokens == 0 {
		t.Error("threshold should be computed")
	}
}

func TestCompactionPolicyAtThreshold(t *testing.T) {
	p := CompactionPolicy{MaxContextTokens: 1000, Threshold: 0.5}
	d := p.Decide(500)
	if !d.ShouldCompact {
		t.Errorf("should compact at exact threshold, got %+v", d)
	}
}

func TestCompactionPolicyAboveThreshold(t *testing.T) {
	p := CompactionPolicy{MaxContextTokens: 1000, Threshold: 0.75}
	d := p.Decide(900)
	if !d.ShouldCompact {
		t.Errorf("should compact above threshold, got %+v", d)
	}
	if d.Reason == "" {
		t.Error("reason should be populated when compacting")
	}
}

func TestDefaultPolicyEnabled(t *testing.T) {
	p := DefaultCompactionPolicy()
	if !p.Enabled() {
		t.Error("default policy should be enabled")
	}
}

func TestEmitDecisionNilRecorderNoCrash(t *testing.T) {
	// 空 recorder 路径不应该 panic
	d := Decision{ShouldCompact: false, EstimatedTokens: 100}
	EmitDecision(nil, nil, d)
}

// ---------- Compact() 行为测试 ----------

func TestCompactNoOpWhenSmall(t *testing.T) {
	contents := []any{"hello world"}
	out, r := Compact(contents, 10000)
	if len(out) != 1 {
		t.Errorf("expected 1 item, got %d", len(out))
	}
	if r.ItemsTouched != 0 {
		t.Errorf("expected no touches, got %d", r.ItemsTouched)
	}
	if r.BeforeTokens != r.AfterTokens {
		t.Errorf("tokens shouldn't change, got %d → %d", r.BeforeTokens, r.AfterTokens)
	}
}

func TestCompactTruncatesLargeToolResult(t *testing.T) {
	bigOutput := strings.Repeat("ABCDEFGH", 5000) // 40k chars ≈ 10k tokens
	contents := []any{
		gollm.FunctionCallResult{
			ID:     "1",
			Name:   "bash",
			Result: map[string]any{"output": bigOutput},
		},
	}
	out, r := Compact(contents, 500)
	if r.AfterTokens > 500 {
		t.Errorf("expected after_tokens <= 500, got %d", r.AfterTokens)
	}
	if r.ItemsTouched == 0 {
		t.Error("expected at least one truncation")
	}
	// 不删除条目
	if len(out) != 1 {
		t.Errorf("expected 1 item preserved, got %d", len(out))
	}
	// FunctionCallResult ID 必须保留
	fcr := out[0].(gollm.FunctionCallResult)
	if fcr.ID != "1" {
		t.Errorf("ID should be preserved, got %q", fcr.ID)
	}
	if !strings.Contains(fcr.Result["output"].(string), truncateMarker) {
		t.Error("expected truncate marker in output")
	}
	// 头部应保留可识别字符
	if !strings.HasPrefix(fcr.Result["output"].(string), "ABCD") {
		t.Error("expected head to be preserved")
	}
}

func TestCompactPreservesShortFields(t *testing.T) {
	short := "small output"
	big := strings.Repeat("X", 10000)
	contents := []any{
		gollm.FunctionCallResult{
			ID:     "small",
			Name:   "stat",
			Result: map[string]any{"output": short},
		},
		gollm.FunctionCallResult{
			ID:     "big",
			Name:   "log_dump",
			Result: map[string]any{"output": big},
		},
	}
	out, _ := Compact(contents, 200)
	// small 不应被剪
	smallFCR := out[0].(gollm.FunctionCallResult)
	if smallFCR.Result["output"].(string) != short {
		t.Errorf("small field should be untouched, got %q", smallFCR.Result["output"])
	}
	// big 必须被剪
	bigFCR := out[1].(gollm.FunctionCallResult)
	if !strings.Contains(bigFCR.Result["output"].(string), truncateMarker) {
		t.Error("big field should be truncated")
	}
}

func TestCompactDoesNotMutateInput(t *testing.T) {
	bigOutput := strings.Repeat("Z", 10000)
	original := gollm.FunctionCallResult{
		ID:     "1",
		Name:   "bash",
		Result: map[string]any{"output": bigOutput},
	}
	contents := []any{original}
	_, _ = Compact(contents, 100)
	// 原 result 不应被改写
	if original.Result["output"].(string) != bigOutput {
		t.Error("Compact should not mutate caller's data")
	}
}

func TestTruncateStringShortReturnsAsIs(t *testing.T) {
	s := "short string"
	if got := truncateString(s); got != s {
		t.Errorf("expected unchanged, got %q", got)
	}
}

func TestEmitCompactionReportNilRecorderNoCrash(t *testing.T) {
	r := CompactionReport{BeforeTokens: 100, AfterTokens: 50, ItemsTouched: 1}
	EmitCompactionReport(nil, nil, r)
}

func TestDefaultPolicyHasSensibleGuards(t *testing.T) {
	p := DefaultCompactionPolicy()
	if p.PreservePrefixItems != 1 {
		t.Errorf("default PreservePrefixItems should be 1, got %d", p.PreservePrefixItems)
	}
	if p.CompactRatio <= 0 || p.CompactRatio > 1 {
		t.Errorf("default CompactRatio should be in (0,1], got %f", p.CompactRatio)
	}
}

// TestCompactWithPrefix_ProtectsHead 保护前缀里就算有大字段也不剪。
func TestCompactWithPrefix_ProtectsHead(t *testing.T) {
	bigOutput := strings.Repeat("HEAD", 5000) // 头部条目大字段
	tailOutput := strings.Repeat("TAIL", 5000)
	contents := []any{
		gollm.FunctionCallResult{
			ID:     "head",
			Name:   "bootstrap",
			Result: map[string]any{"output": bigOutput},
		},
		gollm.FunctionCallResult{
			ID:     "tail",
			Name:   "bash",
			Result: map[string]any{"output": tailOutput},
		},
	}
	out, r := CompactWithPrefix(contents, 200, 1)
	headFCR := out[0].(gollm.FunctionCallResult)
	if headFCR.Result["output"].(string) != bigOutput {
		t.Error("head item must not be truncated when in preserve prefix")
	}
	tailFCR := out[1].(gollm.FunctionCallResult)
	if !strings.Contains(tailFCR.Result["output"].(string), truncateMarker) {
		t.Error("tail item should still be truncated")
	}
	if r.Stalled {
		t.Error("should not stall — tail was compactable")
	}
}

// TestCompactWithPrefix_StalledWhenAllProtected 全部条目都在保护区里 → Stalled。
func TestCompactWithPrefix_StalledWhenAllProtected(t *testing.T) {
	bigOutput := strings.Repeat("BIG", 5000)
	contents := []any{
		gollm.FunctionCallResult{
			ID:     "1",
			Name:   "a",
			Result: map[string]any{"output": bigOutput},
		},
		gollm.FunctionCallResult{
			ID:     "2",
			Name:   "b",
			Result: map[string]any{"output": bigOutput},
		},
	}
	_, r := CompactWithPrefix(contents, 100, 5) // 保护数 > 长度
	if !r.Stalled {
		t.Errorf("expected Stalled=true when all items protected, got %+v", r)
	}
	if r.ItemsTouched != 0 {
		t.Errorf("expected 0 touches, got %d", r.ItemsTouched)
	}
}

// TestCompactWithPrefix_StalledWhenOnlyShortFields 全部字段都已经短 → Stalled。
func TestCompactWithPrefix_StalledWhenOnlyShortFields(t *testing.T) {
	// 用一个 string 条目（不是 FCR），Compact 不会动它
	contents := []any{strings.Repeat("Q", 10000)}
	_, r := CompactWithPrefix(contents, 100, 0)
	if !r.Stalled {
		t.Errorf("expected Stalled=true when no FCR fields exist, got %+v", r)
	}
}

// TestCompactWithPrefix_NegativePrefixTreatedAsZero 防御负数。
func TestCompactWithPrefix_NegativePrefixTreatedAsZero(t *testing.T) {
	bigOutput := strings.Repeat("X", 10000)
	contents := []any{
		gollm.FunctionCallResult{
			ID:     "1",
			Name:   "a",
			Result: map[string]any{"output": bigOutput},
		},
	}
	out, r := CompactWithPrefix(contents, 100, -5)
	if r.ItemsTouched == 0 {
		t.Error("negative prefix should not block compaction")
	}
	fcr := out[0].(gollm.FunctionCallResult)
	if !strings.Contains(fcr.Result["output"].(string), truncateMarker) {
		t.Error("expected truncation marker after compaction")
	}
}
