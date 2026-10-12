package memory

import (
	"context"
	"fmt"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"k8s.io/klog/v2"
)

// ProfileReadTool 读取用户画像的工具
type ProfileReadTool struct {
	manager *Manager
}

// NewProfileReadTool 创建用户画像读取工具
func NewProfileReadTool(manager *Manager) *ProfileReadTool {
	return &ProfileReadTool{manager: manager}
}

func (t *ProfileReadTool) Name() string { return "profile_read" }

func (t *ProfileReadTool) Description() string {
	return "Read the user's personal profile document to understand their preferences, background, and behavior constraints. Use this to personalize responses."
}

func (t *ProfileReadTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        "profile_read",
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type:       gollm.TypeObject,
			Properties: map[string]*gollm.Schema{},
		},
	}
}

func (t *ProfileReadTool) Run(ctx context.Context, args map[string]any) (any, error) {
	content, err := t.manager.ReadUserProfile()
	if err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	if content == "" {
		return map[string]any{"content": "(empty - no user profile yet)", "onboarding": true}, nil
	}
	return map[string]any{"content": content}, nil
}

func (t *ProfileReadTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *ProfileReadTool) CheckModifiesResource(args map[string]any) string { return "no" }

// ProfileUpdateTool 更新用户画像的工具
type ProfileUpdateTool struct {
	manager *Manager
}

// NewProfileUpdateTool 创建用户画像更新工具
func NewProfileUpdateTool(manager *Manager) *ProfileUpdateTool {
	return &ProfileUpdateTool{manager: manager}
}

func (t *ProfileUpdateTool) Name() string { return "profile_update" }

func (t *ProfileUpdateTool) Description() string {
	return `Update a specific section of the user's personal profile. Only use when:
- User explicitly expresses a preference (e.g., "I don't like verbose responses")
- User repeats the same request multiple times (>=2 times)
- User provides important identity/background information
- User corrects an incorrect assumption by the AI
Do NOT use for: temporary one-time requests, normal Q&A content, already recorded information, sensitive data like passwords.`
}

func (t *ProfileUpdateTool) FunctionDefinition() *gollm.FunctionDefinition {
	return &gollm.FunctionDefinition{
		Name:        "profile_update",
		Description: t.Description(),
		Parameters: &gollm.Schema{
			Type: gollm.TypeObject,
			Properties: map[string]*gollm.Schema{
				"section": {
					Type:        gollm.TypeString,
					Description: "Section name to update. Must be one of: 基础信息, 沟通风格偏好, 核心使用场景, 行为约束, 动态偏好, 重要背景信息",
				},
				"content": {
					Type:        gollm.TypeString,
					Description: "New content for this section in Markdown list format (e.g., '- 称呼：小王\\n- 职业/领域：运维工程师')",
				},
				"reason": {
					Type:        gollm.TypeString,
					Description: "Brief reason for this update (for audit logging)",
				},
			},
			Required: []string{"section", "content", "reason"},
		},
	}
}

func (t *ProfileUpdateTool) Run(ctx context.Context, args map[string]any) (any, error) {
	section, _ := args["section"].(string)
	content, _ := args["content"].(string)
	reason, _ := args["reason"].(string)

	if section == "" || content == "" {
		return map[string]any{"error": "section and content are required"}, nil
	}

	// 验证 section 名称
	validSections := map[string]bool{
		"基础信息":    true,
		"沟通风格偏好":  true,
		"核心使用场景":  true,
		"行为约束":    true,
		"动态偏好":    true,
		"重要背景信息":  true,
	}
	if !validSections[section] {
		return map[string]any{"error": fmt.Sprintf("invalid section '%s', must be one of: 基础信息, 沟通风格偏好, 核心使用场景, 行为约束, 动态偏好, 重要背景信息", section)}, nil
	}

	klog.Infof("[ProfileUpdate] section=%s, reason=%s, content_len=%d", section, reason, len(content))

	// 如果 profile 不存在，先用模板初始化
	if t.manager.IsProfileEmpty() {
		template := t.manager.DefaultProfileTemplate()
		if err := t.manager.WriteUserProfile(template); err != nil {
			return map[string]any{"error": fmt.Sprintf("failed to initialize profile: %s", err.Error())}, nil
		}
		klog.Infof("[ProfileUpdate] 用户画像已用默认模板初始化")
	}

	// 更新指定 section
	if err := t.manager.UpdateProfileSection(section, content); err != nil {
		return map[string]any{"error": err.Error()}, nil
	}

	// 记录变更到 daily log
	logEntry := fmt.Sprintf("profile_update: [%s] %s", section, reason)
	if err := t.manager.AppendDailyLog(logEntry); err != nil {
		klog.Warningf("[ProfileUpdate] 写入审计日志失败: %v", err)
	}

	return map[string]any{
		"status":  "ok",
		"message": fmt.Sprintf("Profile section '%s' updated successfully", section),
	}, nil
}

func (t *ProfileUpdateTool) IsInteractive(args map[string]any) (bool, error) { return false, nil }
func (t *ProfileUpdateTool) CheckModifiesResource(args map[string]any) string { return "no" }
