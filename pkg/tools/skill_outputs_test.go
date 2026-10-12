// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"strings"
	"testing"
)

// --- validateOutputs ---

func TestValidateOutputs_Empty(t *testing.T) {
	got, err := validateOutputs("noop", nil)
	if err != nil {
		t.Fatalf("nil 应当无错: %v", err)
	}
	if got != nil {
		t.Errorf("nil 应当返回 nil，得到 %v", got)
	}
}

func TestValidateOutputs_DefaultsApplied(t *testing.T) {
	got, err := validateOutputs("t", []SkillOutput{{Name: "v"}})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if got[0].From != OutputFromStdout || got[0].Source != OutputSourceRaw || got[0].Type != OutputTypeString {
		t.Errorf("默认值未生效: %+v", got[0])
	}
}

func TestValidateOutputs_ExitCodeForcedInt(t *testing.T) {
	got, err := validateOutputs("t", []SkillOutput{{Name: "rc", From: OutputFromExitCode, Type: OutputTypeString}})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if got[0].Type != OutputTypeInteger {
		t.Errorf("exit_code 来源应强制 integer，得到 %q", got[0].Type)
	}
}

func TestValidateOutputs_BadName(t *testing.T) {
	_, err := validateOutputs("t", []SkillOutput{{Name: "1bad"}})
	if err == nil {
		t.Fatal("以数字开头应被拒绝")
	}
}

func TestValidateOutputs_DuplicateName(t *testing.T) {
	_, err := validateOutputs("t", []SkillOutput{{Name: "x"}, {Name: "x"}})
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复名称应被拒绝, got %v", err)
	}
}

func TestValidateOutputs_BadFrom(t *testing.T) {
	_, err := validateOutputs("t", []SkillOutput{{Name: "v", From: "stdin"}})
	if err == nil {
		t.Fatal("非法 from 应被拒绝")
	}
}

func TestValidateOutputs_LineNeedsIntPattern(t *testing.T) {
	if _, err := validateOutputs("t", []SkillOutput{{Name: "v", Source: OutputSourceLine}}); err == nil {
		t.Fatal("source=line 缺 pattern 应被拒绝")
	}
	if _, err := validateOutputs("t", []SkillOutput{{Name: "v", Source: OutputSourceLine, Pattern: "abc"}}); err == nil {
		t.Fatal("source=line 非整数 pattern 应被拒绝")
	}
	if _, err := validateOutputs("t", []SkillOutput{{Name: "v", Source: OutputSourceLine, Pattern: "2"}}); err != nil {
		t.Fatalf("source=line + 整数 pattern 应通过, got %v", err)
	}
}

func TestValidateOutputs_RegexCompiles(t *testing.T) {
	if _, err := validateOutputs("t", []SkillOutput{{Name: "v", Source: OutputSourceRegex, Pattern: "[bad"}}); err == nil {
		t.Fatal("非法正则应被拒绝")
	}
}

// --- applyOutputs (extraction + casting) ---

func TestApplyOutputs_RawString(t *testing.T) {
	result := &ExecResult{Stdout: "hello world\n"}
	outs, _ := validateOutputs("t", []SkillOutput{{Name: "greet"}})
	applyOutputs(result, outs)
	if result.Outputs["greet"] != "hello world" {
		t.Errorf("raw 应去掉尾换行, got %q", result.Outputs["greet"])
	}
}

func TestApplyOutputs_Line(t *testing.T) {
	result := &ExecResult{Stdout: "alpha\nbeta\ngamma\n"}
	outs, _ := validateOutputs("t", []SkillOutput{
		{Name: "first", Source: OutputSourceLine, Pattern: "1"},
		{Name: "last", Source: OutputSourceLine, Pattern: "-1"},
	})
	applyOutputs(result, outs)
	if result.Outputs["first"] != "alpha" {
		t.Errorf("first 行错: %v", result.Outputs["first"])
	}
	if result.Outputs["last"] != "gamma" {
		t.Errorf("last 行错: %v", result.Outputs["last"])
	}
}

func TestApplyOutputs_Regex(t *testing.T) {
	result := &ExecResult{Stdout: "release pod-abc-123 deployed at 2026-05-13"}
	outs, _ := validateOutputs("t", []SkillOutput{
		{Name: "pod", Source: OutputSourceRegex, Pattern: `pod-([a-z]+)-\d+`},
		{Name: "date", Source: OutputSourceRegex, Pattern: `\d{4}-\d{2}-\d{2}`},
	})
	applyOutputs(result, outs)
	if result.Outputs["pod"] != "abc" {
		t.Errorf("regex 捕获组应取 group 1, got %v", result.Outputs["pod"])
	}
	if result.Outputs["date"] != "2026-05-13" {
		t.Errorf("regex 无 group 应取整段, got %v", result.Outputs["date"])
	}
}

func TestApplyOutputs_JSONPath(t *testing.T) {
	result := &ExecResult{Stdout: `{"data":{"items":[{"name":"web-01"},{"name":"web-02"}]}}`}
	outs, _ := validateOutputs("t", []SkillOutput{
		{Name: "first_name", Source: OutputSourceJSON, Pattern: "data.items.0.name"},
		{Name: "count", Source: OutputSourceJSON, Pattern: "data.items.1.name"},
	})
	applyOutputs(result, outs)
	if result.Outputs["first_name"] != "web-01" {
		t.Errorf("JSON path 0 解析错: %v", result.Outputs["first_name"])
	}
	if result.Outputs["count"] != "web-02" {
		t.Errorf("JSON path 1 解析错: %v", result.Outputs["count"])
	}
}

func TestApplyOutputs_ExitCodeInt(t *testing.T) {
	result := &ExecResult{ExitCode: 42, Stdout: "ignored"}
	outs, _ := validateOutputs("t", []SkillOutput{{Name: "rc", From: OutputFromExitCode}})
	applyOutputs(result, outs)
	if got, ok := result.Outputs["rc"].(int); !ok || got != 42 {
		t.Errorf("exit_code 抽取错: %v (type %T)", result.Outputs["rc"], result.Outputs["rc"])
	}
}

func TestApplyOutputs_CastInteger(t *testing.T) {
	result := &ExecResult{Stdout: "  17\n"}
	outs, _ := validateOutputs("t", []SkillOutput{{Name: "count", Type: OutputTypeInteger}})
	applyOutputs(result, outs)
	got, ok := result.Outputs["count"].(int)
	if !ok || got != 17 {
		t.Errorf("integer 类型转换错: %v (type %T)", result.Outputs["count"], result.Outputs["count"])
	}
}

func TestApplyOutputs_CastNumber(t *testing.T) {
	result := &ExecResult{Stdout: "3.14\n"}
	outs, _ := validateOutputs("t", []SkillOutput{{Name: "pi", Type: OutputTypeNumber}})
	applyOutputs(result, outs)
	got, ok := result.Outputs["pi"].(float64)
	if !ok || got != 3.14 {
		t.Errorf("number 类型转换错: %v", result.Outputs["pi"])
	}
}

func TestApplyOutputs_CastBool(t *testing.T) {
	result := &ExecResult{Stdout: "true"}
	outs, _ := validateOutputs("t", []SkillOutput{{Name: "ready", Type: OutputTypeBoolean}})
	applyOutputs(result, outs)
	got, ok := result.Outputs["ready"].(bool)
	if !ok || !got {
		t.Errorf("boolean 转换错: %v", result.Outputs["ready"])
	}
}

func TestApplyOutputs_DefaultOnMiss(t *testing.T) {
	result := &ExecResult{Stdout: ""}
	outs, _ := validateOutputs("t", []SkillOutput{{Name: "v", Default: "fallback"}})
	applyOutputs(result, outs)
	if result.Outputs["v"] != "fallback" {
		t.Errorf("missing 应走 default, got %v", result.Outputs["v"])
	}
}

func TestApplyOutputs_DefaultOnCastFail(t *testing.T) {
	result := &ExecResult{Stdout: "not-a-number"}
	outs, _ := validateOutputs("t", []SkillOutput{{Name: "v", Type: OutputTypeInteger, Default: -1}})
	applyOutputs(result, outs)
	got, ok := result.Outputs["v"].(int)
	if !ok || got != -1 {
		t.Errorf("转换失败应走 default, got %v", result.Outputs["v"])
	}
}

func TestApplyOutputs_StderrSource(t *testing.T) {
	result := &ExecResult{Stderr: "Error: pod web-01 not ready\n"}
	outs, _ := validateOutputs("t", []SkillOutput{
		{Name: "err", From: OutputFromStderr, Source: OutputSourceRegex, Pattern: `pod (\S+) not ready`},
	})
	applyOutputs(result, outs)
	if result.Outputs["err"] != "web-01" {
		t.Errorf("stderr 抽取错: %v", result.Outputs["err"])
	}
}

func TestApplyOutputs_NoOutputsKeepsResultClean(t *testing.T) {
	result := &ExecResult{Stdout: "anything"}
	applyOutputs(result, nil)
	if result.Outputs != nil {
		t.Errorf("无 Outputs 声明时不应触碰 result.Outputs, got %v", result.Outputs)
	}
}
