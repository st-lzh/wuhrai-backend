// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://github.com/st-lzh/kubelet-wuhrai/blob/main/LICENSE
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// This software is based on kubectl-ai by Google Cloud Platform:
// https://github.com/GoogleCloudPlatform/kubectl-ai

package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/approval"
	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"github.com/st-lzh/kubelet-wuhrai/pkg/metrics"
	"github.com/st-lzh/kubelet-wuhrai/pkg/security"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ssh"
	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
	"github.com/st-lzh/kubelet-wuhrai/pkg/ui"
	"k8s.io/klog/v2"
)

//go:embed systemprompt_template_default.txt
var defaultSystemPromptTemplate string

type Conversation struct {
	LLM gollm.Client

	// PromptTemplateFile allows specifying a custom template file
	PromptTemplateFile string
	// ExtraPromptPaths allows specifying additional prompt templates
	// to be combined with PromptTemplateFile
	ExtraPromptPaths []string
	Model            string

	RemoveWorkDir bool

	MaxIterations int

	// Kubeconfig is the path to the kubeconfig file.
	Kubeconfig string

	SkipPermissions bool

	// RequireApproval indicates whether to require user approval before executing commands
	RequireApproval bool

	Tools tools.Tools

	EnableToolUseShim bool

	// MCPClientEnabled indicates whether MCP client mode is enabled
	MCPClientEnabled bool

	// StreamingOutput enables streaming output for AI responses
	StreamingOutput bool

	// HostConfig SSH 远程主机配置（nil 表示本地执行）
	HostConfig *ssh.HostConfig
	// SSHPool SSH 连接池
	SSHPool *ssh.Pool
	// HostInventory 主机清单实例（host_fanout 工具按 label selector 用）
	// 使用 interface{} 解耦 pkg/hosts 依赖；agent 注入方需保证类型为 *hosts.Inventory。
	HostInventory interface{}

	// HostInventoryText 主机清单文本（注入到系统提示词）
	HostInventoryText string
	// BatchMode 表示当前清单是用户在 Web 端明确选择的批量目标。
	BatchMode bool
	// BatchTargetCount 是本次已鉴权并去重后的目标数。
	BatchTargetCount int
	// MemoryText 长期记忆文本（注入到系统提示词）
	// 当索引模式启用时（MemoryIndexText 非空），调用方应将此字段置空
	// 以避免把全文重复注入。
	MemoryText string
	// MemoryIndexText 记忆索引区的紧凑渲染（仅条目 id+summary）。
	// 这是 just-in-time 记忆访问的入口：注入索引而非正文，
	// agent 通过 memory_index_search / memory_index_read 工具按需取回。
	MemoryIndexText string
	// UserProfileText 用户画像文本（注入到系统提示词）
	UserProfileText string
	// OnboardingMode 是否处于 Onboarding 模式（首次用户画像采集）
	OnboardingMode bool
	// ConversationHistoryText 是由持久化聊天记录恢复出的、经过裁剪的只读历史。
	// 它只用于帮助模型理解指代关系，历史中的命令不得被当作本轮执行请求。
	ConversationHistoryText string

	// LessonsText self-improving Milestone B：注入到系统提示词的"教训段"渲染。
	// 优先级：若手动设置了 LessonsText（非空）则用手动值；否则若 ImproveLessons!=nil，
	// Init 会自动调 RecallForSkill 拉 TopK 条最相关 lesson 填充。
	LessonsText string

	// ImproveCapturer self-improving：每次 skill 执行后写 outcome 到本地 + 失败自动转 lesson。
	// nil 时 self-improving 整体未启用（保持原有行为）。
	ImproveCapturer *improve.Capturer
	// ImproveLessons 已批准的 lesson 库；同时供 Recall 注入 prompt + recall_lessons 工具检索。
	// nil 时 recall_lessons 工具仍可注册但返回"未启用"提示。
	ImproveLessons *improve.LessonStore
	// ImproveRecallTopK 启动 Recall 取 TopK 条 lesson；<=0 时不主动 Recall（依赖外部填 LessonsText）。
	ImproveRecallTopK int

	// Compaction 上下文压缩策略；零值禁用（兼容旧调用方）
	// 详见 compaction.go 的设计说明
	Compaction CompactionPolicy

	// CleanupFuncs 保存本次请求动态创建的外部资源清理函数（例如 MCP manager）。
	// 会话结束时统一关闭，避免 stdio 子进程和事件监听器泄漏。
	CleanupFuncs []func() error

	// Recorder captures events for diagnostics
	Recorder journal.Recorder

	// doc is the document which renders the conversation
	doc *ui.Document

	// HTTPUI is the HTTP UI instance for SSE streaming (if in HTTP mode)
	HTTPUI *ui.HTTPUI

	// ChatApprovalFunc 基于聊天消息的审批回调（微信/飞书用）
	// 当命令风险等级 >= medium 时调用，发送审批消息并等待用户回复
	ChatApprovalFunc func(ctx context.Context, command, toolName, riskLevel, riskDesc string) (bool, error)

	llmChat gollm.Chat

	workDir string

	// commandHistory tracks executed commands to prevent repetition
	commandHistory map[string]int // command -> execution count

	// sessionApprovedAll 本次会话用户选择"全部批准"后跳过后续审批
	sessionApprovedAll bool
}

// commandApprovalPolicy 统一计算命令是否需要审批以及是否走聊天审批通道。
// Web 请求显式开启 RequireApproval 时必须优先于 SkipPermissions，避免服务端的
// 免确认启动参数绕过用户在安全面板中开启的人工审核。
func commandApprovalPolicy(sessionApprovedAll, requireApproval, skipPermissions, hasHTTPUI, hasChatApproval, riskNeedsApproval bool, modifiesResource string) (bool, bool) {
	if sessionApprovedAll {
		return false, false
	}

	if hasHTTPUI {
		if requireApproval {
			return true, false
		}
		if !skipPermissions && riskNeedsApproval {
			return true, false
		}
		return false, false
	}

	if hasChatApproval && (riskNeedsApproval || modifiesResource != "no") {
		return true, true
	}

	return false, false
}

// approvalCommandText returns the exact operation shown in approval events and
// audit logs. Not every tool has a "command" argument (for example MCP tools),
// so falling back to the human-readable tool description avoids recording
// "<nil>" for a real operation.
func approvalCommandText(arguments map[string]any, toolDescription string) string {
	if command, ok := arguments["command"]; ok && command != nil {
		commandText := strings.TrimSpace(fmt.Sprint(command))
		if commandText != "" && commandText != "<nil>" {
			return commandText
		}
	}
	return toolDescription
}

func (s *Conversation) Init(ctx context.Context, doc *ui.Document) error {
	log := klog.FromContext(ctx)

	// Create a temporary working directory
	workDir, err := os.MkdirTemp("", "agent-workdir-*")
	if err != nil {
		log.Error(err, "Failed to create temporary working directory")
		return err
	}

	log.Info("Created temporary working directory", "workDir", workDir)

	// self-improving Recall：会话启动时把最相关的 TopK 条 lesson 拉出来填到 LessonsText。
	// 调用方可以预设 LessonsText 跳过自动 Recall（unit test / 特殊上下文）。
	if s.LessonsText == "" && s.ImproveLessons != nil && s.ImproveRecallTopK > 0 {
		s.LessonsText = improve.RecallForSkill(
			ctx, s.ImproveLessons,
			"",     // 不限 skill
			nil,    // 无 args 上下文
			"",     // 无 free text（启动时还不知道用户要干啥）
			"", "", // 无 project/cluster scope
			improve.RecallOptions{TopK: s.ImproveRecallTopK},
		)
		if s.LessonsText != "" {
			klog.V(2).Infof("[improve] Recall 注入了 lesson 段（topK=%d）", s.ImproveRecallTopK)
		}
	}

	systemPrompt, err := s.generatePrompt(ctx, defaultSystemPromptTemplate, PromptData{
		Tools:               s.Tools,
		EnableToolUseShim:   s.EnableToolUseShim,
		HostInventory:       s.HostInventoryText,
		BatchMode:           s.BatchMode,
		BatchTargetCount:    s.BatchTargetCount,
		Memory:              s.MemoryText,
		MemoryIndex:         s.MemoryIndexText,
		UserProfile:         s.UserProfileText,
		OnboardingMode:      s.OnboardingMode,
		Lessons:             s.LessonsText,
		ConversationHistory: s.ConversationHistoryText,
	})
	if err != nil {
		return fmt.Errorf("generating system prompt: %w", err)
	}

	// Start a new chat session
	s.llmChat = gollm.NewRetryChat(
		s.LLM.StartChat(systemPrompt, s.Model),
		gollm.RetryConfig{
			MaxAttempts:    3,
			InitialBackoff: 10 * time.Second,
			MaxBackoff:     60 * time.Second,
			BackoffFactor:  2,
			Jitter:         true,
		},
	)

	// Initialize command history tracking
	s.commandHistory = make(map[string]int)

	if !s.EnableToolUseShim {
		var functionDefinitions []*gollm.FunctionDefinition
		klog.Infof("🔧 [Conversation.Init] EnableToolUseShim=false, 准备设置function definitions")
		klog.Infof("🔧 [Conversation.Init] 工具总数: %d", len(s.Tools.AllTools()))

		for _, tool := range s.Tools.AllTools() {
			funcDef := tool.FunctionDefinition()
			functionDefinitions = append(functionDefinitions, funcDef)
			klog.Infof("   ✅ 添加工具定义: %s - %s", funcDef.Name, funcDef.Description)
		}

		if len(functionDefinitions) == 0 {
			klog.Errorf("❌ [Conversation.Init] 严重错误: 没有工具定义! 这会导致模型无法调用任何工具!")
		}

		// Sort function definitions to help KV cache reuse
		sort.Slice(functionDefinitions, func(i, j int) bool {
			return functionDefinitions[i].Name < functionDefinitions[j].Name
		})

		klog.Infof("🔧 [Conversation.Init] 正在设置 %d 个function definitions到LLM客户端", len(functionDefinitions))
		if err := s.llmChat.SetFunctionDefinitions(functionDefinitions); err != nil {
			return fmt.Errorf("setting function definitions: %w", err)
		}
		klog.Infof("✅ [Conversation.Init] Function definitions设置成功")
	} else {
		klog.Warningf("⚠️ [Conversation.Init] EnableToolUseShim=true, 跳过设置function definitions (使用工具垫片模式)")
	}
	s.workDir = workDir
	s.doc = doc

	return nil
}

func (c *Conversation) Close() error {
	var closeErr error
	for i := len(c.CleanupFuncs) - 1; i >= 0; i-- {
		if c.CleanupFuncs[i] == nil {
			continue
		}
		if err := c.CleanupFuncs[i](); err != nil && closeErr == nil {
			closeErr = err
		}
	}
	if c.workDir != "" {
		if c.RemoveWorkDir {
			if err := os.RemoveAll(c.workDir); err != nil {
				klog.Warningf("error cleaning up directory %q: %v", c.workDir, err)
				if closeErr == nil {
					closeErr = err
				}
			}
		}
	}
	return closeErr
}

// RunOneRound executes a chat-based agentic loop with the LLM using function calling.
func (a *Conversation) RunOneRound(ctx context.Context, query string) error {
	log := klog.FromContext(ctx)
	log.Info("Starting chat loop for query:", "query", query)

	// currChatContent tracks chat content that needs to be sent
	// to the LLM in each iteration of  the agentic loop below
	var currChatContent []any

	// Set the initial message to start the conversation
	currChatContent = []any{query}

	currentIteration := 0
	maxIterations := a.MaxIterations

	for currentIteration < maxIterations {
		log.Info("Starting iteration", "iteration", currentIteration)

		// Harness · token 埋点：估算本轮 chat content token 数，
		// 写入 journal 供评测/分析。当 CompactionPolicy 启用时同时
		// 输出 compaction-decision 事件（Phase 1 仅信号，不真正压缩）。
		estimatedTokens := EstimateContents(currChatContent)
		metrics.AgentContextTokensEstimated.Set(float64(estimatedTokens))
		a.Recorder.Write(ctx, &journal.Event{
			Timestamp: time.Now(),
			Action:    "context-estimate",
			Payload: map[string]any{
				"iteration":        currentIteration,
				"estimated_tokens": estimatedTokens,
				"content_parts":    len(currChatContent),
			},
		})
		if a.Compaction.Enabled() {
			decision := a.Compaction.Decide(estimatedTokens)
			EmitDecision(ctx, a.Recorder, decision)
			if decision.ShouldCompact {
				// Phase 2 · 实际剪枝：剪到 ThresholdTokens * CompactRatio（默认 0.7），
				// 留点头部空间避免一压完立刻又触发。
				ratio := a.Compaction.CompactRatio
				if ratio <= 0 || ratio > 1 {
					ratio = 0.7
				}
				targetTokens := int(float64(decision.ThresholdTokens) * ratio)
				compacted, report := CompactWithPrefix(
					currChatContent, targetTokens, a.Compaction.PreservePrefixItems)
				currChatContent = compacted
				EmitCompactionReport(ctx, a.Recorder, report)
				outcome := "applied"
				if report.Stalled {
					outcome = "stalled"
				}
				metrics.AgentCompactionEventsTotal.Inc(outcome)
				if saved := report.BeforeTokens - report.AfterTokens; saved > 0 {
					metrics.AgentTokensSavedByCompaction.Add(int64(saved))
				}
				metrics.AgentContextTokensEstimated.Set(float64(report.AfterTokens))
				estimatedTokens = report.AfterTokens
			} else {
				metrics.AgentCompactionEventsTotal.Inc("skipped")
			}
		}

		a.Recorder.Write(ctx, &journal.Event{
			Timestamp: time.Now(),
			Action:    "llm-chat",
			Payload:   []any{currChatContent},
		})

		var agentTextBlock *ui.AgentTextBlock

		// We create the agent text block here; this lets renderers render a "thinking" state
		// before the first response arrives.
		agentTextBlock = ui.NewAgentTextBlock()
		agentTextBlock.SetStreaming(a.StreamingOutput)
		a.doc.AddBlock(agentTextBlock)

		var functionCalls []gollm.FunctionCall

		if a.StreamingOutput {
			// Use streaming mode
			stream, err := a.llmChat.SendStreaming(ctx, currChatContent...)
			if err != nil {
				metrics.AgentIterationsTotal.Inc("error")
				return err
			}

			if a.EnableToolUseShim {
				// convert the candidate response into a gollm.ChatResponse
				stream, err = candidateToShimCandidate(stream)
				if err != nil {
					return err
				}
			}

			// Process streaming response
			for response, err := range stream {
				if err != nil {
					log.Error(err, "error reading streaming LLM response")
					return fmt.Errorf("reading streaming LLM response: %w", err)
				}
				if response == nil {
					// end of streaming response
					break
				}

				a.Recorder.Write(ctx, &journal.Event{
					Timestamp: time.Now(),
					Action:    "llm-response",
					Payload:   response,
				})

				if len(response.Candidates()) == 0 {
					log.Error(nil, "No candidates in response")
					return fmt.Errorf("no candidates in LLM response")
				}

				candidate := response.Candidates()[0]

				for _, part := range candidate.Parts() {
					// Check if it's a text response
					if text, ok := part.AsText(); ok {
						log.Info("text response", "text", text)
						agentTextBlock.AppendText(text)
					}

					// Check if it's a function call
					if calls, ok := part.AsFunctionCalls(); ok && len(calls) > 0 {
						log.Info("function calls", "calls", calls)
						functionCalls = append(functionCalls, calls...)
					}
				}
			}
		} else {
			// Use non-streaming mode
			response, err := a.llmChat.Send(ctx, currChatContent...)
			if err != nil {
				metrics.AgentIterationsTotal.Inc("error")
				return err
			}

			a.Recorder.Write(ctx, &journal.Event{
				Timestamp: time.Now(),
				Action:    "llm-response",
				Payload:   response,
			})

			if len(response.Candidates()) == 0 {
				log.Error(nil, "No candidates in response")
				metrics.AgentIterationsTotal.Inc("error")
				return fmt.Errorf("no candidates in LLM response")
			}

			candidate := response.Candidates()[0]

			for _, part := range candidate.Parts() {
				// Check if it's a text response
				if text, ok := part.AsText(); ok {
					log.Info("text response", "text", text)
					agentTextBlock.AppendText(text)
				}

				// Check if it's a function call
				if calls, ok := part.AsFunctionCalls(); ok && len(calls) > 0 {
					log.Info("function calls", "calls", calls)
					functionCalls = append(functionCalls, calls...)
				}
			}
		}

		// Clear our "response" now that we sent the last response
		currChatContent = nil

		if agentTextBlock != nil {
			agentTextBlock.SetStreaming(false)
		}

		// TODO(droot): Run all function calls in parallel
		// (may have to specify in the prompt to make these function calls independent)
		// NOTE: Currently, function calls are executed sequentially.
		// Suggestion: Use goroutines and sync.WaitGroup to parallelize execution if tool calls are independent.
		// Be careful with shared state and UI updates if running in parallel.

		for _, call := range functionCalls {
			klog.Infof("🔧 [工具调用] 开始处理工具调用: %s", call.Name)
			toolCall, err := a.Tools.ParseToolInvocation(ctx, call.Name, call.Arguments)
			if err != nil {
				metrics.AgentIterationsTotal.Inc("error")
				return fmt.Errorf("building tool call: %w", err)
			}

			// Check for command repetition to prevent infinite loops
			var commandKey string
			if command, ok := call.Arguments["command"].(string); ok {
				commandKey = fmt.Sprintf("%s:%s", call.Name, command)
			} else {
				// For tools without command parameter, use tool name and all arguments
				argsStr := fmt.Sprintf("%v", call.Arguments)
				commandKey = fmt.Sprintf("%s:%s", call.Name, argsStr)
			}

			a.commandHistory[commandKey]++
			log.Info("Command execution tracking", "commandKey", commandKey, "count", a.commandHistory[commandKey], "toolName", call.Name)

			if a.commandHistory[commandKey] > 3 { // Allow max 3 repetitions
				log.Info("Detected repeated command execution, skipping", "commandKey", commandKey, "count", a.commandHistory[commandKey])

				// Add a message to inform AI about the repetition
				currChatContent = append(currChatContent, gollm.FunctionCallResult{
					ID:   call.ID,
					Name: call.Name,
					Result: map[string]any{
						"error":           fmt.Sprintf("Tool '%s' with these parameters has been executed %d times already. Please provide a final answer based on the previous results or try a different approach.", call.Name, a.commandHistory[commandKey]-1),
						"repeated_tool":   call.Name,
						"execution_count": a.commandHistory[commandKey] - 1,
						"suggestion":      "Based on the previous results, please summarize your findings and provide a comprehensive answer.",
					},
				})
				continue
			}

			// Check if the command is interactive using the tool's implementation
			isInteractive, err := toolCall.GetTool().IsInteractive(call.Arguments)

			// If interactive, handle based on whether we're using tool-use shim
			if isInteractive {
				// Show error block for both shim enabled and disabled modes
				errorBlock := ui.NewErrorBlock().SetText(fmt.Sprintf("  %s\n", err.Error()))
				a.doc.AddBlock(errorBlock)

				if a.EnableToolUseShim {
					// Add the error as an observation
					observation := fmt.Sprintf("Result of running %q:\n%v", call.Name, err)
					currChatContent = append(currChatContent, observation)
				} else {
					// For models with tool-use support (shim disabled), use proper FunctionCallResult
					// Note: This assumes the model supports sending FunctionCallResult
					currChatContent = append(currChatContent, gollm.FunctionCallResult{
						ID:     call.ID,
						Name:   call.Name,
						Result: map[string]any{"error": err.Error()},
					})
				}
				continue // Skip execution for interactive commands
			}

			// Only show "Running" message and proceed with execution for non-interactive commands
			toolDescription := toolCall.Description()
			functionCallRequestBlock := ui.NewFunctionCallRequestBlock().
				SetDescription(toolDescription).
				SetToolName(call.Name) // 🔧 设置工具名称,用于前端识别
			a.doc.AddBlock(functionCallRequestBlock)

			// 🔥 HTTP模式下的命令批准逻辑（自动风险检测 + RequireApproval）
			// 获取风险评估信息
			var riskAssessment *security.RiskAssessment
			if assessor, ok := toolCall.GetTool().(interface {
				AssessRisk(map[string]any) *security.RiskAssessment
			}); ok {
				riskAssessment = assessor.AssessRisk(call.Arguments)
			}

			var riskLevel, riskDesc, riskSuggestion string
			if riskAssessment != nil {
				riskLevel = string(riskAssessment.Level)
				riskDesc = riskAssessment.Description
				riskSuggestion = riskAssessment.Suggestion
			}

			// 提前计算 modifiesResourceStr，供审批判断和后续 CLI 确认使用
			modifiesResourceStr := toolCall.GetTool().CheckModifiesResource(call.Arguments)
			if modifiesResourceStr == "unknown" {
				if llmModifies, ok := call.Arguments["modifies_resource"].(string); ok {
					modifiesResourceStr = llmModifies
				}
			}

			klog.Infof("🔐 [批准检查] RequireApproval=%v, SkipPermissions=%v, sessionApprovedAll=%v, HTTPUI!=nil=%v, ChatApprovalFunc!=nil=%v, riskLevel=%s, modifiesResource=%s",
				a.RequireApproval, a.SkipPermissions, a.sessionApprovedAll, a.HTTPUI != nil, a.ChatApprovalFunc != nil, riskLevel, modifiesResourceStr)

			// Web 显式开启 RequireApproval 时，即使服务以 --skip-permissions 启动也必须审批。
			// SkipPermissions 仅用于关闭未显式开启时的风险型自动审批。
			riskNeedsApproval := riskAssessment != nil && riskAssessment.NeedsApproval()
			needsApproval, useChatApproval := commandApprovalPolicy(
				a.sessionApprovedAll,
				a.RequireApproval,
				a.SkipPermissions,
				a.HTTPUI != nil,
				a.ChatApprovalFunc != nil,
				riskNeedsApproval,
				modifiesResourceStr,
			)

			if needsApproval {
				commandStr := approvalCommandText(call.Arguments, toolDescription)

				if useChatApproval {
					// 🔥 聊天审批路径（微信/飞书）
					klog.Infof("🔐 [聊天审批] 发起聊天审批: command=%s, tool=%s, risk=%s", commandStr, call.Name, riskLevel)
					approved, err := a.ChatApprovalFunc(ctx, commandStr, call.Name, riskLevel, riskDesc)
					if err != nil || !approved {
						reason := "用户拒绝执行"
						if err != nil {
							reason = err.Error()
						}
						klog.Infof("🔐 [聊天审批] 命令被拒绝: %s", reason)

						rejectResult := map[string]any{
							"error":     fmt.Sprintf("命令已拒绝: %s", reason),
							"status":    "rejected",
							"retryable": false,
						}
						if riskLevel != "" {
							rejectResult["risk_level"] = riskLevel
							rejectResult["risk_description"] = riskDesc
						}
						if riskSuggestion != "" {
							rejectResult["suggestion"] = riskSuggestion
							rejectResult["instruction"] = "请根据安全建议，生成一个更安全的替代命令方案"
						}

						currChatContent = append(currChatContent, gollm.FunctionCallResult{
							ID:     call.ID,
							Name:   call.Name,
							Result: rejectResult,
						})
						continue
					}
					klog.Infof("🔐 [聊天审批] 用户已批准命令: %s", commandStr)
				} else {
					// 🔥 原有 SSE 审批路径（Web前端）
					approvalID := fmt.Sprintf("approval_%d_%s", time.Now().UnixNano(), call.ID)

					// 发送带风险信息的SSE命令批准请求事件
					a.HTTPUI.SendCommandApprovalRequest(approvalID, commandStr, toolDescription, call.Name, riskLevel, riskDesc)

					// 等待用户批准 - 10分钟超时
					approvalManager := approval.GetManager()
					approvalResp, err := approvalManager.RequestApproval(
						approvalID,
						commandStr,
						toolDescription,
						call.Name,
						10*time.Minute,
					)

					if err != nil || !approvalResp.Approved {
						reason := "用户拒绝执行"
						if err != nil {
							reason = err.Error()
						} else if approvalResp.Reason != "" {
							reason = approvalResp.Reason
						}

						// 发送命令拒绝事件
						a.HTTPUI.SendCommandRejected(approvalID, commandStr, reason)

						// 返回拒绝结果和安全建议给AI，引导生成替代方案
						rejectResult := map[string]any{
							"error":     fmt.Sprintf("命令已拒绝: %s", reason),
							"status":    "rejected",
							"retryable": false,
						}
						if riskLevel != "" {
							rejectResult["risk_level"] = riskLevel
							rejectResult["risk_description"] = riskDesc
						}
						if riskSuggestion != "" {
							rejectResult["suggestion"] = riskSuggestion
							rejectResult["instruction"] = "请根据安全建议，生成一个更安全的替代命令方案"
						}

						currChatContent = append(currChatContent, gollm.FunctionCallResult{
							ID:     call.ID,
							Name:   call.Name,
							Result: rejectResult,
						})
						continue
					}

					// 用户批准
					a.HTTPUI.SendCommandApproved(approvalID, commandStr)
					log.Info("✅ 用户已批准命令执行", "command", commandStr)

					// 检查是否"本次会话全部批准"
					if approvalResp.Reason == "approve_all" {
						a.sessionApprovedAll = true
						klog.Infof("🔓 [批准] 用户选择本次会话全部批准，后续命令将自动执行")
					}
				}
			}

			// 🔥 CLI模式下的权限确认逻辑 (仅当不是RequireApproval模式且无ChatApprovalFunc时)
			if !a.RequireApproval && !a.SkipPermissions && a.ChatApprovalFunc == nil && modifiesResourceStr != "no" {
				confirmationPrompt := `  Do you want to proceed ?`

				optionsBlock := ui.NewInputOptionBlock().SetPrompt(confirmationPrompt)
				optionsBlock.AddOption("yes", "Yes", "yes", "y")
				optionsBlock.AddOption("yes_and_dont_ask_me_again", "Yes, and don't ask me again")
				optionsBlock.AddOption("no", "No", "no", "n")
				a.doc.AddBlock(optionsBlock)

				selectedChoice, err := optionsBlock.Selection().Wait()
				if err != nil {
					if err == io.EOF {
						return nil
					}
					return fmt.Errorf("reading input: %w", err)
				}

				// Normalize the input
				switch selectedChoice {
				case "yes":
					// Proceed with the operation
				case "yes_and_dont_ask_me_again":
					a.SkipPermissions = true
				case "no":
					a.doc.AddBlock(ui.NewAgentTextBlock().WithText("Operation was skipped. User declined to run this operation."))
					currChatContent = append(currChatContent, gollm.FunctionCallResult{
						ID:   call.ID,
						Name: call.Name,
						Result: map[string]any{
							"error":     "User declined to run this operation.",
							"status":    "declined",
							"retryable": false,
						},
					})
					continue
				default:
					// This case should technically not be reachable due to AskForConfirmation loop
					err := fmt.Errorf("invalid confirmation choice: %q", selectedChoice)
					log.Error(err, "Invalid choice received from AskForConfirmation")
					a.doc.AddBlock(ui.NewErrorBlock().SetText("Invalid choice received. Cancelling operation."))
					return err
				}
			}

			ctx := journal.ContextWithRecorder(ctx, a.Recorder)
			// self-improving：把 Capturer 放进 ctx，SkillTool.Run 在执行后会自动调
			// improve.CapturerFromContext(ctx) 写 outcome（含失败→lesson 自动闭环）。
			if a.ImproveCapturer != nil {
				ctx = improve.ContextWithCapturer(ctx, a.ImproveCapturer)
			}
			output, err := toolCall.InvokeTool(ctx, tools.InvokeToolOptions{
				Kubeconfig: a.Kubeconfig,
				WorkDir:    a.workDir,
				HostConfig: a.HostConfig,
				SSHPool:    a.SSHPool,
				Inventory:  a.HostInventory,
			})
			toolResult := "ok"
			if err != nil {
				toolResult = "error"
			}
			metrics.AgentToolCallsTotal.Inc(call.Name, toolResult)
			if err != nil {
				log.Error(err, "error executing action", "output", output)
				metrics.AgentIterationsTotal.Inc("error")
				return fmt.Errorf("executing action: %w", err)
			}

			// Handle timeout message using UI blocks
			if execResult, ok := output.(*tools.ExecResult); ok && execResult != nil && execResult.StreamType == "timeout" {
				timeoutMessage := execResult.Error
				if timeoutMessage == "" {
					timeoutMessage = "命令执行超时"
				}
				a.doc.AddBlock(ui.NewAgentTextBlock().WithText("\n" + timeoutMessage + "\n"))
			}

			// 无论模型是否使用 tool-use shim，都要把真实执行结果写回
			// FunctionCallRequestBlock。HTTP UI 会因此发送第二个 command 事件，
			// 前端执行流程才能同时展示“执行命令”和“执行结果”。
			functionCallRequestBlock.SetResult(output)

			// Add the tool call result to maintain conversation flow
			if a.EnableToolUseShim {
				// If shim is enabled, format the result as a text observation
				observation := fmt.Sprintf("Result of running %q:\n%v", call.Name, output)
				currChatContent = append(currChatContent, observation)
			} else {
				// If shim is disabled, convert the result to a map and append FunctionCallResult
				result, err := tools.ToolResultToMap(output)
				if err != nil {
					log.Error(err, "error converting tool result to map", "output", output)
					return err
				}

				currChatContent = append(currChatContent, gollm.FunctionCallResult{
					ID:     call.ID,
					Name:   call.Name,
					Result: result,
				})
			}
		}

		// If no function calls were made, we're done
		if len(functionCalls) == 0 {
			log.Info("No function calls were made, so most likely the task is completed, so we're done.")
			metrics.AgentIterationsTotal.Inc("finished")
			return nil
		}

		currentIteration++
	}

	// If we've reached the maximum number of iterations
	log.Info("Max iterations reached", "iterations", maxIterations)
	metrics.AgentIterationsTotal.Inc("max_iterations")
	errorBlock := ui.NewErrorBlock().SetText(fmt.Sprintf("Sorry, couldn't complete the task after %d iterations.\n", maxIterations))
	a.doc.AddBlock(errorBlock)
	return fmt.Errorf("max iterations reached")
}

// generateFromTemplate generates a prompt for LLM. It uses the prompt from the provides template file or default.
func (a *Conversation) generatePrompt(_ context.Context, defaultPromptTemplate string, data PromptData) (string, error) {
	promptTemplate := defaultPromptTemplate
	if a.PromptTemplateFile != "" {
		content, err := os.ReadFile(a.PromptTemplateFile)
		if err != nil {
			return "", fmt.Errorf("error reading template file: %v", err)
		}
		promptTemplate = string(content)
	}

	for _, extraPromptPath := range a.ExtraPromptPaths {
		content, err := os.ReadFile(extraPromptPath)
		if err != nil {
			return "", fmt.Errorf("error reading extra prompt path: %v", err)
		}
		promptTemplate += "\n" + string(content)
	}

	tmpl, err := template.New("promptTemplate").Parse(promptTemplate)
	if err != nil {
		return "", fmt.Errorf("building template for prompt: %w", err)
	}

	var result strings.Builder
	err = tmpl.Execute(&result, &data)
	if err != nil {
		return "", fmt.Errorf("evaluating template for prompt: %w", err)
	}
	return result.String(), nil
}

// PromptData represents the structure of the data to be filled into the template.
type PromptData struct {
	Query string
	Tools tools.Tools

	EnableToolUseShim bool

	// HostInventory 主机清单 Markdown（注入到系统提示词）
	HostInventory string
	// BatchMode/BatchTargetCount 约束模型只生成一次命令并调用一次 fan-out。
	BatchMode        bool
	BatchTargetCount int
	// Memory 长期记忆内容（注入到系统提示词）
	Memory string
	// MemoryIndex 记忆索引区的紧凑渲染（用于 just-in-time 访问模式）
	MemoryIndex string
	// UserProfile 用户画像内容（注入到系统提示词）
	UserProfile string
	// OnboardingMode 是否处于 Onboarding 模式
	OnboardingMode bool
	// Lessons 是 self-improving Milestone B 注入的"教训段"——
	// 启动时从 LessonStore 拉 TopK 条最相关 lesson（按 cluster/project scope 过滤）
	// 渲染成 markdown 直接拼进系统提示词。空字符串时不渲染整段。
	Lessons string
	// ConversationHistory 是当前持久化聊天会话的最近历史。
	ConversationHistory string
}

func (a *PromptData) ToolsAsJSON() string {
	var toolDefinitions []*gollm.FunctionDefinition

	for _, tool := range a.Tools.AllTools() {
		toolDefinitions = append(toolDefinitions, tool.FunctionDefinition())
	}

	json, err := json.MarshalIndent(toolDefinitions, "", "  ")
	if err != nil {
		return ""
	}
	return string(json)
}

func (a *PromptData) ToolNames() string {
	return strings.Join(a.Tools.Names(), ", ")
}

type ReActResponse struct {
	Thought string  `json:"thought"`
	Answer  string  `json:"answer,omitempty"`
	Action  *Action `json:"action,omitempty"`
}

type Action struct {
	Name             string `json:"name"`
	Reason           string `json:"reason"`
	Command          string `json:"command"`
	ModifiesResource string `json:"modifies_resource"`
}

func extractJSON(s string) (string, bool) {
	const jsonBlockMarker = "```json"

	first := strings.Index(s, jsonBlockMarker)
	last := strings.LastIndex(s, "```")
	if first == -1 || last == -1 || first == last {
		return "", false
	}
	data := s[first+len(jsonBlockMarker) : last]

	return data, true
}

// parseReActResponse parses the LLM response into a ReActResponse struct.
// Tool actions must remain inside a valid JSON code block. Some OpenAI-compatible
// models return the final answer as plain Markdown after receiving a tool result;
// that response is safe to treat as an answer because it can never become an
// executable Action.
func parseReActResponse(input string) (*ReActResponse, error) {
	cleaned, found := extractJSON(input)
	if !found {
		answer := strings.TrimSpace(input)
		if answer == "" {
			return nil, fmt.Errorf("empty ReAct response")
		}
		return &ReActResponse{Answer: answer}, nil
	}

	cleaned = strings.ReplaceAll(cleaned, "\n", "")
	cleaned = strings.TrimSpace(cleaned)

	var reActResp ReActResponse
	if err := json.Unmarshal([]byte(cleaned), &reActResp); err != nil {
		// 部分 OpenAI 兼容模型会在最终 answer 中输出未转义的双引号，
		// 例如 `这是"macOS"系统`，导致整个 JSON 无法解析。最终答复不含工具
		// 调用时可以安全降级为文本；action 结构仍必须严格 JSON 解析，避免
		// 容错逻辑误读并执行命令。
		if answer, ok := extractRelaxedFinalAnswer(cleaned); ok {
			return &ReActResponse{Answer: answer}, nil
		}
		return nil, fmt.Errorf("parsing JSON %q: %w", cleaned, err)
	}
	return &reActResp, nil
}

// extractRelaxedFinalAnswer 只容错无 action 的最终答复。answer 是对象中的最后
// 一个字符串字段，因此可用最后一个引号确定边界，并保留模型未转义的内部引号。
func extractRelaxedFinalAnswer(input string) (string, bool) {
	if strings.Contains(input, `"action"`) {
		return "", false
	}

	const answerKey = `"answer"`
	keyIndex := strings.Index(input, answerKey)
	if keyIndex < 0 {
		return "", false
	}
	colonIndex := strings.Index(input[keyIndex+len(answerKey):], ":")
	if colonIndex < 0 {
		return "", false
	}
	colonIndex += keyIndex + len(answerKey)
	valueStartOffset := strings.Index(input[colonIndex+1:], `"`)
	if valueStartOffset < 0 {
		return "", false
	}
	valueStart := colonIndex + 1 + valueStartOffset + 1
	valueEnd := strings.LastIndex(input, `"`)
	if valueEnd < valueStart {
		return "", false
	}

	answer := decodeRelaxedJSONString(input[valueStart:valueEnd])
	return answer, strings.TrimSpace(answer) != ""
}

func decodeRelaxedJSONString(input string) string {
	replacer := strings.NewReplacer(
		`\n`, "\n",
		`\r`, "\r",
		`\t`, "\t",
		`\"`, `"`,
		`\\`, `\`,
		`\/`, `/`,
	)
	return replacer.Replace(input)
}

// toMap converts the value to a map, going via JSON
func toMap(v any) (map[string]any, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("converting %T to json: %w", v, err)
	}
	m := make(map[string]any)
	if err := json.Unmarshal(j, &m); err != nil {
		return nil, fmt.Errorf("converting json to map: %w", err)
	}
	return m, nil
}

func candidateToShimCandidate(iterator gollm.ChatResponseIterator) (gollm.ChatResponseIterator, error) {
	return func(yield func(gollm.ChatResponse, error) bool) {
		buffer := ""
		for response, err := range iterator {
			if err != nil {
				yield(nil, err)
				return
			}

			if len(response.Candidates()) == 0 {
				yield(nil, fmt.Errorf("no candidates in LLM response"))
				return
			}

			candidate := response.Candidates()[0]

			for _, part := range candidate.Parts() {
				if text, ok := part.AsText(); ok {
					buffer += text

				} else {
					yield(nil, fmt.Errorf("no text part found in candidate"))
					return
				}
			}
		}

		if buffer == "" {
			yield(nil, nil)
			return
		}

		parsedReActResp, err := parseReActResponse(buffer)
		if err != nil {
			yield(nil, fmt.Errorf("parsing ReAct response %q: %w", buffer, err))
			return
		}
		buffer = ""
		yield(&ShimResponse{candidate: parsedReActResp}, nil)
	}, nil
}

type ShimResponse struct {
	candidate *ReActResponse
}

func (r *ShimResponse) UsageMetadata() any {
	return nil
}

func (r *ShimResponse) Candidates() []gollm.Candidate {
	return []gollm.Candidate{&ShimCandidate{candidate: r.candidate}}
}

type ShimCandidate struct {
	candidate *ReActResponse
}

func (c *ShimCandidate) String() string {
	return fmt.Sprintf("Thought: %s\nAnswer: %s\nAction: %s", c.candidate.Thought, c.candidate.Answer, c.candidate.Action)
}

func (c *ShimCandidate) Parts() []gollm.Part {
	var parts []gollm.Part
	if c.candidate.Thought != "" {
		parts = append(parts, &ShimPart{text: c.candidate.Thought})
	}
	if c.candidate.Answer != "" {
		parts = append(parts, &ShimPart{text: c.candidate.Answer})
	}
	if c.candidate.Action != nil {
		parts = append(parts, &ShimPart{action: c.candidate.Action})
	}
	return parts
}

type ShimPart struct {
	text   string
	action *Action
}

func (p *ShimPart) AsText() (string, bool) {
	return p.text, p.text != ""
}

func (p *ShimPart) AsFunctionCalls() ([]gollm.FunctionCall, bool) {
	if p.action != nil {
		functionCallArgs, err := toMap(p.action)
		if err != nil {
			return nil, false
		}
		delete(functionCallArgs, "name") // passed separately
		// delete(functionCallArgs, "reason")
		// delete(functionCallArgs, "modifies_resource")
		return []gollm.FunctionCall{
			{
				Name:      p.action.Name,
				Arguments: functionCallArgs,
			},
		}, true
	}
	return nil, false
}
