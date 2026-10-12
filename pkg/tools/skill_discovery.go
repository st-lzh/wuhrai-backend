// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"
	"fmt"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"k8s.io/klog/v2"
)

const (
	ListSkillsToolName   = "list_skills"
	InvokeSkillToolName  = "invoke_skill"
	maxSkillResultsLimit = 50
)

// SkillSummary 是 list_skills 返回给 LLM 的 skill 元信息（不含 executor 实现细节）。
type SkillSummary struct {
	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	Category    string                  `json:"category,omitempty"`
	Tags        []string                `json:"tags,omitempty"`
	Parameters  []SkillSummaryParameter `json:"parameters,omitempty"`
	Approval    string                  `json:"approvalPolicy,omitempty"`
}

// SkillSummaryParameter 是 SkillParameter 的精简视图（剔除前端内部字段）。
type SkillSummaryParameter struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Enum        []string `json:"enum,omitempty"`
}

// ListSkillsTool 是发现型元工具，让 LLM 按 category/query 浏览仓库中所有 skill。
type ListSkillsTool struct {
	registry *SkillRegistry
}

// NewListSkillsTool 创建 list_skills 元工具。
func NewListSkillsTool(registry *SkillRegistry) *ListSkillsTool {
	return &ListSkillsTool{registry: registry}
}

func (t *ListSkillsTool) Name() string { return ListSkillsToolName }

func (t *ListSkillsTool) Description() string {
	return "列出仓库中所有可用的 skill。可选按 category 精确筛选，或按 query 在 name/description/tags 中做模糊匹配。" +
		"默认最多返回 50 个；先用 list_skills 找到目标 skill，再用 invoke_skill 调用。"
}

func (t *ListSkillsTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        ListSkillsToolName,
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"category": {Type: gollm.TypeString, Description: "可选：仅返回该分类下的 skill（精确匹配）"},
				"query":    {Type: gollm.TypeString, Description: "可选：在 name/description/tags 中做不区分大小写的子串匹配"},
				"limit":    {Type: gollm.TypeInteger, Description: "可选：返回数量上限（默认 50，硬上限 50）"},
			},
		},
	}
}

func (t *ListSkillsTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *ListSkillsTool) CheckModifiesResource(args map[string]any) string {
	return "no"
}

func (t *ListSkillsTool) Run(ctx context.Context, args map[string]any) (any, error) {
	category, _ := args["category"].(string)
	query, _ := args["query"].(string)

	limit := maxSkillResultsLimit
	if v, ok := args["limit"]; ok {
		switch x := v.(type) {
		case float64:
			if int(x) > 0 && int(x) < limit {
				limit = int(x)
			}
		case int:
			if x > 0 && x < limit {
				limit = x
			}
		}
	}

	matched := t.registry.Filter(category, query)
	if len(matched) > limit {
		matched = matched[:limit]
	}

	summaries := make([]SkillSummary, 0, len(matched))
	for _, s := range matched {
		summaries = append(summaries, summarizeSkill(s.config))
	}

	klog.V(2).Infof("[list_skills] category=%q query=%q returned=%d (registry=%d)",
		category, query, len(summaries), t.registry.Len())

	return map[string]any{
		"total":  t.registry.Len(),
		"count":  len(summaries),
		"skills": summaries,
	}, nil
}

func summarizeSkill(c SkillConfig) SkillSummary {
	params := make([]SkillSummaryParameter, 0, len(c.Parameters))
	for _, p := range c.Parameters {
		params = append(params, SkillSummaryParameter{
			Name:        p.Name,
			Type:        p.Type,
			Description: p.Description,
			Required:    p.Required,
			Enum:        p.Enum,
		})
	}
	return SkillSummary{
		Name:        c.Name,
		Description: c.Description,
		Category:    c.Category,
		Tags:        c.Tags,
		Parameters:  params,
		Approval:    c.ApprovalPolicy,
	}
}

// InvokeSkillTool 是调用型元工具，让 LLM 通过名字 + 参数包装调用任意 skill。
type InvokeSkillTool struct {
	registry *SkillRegistry
}

// NewInvokeSkillTool 创建 invoke_skill 元工具。
func NewInvokeSkillTool(registry *SkillRegistry) *InvokeSkillTool {
	return &InvokeSkillTool{registry: registry}
}

func (t *InvokeSkillTool) Name() string { return InvokeSkillToolName }

func (t *InvokeSkillTool) Description() string {
	return "调用一个已注册的 skill。先用 list_skills 找到 skill 名和必填参数，再调用本工具。" +
		"传 dry_run=true 可只渲染命令不执行；含 approvalPolicy=always 的 skill 仍会阻塞等待审批。"
}

func (t *InvokeSkillTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        InvokeSkillToolName,
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"name":    {Type: gollm.TypeString, Description: "目标 skill 的 name 字段"},
				"args":    {Type: gollm.TypeObject, Description: "传给 skill 的参数对象（按 list_skills 返回的 parameters 字段填充）"},
				"dry_run": {Type: gollm.TypeBoolean, Description: "只渲染命令不执行；审计 status=dry_run"},
			},
			Required: []string{"name"},
		},
	}
}

func (t *InvokeSkillTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *InvokeSkillTool) CheckModifiesResource(args map[string]any) string {
	return "unknown"
}

func (t *InvokeSkillTool) Run(ctx context.Context, args map[string]any) (any, error) {
	name, _ := args["name"].(string)
	if name == "" {
		return nil, fmt.Errorf("invoke_skill: name 是必填参数")
	}
	skill := t.registry.Get(name)
	if skill == nil {
		return nil, fmt.Errorf("invoke_skill: skill %q 未在仓库中找到（用 list_skills 浏览可用项）", name)
	}

	skillArgs := map[string]any{}
	if rawArgs, ok := args["args"].(map[string]any); ok {
		for k, v := range rawArgs {
			skillArgs[k] = v
		}
	}
	// dry_run 可以传在外层（与现有 SkillTool 元参数兼容）
	if dr, ok := args["dry_run"]; ok {
		skillArgs[SkillDryRunArg] = dr
	}

	klog.V(2).Infof("[invoke_skill] name=%s args=%v", name, skillArgs)
	return skill.Run(ctx, skillArgs)
}

// RegisterDiscoveryMetaTools 把 list_skills + invoke_skill 元工具注册到 Tools。
// 调用方负责保证 registry 已经填充了真实 skill。
func RegisterDiscoveryMetaTools(t *Tools, registry *SkillRegistry) {
	if existing := t.Lookup(ListSkillsToolName); existing == nil {
		t.RegisterTool(NewListSkillsTool(registry))
	}
	if existing := t.Lookup(InvokeSkillToolName); existing == nil {
		t.RegisterTool(NewInvokeSkillTool(registry))
	}
	klog.Infof("✅ [SkillDiscovery] 元工具已注册：list_skills + invoke_skill (registry size=%d)", registry.Len())
}
