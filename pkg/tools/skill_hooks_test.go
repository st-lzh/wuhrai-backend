// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"strings"
	"testing"
)

// fakeLookup 实现 hookSkillLookup —— 让测试无需触碰全局 Tools 注册表。
type fakeLookup struct {
	tools map[string]Tool
}

func (f *fakeLookup) Lookup(name string) Tool { return f.tools[name] }

func newFakeLookup(skills ...*SkillTool) *fakeLookup {
	m := make(map[string]Tool, len(skills))
	for _, s := range skills {
		m[s.config.Name] = s
	}
	return &fakeLookup{tools: m}
}

// echoSkill 是一个"几乎不会失败"的 shell skill，用 /bin/echo 写出参数。
// 它的 stdout 被设计成可被 outputs raw 直接抽取。
func echoSkill(t *testing.T, name string, command string, outputs []SkillOutput) *SkillTool {
	t.Helper()
	tool, err := NewSkillTool(SkillConfig{
		Name:        name,
		Description: name,
		Executor: SkillExecutor{
			Type:    ExecutorShell,
			Command: command,
			Timeout: 5,
		},
		Outputs: outputs,
	})
	if err != nil {
		t.Fatalf("构造 %s 失败: %v", name, err)
	}
	return tool
}

// failSkill 总是失败（exit 1）
func failSkill(t *testing.T, name string) *SkillTool {
	t.Helper()
	tool, err := NewSkillTool(SkillConfig{
		Name:        name,
		Description: name,
		Executor: SkillExecutor{
			Type:    ExecutorShell,
			Command: "exit 7",
			Timeout: 5,
		},
	})
	if err != nil {
		t.Fatalf("构造 %s 失败: %v", name, err)
	}
	return tool
}

// --- validateHookRefs ---

func TestValidateHookRefs_Empty(t *testing.T) {
	if err := validateHookRefs("p", "preHooks", nil); err != nil {
		t.Fatalf("nil 不应报错: %v", err)
	}
}

func TestValidateHookRefs_EmptySkillName(t *testing.T) {
	err := validateHookRefs("p", "preHooks", []SkillHookRef{{Skill: ""}})
	if err == nil {
		t.Fatal("空 skill 名应被拒绝")
	}
}

func TestValidateHookRefs_SelfReference(t *testing.T) {
	err := validateHookRefs("p", "preHooks", []SkillHookRef{{Skill: "p"}})
	if err == nil || !strings.Contains(err.Error(), "自身") {
		t.Fatalf("引用自身应被拒绝，got %v", err)
	}
}

func TestValidateHookRefs_BadTemplate(t *testing.T) {
	err := validateHookRefs("p", "preHooks", []SkillHookRef{
		{Skill: "x", Args: map[string]string{"k": "{{ .broken"}},
	})
	if err == nil {
		t.Fatal("非法 args 模板应被拒绝")
	}
}

// --- NewSkillTool 集成校验 ---

func TestNewSkillTool_ValidatesHooks(t *testing.T) {
	_, err := NewSkillTool(SkillConfig{
		Name:        "main",
		Description: "x",
		Executor:    SkillExecutor{Type: ExecutorShell, Command: "echo ok"},
		PreHooks:    []SkillHookRef{{Skill: ""}},
	})
	if err == nil {
		t.Fatal("PreHooks 校验失败应被 NewSkillTool 提前抛出")
	}
}

// --- 运行时编排 ---

// outputsOf 安全地从一个 *ExecResult.Steps 拿到 phase=X 的第一个 step
func findStep(t *testing.T, result *ExecResult, phase string) *StepResult {
	t.Helper()
	for _, s := range result.Steps {
		if s.Phase == phase {
			return s
		}
	}
	return nil
}

func TestRun_NoHooks_FastPath(t *testing.T) {
	tool := echoSkill(t, "noop", "echo hello", nil)
	ctx := WithHookSkillLookup(context.Background(), newFakeLookup(tool))
	raw, err := tool.Run(ctx, map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	r := raw.(*ExecResult)
	if r.Steps != nil {
		t.Errorf("无 hook 时 Steps 应为 nil，得到 %v", r.Steps)
	}
	if strings.TrimSpace(r.Stdout) != "hello" {
		t.Errorf("主步骤 stdout 错: %q", r.Stdout)
	}
}

func TestRun_PostHook_SeesMainOutputs(t *testing.T) {
	// main 输出 release id，post hook 把它 echo 出来
	mainSkill, err := NewSkillTool(SkillConfig{
		Name:        "deploy",
		Description: "deploy",
		Executor:    SkillExecutor{Type: ExecutorShell, Command: "echo rel-42"},
		Outputs:     []SkillOutput{{Name: "release_id"}},
		PostHooks: []SkillHookRef{
			{Skill: "notify", Args: map[string]string{"msg": "released {{.steps.main.outputs.release_id}}"}},
		},
	})
	if err != nil {
		t.Fatalf("构造 deploy 失败: %v", err)
	}
	notify := echoSkill(t, "notify", "echo {{.msg}}", []SkillOutput{{Name: "echoed"}})

	ctx := WithHookSkillLookup(context.Background(), newFakeLookup(mainSkill, notify))
	raw, err := mainSkill.Run(ctx, map[string]any{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	r := raw.(*ExecResult)
	if r.Outputs["release_id"] != "rel-42" {
		t.Fatalf("main outputs 错: %v", r.Outputs)
	}
	postStep := findStep(t, r, "post")
	if postStep == nil {
		t.Fatal("应该有一条 post step 结果")
	}
	if !strings.Contains(postStep.Stdout, "released rel-42") {
		t.Errorf("post hook 没有渲染到 main outputs: stdout=%q", postStep.Stdout)
	}
}

func TestRun_PreHookFails_SkipsMain_RunsOnFailure(t *testing.T) {
	bad := failSkill(t, "broken_pre")
	mainSkill, err := NewSkillTool(SkillConfig{
		Name:        "deploy_pre_fail",
		Description: "x",
		Executor:    SkillExecutor{Type: ExecutorShell, Command: "echo MAIN_RAN"},
		PreHooks:    []SkillHookRef{{Skill: "broken_pre"}},
		OnFailure:   []SkillHookRef{{Skill: "rollback"}},
	})
	if err != nil {
		t.Fatalf("构造主 skill: %v", err)
	}
	rollback := echoSkill(t, "rollback", "echo rolled-back", nil)

	ctx := WithHookSkillLookup(context.Background(), newFakeLookup(mainSkill, bad, rollback))
	raw, _ := mainSkill.Run(ctx, map[string]any{})
	r := raw.(*ExecResult)

	// main 不应该执行
	if strings.Contains(r.Stdout, "MAIN_RAN") {
		t.Error("pre 失败时不应执行 main")
	}
	if r.Error == "" || !strings.Contains(r.Error, "pre-hook") {
		t.Errorf("应当返回 pre-hook 失败信息，得到 %q", r.Error)
	}
	// onFailure 应当执行
	of := findStep(t, r, "on_failure")
	if of == nil {
		t.Fatal("应执行 onFailure hook")
	}
	if !strings.Contains(of.Stdout, "rolled-back") {
		t.Errorf("onFailure stdout 错: %q", of.Stdout)
	}
}

func TestRun_MainFails_RunsOnFailure_SkipsPost(t *testing.T) {
	rollback := echoSkill(t, "rollback2", "echo rb", nil)
	post := echoSkill(t, "post2", "echo SHOULD_NOT_RUN", nil)
	mainSkill, err := NewSkillTool(SkillConfig{
		Name:        "deploy_main_fail",
		Description: "x",
		Executor:    SkillExecutor{Type: ExecutorShell, Command: "exit 13"},
		PostHooks:   []SkillHookRef{{Skill: "post2"}},
		OnFailure:   []SkillHookRef{{Skill: "rollback2"}},
	})
	if err != nil {
		t.Fatalf("构造主 skill: %v", err)
	}

	ctx := WithHookSkillLookup(context.Background(), newFakeLookup(mainSkill, post, rollback))
	raw, _ := mainSkill.Run(ctx, map[string]any{})
	r := raw.(*ExecResult)

	if r.ExitCode != 13 {
		t.Errorf("应保留 main exit_code=13，得到 %d", r.ExitCode)
	}
	if findStep(t, r, "post") != nil {
		t.Error("main 失败时不应执行 post hook")
	}
	if findStep(t, r, "on_failure") == nil {
		t.Error("应执行 onFailure hook")
	}
}

func TestRun_CycleDetection(t *testing.T) {
	// a → b → a 形成循环
	a, err := NewSkillTool(SkillConfig{
		Name:        "a",
		Description: "a",
		Executor:    SkillExecutor{Type: ExecutorShell, Command: "echo a"},
		PostHooks:   []SkillHookRef{{Skill: "b"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewSkillTool(SkillConfig{
		Name:        "b",
		Description: "b",
		Executor:    SkillExecutor{Type: ExecutorShell, Command: "echo b"},
		PostHooks:   []SkillHookRef{{Skill: "a"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := WithHookSkillLookup(context.Background(), newFakeLookup(a, b))
	raw, _ := a.Run(ctx, map[string]any{})
	r := raw.(*ExecResult)
	// 从 a 角度看：a 主成功 → 跑 b 的 post (a 主成功 + b 主成功 + b 想跑 a)
	// b 的 post hook 调 a → ctx 调用栈含 [a, b] → 命中循环检测 → b 的 post 失败
	// b 失败回到 a 的 post → a 的 post hook 失败
	if r.Error == "" || !strings.Contains(r.Error, "post-hook") {
		t.Errorf("a 应当感知 b 失败并写入 Error: %q", r.Error)
	}
}

func TestRun_HookTargetMissing(t *testing.T) {
	mainSkill, err := NewSkillTool(SkillConfig{
		Name:        "missing_target",
		Description: "x",
		Executor:    SkillExecutor{Type: ExecutorShell, Command: "echo ok"},
		PostHooks:   []SkillHookRef{{Skill: "ghost"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithHookSkillLookup(context.Background(), newFakeLookup(mainSkill))
	raw, _ := mainSkill.Run(ctx, map[string]any{})
	r := raw.(*ExecResult)
	if !strings.Contains(r.Error, "ghost") {
		t.Errorf("应当报告找不到目标 skill，got %q", r.Error)
	}
}

func TestRun_DryRunPropagates(t *testing.T) {
	post := echoSkill(t, "post_dr", "echo IF_RAN", nil)
	mainSkill, err := NewSkillTool(SkillConfig{
		Name:        "dr_main",
		Description: "x",
		Executor:    SkillExecutor{Type: ExecutorShell, Command: "echo ok"},
		PostHooks:   []SkillHookRef{{Skill: "post_dr"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := WithHookSkillLookup(context.Background(), newFakeLookup(mainSkill, post))
	raw, _ := mainSkill.Run(ctx, map[string]any{SkillDryRunArg: true})
	r := raw.(*ExecResult)
	if !r.DryRun {
		t.Error("main 应当为 dry-run")
	}
	postStep := findStep(t, r, "post")
	if postStep == nil {
		t.Fatal("post 应被记录")
	}
	if !postStep.DryRun {
		t.Errorf("post 也应是 dry-run，got DryRun=%v stdout=%q", postStep.DryRun, postStep.Stdout)
	}
	if !strings.HasPrefix(postStep.Stdout, "[dry-run]") {
		t.Errorf("dry-run 模式下 post stdout 应当以 [dry-run] 开头，得到 %q", postStep.Stdout)
	}
}

func TestRun_ParentArgsVisibleToHook(t *testing.T) {
	notify := echoSkill(t, "notify_p", "echo {{.line}}", []SkillOutput{{Name: "echoed"}})
	mainSkill, err := NewSkillTool(SkillConfig{
		Name:        "with_parent_args",
		Description: "x",
		Parameters:  []SkillParameter{{Name: "env", Type: "string", Required: true}},
		Executor:    SkillExecutor{Type: ExecutorShell, Command: "echo deploying-{{.env}}"},
		Outputs:     []SkillOutput{{Name: "msg"}},
		PostHooks: []SkillHookRef{
			{Skill: "notify_p", Args: map[string]string{"line": "env={{.parent.env}} msg={{.steps.main.outputs.msg}}"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := WithHookSkillLookup(context.Background(), newFakeLookup(mainSkill, notify))
	raw, err := mainSkill.Run(ctx, map[string]any{"env": "prod"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	r := raw.(*ExecResult)
	postStep := findStep(t, r, "post")
	if postStep == nil {
		t.Fatal("post step missing")
	}
	want := "env=prod msg=deploying-prod"
	if !strings.Contains(postStep.Stdout, want) {
		t.Errorf("post stdout 应当包含 %q，实际 %q", want, postStep.Stdout)
	}
}
