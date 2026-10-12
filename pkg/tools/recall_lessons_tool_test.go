// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
)

func TestRecallLessonsTool_NilStoreReturnsHint(t *testing.T) {
	tool := NewRecallLessonsTool(nil)
	res, err := tool.Run(context.Background(), map[string]any{"skill_name": "x"})
	if err != nil {
		t.Fatal(err)
	}
	m, ok := res.(map[string]any)
	if !ok || m["error"] == nil {
		t.Errorf("expected error hint when store nil, got %v", res)
	}
}

func TestRecallLessonsTool_HappyPath(t *testing.T) {
	store, _ := improve.NewLessonStore(filepath.Join(t.TempDir(), "lessons.json"), nil)
	_, _ = store.Add(context.Background(), &improve.Lesson{
		SkillPattern: "kubectl_set_image",
		Text:         "禁止 latest tag",
		Severity:     improve.LessonCritical,
	})
	_, _ = store.Add(context.Background(), &improve.Lesson{
		SkillPattern: "helm_*",
		Text:         "atomic flag needed",
		Severity:     improve.LessonInfo,
	})

	tool := NewRecallLessonsTool(store)
	res, err := tool.Run(context.Background(), map[string]any{
		"skill_name": "kubectl_set_image",
		"top_k":      float64(5), // 模拟 LLM 传 number
	})
	if err != nil {
		t.Fatal(err)
	}
	m := res.(map[string]any)
	if m["count"].(int) != 1 {
		t.Errorf("expected 1 lesson for kubectl_set_image, got %v", m["count"])
	}
	lessons := m["lessons"].([]map[string]any)
	if lessons[0]["severity"] != "critical" {
		t.Errorf("expected critical, got %v", lessons[0]["severity"])
	}
}

func TestRecallLessonsTool_Metadata(t *testing.T) {
	tool := NewRecallLessonsTool(nil)
	if tool.Name() != RecallLessonsToolName {
		t.Error("Name mismatch")
	}
	if tool.CheckModifiesResource(nil) != "no" {
		t.Error("should be read-only")
	}
	def := tool.FunctionDefinition()
	if def.Parameters == nil || def.Parameters.Properties == nil {
		t.Fatal("missing param schema")
	}
	for _, k := range []string{"skill_name", "free_text", "cluster", "project", "top_k"} {
		if _, ok := def.Parameters.Properties[k]; !ok {
			t.Errorf("missing param %q", k)
		}
	}
}
