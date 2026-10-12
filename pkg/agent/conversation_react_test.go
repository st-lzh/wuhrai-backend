package agent

import (
	"strings"
	"testing"
)

func TestParseReActResponseAcceptsValidAction(t *testing.T) {
	input := "```json\n" +
		`{"thought":"检查系统","action":{"name":"bash","reason":"只读检查","command":"uname -s","modifies_resource":"no"}}` +
		"\n```"

	response, err := parseReActResponse(input)
	if err != nil {
		t.Fatalf("解析合法 action 失败: %v", err)
	}
	if response.Action == nil || response.Action.Command != "uname -s" {
		t.Fatalf("action 解析结果不正确: %#v", response.Action)
	}
}

func TestParseReActResponseRecoversMalformedFinalAnswerQuotes(t *testing.T) {
	input := "```json\n" +
		`{"thought":"命令已完成","answer":"结果是"Darwin"，说明当前系统是 macOS。\n无需继续执行。"}` +
		"\n```"

	response, err := parseReActResponse(input)
	if err != nil {
		t.Fatalf("最终答复应当安全降级为文本: %v", err)
	}
	if response.Action != nil {
		t.Fatalf("容错后的最终答复不得生成 action: %#v", response.Action)
	}
	if response.Answer != "结果是\"Darwin\"，说明当前系统是 macOS。\n无需继续执行。" {
		t.Fatalf("最终答复内容不正确: %q", response.Answer)
	}
}

func TestParseReActResponseAcceptsPlainMarkdownFinalAnswer(t *testing.T) {
	input := "已获取本机所有 IPv4 地址，结果如下：\n\n" +
		"## 当前服务器内网 IP\n\n" +
		"**主内网 IP：`10.10.207.18/24`**"

	response, err := parseReActResponse(input)
	if err != nil {
		t.Fatalf("普通 Markdown 最终答复不应被当作 ReAct 解析错误: %v", err)
	}
	if response.Action != nil {
		t.Fatalf("普通 Markdown 最终答复不得生成 action: %#v", response.Action)
	}
	if response.Answer != input {
		t.Fatalf("最终答复内容不正确: %q", response.Answer)
	}
}

func TestParseReActResponseNeverExecutesUnfencedActionJSON(t *testing.T) {
	input := `{"thought":"执行命令","action":{"name":"bash","command":"uname -s"}}`

	response, err := parseReActResponse(input)
	if err != nil {
		t.Fatalf("无围栏内容应安全降级为文本: %v", err)
	}
	if response.Action != nil {
		t.Fatalf("没有 JSON 代码块的 action 绝不能进入命令执行: %#v", response.Action)
	}
	if response.Answer != input {
		t.Fatalf("安全降级后的文本不正确: %q", response.Answer)
	}
}

func TestParseReActResponseRejectsMalformedAction(t *testing.T) {
	input := "```json\n" +
		`{"thought":"执行命令","action":{"name":"bash","reason":"检查"主机"","command":"uname -s","modifies_resource":"no"}}` +
		"\n```"

	_, err := parseReActResponse(input)
	if err == nil {
		t.Fatal("畸形 action 必须拒绝，不能进入命令执行")
	}
	if !strings.Contains(err.Error(), "parsing JSON") {
		t.Fatalf("错误信息不正确: %v", err)
	}
}
