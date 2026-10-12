// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 本文件覆盖 P1-1 续 五个新增部署 skill：
//   kubectl_set_image / kubectl_scale / canary_create / blue_green_swap / db_migrate
// 重点验证：
//   - 模板渲染（dry-run 拿到的 stdout 包含关键片段）
//   - ApprovalPolicy 设置正确
//   - canary_create 的 Idempotent Check 存在且渲染参数

package tools

import (
	"context"
	"strings"
	"testing"
)

// 一个 helper：通过 invoke_skill 元工具用 dry-run 调用 skill，拿回 ExecResult
func invokeDryRun(t *testing.T, skillName string, args map[string]any) *ExecResult {
	t.Helper()
	registry := NewSkillRegistry()
	if added := registry.AddConfigs(BuiltinSkills, nil); added == 0 {
		t.Fatalf("registry empty after adding builtins")
	}
	invoke := NewInvokeSkillTool(registry)

	full := map[string]any{
		"name":    skillName,
		"args":    args, // invoke_skill 使用 "args" 字段，不是 "arguments"
		"dry_run": true,
	}
	res, err := invoke.Run(context.Background(), full)
	if err != nil {
		t.Fatalf("invoke %s dry-run err: %v", skillName, err)
	}
	er, ok := res.(*ExecResult)
	if !ok {
		t.Fatalf("invoke %s: expected *ExecResult, got %T", skillName, res)
	}
	if !er.DryRun {
		t.Fatalf("invoke %s: expected DryRun=true", skillName)
	}
	return er
}

func TestBuiltinSkill_KubectlSetImage_DryRun(t *testing.T) {
	er := invokeDryRun(t, "kubectl_set_image", map[string]any{
		"namespace": "billing",
		"kind":      "deployment",
		"name":      "payment-svc",
		"container": "app",
		"image":     "registry.example.com/payment:v1.4.1",
	})
	// 字符串参数会经 shell 安全单引号包裹；裸字符串/操作符（=、/）不会被引号。
	for _, frag := range []string{
		"kubectl",
		"-n 'billing'",
		"set image",
		"'deployment'/'payment-svc'",
		"'app'='registry.example.com/payment:v1.4.1'",
	} {
		if !strings.Contains(er.Stdout, frag) {
			t.Errorf("rendered cmd missing %q\n--full--\n%s", frag, er.Stdout)
		}
	}
}

func TestBuiltinSkill_KubectlSetImage_RequiresApproval(t *testing.T) {
	for _, cfg := range BuiltinSkills {
		if cfg.Name != "kubectl_set_image" {
			continue
		}
		if cfg.ApprovalPolicy != ApprovalPolicyAlways {
			t.Errorf("kubectl_set_image: expected always-approval, got %q", cfg.ApprovalPolicy)
		}
		if !cfg.Idempotent {
			t.Errorf("kubectl_set_image: expected Idempotent=true (set image is no-op when same)")
		}
		return
	}
	t.Fatal("kubectl_set_image not found in BuiltinSkills")
}

func TestBuiltinSkill_KubectlScale_DryRun(t *testing.T) {
	er := invokeDryRun(t, "kubectl_scale", map[string]any{
		"namespace": "prod",
		"kind":      "deployment",
		"name":      "web",
		"replicas":  10,
	})
	for _, frag := range []string{"scale", "'deployment'/'web'", "--replicas=10"} {
		if !strings.Contains(er.Stdout, frag) {
			t.Errorf("rendered cmd missing %q\n--full--\n%s", frag, er.Stdout)
		}
	}
}

func TestBuiltinSkill_KubectlScale_HasMediumRiskOverride(t *testing.T) {
	for _, cfg := range BuiltinSkills {
		if cfg.Name != "kubectl_scale" {
			continue
		}
		if cfg.ApprovalPolicy != ApprovalPolicyRiskBased {
			t.Errorf("kubectl_scale: expected risk_based, got %q", cfg.ApprovalPolicy)
		}
		if cfg.RiskOverride != "medium" {
			t.Errorf("kubectl_scale: expected RiskOverride=medium, got %q", cfg.RiskOverride)
		}
		return
	}
	t.Fatal("kubectl_scale not found")
}

func TestBuiltinSkill_CanaryCreate_DryRunRendersJqPipeline(t *testing.T) {
	er := invokeDryRun(t, "canary_create", map[string]any{
		"namespace": "billing",
		"name":      "payment-svc",
		"container": "app",
		"image":     "registry.example.com/payment:v1.5.0-rc1",
		"replicas":  2,
	})
	// {{.name}} 被 shell 安全包成 'payment-svc'，模板里再拼 -canary 后缀，最终 jq --arg name "'payment-svc'-canary"。
	// shell 看到这串字符串：'payment-svc'-canary 经 shell 拼接还原成 payment-svc-canary，行为正确。
	for _, frag := range []string{
		"kubectl -n 'billing' get deployment 'payment-svc'",
		`"'payment-svc'-canary"`,         // jq --arg name 的实际渲染结果
		".spec.replicas=$rep",             // jq 动作
		"--argjson rep 2",                 // 副本数（int 不加引号）
		"kubectl -n 'billing' apply -f -", // 收尾 apply
	} {
		if !strings.Contains(er.Stdout, frag) {
			t.Errorf("canary_create rendered cmd missing %q\n--full--\n%s", frag, er.Stdout)
		}
	}
}

func TestBuiltinSkill_CanaryCreate_HasIdempotentCheck(t *testing.T) {
	for _, cfg := range BuiltinSkills {
		if cfg.Name != "canary_create" {
			continue
		}
		if !cfg.Idempotent {
			t.Errorf("canary_create: expected Idempotent=true")
		}
		if cfg.Check == nil {
			t.Fatalf("canary_create: expected Check != nil")
		}
		if !strings.Contains(cfg.Check.Command, "{{.name}}-canary") {
			t.Errorf("canary_create.Check should probe -canary deployment; got %q", cfg.Check.Command)
		}
		return
	}
	t.Fatal("canary_create not found")
}

func TestBuiltinSkill_BlueGreenSwap_DryRun(t *testing.T) {
	er := invokeDryRun(t, "blue_green_swap", map[string]any{
		"namespace": "prod",
		"service":   "web-svc",
		"target":    "green",
	})
	// 注意：模板里的字符串参数经 shell 安全拼接会被单引号包裹，渲染结果是 `'green'` 而不是裸 green。
	// 这是有意为之（防 shell 注入）。
	for _, frag := range []string{
		"kubectl",
		"-n 'prod'",
		"patch service 'web-svc'",
		`"version":"'green'"`,
	} {
		if !strings.Contains(er.Stdout, frag) {
			t.Errorf("blue_green_swap rendered cmd missing %q\n--full--\n%s", frag, er.Stdout)
		}
	}
}

func TestBuiltinSkill_BlueGreenSwap_TargetEnumEnforced(t *testing.T) {
	for _, cfg := range BuiltinSkills {
		if cfg.Name != "blue_green_swap" {
			continue
		}
		var found bool
		for _, p := range cfg.Parameters {
			if p.Name != "target" {
				continue
			}
			found = true
			if len(p.Enum) != 2 {
				t.Errorf("target enum should have 2 values (blue, green), got %v", p.Enum)
			}
		}
		if !found {
			t.Errorf("blue_green_swap missing 'target' parameter")
		}
		return
	}
	t.Fatal("blue_green_swap not found")
}

func TestBuiltinSkill_DBMigrate_DryRunRendersToolBranches(t *testing.T) {
	// 用 alembic 这一支验证渲染：模板里的 case 分支保留所有 case 文本，
	// 不会因为 tool=alembic 就丢掉其他分支（dry-run 不执行 shell，case 是 shell 解释的）。
	er := invokeDryRun(t, "db_migrate", map[string]any{
		"tool":     "alembic",
		"work_dir": "/srv/app",
	})
	// 字符串参数会被 shell 安全拼接（单引号包裹），cd 后面是 "'/srv/app'" 而不是 "/srv/app"。
	for _, frag := range []string{
		`cd "'/srv/app'"`,
		`case "'alembic'" in`,
		`migrate -database "$DATABASE_URL"`,
		`flyway -url="$DATABASE_URL"`,
		`alembic upgrade head`,
		`bundle exec rails db:migrate`,
	} {
		if !strings.Contains(er.Stdout, frag) {
			t.Errorf("db_migrate rendered cmd missing %q\n--full--\n%s", frag, er.Stdout)
		}
	}
}

func TestBuiltinSkill_DBMigrate_HasDatabaseUrlEnv(t *testing.T) {
	for _, cfg := range BuiltinSkills {
		if cfg.Name != "db_migrate" {
			continue
		}
		if cfg.ApprovalPolicy != ApprovalPolicyAlways {
			t.Errorf("db_migrate: expected always-approval, got %q", cfg.ApprovalPolicy)
		}
		var hasDB bool
		for _, e := range cfg.Executor.Env {
			if e.Name == "DATABASE_URL" && strings.HasPrefix(e.Value, "secret://") {
				hasDB = true
			}
		}
		if !hasDB {
			t.Errorf("db_migrate must declare DATABASE_URL via secret:// URI")
		}
		return
	}
	t.Fatal("db_migrate not found")
}
