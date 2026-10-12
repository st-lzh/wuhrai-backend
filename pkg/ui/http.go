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

package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"k8s.io/klog/v2"
)

// HTTPUI implements UI interface for HTTP/SSE streaming
type HTTPUI struct {
	journal      journal.Recorder
	writer       http.ResponseWriter
	flusher      http.Flusher
	subscription io.Closer

	// Track current state
	currentBlock     Block
	currentBlockText string
	sessionID        string
	closed           bool
}

// SSEEvent represents a Server-Sent Event
type SSEEvent struct {
	Type      string      `json:"type"`
	Data      interface{} `json:"data"`
	Timestamp time.Time   `json:"timestamp"`
	SessionID string      `json:"sessionId,omitempty"`
}

// BlockData represents the data structure for different block types
type BlockData struct {
	BlockType   string      `json:"blockType"`
	BlockIndex  int         `json:"blockIndex"`
	Text        string      `json:"text,omitempty"`
	Streaming   bool        `json:"streaming,omitempty"`
	Color       ColorValue  `json:"color,omitempty"`
	Description string      `json:"description,omitempty"`
	Result      interface{} `json:"result,omitempty"`
	Options     interface{} `json:"options,omitempty"`
	Prompt      string      `json:"prompt,omitempty"`
}

var _ UI = &HTTPUI{}

// NewHTTPUI creates a new HTTP UI instance for SSE streaming
func NewHTTPUI(doc *Document, journal journal.Recorder, w http.ResponseWriter, sessionID string) (*HTTPUI, error) {
	// Check if the response writer supports flushing
	flusher, ok := w.(http.Flusher)
	if !ok {
		// Try to unwrap the response writer to find the underlying flusher
		if unwrapper, hasUnwrap := w.(interface{ Unwrap() http.ResponseWriter }); hasUnwrap {
			if innerFlusher, innerOk := unwrapper.Unwrap().(http.Flusher); innerOk {
				flusher = innerFlusher
			} else {
				return nil, fmt.Errorf("response writer does not support flushing")
			}
		} else {
			return nil, fmt.Errorf("response writer does not support flushing")
		}
	}

	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Cache-Control")

	httpUI := &HTTPUI{
		journal:   journal,
		writer:    w,
		flusher:   flusher,
		sessionID: sessionID,
		closed:    false,
	}

	// Subscribe to document changes
	httpUI.subscription = doc.AddSubscription(SubscriberFromFunc(httpUI.DocumentChanged))

	// Send initial connection event
	httpUI.sendSSEEvent("connection", map[string]interface{}{
		"status":    "connected",
		"sessionId": sessionID,
		"message":   "Connected to kubelet-wuhrai HTTP stream",
	})

	return httpUI, nil
}

// ClearScreen clears any output rendered to the screen (no-op for HTTP)
func (u *HTTPUI) ClearScreen() {
	// No-op for HTTP UI
}

// DocumentChanged handles document changes and converts them to SSE events
func (u *HTTPUI) DocumentChanged(doc *Document, block Block) {
	if u.closed {
		return
	}

	blockIndex := doc.IndexOf(block)

	// Handle different block types
	switch b := block.(type) {
	case *AgentTextBlock:
		u.handleAgentTextBlock(b, blockIndex)
	case *FunctionCallRequestBlock:
		u.handleFunctionCallRequestBlock(b, blockIndex)
	case *ErrorBlock:
		u.handleErrorBlock(b, blockIndex)
	case *InputTextBlock:
		u.handleInputTextBlock(b, blockIndex)
	case *InputOptionBlock:
		u.handleInputOptionBlock(b, blockIndex)
	default:
		klog.V(4).Infof("Unknown block type: %T", block)
	}
}

// handleAgentTextBlock processes AgentTextBlock changes
func (u *HTTPUI) handleAgentTextBlock(block *AgentTextBlock, blockIndex int) {
	text := block.Text()
	streaming := block.Streaming()

	// Send in frontend-compatible format
	streamData := map[string]interface{}{
		"type":      "text",
		"content":   text,
		"timestamp": time.Now().Format(time.RFC3339),
		"metadata": map[string]interface{}{
			"blockType":  "agent_text",
			"blockIndex": blockIndex,
			"streaming":  streaming,
			"color":      block.Color,
		},
	}

	u.sendFrontendCompatibleEvent(streamData)
}

// handleFunctionCallRequestBlock processes FunctionCallRequestBlock changes
func (u *HTTPUI) handleFunctionCallRequestBlock(block *FunctionCallRequestBlock, blockIndex int) {
	// Send command execution info in frontend-compatible format
	streamData := map[string]interface{}{
		"type":      "command",
		"content":   block.Description(),
		"timestamp": time.Now().Format(time.RFC3339),
		"metadata": map[string]interface{}{
			"blockType":   "function_call",
			"blockIndex":  blockIndex,
			"description": block.Description(),
			"result":      block.Result(),
			"toolName":    block.ToolName(), // 🔧 添加工具名称
		},
	}

	u.sendFrontendCompatibleEvent(streamData)
}

// handleErrorBlock processes ErrorBlock changes
func (u *HTTPUI) handleErrorBlock(block *ErrorBlock, blockIndex int) {
	// Send error in frontend-compatible format
	streamData := map[string]interface{}{
		"type":      "error",
		"content":   block.Text(),
		"timestamp": time.Now().Format(time.RFC3339),
		"metadata": map[string]interface{}{
			"blockType":  "error",
			"blockIndex": blockIndex,
		},
	}

	u.sendFrontendCompatibleEvent(streamData)
}

// handleInputTextBlock processes InputTextBlock changes
func (u *HTTPUI) handleInputTextBlock(block *InputTextBlock, blockIndex int) {
	text, _ := block.Text()

	blockData := BlockData{
		BlockType:  "input_text",
		BlockIndex: blockIndex,
		Text:       text,
	}

	u.sendSSEEvent("block_update", blockData)
}

// handleInputOptionBlock processes InputOptionBlock changes
func (u *HTTPUI) handleInputOptionBlock(block *InputOptionBlock, blockIndex int) {
	blockData := BlockData{
		BlockType:  "input_option",
		BlockIndex: blockIndex,
		Options:    block.Options,
		Prompt:     block.Prompt,
	}

	u.sendSSEEvent("block_update", blockData)
}

// sendSSEEvent sends a Server-Sent Event to the client
func (u *HTTPUI) sendSSEEvent(eventType string, data interface{}) {
	if u.closed {
		return
	}

	event := SSEEvent{
		Type:      eventType,
		Data:      data,
		Timestamp: time.Now(),
		SessionID: u.sessionID,
	}

	// Marshal event to JSON
	jsonData, err := json.Marshal(event)
	if err != nil {
		klog.Errorf("Failed to marshal SSE event: %v", err)
		return
	}

	// Send SSE formatted data
	fmt.Fprintf(u.writer, "event: %s\n", eventType)
	fmt.Fprintf(u.writer, "data: %s\n\n", string(jsonData))

	// Flush immediately for real-time streaming
	u.flusher.Flush()

	klog.V(4).Infof("Sent SSE event: %s", eventType)
}

// sendFrontendCompatibleEvent sends events in frontend-compatible format
func (u *HTTPUI) sendFrontendCompatibleEvent(data interface{}) {
	if u.closed {
		return
	}

	// Marshal data to JSON
	jsonData, err := json.Marshal(data)
	if err != nil {
		klog.Errorf("Failed to marshal frontend-compatible event: %v", err)
		return
	}

	// Send in simple data format expected by frontend
	fmt.Fprintf(u.writer, "data: %s\n\n", string(jsonData))

	// Flush immediately for real-time streaming
	u.flusher.Flush()

	klog.V(4).Infof("Sent frontend-compatible event")
}

// SendHeartbeat sends a heartbeat event to keep the connection alive
func (u *HTTPUI) SendHeartbeat() {
	u.sendSSEEvent("heartbeat", map[string]interface{}{
		"timestamp": time.Now(),
		"status":    "alive",
	})
}

// SendError sends an error event
func (u *HTTPUI) SendError(message string, err error) {
	errorMessage := message
	if err != nil {
		errorMessage = fmt.Sprintf("%s: %v", message, err)
	}

	// Send error in frontend-compatible format
	streamData := map[string]interface{}{
		"type":      "error",
		"content":   errorMessage,
		"timestamp": time.Now().Format(time.RFC3339),
		"metadata": map[string]interface{}{
			"source": "http_ui",
		},
	}

	u.sendFrontendCompatibleEvent(streamData)
}

// SendCompletion sends a completion event
func (u *HTTPUI) SendCompletion(success bool, message string) {
	// Send completion in frontend-compatible format
	streamData := map[string]interface{}{
		"type":      "done",
		"content":   message,
		"timestamp": time.Now().Format(time.RFC3339),
		"metadata": map[string]interface{}{
			"success":       success,
			"executionMode": "http-api",
			"sessionId":     u.sessionID,
		},
	}

	u.sendFrontendCompatibleEvent(streamData)
}

// 🔥 SendCommandApprovalRequest 发送命令批准请求事件（含风险信息）
func (u *HTTPUI) SendCommandApprovalRequest(approvalID, command, description, tool, riskLevel, riskDescription string) {
	streamData := map[string]interface{}{
		"type":            "command_approval_request",
		"approvalId":      approvalID,
		"command":         command,
		"description":     description,
		"tool":            tool,
		"riskLevel":       riskLevel,       // 风险等级: low/medium/high/critical
		"riskDescription": riskDescription, // 风险描述（中文）
		"timestamp":       time.Now().Format(time.RFC3339),
		"metadata": map[string]interface{}{
			"sessionId": u.sessionID,
			"timeout":   600, // 10分钟超时
		},
	}

	u.sendFrontendCompatibleEvent(streamData)
	klog.V(2).Infof("📤 [SSE] 发送命令批准请求: approvalId=%s, riskLevel=%s, command=%s", approvalID, riskLevel, command)
}

// 🔥 SendCommandRejected 发送命令被拒绝事件
func (u *HTTPUI) SendCommandRejected(approvalID, command, reason string) {
	streamData := map[string]interface{}{
		"type":       "command_rejected",
		"approvalId": approvalID, // 🔥 添加approvalId用于前端去重
		"command":    command,
		"content":    reason, // 🔥 添加content字段用于显示
		"reason":     reason,
		"timestamp":  time.Now().Format(time.RFC3339),
		"metadata": map[string]interface{}{
			"sessionId": u.sessionID,
		},
	}

	u.sendFrontendCompatibleEvent(streamData)
	klog.V(2).Infof("📤 [SSE] 发送命令拒绝事件: approvalId=%s, command=%s, reason=%s", approvalID, command, reason)
}

// 🔥 SendCommandApproved 发送命令已批准事件
func (u *HTTPUI) SendCommandApproved(approvalID, command string) {
	streamData := map[string]interface{}{
		"type":       "command_approved",
		"approvalId": approvalID, // 🔥 添加approvalId用于前端去重
		"command":    command,
		"timestamp":  time.Now().Format(time.RFC3339),
		"metadata": map[string]interface{}{
			"sessionId": u.sessionID,
		},
	}

	u.sendFrontendCompatibleEvent(streamData)
	klog.V(2).Infof("📤 [SSE] 发送命令批准事件: command=%s", command)
}

// Close closes the HTTP UI and cleans up resources
func (u *HTTPUI) Close() error {
	if u.closed {
		return nil
	}

	u.closed = true

	// Send final disconnection event in frontend-compatible format
	streamData := map[string]interface{}{
		"type":      "done",
		"content":   "Stream connection closed",
		"timestamp": time.Now().Format(time.RFC3339),
		"metadata": map[string]interface{}{
			"status":    "disconnected",
			"sessionId": u.sessionID,
		},
	}

	u.sendFrontendCompatibleEvent(streamData)

	// Close subscription
	if u.subscription != nil {
		return u.subscription.Close()
	}

	return nil
}
