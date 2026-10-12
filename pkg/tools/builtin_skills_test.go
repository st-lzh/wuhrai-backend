// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"strings"
	"testing"
)

// 内置 skill 列表里所有条目都能成功构造（schema/template/policy/risk override 都有效）
func TestBuiltinSkills_AllConstruct(t *testing.T) {
	for _, cfg := range BuiltinSkills {
		if _, err := NewSkillTool(cfg); err != nil {
			t.Errorf("builtin skill %q failed to construct: %v", cfg.Name, err)
		}
	}
}

// 部署类 skill 应当声明明确的 ApprovalPolicy（不是默认 none）
func TestBuiltinSkills_DeploymentSkillsHaveApproval(t *testing.T) {
	want := map[string]string{
		"kubectl_rollout_restart": ApprovalPolicyRiskBased,
		"helm_upgrade":            ApprovalPolicyAlways,
		"helm_rollback":           ApprovalPolicyAlways,
	}
	for _, cfg := range BuiltinSkills {
		expected, ok := want[cfg.Name]
		if !ok {
			continue
		}
		if cfg.ApprovalPolicy != expected {
			t.Errorf("skill %s: expected ApprovalPolicy=%q, got %q", cfg.Name, expected, cfg.ApprovalPolicy)
		}
	}
}

// 只读类 skill 不应触发审批
func TestBuiltinSkills_ReadonlyHaveNoApproval(t *testing.T) {
	readonly := []string{
		"kubectl_rollout_status",
		"helm_status",
		"kubectl_logs",
		"check_disk",
		"get_server_status",
	}
	policies := map[string]string{}
	for _, cfg := range BuiltinSkills {
		policies[cfg.Name] = cfg.ApprovalPolicy
	}
	for _, name := range readonly {
		p, ok := policies[name]
		if !ok {
			t.Errorf("skill %s missing from BuiltinSkills", name)
			continue
		}
		if p != "" && p != ApprovalPolicyNone {
			t.Errorf("readonly skill %s should not require approval, got %q", name, p)
		}
	}
}

// kubectl/helm 类型的 command 必须以正确前缀开头（discovery 模式下 list_skills 也会暴露）
func TestBuiltinSkills_PrefixesMatchType(t *testing.T) {
	for _, cfg := range BuiltinSkills {
		switch cfg.Executor.Type {
		case ExecutorKubectl:
			if !strings.HasPrefix(strings.TrimSpace(cfg.Executor.Command), "kubectl") {
				t.Errorf("kubectl skill %s template must start with 'kubectl'; got %q", cfg.Name, cfg.Executor.Command)
			}
		case ExecutorHelm:
			if !strings.HasPrefix(strings.TrimSpace(cfg.Executor.Command), "helm") {
				t.Errorf("helm skill %s template must start with 'helm'; got %q", cfg.Name, cfg.Executor.Command)
			}
		}
	}
}

// 端到端：通过 invoke_skill 元工具用 dry-run 调用 helm_upgrade 应该返回渲染后的命令
func TestBuiltinSkills_HelmUpgradeDryRunViaDiscovery(t *testing.T) {
	registry := NewSkillRegistry()
	if added := registry.AddConfigs(BuiltinSkills, nil); added == 0 {
		t.Fatalf("registry empty after adding builtins")
	}
	invoke := NewInvokeSkillTool(registry)

	res, err := invoke.Run(context.Background(), map[string]any{
		"name": "helm_upgrade",
		"args": map[string]any{
			"release":   "my-app",
			"chart":     "./chart",
			"namespace": "prod",
		},
		"dry_run": true,
	})
	if err != nil {
		t.Fatalf("invoke_skill: %v", err)
	}
	er := res.(*ExecResult)
	if !er.DryRun {
		t.Errorf("expected DryRun=true on dry-run path")
	}
	for _, frag := range []string{"helm upgrade --install", "my-app", "./chart", "--namespace 'prod'", "--atomic --wait"} {
		if !strings.Contains(er.Stdout, frag) {
			t.Errorf("expected rendered command to contain %q; got %q", frag, er.Stdout)
		}
	}
}

// list_skills 元工具按 deployment 分类应该过滤出全部内置部署 skill。
// 注意：本测试维护的列表与 BuiltinSkills 里 Category=="deployment" 的条目一一对应，
// 加新的部署 skill 时需要同步更新；不建议改成"只校验大于等于"避免漏检命名错误。
func TestBuiltinSkills_ListSkillsDeploymentCategory(t *testing.T) {
	registry := NewSkillRegistry()
	registry.AddConfigs(BuiltinSkills, nil)
	list := NewListSkillsTool(registry)

	res, _ := list.Run(context.Background(), map[string]any{
		"category": "deployment",
	})
	m := res.(map[string]any)
	deployment := []string{
		// 旧 7 个
		"kubectl_rollout_status",
		"kubectl_rollout_restart",
		"helm_upgrade",
		"helm_rollback",
		"helm_status",
		"kubectl_logs",
		"ensure_namespace",
		// P1-1 续：补齐 image / scale / canary / blue_green / db_migrate
		"kubectl_set_image",
		"kubectl_scale",
		"canary_create",
		"blue_green_swap",
		"db_migrate",
	}
	if got := m["count"].(int); got != len(deployment) {
		t.Errorf("expected %d deployment skills, got %d", len(deployment), got)
	}
	seen := map[string]bool{}
	for _, s := range m["skills"].([]SkillSummary) {
		seen[s.Name] = true
	}
	for _, name := range deployment {
		if !seen[name] {
			t.Errorf("deployment category missing %s", name)
		}
	}
}
