package agent

import "testing"

func TestCommandApprovalPolicy_WebExplicitApprovalOverridesSkipPermissions(t *testing.T) {
	needsApproval, useChatApproval := commandApprovalPolicy(false, true, true, true, false, false, "no")
	if !needsApproval {
		t.Fatal("Web 显式开启人工审核时不应被 SkipPermissions 绕过")
	}
	if useChatApproval {
		t.Fatal("Web 请求应走 SSE 审批通道")
	}
}

func TestCommandApprovalPolicy_WebSkipPermissionsDisablesRiskOnlyApproval(t *testing.T) {
	needsApproval, _ := commandApprovalPolicy(false, false, true, true, false, true, "yes")
	if needsApproval {
		t.Fatal("未显式开启人工审核时，SkipPermissions 应关闭风险型自动审批")
	}
}

func TestCommandApprovalPolicy_ChatModificationRequiresApproval(t *testing.T) {
	needsApproval, useChatApproval := commandApprovalPolicy(false, false, true, false, true, false, "unknown")
	if !needsApproval || !useChatApproval {
		t.Fatal("聊天通道中的资源修改命令应进入聊天审批")
	}
}

func TestCommandApprovalPolicy_ApprovedSessionSkipsFurtherApproval(t *testing.T) {
	needsApproval, _ := commandApprovalPolicy(true, true, false, true, false, true, "yes")
	if needsApproval {
		t.Fatal("已批准整场会话后不应重复请求审批")
	}
}

func TestApprovalCommandText_UsesToolDescriptionWithoutCommandArgument(t *testing.T) {
	got := approvalCommandText(map[string]any{}, "[MCP: filesystem] list_allowed_directories()")
	if got != "[MCP: filesystem] list_allowed_directories()" {
		t.Fatalf("MCP 审批记录应显示工具描述，实际为 %q", got)
	}
}

func TestApprovalCommandText_PrefersExplicitCommand(t *testing.T) {
	got := approvalCommandText(map[string]any{"command": "printf ok"}, "bash()")
	if got != "printf ok" {
		t.Fatalf("命令工具应显示实际命令，实际为 %q", got)
	}
}
