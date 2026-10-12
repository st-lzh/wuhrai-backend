package security

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"k8s.io/klog/v2"
)

// SecurityConfig 安全配置结构
type SecurityConfig struct {
	Enabled                   bool `json:"enabled"`                   // 总开关
	RequireApproval           bool `json:"requireApproval"`           // 命令执行询问
	CommandValidation         bool `json:"commandValidation"`         // 命令验证
	PrivilegedCommandBlocking bool `json:"privilegedCommandBlocking"` // 特权命令阻断
	PathTraversalProtection   bool `json:"pathTraversalProtection"`   // 路径遍历保护
	CommandHistory            bool `json:"commandHistory"`            // 命令历史记录
	AuditLogging              bool `json:"auditLogging"`              // 审计日志
	RateLimiting              bool `json:"rateLimiting"`              // 速率限制
	SessionTimeout            int  `json:"sessionTimeout"`            // 会话超时(秒)
	MaxConcurrentSessions     int  `json:"maxConcurrentSessions"`     // 最大并发会话数
}

// ConfigManager 配置管理器
type ConfigManager struct {
	config     *SecurityConfig
	configPath string
	mu         sync.RWMutex
}

var (
	defaultConfig = &SecurityConfig{
		Enabled:                   true,
		RequireApproval:           true,
		CommandValidation:         true,
		PrivilegedCommandBlocking: true,
		PathTraversalProtection:   true,
		CommandHistory:            true,
		AuditLogging:              true,
		RateLimiting:              true,
		SessionTimeout:            3600,
		MaxConcurrentSessions:     10,
	}
	globalManager *ConfigManager
	once          sync.Once
)

// GetConfigManager 获取全局配置管理器实例
func GetConfigManager() *ConfigManager {
	once.Do(func() {
		configPath := defaultSecurityConfigPath()
		globalManager = NewConfigManager(configPath)
	})
	return globalManager
}

// defaultSecurityConfigPath 返回可跨服务重启保留的安全配置路径。
// 环境变量用于生产显式指定；默认落到当前用户配置目录，只有无法获取时才降级到临时目录。
func defaultSecurityConfigPath() string {
	if configured := strings.TrimSpace(os.Getenv("KUBELET_WUHRAI_SECURITY_CONFIG")); configured != "" {
		return configured
	}

	if configDir, err := os.UserConfigDir(); err == nil && configDir != "" {
		return filepath.Join(configDir, "kubelet-wuhrai", "security.json")
	}

	return filepath.Join(os.TempDir(), "kubelet-wuhrai-security.json")
}

// NewConfigManager 创建配置管理器
func NewConfigManager(configPath string) *ConfigManager {
	cm := &ConfigManager{
		config:     defaultConfig,
		configPath: configPath,
	}

	// 尝试加载配置
	if err := cm.Load(); err != nil {
		klog.Warningf("Failed to load security config, using defaults: %v", err)
		// 保存默认配置
		if err := cm.Save(); err != nil {
			klog.Errorf("Failed to save default security config: %v", err)
		}
	}

	return cm
}

// GetConfig 获取当前配置
func (cm *ConfigManager) GetConfig() *SecurityConfig {
	cm.mu.RLock()
	defer cm.mu.RUnlock()

	// 返回副本,避免外部修改
	configCopy := *cm.config
	return &configCopy
}

// UpdateConfig 更新配置
func (cm *ConfigManager) UpdateConfig(newConfig *SecurityConfig) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	cm.config = newConfig
	return cm.save()
}

// Load 从文件加载配置
func (cm *ConfigManager) Load() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	data, err := os.ReadFile(cm.configPath)
	if err != nil {
		if os.IsNotExist(err) {
			klog.V(2).Infof("Security config file does not exist: %s", cm.configPath)
			return nil
		}
		return err
	}

	var config SecurityConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return err
	}

	cm.config = &config
	klog.V(2).Infof("Security config loaded from: %s", cm.configPath)
	return nil
}

// Save 保存配置到文件
func (cm *ConfigManager) Save() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.save()
}

// save 内部保存方法(需要调用者持有锁)
func (cm *ConfigManager) save() error {
	data, err := json.MarshalIndent(cm.config, "", "  ")
	if err != nil {
		return err
	}

	// 确保目录存在
	dir := filepath.Dir(cm.configPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	// 安全配置包含审批与阻断策略。系统服务场景下不应允许普通本机用户读取，
	// 同时显式 chmod 可修复由旧版本以 0644 创建的文件。
	if err := os.WriteFile(cm.configPath, data, 0600); err != nil {
		return err
	}
	if err := os.Chmod(cm.configPath, 0600); err != nil {
		return err
	}

	klog.V(2).Infof("Security config saved to: %s", cm.configPath)
	return nil
}

// IsEnabled 检查安全功能是否启用
func (cm *ConfigManager) IsEnabled() bool {
	config := cm.GetConfig()
	return config.Enabled
}

// RequiresApproval 检查是否需要命令批准
func (cm *ConfigManager) RequiresApproval() bool {
	config := cm.GetConfig()
	return config.Enabled && config.RequireApproval
}
