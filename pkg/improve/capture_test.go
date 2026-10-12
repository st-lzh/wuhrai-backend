// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package improve

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- ArgsSignature ----

func TestArgsSignature_Stability(t *testing.T) {
	// 顺序无关：两次相同输入应得相同签名
	a := ArgsSignature("kubectl_set_image", map[string]any{
		"namespace": "billing", "name": "payment", "image": "v1.4",
	})
	b := ArgsSignature("kubectl_set_image", map[string]any{
		"image": "v1.4", "name": "payment", "namespace": "billing",
	})
	if a != b {
		t.Errorf("signature should be order-independent\na=%s\nb=%s", a, b)
	}
	if len(a) != 16 {
		t.Errorf("signature should be 16 hex chars, got %d (%s)", len(a), a)
	}
}

func TestArgsSignature_DryRunIgnored(t *testing.T) {
	withDry := ArgsSignature("s", map[string]any{"x": 1, "dry_run": true})
	withoutDry := ArgsSignature("s", map[string]any{"x": 1})
	if withDry != withoutDry {
		t.Errorf("dry_run should not affect signature\nwith=%s\nwithout=%s", withDry, withoutDry)
	}
}

func TestArgsSignature_ValueChangesSig(t *testing.T) {
	v14 := ArgsSignature("s", map[string]any{"image": "v1.4"})
	v15 := ArgsSignature("s", map[string]any{"image": "v1.5"})
	if v14 == v15 {
		t.Errorf("different values should produce different signatures: %s == %s", v14, v15)
	}
}

func TestArgsSignature_NumericNormalization(t *testing.T) {
	// int(2) 和 float64(2) 经 json.Marshal 都成 "2"，应该等价
	asInt := ArgsSignature("s", map[string]any{"r": 2})
	asFloat := ArgsSignature("s", map[string]any{"r": float64(2)})
	if asInt != asFloat {
		t.Errorf("int(2) and float64(2) should match after JSON normalization: %s vs %s", asInt, asFloat)
	}
}

// ---- truncateTail ----

func TestTruncateTail(t *testing.T) {
	if got := truncateTail("abc", 10); got != "abc" {
		t.Errorf("short string should pass through, got %q", got)
	}
	long := strings.Repeat("X", 100)
	got := truncateTail(long, 20)
	if !strings.Contains(got, "(truncated)") {
		t.Errorf("expected truncation marker, got %q", got)
	}
	// 应保留尾部
	if !strings.HasSuffix(got, strings.Repeat("X", 20)) {
		t.Errorf("expected last 20 X preserved, got %q", got)
	}
}

// ---- inferStatus ----

func TestInferStatus(t *testing.T) {
	cases := []struct {
		name string
		o    Outcome
		want OutcomeStatus
	}{
		{"clean success", Outcome{ExitCode: 0}, OutcomeSuccess},
		{"non-zero exit", Outcome{ExitCode: 1}, OutcomeFailure},
		{"tool error trumps exit", Outcome{ExitCode: 0, Error: "approval denied"}, OutcomeError},
		{"skipped trumps all", Outcome{Skipped: true, ExitCode: 0}, OutcomeSkipped},
		{"skipped trumps error too", Outcome{Skipped: true, Error: "x"}, OutcomeSkipped},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := inferStatus(&c.o); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// ---- Capturer round-trip ----

func newTempCapturer(t *testing.T) *Capturer {
	t.Helper()
	c, err := NewCapturer(t.TempDir())
	if err != nil {
		t.Fatalf("NewCapturer: %v", err)
	}
	return c
}

func TestCapturer_Capture_PersistsJSONL(t *testing.T) {
	c := newTempCapturer(t)
	fixedTime := time.Date(2026, 5, 24, 10, 30, 0, 0, time.UTC)
	c.SetNow(func() time.Time { return fixedTime })

	err := c.Capture(context.Background(), &Outcome{
		SkillName:  "kubectl_set_image",
		Args:       map[string]any{"namespace": "prod", "image": "v1.5"},
		ExitCode:   1,
		StderrTail: "ImagePullBackOff",
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}

	// 文件名应是 2026-05-24.jsonl
	files, _ := os.ReadDir(c.Dir())
	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(files))
	}
	if files[0].Name() != "2026-05-24.jsonl" {
		t.Errorf("expected 2026-05-24.jsonl, got %s", files[0].Name())
	}

	// 内容应是一条 JSON
	b, _ := os.ReadFile(filepath.Join(c.Dir(), files[0].Name()))
	var got Outcome
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(b))), &got); err != nil {
		t.Fatalf("unmarshal: %v\ncontent=%q", err, string(b))
	}
	if got.SkillName != "kubectl_set_image" {
		t.Errorf("skill_name=%q", got.SkillName)
	}
	if got.Status != OutcomeFailure {
		t.Errorf("expected failure, got %q", got.Status)
	}
	if got.ArgsSignature == "" {
		t.Errorf("args_signature should be auto-filled")
	}
}

func TestCapturer_Capture_AppendsMultiple(t *testing.T) {
	c := newTempCapturer(t)
	for i := 0; i < 3; i++ {
		if err := c.Capture(context.Background(), &Outcome{
			SkillName: "s",
			ExitCode:  i, // 0 succ, 1 fail, 2 fail
		}); err != nil {
			t.Fatalf("Capture %d: %v", i, err)
		}
	}
	files, _ := os.ReadDir(c.Dir())
	if len(files) != 1 {
		t.Fatalf("expected 1 daily file, got %d", len(files))
	}
	b, _ := os.ReadFile(filepath.Join(c.Dir(), files[0].Name()))
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines, got %d\n%s", len(lines), string(b))
	}
}

func TestCapturer_Capture_RejectsEmptySkillName(t *testing.T) {
	c := newTempCapturer(t)
	if err := c.Capture(context.Background(), &Outcome{}); err == nil {
		t.Error("expected error for empty skill_name")
	}
}

func TestCapturer_Capture_RejectsNil(t *testing.T) {
	c := newTempCapturer(t)
	if err := c.Capture(context.Background(), nil); err == nil {
		t.Error("expected error for nil outcome")
	}
}

func TestCapturer_Capture_TruncatesLongOutput(t *testing.T) {
	c := newTempCapturer(t)
	huge := strings.Repeat("X", DefaultStderrTailBytes*3)
	err := c.Capture(context.Background(), &Outcome{
		SkillName:  "s",
		StderrTail: huge,
	})
	if err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(c.Dir())
	b, _ := os.ReadFile(filepath.Join(c.Dir(), files[0].Name()))
	var got Outcome
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(b))), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.StderrTail) >= len(huge) {
		t.Errorf("expected stderr truncated, got %d bytes", len(got.StderrTail))
	}
	if !strings.Contains(got.StderrTail, "(truncated)") {
		t.Errorf("expected truncation marker")
	}
}

// ---- ReadSince / FailuresBySignature ----

func TestCapturer_ReadSince(t *testing.T) {
	c := newTempCapturer(t)
	now := time.Date(2026, 5, 24, 12, 0, 0, 0, time.UTC)

	// 三条：两天前的 / 一小时前的 / 现在
	mustCapture(t, c, &Outcome{SkillName: "s", Timestamp: now.AddDate(0, 0, -2)})
	mustCapture(t, c, &Outcome{SkillName: "s", Timestamp: now.Add(-1 * time.Hour)})
	mustCapture(t, c, &Outcome{SkillName: "s", Timestamp: now})

	// 只读最近 24 小时
	got, err := c.ReadSince(now.Add(-24 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("expected 2 recent, got %d", len(got))
	}
	// 升序
	if !got[0].Timestamp.Before(got[1].Timestamp) {
		t.Error("expected ascending order")
	}
}

func TestCapturer_FailuresBySignature(t *testing.T) {
	c := newTempCapturer(t)
	now := time.Date(2026, 5, 24, 12, 0, 0, 0, time.UTC)

	// 同一 signature 三次失败、一次成功
	sameArgs := map[string]any{"x": "a"}
	mustCapture(t, c, &Outcome{SkillName: "s", Args: sameArgs, ExitCode: 1, Timestamp: now})
	mustCapture(t, c, &Outcome{SkillName: "s", Args: sameArgs, ExitCode: 2, Timestamp: now})
	mustCapture(t, c, &Outcome{SkillName: "s", Args: sameArgs, ExitCode: 0, Timestamp: now}) // succ
	mustCapture(t, c, &Outcome{SkillName: "s", Args: sameArgs, ExitCode: 1, Timestamp: now})

	// 另一 signature 只 1 次失败
	mustCapture(t, c, &Outcome{SkillName: "s", Args: map[string]any{"x": "b"}, ExitCode: 1, Timestamp: now})

	groups, err := c.FailuresBySignature(now.Add(-1*time.Hour), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 {
		t.Errorf("expected 1 group meeting minFail=3, got %d", len(groups))
	}
	for _, fails := range groups {
		if len(fails) != 3 {
			t.Errorf("expected exactly 3 failures (skipping success), got %d", len(fails))
		}
	}
}

func mustCapture(t *testing.T, c *Capturer, o *Outcome) {
	t.Helper()
	if err := c.Capture(context.Background(), o); err != nil {
		t.Fatalf("Capture: %v", err)
	}
}

// ---- Context helpers ----

func TestContextWithCapturer_RoundTrip(t *testing.T) {
	c := newTempCapturer(t)
	ctx := ContextWithCapturer(context.Background(), c)
	got := CapturerFromContext(ctx)
	if got != c {
		t.Errorf("expected same Capturer back, got %v", got)
	}
}

func TestCapturerFromContext_NilWhenAbsent(t *testing.T) {
	if got := CapturerFromContext(context.Background()); got != nil {
		t.Errorf("expected nil Capturer for empty context, got %v", got)
	}
}

// ---- Auto-promote (failure → lesson) closed loop ----

func TestCapturer_AutoPromoteFailureToLesson(t *testing.T) {
	dir := t.TempDir()
	cap, err := NewCapturer(dir + "/outcomes")
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewLessonStore(dir+"/lessons.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	cap.SetLessonStore(store)

	// 失败 outcome → lesson 应被自动 Add
	err = cap.Capture(context.Background(), &Outcome{
		SkillName:  "kubectl_set_image",
		Args:       map[string]any{"image": "registry/x:v1.9"},
		ExitCode:   1,
		StderrTail: "ImagePullBackOff",
	})
	if err != nil {
		t.Fatal(err)
	}
	all := store.All()
	if len(all) != 1 {
		t.Fatalf("expected 1 lesson auto-promoted, got %d", len(all))
	}
	if all[0].Source != LessonSourceFailure {
		t.Errorf("expected source=skill-failure, got %q", all[0].Source)
	}
	if all[0].SkillPattern != "kubectl_set_image" {
		t.Errorf("expected SkillPattern, got %q", all[0].SkillPattern)
	}
}

func TestCapturer_AutoPromoteSkipsSuccess(t *testing.T) {
	dir := t.TempDir()
	cap, _ := NewCapturer(dir + "/outcomes")
	store, _ := NewLessonStore(dir+"/lessons.json", nil)
	cap.SetLessonStore(store)

	_ = cap.Capture(context.Background(), &Outcome{
		SkillName: "x",
		ExitCode:  0, // success
	})
	if len(store.All()) != 0 {
		t.Errorf("success should not produce lesson, got %d", len(store.All()))
	}
}

func TestCapturer_AutoPromoteCanBeDisabled(t *testing.T) {
	dir := t.TempDir()
	cap, _ := NewCapturer(dir + "/outcomes")
	store, _ := NewLessonStore(dir+"/lessons.json", nil)
	cap.SetLessonStore(store)
	cap.SetAutoPromote(false) // 关闭

	_ = cap.Capture(context.Background(), &Outcome{
		SkillName: "x",
		ExitCode:  1, // failure
	})
	if len(store.All()) != 0 {
		t.Errorf("autoPromote=false should not write lesson, got %d", len(store.All()))
	}
}
