// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
)

// fakeLLM 仅实现 GenerateCompletion，其它方法返回 nil/error。
// 这是 delegate 唯一用到的接口。
type fakeLLM struct {
	respText string
	err      error
	gotModel string
	gotPrompt string
}

func (f *fakeLLM) Close() error { return nil }
func (f *fakeLLM) StartChat(systemPrompt, model string) gollm.Chat { return nil }
func (f *fakeLLM) SetResponseSchema(schema *gollm.Schema) error    { return nil }
func (f *fakeLLM) ListModels(ctx context.Context) ([]string, error) {
	return nil, errors.New("not implemented")
}
func (f *fakeLLM) GenerateCompletion(ctx context.Context, req *gollm.CompletionRequest) (gollm.CompletionResponse, error) {
	f.gotModel = req.Model
	f.gotPrompt = req.Prompt
	if f.err != nil {
		return nil, f.err
	}
	return &fakeCompletionResp{text: f.respText}, nil
}

type fakeCompletionResp struct{ text string }

func (r *fakeCompletionResp) Response() string  { return r.text }
func (r *fakeCompletionResp) UsageMetadata() any { return nil }

func TestDelegateBasicAnswer(t *testing.T) {
	llm := &fakeLLM{respText: "OOMKilled at 14:23, memory limit 256Mi exceeded"}
	tool := NewDelegateTool(llm, "test-model", nil)

	bigInput := strings.Repeat("kubectl describe output line\n", 500)
	out, err := tool.Run(context.Background(), map[string]any{
		"input":    bigInput,
		"question": "What killed the pod?",
	})
	if err != nil {
		t.Fatalf("Run err: %v", err)
	}
	m := out.(map[string]any)
	if !strings.Contains(m["answer"].(string), "OOMKilled") {
		t.Errorf("expected OOMKilled in answer, got %q", m["answer"])
	}
	if m["input_tokens_est"].(int) <= m["answer_tokens_est"].(int) {
		t.Errorf("delegate should reduce tokens; in=%v out=%v",
			m["input_tokens_est"], m["answer_tokens_est"])
	}
	if !strings.Contains(llm.gotPrompt, "What killed the pod?") {
		t.Errorf("question should appear in sub-agent prompt")
	}
	if !strings.Contains(llm.gotPrompt, bigInput) {
		t.Errorf("input should appear in sub-agent prompt")
	}
	if llm.gotModel != "test-model" {
		t.Errorf("expected model 'test-model', got %q", llm.gotModel)
	}
}

func TestDelegateRequiresFields(t *testing.T) {
	llm := &fakeLLM{}
	tool := NewDelegateTool(llm, "m", nil)

	out, _ := tool.Run(context.Background(), map[string]any{"input": "x"})
	m := out.(map[string]any)
	if m["error"] == nil {
		t.Error("expected error when question missing")
	}

	out, _ = tool.Run(context.Background(), map[string]any{"question": "x"})
	m = out.(map[string]any)
	if m["error"] == nil {
		t.Error("expected error when input missing")
	}
}

func TestDelegateNilLLM(t *testing.T) {
	tool := NewDelegateTool(nil, "m", nil)
	out, _ := tool.Run(context.Background(), map[string]any{
		"input": "x", "question": "y",
	})
	m := out.(map[string]any)
	if m["error"] == nil {
		t.Error("expected error when LLM is nil")
	}
}

func TestDelegateLLMError(t *testing.T) {
	llm := &fakeLLM{err: errors.New("upstream 500")}
	tool := NewDelegateTool(llm, "m", nil)
	out, _ := tool.Run(context.Background(), map[string]any{
		"input": "x", "question": "y",
	})
	m := out.(map[string]any)
	if m["error"] == nil {
		t.Error("expected error to be surfaced")
	}
	if !strings.Contains(m["error"].(string), "upstream 500") {
		t.Errorf("expected upstream error, got %q", m["error"])
	}
}

func TestDelegateHardCap(t *testing.T) {
	// 子 agent 不遵守上限时主 agent 兜底硬截断
	long := strings.Repeat("X", 5000)
	llm := &fakeLLM{respText: long}
	tool := NewDelegateTool(llm, "m", nil)

	out, _ := tool.Run(context.Background(), map[string]any{
		"input": "x", "question": "y", "max_chars": 100,
	})
	m := out.(map[string]any)
	answer := m["answer"].(string)
	if len(answer) > 200 { // 100 + marker
		t.Errorf("expected hard-cut to ~100 chars, got %d", len(answer))
	}
	if !strings.Contains(answer, "hard-cut") {
		t.Errorf("expected hard-cut marker, got %q", answer)
	}
}

func TestDelegateInterfaceConformance(t *testing.T) {
	// 编译期保证 DelegateTool 实现了 tools.Tool 接口（通过 FunctionDefinition 等方法）
	tool := NewDelegateTool(&fakeLLM{}, "m", nil)
	if tool.Name() != "delegate" {
		t.Errorf("Name should be 'delegate', got %q", tool.Name())
	}
	if tool.FunctionDefinition() == nil {
		t.Error("FunctionDefinition should not be nil")
	}
	if interactive, _ := tool.IsInteractive(nil); interactive {
		t.Error("delegate should not be interactive")
	}
	if tool.CheckModifiesResource(nil) != "no" {
		t.Error("delegate should not modify resources")
	}
}
