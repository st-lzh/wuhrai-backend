package security

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"k8s.io/klog/v2"
)

// CommandValidator 命令验证器
type CommandValidator struct {
	config *ConfigManager
}

// NewCommandValidator 创建命令验证器
func NewCommandValidator(config *ConfigManager) *CommandValidator {
	return &CommandValidator{
		config: config,
	}
}

// ValidateCommand 验证命令
func (v *CommandValidator) ValidateCommand(command string) error {
	config := v.config.GetConfig()

	if !config.Enabled {
		return nil // 安全功能未启用
	}

	// 1. 命令验证
	if config.CommandValidation {
		if err := v.validateSyntax(command); err != nil {
			return fmt.Errorf("命令验证失败: %w", err)
		}
	}

	// 2. 特权命令阻断
	if config.PrivilegedCommandBlocking {
		if err := v.checkPrivilegedCommand(command); err != nil {
			return fmt.Errorf("特权命令阻断: %w", err)
		}
	}

	// 3. 路径遍历保护
	if config.PathTraversalProtection {
		if err := v.checkPathTraversal(command); err != nil {
			return fmt.Errorf("路径遍历检测: %w", err)
		}
	}

	return nil
}

// validateSyntax 验证命令语法
func (v *CommandValidator) validateSyntax(command string) error {
	command = strings.TrimSpace(command)

	if command == "" {
		return fmt.Errorf("命令不能为空")
	}

	// 检查危险字符序列
	dangerousPatterns := []string{
		"&&", "||", ";", "|",  // 命令链接
		"$(", "`",              // 命令替换
		">", ">>", "<",         // 重定向
	}

	for _, pattern := range dangerousPatterns {
		if strings.Contains(command, pattern) {
			klog.V(2).Infof("命令包含潜在危险字符: %s", pattern)
			// 记录但不阻止,因为这些在正常使用中很常见
		}
	}

	return nil
}

// checkPrivilegedCommand 检查特权命令
func (v *CommandValidator) checkPrivilegedCommand(command string) error {
	command = strings.ToLower(strings.TrimSpace(command))

	// 危险命令列表
	privilegedCommands := []string{
		"rm -rf /",
		"mkfs",
		"dd if=",
		":(){ :|:& };:",  // fork炸弹
		"chmod 777",
		"chmod -R 777",
		"> /dev/sda",
		"> /dev/hda",
	}

	for _, dangerous := range privilegedCommands {
		if strings.Contains(command, dangerous) {
			return fmt.Errorf("检测到危险命令: %s", dangerous)
		}
	}

	// 检查需要root权限的命令
	rootCommands := []string{
		"sudo", "su -", "passwd",
		"useradd", "userdel", "usermod",
		"groupadd", "groupdel",
		"systemctl", "service",
		"iptables", "firewall-cmd",
		"mount", "umount",
		"fdisk", "parted",
	}

	words := strings.Fields(command)
	if len(words) > 0 {
		firstWord := words[0]
		for _, rootCmd := range rootCommands {
			if firstWord == rootCmd {
				klog.V(2).Infof("检测到需要特权的命令: %s", firstWord)
				// 允许执行,但记录日志
			}
		}
	}

	return nil
}

// checkPathTraversal 检查路径遍历
func (v *CommandValidator) checkPathTraversal(command string) error {
	// 检查路径遍历模式
	pathTraversalPatterns := []string{
		"../",
		"..\\",
		"%2e%2e/",
		"%2e%2e\\",
		"..%2f",
		"..%5c",
	}

	commandLower := strings.ToLower(command)
	for _, pattern := range pathTraversalPatterns {
		if strings.Contains(commandLower, pattern) {
			klog.Warningf("检测到路径遍历尝试: %s", pattern)
			// 警告但允许,因为../在正常使用中很常见
		}
	}

	// 检查访问敏感目录
	sensitivePaths := []string{
		"/etc/shadow",
		"/etc/passwd",
		"/root/.ssh",
		"~/.ssh/id_rsa",
		"/proc/",
		"/sys/",
	}

	for _, path := range sensitivePaths {
		if strings.Contains(command, path) {
			klog.Warningf("命令访问敏感路径: %s", path)
			// 记录但允许
		}
	}

	return nil
}

// AuditLogger 审计日志记录器
type AuditLogger struct {
	config *ConfigManager
}

// NewAuditLogger 创建审计日志记录器
func NewAuditLogger(config *ConfigManager) *AuditLogger {
	return &AuditLogger{
		config: config,
	}
}

// LogCommand 记录命令执行
func (al *AuditLogger) LogCommand(user, command, result string, success bool) {
	config := al.config.GetConfig()

	if !config.Enabled || !config.AuditLogging {
		return
	}

	status := "SUCCESS"
	if !success {
		status = "FAILED"
	}

	klog.V(1).Infof("[AUDIT] user=%s status=%s command=%s result=%s",
		user, status, command, truncate(result, 100))
}

// LogEvent 记录安全事件
func (al *AuditLogger) LogEvent(eventType, user, message string) {
	config := al.config.GetConfig()

	if !config.Enabled || !config.AuditLogging {
		return
	}

	klog.V(1).Infof("[AUDIT] type=%s user=%s message=%s",
		eventType, user, message)
}

// RateLimiter 速率限制器
type RateLimiter struct {
	config        *ConfigManager
	requestCounts map[string]*rateLimitEntry
	mu            sync.RWMutex
}

type rateLimitEntry struct {
	count     int
	startTime time.Time
}

// NewRateLimiter 创建速率限制器
func NewRateLimiter(config *ConfigManager) *RateLimiter {
	rl := &RateLimiter{
		config:        config,
		requestCounts: make(map[string]*rateLimitEntry),
	}

	// 启动清理goroutine
	go rl.cleanup()

	return rl
}

// CheckLimit 检查是否超过速率限制
func (rl *RateLimiter) CheckLimit(user string) error {
	config := rl.config.GetConfig()

	if !config.Enabled || !config.RateLimiting {
		return nil
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	entry, exists := rl.requestCounts[user]

	if !exists {
		rl.requestCounts[user] = &rateLimitEntry{
			count:     1,
			startTime: now,
		}
		return nil
	}

	// 检查时间窗口(1分钟)
	if now.Sub(entry.startTime) > time.Minute {
		// 重置计数
		entry.count = 1
		entry.startTime = now
		return nil
	}

	// 限制: 每分钟最多20个请求
	maxRequests := 20
	if entry.count >= maxRequests {
		return fmt.Errorf("速率限制: 每分钟最多%d个请求", maxRequests)
	}

	entry.count++
	return nil
}

// cleanup 定期清理过期的速率限制记录
func (rl *RateLimiter) cleanup() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for range ticker.C {
		rl.mu.Lock()
		now := time.Now()
		for user, entry := range rl.requestCounts {
			if now.Sub(entry.startTime) > 5*time.Minute {
				delete(rl.requestCounts, user)
			}
		}
		rl.mu.Unlock()
	}
}

// truncate 截断字符串
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
