package ui

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPUIFunctionCallPublishesCommandAndExecutionResult(t *testing.T) {
	doc := NewDocument()
	recorder := httptest.NewRecorder()
	httpUI, err := NewHTTPUI(doc, nil, recorder, "session-test")
	if err != nil {
		t.Fatalf("NewHTTPUI() error = %v", err)
	}
	defer httpUI.Close()

	block := NewFunctionCallRequestBlock().
		SetDescription("df -h").
		SetToolName("bash")
	doc.AddBlock(block)
	block.SetResult(map[string]any{
		"stdout":    "disk ok\n",
		"exit_code": 0,
	})

	var commandEvents []map[string]any
	for _, line := range strings.Split(recorder.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
			continue
		}
		if event["type"] == "command" {
			commandEvents = append(commandEvents, event)
		}
	}

	if len(commandEvents) != 2 {
		t.Fatalf("command 事件数 = %d，期望 2（命令 + 执行结果）", len(commandEvents))
	}
	firstMetadata, _ := commandEvents[0]["metadata"].(map[string]any)
	if firstMetadata["result"] != nil {
		t.Fatalf("首个 command 事件不应已有结果: %#v", firstMetadata["result"])
	}
	secondMetadata, _ := commandEvents[1]["metadata"].(map[string]any)
	result, ok := secondMetadata["result"].(map[string]any)
	if !ok || result["stdout"] != "disk ok\n" {
		t.Fatalf("第二个 command 事件缺少真实结果: %#v", secondMetadata["result"])
	}
}
