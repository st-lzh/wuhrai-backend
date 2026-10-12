// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"fmt"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
)

// RecallLessonsToolName 是 self-improving Milestone B 暴露给 LLM 的元工具名。
//   - system prompt 在初始化时已经注入 TopK 条 lesson（被动）；
//   - 这个工具让 LLM 主动按 (skill, args, free_text) 查更精确的 lesson（主动）。
const RecallLessonsToolName = "recall_lessons"

// RecallLessonsTool 是一个只读元工具：按 skill+args+freetext 检索教训库。
//
// LLM 用法示例：
//
//	recall_lessons(skill_name="kubectl_set_image", free_text="ImagePullBackOff in prod")
//	recall_lessons(skill_name="helm_upgrade", cluster="prod", project="billing", top_k=3)
type RecallLessonsTool struct {
	store *improve.LessonStore
}

// NewRecallLessonsTool 构造工具。store 为 nil 时工具仍可注册但 Run 会返回"feature disabled"。
func NewRecallLessonsTool(store *improve.LessonStore) *RecallLessonsTool {
	return &RecallLessonsTool{store: store}
}

func (t *RecallLessonsTool) Name() string { return RecallLessonsToolName }

func (t *RecallLessonsTool) Description() string {
	return "Recall lessons learned from past skill executions, filtered by skill name / args signature / scope / free-text. Use this before invoking a risky skill to check if past failures suggest pitfalls. Read-only, no side effects."
}

func (t *RecallLessonsTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        RecallLessonsToolName,
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"skill_name": {
					Type:        gollm.TypeString,
					Description: "Exact skill name to search lessons for (e.g. 'kubectl_set_image'). Optional; if empty, all skills are considered.",
				},
				"free_text": {
					Type:        gollm.TypeString,
					Description: "Free-form description of the current intent (e.g. 'rolling update billing to v1.5'). Used for semantic similarity if embedding backend is configured.",
				},
				"cluster": {
					Type:        gollm.TypeString,
					Description: "Cluster scope (e.g. 'prod'). Lessons tagged for a different cluster are excluded.",
				},
				"project": {
					Type:        gollm.TypeString,
					Description: "Project scope (e.g. 'billing'). Lessons tagged for a different project are excluded.",
				},
				"top_k": {
					Type:        gollm.TypeInteger,
					Description: "Max number of lessons to return. Default 5.",
				},
			},
		},
	}
}

// IsInteractive 返回 false：纯读，不需要终端交互。
func (t *RecallLessonsTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }

// CheckModifiesResource 返回 "no"：只读工具。
func (t *RecallLessonsTool) CheckModifiesResource(args map[string]any) string { return "no" }

// Run 执行检索；返回结构化结果（lesson 数组），UI 层可以渲染成表格。
// store 为 nil 时返回提示性错误，不 panic。
func (t *RecallLessonsTool) Run(ctx context.Context, args map[string]any) (any, error) {
	if t.store == nil {
		return map[string]any{
			"error":   "self-improving lesson store is not configured",
			"hint":    "set --lessons-file or configure improve.LessonStore in the agent",
			"lessons": []any{},
		}, nil
	}
	skillName, _ := args["skill_name"].(string)
	freeText, _ := args["free_text"].(string)
	cluster, _ := args["cluster"].(string)
	project, _ := args["project"].(string)

	topK := 5
	switch v := args["top_k"].(type) {
	case int:
		if v > 0 {
			topK = v
		}
	case float64:
		if v > 0 {
			topK = int(v)
		}
	}

	res, err := t.store.Search(ctx, improve.SearchQuery{
		SkillName: skillName,
		FreeText:  freeText,
		Project:   project,
		Cluster:   cluster,
		TopK:      topK,
	})
	if err != nil {
		return nil, fmt.Errorf("recall_lessons: %w", err)
	}

	// 转成 LLM 友好结构（去掉 embedding 等噪声字段）
	lessons := make([]map[string]any, 0, len(res))
	for _, r := range res {
		l := r.Lesson
		lessons = append(lessons, map[string]any{
			"id":             l.ID,
			"skill_pattern":  l.SkillPattern,
			"args_signature": l.ArgsSignature,
			"trigger":        l.Trigger,
			"text":           l.Text,
			"severity":       string(l.Severity),
			"source":         string(l.Source),
			"scope_project":  l.ScopeProject,
			"scope_cluster":  l.ScopeCluster,
			"created_at":     l.CreatedAt,
			"usage_count":    l.UsageCount,
			"similarity":     r.Similarity,
			"reason":         r.Reason,
		})
	}
	return map[string]any{
		"count":   len(lessons),
		"lessons": lessons,
	}, nil
}
