package lark

import (
	"fmt"
	"os"
	"strings"
)

// LarkConfig 飞书机器人配置
type LarkConfig struct {
	AppID             string `json:"appId" yaml:"appId"`
	AppSecret         string `json:"appSecret" yaml:"appSecret"`
	VerificationToken string `json:"verificationToken" yaml:"verificationToken"`
	EncryptKey        string `json:"encryptKey" yaml:"encryptKey"`

	// LLM 配置（飞书消息使用的模型）
	Provider string `json:"provider" yaml:"provider"`
	Model    string `json:"model" yaml:"model"`
	ApiKey   string `json:"apiKey" yaml:"apiKey"`
	BaseUrl  string `json:"baseUrl" yaml:"baseUrl"`

	// 默认 SSH 主机配置（当消息中未指定服务器时使用）
	DefaultHost *SSHHostConfig `json:"defaultHost,omitempty" yaml:"defaultHost,omitempty"`

	// 允许使用机器人的飞书用户 ID 列表（空=所有人可用）
	AllowedUsers []string `json:"allowedUsers,omitempty" yaml:"allowedUsers,omitempty"`

	// 定时推送的目标群聊 ID
	TargetChatID string `json:"targetChatId,omitempty" yaml:"targetChatId,omitempty"`
}

// SSHHostConfig SSH 主机配置（与 http.SSHHostConfig 对应）
type SSHHostConfig struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	KeyPath  string `json:"keyPath,omitempty"`
	AuthType string `json:"authType"` // "password" | "key"
}

// LoadFromEnv 从环境变量加载飞书配置
func LoadFromEnv() *LarkConfig {
	config := &LarkConfig{
		AppID:             os.Getenv("LARK_APP_ID"),
		AppSecret:         os.Getenv("LARK_APP_SECRET"),
		VerificationToken: os.Getenv("LARK_VERIFICATION_TOKEN"),
		EncryptKey:        os.Getenv("LARK_ENCRYPT_KEY"),
		Provider:          os.Getenv("LARK_LLM_PROVIDER"),
		Model:             os.Getenv("LARK_LLM_MODEL"),
		ApiKey:            os.Getenv("LARK_LLM_API_KEY"),
		BaseUrl:           os.Getenv("LARK_LLM_BASE_URL"),
		TargetChatID:      os.Getenv("LARK_TARGET_CHAT_ID"),
	}

	// 解析允许的用户列表
	if allowedUsers := os.Getenv("LARK_ALLOWED_USERS"); allowedUsers != "" {
		config.AllowedUsers = strings.Split(allowedUsers, ",")
		for i, u := range config.AllowedUsers {
			config.AllowedUsers[i] = strings.TrimSpace(u)
		}
	}

	return config
}

// Validate 验证配置完整性
func (c *LarkConfig) Validate() error {
	if c.AppID == "" {
		return fmt.Errorf("飞书 AppID 不能为空")
	}
	if c.AppSecret == "" {
		return fmt.Errorf("飞书 AppSecret 不能为空")
	}
	return nil
}

// IsUserAllowed 检查用户是否允许使用机器人
func (c *LarkConfig) IsUserAllowed(userID string) bool {
	if len(c.AllowedUsers) == 0 {
		return true // 无白名单限制
	}
	for _, allowed := range c.AllowedUsers {
		if allowed == userID {
			return true
		}
	}
	return false
}

// MaskedConfig 返回隐藏敏感信息的配置（用于 API 返回）
func (c *LarkConfig) MaskedConfig() map[string]interface{} {
	masked := map[string]interface{}{
		"appId":    c.AppID,
		"provider": c.Provider,
		"model":    c.Model,
		"baseUrl":  c.BaseUrl,
	}

	if c.AppSecret != "" {
		masked["appSecret"] = c.AppSecret[:4] + "****"
	}
	if c.ApiKey != "" {
		masked["apiKey"] = c.ApiKey[:4] + "****"
	}
	if c.VerificationToken != "" {
		masked["verificationToken"] = "****"
	}
	if c.EncryptKey != "" {
		masked["encryptKey"] = "****"
	}
	if len(c.AllowedUsers) > 0 {
		masked["allowedUsers"] = c.AllowedUsers
	}
	if c.DefaultHost != nil {
		masked["defaultHost"] = map[string]interface{}{
			"name":     c.DefaultHost.Name,
			"ip":       c.DefaultHost.IP,
			"port":     c.DefaultHost.Port,
			"username": c.DefaultHost.Username,
		}
	}
	if c.TargetChatID != "" {
		masked["targetChatId"] = c.TargetChatID
	}

	return masked
}
