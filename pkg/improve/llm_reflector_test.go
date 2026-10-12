// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package improve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
)

// ---- fakeClient：实现 gollm.Client，可控返回 ----

type fakeClient struct {
	// 每次 GenerateCompletion 按顺序消费这些响应
	responses []string
	errs      []error
	calls     int
}

func (c *fakeClient) StartChat(systemPrompt, model string) gollm.Chat { return nil }
func (c *fakeClient) SetResponseSchema(schema *gollm.Schema) error    { return nil }
func (c *fakeClient) ListModels(ctx context.Context) ([]string, error) {
	return []string{"fake-model"}, nil
}
func (c *fakeClient) Close() error { return nil }

func (c *fakeClient) GenerateCompletion(ctx context.Context, req *gollm.CompletionRequest) (gollm.CompletionResponse, error) {
	idx := c.calls
	c.calls++
	if idx < len(c.errs) && c.errs[idx] != nil {
		return nil, c.errs[idx]
	}
	if idx >= len(c.responses) {
		return nil, fmt.Errorf("fakeClient: no more responses (call %d)", idx)
	}
	return &fakeResp{text: c.responses[idx]}, nil
}

type fakeResp struct{ text string }

func (r *fakeResp) Response() string  { return r.text }
func (r *fakeResp) UsageMetadata() any { return nil }

var _ gollm.Client = (*fakeClient)(nil)
var _ io.Closer = (*fakeClient)(nil)

// ---- parseLLMLessonJSON ----

func TestParseLLMLessonJSON_PlainJSON(t *testing.T) {
	raw := `{"text":"abc","severity":"warn","trigger":"x"}`
	got, err := parseLLMLessonJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "abc" || got.Severity != "warn" || got.Trigger != "x" {
		t.Errorf("bad parse: %+v", got)
	}
}

func TestParseLLMLessonJSON_StripsMarkdownFence(t *testing.T) {
	raw := "```json\n{\"text\":\"hello\",\"severity\":\"critical\",\"trigger\":\"t\"}\n```"
	got, err := parseLLMLessonJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "hello" || got.Severity != "critical" {
		t.Errorf("bad strip: %+v", got)
	}
}

func TestParseLLMLessonJSON_ExtractsFromExtraText(t *testing.T) {
	raw := `这是 LLM 啰嗦的前言。{"text":"y","severity":"info","trigger":"z"} 这是结尾。`
	got, err := parseLLMLessonJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "y" {
		t.Errorf("got %+v", got)
	}
}

func TestParseLLMLessonJSON_EmptyTextRejected(t *testing.T) {
	raw := `{"text":"","severity":"info","trigger":"z"}`
	if _, err := parseLLMLessonJSON(raw); err == nil {
		t.Error("expected error on empty text")
	}
}

func TestParseLLMLessonJSON_MalformedRejected(t *testing.T) {
	if _, err := parseLLMLessonJSON("{not json}"); err == nil {
		t.Error("expected error on malformed json")
	}
}

// ---- LLMReflector core ----

func TestLLMReflector_HappyPath(t *testing.T) {
	fc := &fakeClient{
		responses: []string{
			`{"text":"避免 latest tag, 用 immutable digest","severity":"warn","trigger":"kubectl_set_image 同 image 反复 ImagePullBackOff"}`,
		},
	}
	r := &LLMReflector{Client: fc, Model: "fake-model", MinFailures: 2}
	o1 := &Outcome{SkillName: "kubectl_set_image", ArgsSignature: "sig1", ExitCode: 1, Status: OutcomeFailure, StderrTail: "ImagePullBackOff"}
	o2 := &Outcome{SkillName: "kubectl_set_image", ArgsSignature: "sig1", ExitCode: 1, Status: OutcomeFailure, StderrTail: "ImagePullBackOff"}

	props, err := r.Reflect(context.Background(), []*Outcome{o1, o2})
	if err != nil {
		t.Fatal(err)
	}
	if len(props) != 1 {
		t.Fatalf("want 1 prop, got %d", len(props))
	}
	p := props[0]
	if !strings.Contains(p.Text, "latest tag") {
		t.Errorf("expected LLM text, got %q", p.Text)
	}
	if p.Severity != LessonWarn {
		t.Errorf("want warn, got %q", p.Severity)
	}
	if p.SkillPattern != "kubectl_set_image" {
		t.Errorf("SkillPattern not filled: %q", p.SkillPattern)
	}
	if p.ArgsSignature != "sig1" {
		t.Errorf("ArgsSignature not filled: %q", p.ArgsSignature)
	}
	if len(p.EvidenceOutcomeIDs) != 2 {
		t.Errorf("EvidenceOutcomeIDs not filled")
	}
}

func TestLLMReflector_SkipsBelowThreshold(t *testing.T) {
	fc := &fakeClient{} // 不会被调
	r := &LLMReflector{Client: fc, Model: "fake-model", MinFailures: 3}
	o := &Outcome{SkillName: "x", ArgsSignature: "s", ExitCode: 1, Status: OutcomeFailure}
	props, _ := r.Reflect(context.Background(), []*Outcome{o, o})
	if len(props) != 0 {
		t.Errorf("want 0 props, got %d", len(props))
	}
	if fc.calls != 0 {
		t.Errorf("expected LLM not called, got %d calls", fc.calls)
	}
}

func TestLLMReflector_FallsBackOnLLMError(t *testing.T) {
	fc := &fakeClient{
		errs: []error{errors.New("LLM 5xx")},
	}
	deterministic := &DeterministicReflector{MinFailures: 2}
	r := &LLMReflector{Client: fc, Model: "fake-model", MinFailures: 2, Fallback: deterministic}

	o1 := &Outcome{SkillName: "helm_upgrade", ArgsSignature: "sig", ExitCode: 1, Status: OutcomeFailure, StderrTail: "deadline exceeded"}
	o2 := &Outcome{SkillName: "helm_upgrade", ArgsSignature: "sig", ExitCode: 1, Status: OutcomeFailure, StderrTail: "deadline exceeded"}

	props, err := r.Reflect(context.Background(), []*Outcome{o1, o2})
	if err != nil {
		t.Fatal(err)
	}
	if len(props) != 1 {
		t.Fatalf("expected fallback to produce 1 prop, got %d", len(props))
	}
	// 兜底 lesson 不含 LLM 的特征短语，但含 Deterministic 的模板特征
	if !strings.Contains(props[0].Text, "已失败 2 次") {
		t.Errorf("expected deterministic template, got %q", props[0].Text)
	}
}

func TestLLMReflector_FallsBackOnBadJSON(t *testing.T) {
	fc := &fakeClient{
		responses: []string{`这不是 JSON，完蛋了`},
	}
	r := &LLMReflector{
		Client:      fc,
		Model:       "fake-model",
		MinFailures: 2,
		Fallback:    &DeterministicReflector{MinFailures: 2},
	}
	o := &Outcome{SkillName: "x", ArgsSignature: "s", ExitCode: 1, Status: OutcomeFailure}
	props, _ := r.Reflect(context.Background(), []*Outcome{o, o})
	if len(props) != 1 {
		t.Fatalf("want 1 (fallback), got %d", len(props))
	}
}

func TestLLMReflector_NoFallbackDropsFailedGroup(t *testing.T) {
	fc := &fakeClient{
		errs: []error{errors.New("LLM err")},
	}
	r := &LLMReflector{Client: fc, Model: "fake-model", MinFailures: 2} // no fallback
	o := &Outcome{SkillName: "x", ArgsSignature: "s", ExitCode: 1, Status: OutcomeFailure}
	props, _ := r.Reflect(context.Background(), []*Outcome{o, o})
	if len(props) != 0 {
		t.Errorf("no fallback should drop failed group, got %d props", len(props))
	}
}

func TestLLMReflector_BadSeverityDefaultsWarn(t *testing.T) {
	fc := &fakeClient{
		responses: []string{`{"text":"x","severity":"BOGUS","trigger":"y"}`},
	}
	r := &LLMReflector{Client: fc, Model: "fake-model", MinFailures: 2}
	o := &Outcome{SkillName: "x", ArgsSignature: "s", ExitCode: 1, Status: OutcomeFailure}
	props, _ := r.Reflect(context.Background(), []*Outcome{o, o})
	if len(props) != 1 || props[0].Severity != LessonWarn {
		t.Errorf("BOGUS severity should default to warn, got %v", props)
	}
}

func TestLLMReflector_RejectsNilClient(t *testing.T) {
	r := &LLMReflector{Model: "m"}
	_, err := r.Reflect(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "nil Client") {
		t.Errorf("expected nil Client error, got %v", err)
	}
}

func TestLLMReflector_RejectsEmptyModel(t *testing.T) {
	r := &LLMReflector{Client: &fakeClient{}}
	_, err := r.Reflect(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "empty Model") {
		t.Errorf("expected empty Model error, got %v", err)
	}
}

func TestLLMReflector_MultipleGroupsOneFailsFallback(t *testing.T) {
	// 两个组：第一组 LLM 成功，第二组 LLM 失败走 fallback
	fc := &fakeClient{
		responses: []string{`{"text":"first ok","severity":"warn","trigger":"t1"}`, ""},
		errs:      []error{nil, errors.New("group 2 fails")},
	}
	r := &LLMReflector{
		Client:      fc,
		Model:       "fake-model",
		MinFailures: 2,
		Fallback:    &DeterministicReflector{MinFailures: 2},
	}
	mk := func(sig string) []*Outcome {
		return []*Outcome{
			{SkillName: "skill1", ArgsSignature: sig, ExitCode: 1, Status: OutcomeFailure},
			{SkillName: "skill1", ArgsSignature: sig, ExitCode: 1, Status: OutcomeFailure},
		}
	}
	all := append(mk("sigA"), mk("sigB")...)
	props, _ := r.Reflect(context.Background(), all)
	if len(props) != 2 {
		t.Fatalf("expected 2 props (LLM + fallback), got %d", len(props))
	}
	// 检查至少一条是 LLM 写的，一条是 fallback 模板写的
	gotLLM, gotFallback := false, false
	for _, p := range props {
		if strings.Contains(p.Text, "first ok") {
			gotLLM = true
		}
		if strings.Contains(p.Text, "已失败 2 次") {
			gotFallback = true
		}
	}
	if !gotLLM || !gotFallback {
		t.Errorf("expected both LLM and fallback, got: %+v", props)
	}
}
