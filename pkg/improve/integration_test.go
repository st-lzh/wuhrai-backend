// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 本文件验证 self-improving 真正接到 Conversation 上之后能闭环：
//   1) Capturer + LessonStore 挂到 ctx
//   2) 任意 tool（这里用一个 fake SkillTool）执行后 outcomes 文件被写
//   3) 失败 outcome 自动转 lesson 进 store
//
// 这层测试覆盖"wiring 真的活的"，区别于 capture_test 的单元粒度。
// 不依赖 pkg/agent（避免循环 import）；用 ctx + Capturer.Capture 直接走最小路径。

package improve

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegration_CtxBoundCapturer_WritesOutcomesAndAutoPromotes(t *testing.T) {
	dir := t.TempDir()
	cap, err := NewCapturer(filepath.Join(dir, "outcomes"))
	if err != nil {
		t.Fatal(err)
	}
	lessons, err := NewLessonStore(filepath.Join(dir, "lessons.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cap.SetLessonStore(lessons)

	// 模拟 agent 把 capturer 放进 ctx（agent.Conversation 在 tool 调用前会做这件事）
	ctx := ContextWithCapturer(context.Background(), cap)

	// 模拟 SkillTool.Run 末尾的 captureOutcome：从 ctx 取出 capturer 写一条失败 outcome
	got := CapturerFromContext(ctx)
	if got == nil {
		t.Fatal("expected Capturer to be retrievable from ctx")
	}

	err = got.Capture(ctx, &Outcome{
		SkillName:  "kubectl_set_image",
		Args:       map[string]any{"image": "registry.example.com/x:v1.9", "namespace": "billing"},
		ExitCode:   1,
		StderrTail: "Error from server (NotFound): images \"x:v1.9\" not found",
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}

	// 1) outcomes 文件存在且含一行
	files, _ := os.ReadDir(cap.Dir())
	if len(files) != 1 {
		t.Fatalf("expected 1 outcomes file, got %d", len(files))
	}
	b, _ := os.ReadFile(filepath.Join(cap.Dir(), files[0].Name()))
	if !strings.Contains(string(b), "kubectl_set_image") {
		t.Errorf("outcomes file missing skill name; content=%q", string(b))
	}

	// 2) lesson 自动入库（autoPromote=true by default）
	if len(lessons.All()) != 1 {
		t.Fatalf("expected 1 lesson auto-promoted, got %d", len(lessons.All()))
	}
	if lessons.All()[0].SkillPattern != "kubectl_set_image" {
		t.Errorf("lesson SkillPattern wrong: %q", lessons.All()[0].SkillPattern)
	}

	// 3) Recall 下次任务能拿到这条 lesson
	promptText := RecallForSkill(ctx, lessons,
		"kubectl_set_image",
		map[string]any{"image": "registry.example.com/x:v2.0", "namespace": "billing"},
		"", "", "", DefaultRecallOptions())
	if !strings.Contains(promptText, "kubectl_set_image") {
		t.Errorf("expected Recall to surface the lesson, got:\n%s", promptText)
	}
	if !strings.Contains(promptText, "NotFound") || !strings.Contains(promptText, "Recalled Lessons") {
		t.Errorf("expected lesson body in recall block, got:\n%s", promptText)
	}
}

func TestIntegration_NoCapturerInCtx_IsNoop(t *testing.T) {
	// 没挂 Capturer 时 SkillTool 应当跳过；模拟同样的"从 ctx 取"流程
	ctx := context.Background()
	if got := CapturerFromContext(ctx); got != nil {
		t.Errorf("empty ctx should give nil Capturer, got %v", got)
	}
	// 上层是 if capturer == nil { return } —— 不会 panic
}
