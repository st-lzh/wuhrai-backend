package weixin

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"k8s.io/klog/v2"
)

// WeixinConfig 微信个人号机器人配置（基于 iLink Bot API）
type WeixinConfig struct {
	// iLink 鉴权
	BotToken     string `json:"botToken" yaml:"botToken"`         // QR 登录后获得的 bot_token
	ILinkBaseURL string `json:"ilinkBaseUrl" yaml:"ilinkBaseUrl"` // QR 登录返回的 API base URL

	// LLM 配置（微信消息使用的模型，与飞书独立）
	Provider string `json:"provider" yaml:"provider"` // WEIXIN_LLM_PROVIDER
	Model    string `json:"model" yaml:"model"`       // WEIXIN_LLM_MODEL
	ApiKey   string `json:"apiKey" yaml:"apiKey"`      // WEIXIN_LLM_API_KEY
	BaseUrl  string `json:"baseUrl" yaml:"baseUrl"`    // WEIXIN_LLM_BASE_URL

	// Token 持久化路径
	TokenFile string `json:"tokenFile" yaml:"tokenFile"` // 默认 /etc/kubelet-wuhrai/weixin_token.json

	// 权限控制
	AllowedUsers []string `json:"allowedUsers,omitempty" yaml:"allowedUsers,omitempty"` // 白名单 user_id

	// 默认 SSH 主机配置
	DefaultHost *SSHHostConfig `json:"defaultHost,omitempty" yaml:"defaultHost,omitempty"`

	// 推送目标（预留）
	TargetUserID string `json:"targetUserId,omitempty" yaml:"targetUserId,omitempty"`
}

// SSHHostConfig SSH 主机配置（与 lark.SSHHostConfig 对称）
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

// TokenData bot_token 持久化数据
type TokenData struct {
	BotToken  string `json:"bot_token"`
	LoginTime string `json:"login_time"`
	BotID     string `json:"bot_id,omitempty"`
	BaseURL   string `json:"base_url,omitempty"` // QR 登录返回的 API base URL
}

// LoadFromEnv 从 WEIXIN_* 环境变量加载微信配置
func LoadFromEnv() *WeixinConfig {
	config := &WeixinConfig{
		BotToken:     os.Getenv("WEIXIN_BOT_TOKEN"),
		Provider:     os.Getenv("WEIXIN_LLM_PROVIDER"),
		Model:        os.Getenv("WEIXIN_LLM_MODEL"),
		ApiKey:       os.Getenv("WEIXIN_LLM_API_KEY"),
		BaseUrl:      os.Getenv("WEIXIN_LLM_BASE_URL"),
		TokenFile:    os.Getenv("WEIXIN_TOKEN_FILE"),
		TargetUserID: os.Getenv("WEIXIN_TARGET_USER_ID"),
	}

	// 默认 token 文件路径
	if config.TokenFile == "" {
		config.TokenFile = "/etc/kubelet-wuhrai/weixin_token.json"
	}

	// 解析允许的用户列表
	if allowedUsers := os.Getenv("WEIXIN_ALLOWED_USERS"); allowedUsers != "" {
		config.AllowedUsers = strings.Split(allowedUsers, ",")
		for i, u := range config.AllowedUsers {
			config.AllowedUsers[i] = strings.TrimSpace(u)
		}
	}

	// 如果没有通过环境变量设置 bot_token，尝试从文件读取
	if config.BotToken == "" {
		config.loadTokenFromFile()
	}

	return config
}

// Validate 验证配置完整性（LLM 配置必须有，bot_token 可以之后通过 QR 登录获取）
func (c *WeixinConfig) Validate() error {
	if c.ApiKey == "" {
		return fmt.Errorf("微信 LLM API Key 不能为空（WEIXIN_LLM_API_KEY）")
	}
	return nil
}

// HasBotToken 检查是否已配置 bot_token（已登录）
func (c *WeixinConfig) HasBotToken() bool {
	return c.BotToken != ""
}

// IsUserAllowed 检查用户是否允许使用机器人
func (c *WeixinConfig) IsUserAllowed(userID string) bool {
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

// SaveToken 保存 bot_token 和 base_url 到文件
func (c *WeixinConfig) SaveToken(botToken, botID, baseURL string) error {
	data := TokenData{
		BotToken:  botToken,
		LoginTime: time.Now().UTC().Format(time.RFC3339),
		BotID:     botID,
		BaseURL:   baseURL,
	}

	bytes, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 token 数据失败: %w", err)
	}

	if err := os.WriteFile(c.TokenFile, bytes, 0600); err != nil {
		return fmt.Errorf("写入 token 文件失败: %w", err)
	}

	c.BotToken = botToken
	klog.Infof("📱 [WeChat] bot_token 已保存到 %s", c.TokenFile)
	return nil
}

// loadTokenFromFile 从文件加载 bot_token
func (c *WeixinConfig) loadTokenFromFile() {
	if c.TokenFile == "" {
		return
	}

	data, err := os.ReadFile(c.TokenFile)
	if err != nil {
		return // 文件不存在不报错
	}

	var tokenData TokenData
	if err := json.Unmarshal(data, &tokenData); err != nil {
		klog.Warningf("📱 [WeChat] 解析 token 文件失败: %v", err)
		return
	}

	if tokenData.BotToken != "" {
		c.BotToken = tokenData.BotToken
		if tokenData.BaseURL != "" {
			c.ILinkBaseURL = tokenData.BaseURL
		}
		klog.Infof("📱 [WeChat] 从文件恢复 bot_token: %s (baseURL=%s)", c.TokenFile, c.ILinkBaseURL)
	}
}

// MaskedConfig 返回隐藏敏感信息的配置（用于 API 返回）
func (c *WeixinConfig) MaskedConfig() map[string]interface{} {
	masked := map[string]interface{}{
		"provider":  c.Provider,
		"model":     c.Model,
		"baseUrl":   c.BaseUrl,
		"tokenFile": c.TokenFile,
		"hasToken":  c.HasBotToken(),
	}

	if c.ApiKey != "" {
		if len(c.ApiKey) > 4 {
			masked["apiKey"] = c.ApiKey[:4] + "****"
		} else {
			masked["apiKey"] = "****"
		}
	}
	if c.BotToken != "" {
		if len(c.BotToken) > 8 {
			masked["botToken"] = c.BotToken[:8] + "****"
		} else {
			masked["botToken"] = "****"
		}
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
	if c.TargetUserID != "" {
		masked["targetUserId"] = c.TargetUserID
	}

	return masked
}
