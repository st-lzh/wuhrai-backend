package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ui"
)

func TestBatchFanoutResultIsReturnedToModelForSummary(t *testing.T) {
	chat := &scriptedBatchChat{responses: []gollm.ChatResponse{
		batchTestResponse{parts: []gollm.Part{batchTestPart{calls: []gollm.FunctionCall{{
			ID:   "call-1",
			Name: tools.HostFanoutToolName,
			Arguments: map[string]any{
				"command":  "hostname",
				"selector": "",
			},
		}}}}},
		batchTestResponse{parts: []gollm.Part{batchTestPart{text: "统一总结、异常分析和后续建议"}}},
	}}

	toolSet := tools.NewTools()
	toolSet.RegisterTool(batchSummaryTool{})
	conversation := &Conversation{
		LLM:              &scriptedBatchClient{chat: chat},
		Model:            "test-model",
		MaxIterations:    3,
		SkipPermissions:  true,
		Tools:            toolSet,
		BatchMode:        true,
		BatchTargetCount: 2,
		Recorder:         noopBatchRecorder{},
		RemoveWorkDir:    true,
	}
	doc := ui.NewDocument()
	if err := conversation.Init(context.Background(), doc); err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer conversation.Close()

	if err := conversation.RunOneRound(context.Background(), "检查两台主机"); err != nil {
		t.Fatalf("RunOneRound() error = %v", err)
	}
	if len(chat.requests) != 2 {
		t.Fatalf("模型调用次数 = %d，期望 2（生成命令一次 + 统一总结一次）", len(chat.requests))
	}
	if len(chat.requests[1]) != 1 {
		t.Fatalf("第二次模型请求内容数 = %d，期望 1", len(chat.requests[1]))
	}
	result, ok := chat.requests[1][0].(gollm.FunctionCallResult)
	if !ok {
		t.Fatalf("第二次模型请求类型 = %T，期望 gollm.FunctionCallResult", chat.requests[1][0])
	}
	if result.Name != tools.HostFanoutToolName {
		t.Fatalf("结果工具名 = %q，期望 %q", result.Name, tools.HostFanoutToolName)
	}
	results, ok := result.Result["results"].([]any)
	if !ok || len(results) != 2 {
		t.Fatalf("送回模型的主机结果 = %#v，期望包含 2 台", result.Result["results"])
	}
}

func TestToolUseShimStillPublishesExecutionResultToDocument(t *testing.T) {
	chat := &scriptedBatchChat{responses: []gollm.ChatResponse{
		batchTestResponse{parts: []gollm.Part{batchTestPart{calls: []gollm.FunctionCall{{
			ID:   "call-shim",
			Name: tools.HostFanoutToolName,
			Arguments: map[string]any{
				"command":  "hostname",
				"selector": "",
			},
		}}}}},
		batchTestResponse{parts: []gollm.Part{batchTestPart{text: "执行结果总结"}}},
	}}

	toolSet := tools.NewTools()
	toolSet.RegisterTool(batchSummaryTool{})
	conversation := &Conversation{
		LLM:               &scriptedBatchClient{chat: chat},
		Model:             "test-model",
		MaxIterations:     3,
		SkipPermissions:   true,
		EnableToolUseShim: true,
		Tools:             toolSet,
		Recorder:          noopBatchRecorder{},
		RemoveWorkDir:     true,
	}
	doc := ui.NewDocument()
	if err := conversation.Init(context.Background(), doc); err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer conversation.Close()

	if err := conversation.RunOneRound(context.Background(), "检查主机名"); err != nil {
		t.Fatalf("RunOneRound() error = %v", err)
	}

	var executionBlock *ui.FunctionCallRequestBlock
	for _, block := range doc.Blocks() {
		if candidate, ok := block.(*ui.FunctionCallRequestBlock); ok {
			executionBlock = candidate
			break
		}
	}
	if executionBlock == nil {
		t.Fatal("执行文档缺少 FunctionCallRequestBlock")
	}
	if executionBlock.Result() == nil {
		t.Fatal("EnableToolUseShim=true 时仍必须把真实工具结果写入执行文档")
	}
	if len(chat.requests) != 2 {
		t.Fatalf("模型调用次数 = %d，期望 2", len(chat.requests))
	}
	if _, ok := chat.requests[1][0].(string); !ok {
		t.Fatalf("shim 结果送回模型的类型 = %T，期望 string", chat.requests[1][0])
	}
}

type batchSummaryTool struct{}

func (batchSummaryTool) Name() string        { return tools.HostFanoutToolName }
func (batchSummaryTool) Description() string { return "test batch fan-out" }
func (batchSummaryTool) FunctionDefinition() *gollm.FunctionDefinition {
	return tools.NewHostFanoutTool().FunctionDefinition()
}
func (batchSummaryTool) IsInteractive(map[string]any) (bool, error)  { return false, nil }
func (batchSummaryTool) CheckModifiesResource(map[string]any) string { return "no" }
func (batchSummaryTool) Run(context.Context, map[string]any) (any, error) {
	return &tools.HostFanoutResult{
		Command: "hostname",
		Status:  "completed",
		Summary: tools.HostFanoutSummary{Total: 2, Success: 1, Failed: 1},
		Results: []tools.HostFanoutHostEntry{
			{Host: "prod-1", IP: "10.0.0.1", ExitCode: 0, Stdout: "host-1\n"},
			{Host: "prod-2", IP: "10.0.0.2", ExitCode: 1, Stderr: "connection failed"},
		},
	}, nil
}

type scriptedBatchClient struct{ chat *scriptedBatchChat }

func (c *scriptedBatchClient) StartChat(string, string) gollm.Chat { return c.chat }
func (*scriptedBatchClient) GenerateCompletion(context.Context, *gollm.CompletionRequest) (gollm.CompletionResponse, error) {
	return nil, errors.New("not implemented")
}
func (*scriptedBatchClient) SetResponseSchema(*gollm.Schema) error        { return nil }
func (*scriptedBatchClient) ListModels(context.Context) ([]string, error) { return nil, nil }
func (*scriptedBatchClient) Close() error                                 { return nil }

type scriptedBatchChat struct {
	responses []gollm.ChatResponse
	requests  [][]any
}

func (c *scriptedBatchChat) Send(_ context.Context, contents ...any) (gollm.ChatResponse, error) {
	c.requests = append(c.requests, contents)
	index := len(c.requests) - 1
	if index >= len(c.responses) {
		return nil, fmt.Errorf("unexpected model call %d", index+1)
	}
	return c.responses[index], nil
}
func (*scriptedBatchChat) SendStreaming(context.Context, ...any) (gollm.ChatResponseIterator, error) {
	return nil, errors.New("not implemented")
}
func (*scriptedBatchChat) SetFunctionDefinitions([]*gollm.FunctionDefinition) error { return nil }
func (*scriptedBatchChat) IsRetryableError(error) bool                              { return false }

type batchTestResponse struct{ parts []gollm.Part }

func (batchTestResponse) UsageMetadata() any { return nil }
func (r batchTestResponse) Candidates() []gollm.Candidate {
	return []gollm.Candidate{batchTestCandidate{parts: r.parts}}
}

type batchTestCandidate struct{ parts []gollm.Part }

func (c batchTestCandidate) String() string      { return "batch-test-candidate" }
func (c batchTestCandidate) Parts() []gollm.Part { return c.parts }

type batchTestPart struct {
	text  string
	calls []gollm.FunctionCall
}

func (p batchTestPart) AsText() (string, bool) { return p.text, p.text != "" }
func (p batchTestPart) AsFunctionCalls() ([]gollm.FunctionCall, bool) {
	return p.calls, len(p.calls) > 0
}

type noopBatchRecorder struct{}

func (noopBatchRecorder) Write(context.Context, *journal.Event) error { return nil }
func (noopBatchRecorder) Close() error                                { return nil }
