// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestResolveSecretValue_Literal(t *testing.T) {
	got, err := resolveSecretValue(context.Background(), "hello")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != "hello" {
		t.Errorf("literal should pass through; got %q", got)
	}
}

func TestResolveSecretValue_EmptyOK(t *testing.T) {
	got, err := resolveSecretValue(context.Background(), "")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != "" {
		t.Errorf("empty should remain empty; got %q", got)
	}
}

func TestResolveSecretValue_EnvBackend(t *testing.T) {
	t.Setenv("TEST_LARK_TOKEN", "tok-xyz")
	got, err := resolveSecretValue(context.Background(), "secret://env/TEST_LARK_TOKEN")
	if err != nil {
		t.Fatalf("env resolve: %v", err)
	}
	if got != "tok-xyz" {
		t.Errorf("expected tok-xyz; got %q", got)
	}
}

func TestEnvForExecutor_InjectsSkillEnv(t *testing.T) {
	t.Setenv("FOO_BACKEND_TOKEN", "secret-value")

	cfg := SkillConfig{
		Name:        "x",
		Description: "test",
		Category:    "test",
		Parameters:  []SkillParameter{},
		Executor: SkillExecutor{
			Type:    ExecutorShell,
			Command: "echo hello",
			Env: []SkillEnv{
				{Name: "LITERAL_VAL", Value: "literal-x"},
				{Name: "FROM_SECRET", Value: "secret://env/FOO_BACKEND_TOKEN"},
			},
		},
	}
	tool, err := NewSkillTool(cfg)
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}

	env := tool.envForExecutor(context.Background())
	if env["LITERAL_VAL"] != "literal-x" {
		t.Errorf("LITERAL_VAL: got %q want literal-x", env["LITERAL_VAL"])
	}
	if env["FROM_SECRET"] != "secret-value" {
		t.Errorf("FROM_SECRET: got %q want secret-value", env["FROM_SECRET"])
	}
}

func TestEnvForExecutor_BadSecretSkipped(t *testing.T) {
	cfg := SkillConfig{
		Name:        "x",
		Description: "test",
		Category:    "test",
		Parameters:  []SkillParameter{},
		Executor: SkillExecutor{
			Type:    ExecutorShell,
			Command: "echo hello",
			Env: []SkillEnv{
				{Name: "GOOD", Value: "literal-x"},
				{Name: "BAD", Value: "secret://nonexistent-backend/whatever"},
			},
		},
	}
	tool, err := NewSkillTool(cfg)
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	env := tool.envForExecutor(context.Background())
	if env["GOOD"] != "literal-x" {
		t.Errorf("GOOD literal should still be injected, got %q", env["GOOD"])
	}
	if _, present := env["BAD"]; present {
		t.Errorf("BAD secret should be skipped on resolve failure")
	}
}

// 验证 lark_webhook_notify 内置 skill 能正常构造并把 env 暴露到子进程
func TestBuiltinLarkWebhook_Constructs(t *testing.T) {
	for _, cfg := range BuiltinSkills {
		if cfg.Name != "lark_webhook_notify" {
			continue
		}
		tool, err := NewSkillTool(cfg)
		if err != nil {
			t.Fatalf("lark_webhook_notify failed to construct: %v", err)
		}
		t.Setenv("LARK_WEBHOOK_URL", "https://example.com/hook")
		env := tool.envForExecutor(context.Background())
		if env["LARK_WEBHOOK_URL"] != "https://example.com/hook" {
			t.Errorf("LARK_WEBHOOK_URL should resolve from env; got %q", env["LARK_WEBHOOK_URL"])
		}
		return
	}
	t.Fatalf("lark_webhook_notify not in BuiltinSkills")
}

// 验证 dry-run 渲染时 env 不必参与，但命令模板里能看到占位的 env 引用
func TestBuiltinLarkWebhook_DryRunRendersCommand(t *testing.T) {
	for _, cfg := range BuiltinSkills {
		if cfg.Name != "lark_webhook_notify" {
			continue
		}
		tool, err := NewSkillTool(cfg)
		if err != nil {
			t.Fatalf("err: %v", err)
		}
		res, err := tool.Run(context.Background(), map[string]any{
			"text":           "deployed v1.2.3 to prod",
			"title":          "deploy",
			SkillDryRunArg:   true,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		er := res.(*ExecResult)
		if !er.DryRun {
			t.Errorf("expected DryRun=true")
		}
		if !strings.Contains(er.Stdout, "LARK_WEBHOOK_URL") {
			t.Errorf("rendered command should reference LARK_WEBHOOK_URL; got: %s", er.Stdout)
		}
		if !strings.Contains(er.Stdout, "deployed v1.2.3 to prod") {
			t.Errorf("user text should appear in rendered command; got: %s", er.Stdout)
		}
		return
	}
	t.Fatalf("lark_webhook_notify not in BuiltinSkills")
}

func TestBuiltinTccli_HasEnvInjection(t *testing.T) {
	t.Setenv("TENCENTCLOUD_SECRET_ID", "sid")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "skey")
	for _, cfg := range BuiltinSkills {
		if cfg.Name != "tccli_run" {
			continue
		}
		tool, _ := NewSkillTool(cfg)
		env := tool.envForExecutor(context.Background())
		if env["TENCENTCLOUD_SECRET_ID"] != "sid" {
			t.Errorf("TENCENTCLOUD_SECRET_ID missing; got %q", env["TENCENTCLOUD_SECRET_ID"])
		}
		if env["TENCENTCLOUD_SECRET_KEY"] != "skey" {
			t.Errorf("TENCENTCLOUD_SECRET_KEY missing; got %q", env["TENCENTCLOUD_SECRET_KEY"])
		}
		return
	}
	t.Fatalf("tccli_run not in BuiltinSkills")
}

// 验证已注册的 CLI 类 skill 都有 env 声明（即不会指望 process env 隐式生效）
func TestBuiltinCLISkills_HaveEnvDeclared(t *testing.T) {
	cliSkills := []string{"lark_webhook_notify", "lark_bitable_append", "lark_doc_create", "tccli_run", "aliyun_cli_run"}
	for _, name := range cliSkills {
		var found bool
		for _, cfg := range BuiltinSkills {
			if cfg.Name == name {
				found = true
				if len(cfg.Executor.Env) == 0 {
					t.Errorf("CLI/notification skill %q should declare Env list", name)
				}
			}
		}
		if !found {
			t.Errorf("expected CLI skill %q to be in BuiltinSkills", name)
		}
	}
	_ = os.Getenv // keep import
}
