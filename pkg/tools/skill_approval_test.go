// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/approval"
)

func TestNewSkillTool_ValidatesApprovalPolicy(t *testing.T) {
	cases := []struct {
		policy  string
		wantErr bool
	}{
		{"", false},
		{"none", false},
		{"always", false},
		{"risk_based", false},
		{"weird", true},
	}
	for _, c := range cases {
		_, err := NewSkillTool(SkillConfig{
			Name: "t",
			Executor: SkillExecutor{
				Type:    "shell",
				Command: "echo hi",
			},
			ApprovalPolicy: c.policy,
		})
		if c.wantErr && err == nil {
			t.Errorf("policy %q: expected error", c.policy)
		}
		if !c.wantErr && err != nil {
			t.Errorf("policy %q: unexpected error: %v", c.policy, err)
		}
	}
}

func TestNewSkillTool_ValidatesRiskOverride(t *testing.T) {
	for _, level := range []string{"low", "medium", "high", "critical", "Medium", "HIGH"} {
		_, err := NewSkillTool(SkillConfig{
			Name: "t",
			Executor: SkillExecutor{
				Type:    "shell",
				Command: "echo hi",
			},
			RiskOverride: level,
		})
		if err != nil {
			t.Errorf("level %q: unexpected error: %v", level, err)
		}
	}
	_, err := NewSkillTool(SkillConfig{
		Name: "bad",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: "echo hi",
		},
		RiskOverride: "extreme",
	})
	if err == nil {
		t.Errorf("expected error for unknown risk level")
	}
}

func TestSkillTool_DryRunShellSkipsExecution(t *testing.T) {
	tool, err := NewSkillTool(SkillConfig{
		Name: "rm_tmp",
		Executor: SkillExecutor{
			Type: "shell",
			// 借用一个会失败/有副作用的命令断言"未真正执行"
			Command: "cat /this-path-definitely-does-not-exist",
			Timeout: 5,
		},
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}

	result, err := tool.Run(context.Background(), map[string]any{
		"dry_run": true,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	res := result.(*ExecResult)
	if !res.DryRun {
		t.Errorf("expected DryRun=true, got false")
	}
	if res.Error != "" {
		t.Errorf("dry-run should not produce an error from real exec; got %q", res.Error)
	}
	if !strings.Contains(res.Stdout, "[dry-run]") {
		t.Errorf("expected stdout to mark dry-run; got %q", res.Stdout)
	}
}

func TestSkillTool_DryRunStringTrue(t *testing.T) {
	tool, _ := NewSkillTool(SkillConfig{
		Name:     "t",
		Executor: SkillExecutor{Type: "shell", Command: "echo hi", Timeout: 5},
	})
	result, _ := tool.Run(context.Background(), map[string]any{"dry_run": "true"})
	if !result.(*ExecResult).DryRun {
		t.Errorf("expected DryRun=true with string \"true\"")
	}
}

func TestSkillTool_FunctionDefExposesDryRun(t *testing.T) {
	tool, _ := NewSkillTool(SkillConfig{
		Name:     "t",
		Executor: SkillExecutor{Type: "shell", Command: "echo hi"},
	})
	def := tool.FunctionDefinition()
	if _, ok := def.Parameters.Properties[SkillDryRunArg]; !ok {
		t.Errorf("expected dry_run parameter in function definition")
	}
}

func TestSkillTool_ApprovalAlwaysBlocks(t *testing.T) {
	tool, err := NewSkillTool(SkillConfig{
		Name: "approval_always",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: "echo benign",
			Timeout: 5,
		},
		ApprovalPolicy: ApprovalPolicyAlways,
	})
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}

	// 启动一个 goroutine 模拟"用户" — 找到 pending approval 后批准
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if id := findPendingApprovalForSkill(t, "approval_always"); id != "" {
				_ = approval.GetManager().RespondToApproval(id, true, "via test")
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	res, err := tool.Run(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	er := res.(*ExecResult)
	if er.Error != "" {
		t.Errorf("approved skill should run; got Error=%q", er.Error)
	}
	if !strings.Contains(er.Stdout, "benign") {
		t.Errorf("expected stdout to include command output, got %q", er.Stdout)
	}
}

func TestSkillTool_ApprovalAlwaysRejected(t *testing.T) {
	tool, _ := NewSkillTool(SkillConfig{
		Name: "approval_reject",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: "echo should-not-run",
			Timeout: 5,
		},
		ApprovalPolicy: ApprovalPolicyAlways,
	})

	// 模拟用户拒绝
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if id := findPendingApprovalForSkill(t, "approval_reject"); id != "" {
				_ = approval.GetManager().RespondToApproval(id, false, "用户拒绝")
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()

	res, _ := tool.Run(context.Background(), map[string]any{})
	er := res.(*ExecResult)
	if !strings.Contains(er.Error, "审批未通过") {
		t.Errorf("expected rejection error, got %q", er.Error)
	}
	if strings.Contains(er.Stdout, "should-not-run") {
		t.Errorf("rejected command must not execute; stdout=%q", er.Stdout)
	}
}

func TestSkillTool_ApprovalRiskBasedSkipsLowRisk(t *testing.T) {
	tool, _ := NewSkillTool(SkillConfig{
		Name: "risk_low_skip",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: "echo safe",
			Timeout: 5,
		},
		ApprovalPolicy: ApprovalPolicyRiskBased,
	})

	// 没有批准协程；如果代码错误地阻塞在 approval，测试会因 5s timeout 失败
	done := make(chan struct{})
	var er *ExecResult
	go func() {
		res, _ := tool.Run(context.Background(), map[string]any{})
		er = res.(*ExecResult)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("low-risk skill blocked on approval (should not)")
	}
	if er.Error != "" {
		t.Errorf("expected no error, got %q", er.Error)
	}
	if !strings.Contains(er.Stdout, "safe") {
		t.Errorf("expected execution; stdout=%q", er.Stdout)
	}
}

func TestSkillTool_RiskOverrideForcesApproval(t *testing.T) {
	tool, _ := NewSkillTool(SkillConfig{
		Name: "override_high",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: "echo benign", // 命令本身评估为 low
			Timeout: 5,
		},
		ApprovalPolicy: ApprovalPolicyRiskBased,
		RiskOverride:   "high",
	})

	// 模拟用户拒绝 — 验证 RiskOverride 触发了审批路径
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if id := findPendingApprovalForSkill(t, "override_high"); id != "" {
				_ = approval.GetManager().RespondToApproval(id, false, "via test")
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()

	res, _ := tool.Run(context.Background(), map[string]any{})
	er := res.(*ExecResult)
	if !strings.Contains(er.Error, "审批未通过") {
		t.Errorf("RiskOverride=high should have triggered approval; got error=%q stdout=%q",
			er.Error, er.Stdout)
	}
}

func TestSkillTool_NoPolicyMeansNoApproval(t *testing.T) {
	// ApprovalPolicy 缺省 — 即使命令命中风险规则也不阻塞（由全局机制处理）
	tool, _ := NewSkillTool(SkillConfig{
		Name: "no_policy",
		Executor: SkillExecutor{
			Type:    "shell",
			Command: "echo hi",
			Timeout: 5,
		},
	})

	done := make(chan struct{})
	var er *ExecResult
	go func() {
		res, _ := tool.Run(context.Background(), map[string]any{})
		er = res.(*ExecResult)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("no-policy skill blocked unexpectedly")
	}
	if er.Error != "" {
		t.Errorf("no-policy run should succeed, got %q", er.Error)
	}
}

// findPendingApprovalForSkill 扫描全局 approval manager，返回 skill 名匹配的 pending ID。
// 注意 pendingApprovals 是 sync.Map，扫描需要 Range。
func findPendingApprovalForSkill(t *testing.T, skillName string) string {
	t.Helper()
	var foundID string
	approval.GetManager().Range(func(id string, p *approval.PendingApproval) bool {
		if p.Tool == skillName {
			foundID = id
			return false
		}
		return true
	})
	return foundID
}
