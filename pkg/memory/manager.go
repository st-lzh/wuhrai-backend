package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"k8s.io/klog/v2"
)

// Manager 记忆系统管理器
type Manager struct {
	baseDir         string
	longTermFile    string // MEMORY.md 完整路径
	dailyDir        string // daily/ 目录路径
	userProfileFile string // user_profile.md 完整路径
	mu              sync.RWMutex
}

// NewManager 创建记忆管理器
func NewManager(baseDir string) (*Manager, error) {
	if err := os.MkdirAll(baseDir, 0755); err != nil {
		return nil, fmt.Errorf("创建记忆目录失败: %w", err)
	}

	dailyDir := filepath.Join(baseDir, "daily")
	if err := os.MkdirAll(dailyDir, 0755); err != nil {
		return nil, fmt.Errorf("创建 daily 目录失败: %w", err)
	}

	longTermFile := filepath.Join(baseDir, "MEMORY.md")
	if _, err := os.Stat(longTermFile); os.IsNotExist(err) {
		if err := os.WriteFile(longTermFile, []byte("# Long-term Memory\n\n"), 0644); err != nil {
			return nil, fmt.Errorf("创建 MEMORY.md 失败: %w", err)
		}
	}

	userProfileFile := filepath.Join(baseDir, "user_profile.md")

	klog.Infof("[Memory] 记忆系统初始化: base=%s, profile=%s", baseDir, userProfileFile)
	return &Manager{
		baseDir:         baseDir,
		longTermFile:    longTermFile,
		dailyDir:        dailyDir,
		userProfileFile: userProfileFile,
	}, nil
}

// Stats 记忆系统使用情况埋点
//
// 设计理由（harness engineering）：
// 当前 MEMORY.md 是 append-only 纯文本，全量注入 system prompt。
// 在没有量化数据前盲目上索引化是过度工程，因此先暴露 Stats，
// 由 agent 主循环 / 评测工具按需采样，达到阈值再启用索引层。
type Stats struct {
	LongTermSize     int64 `json:"long_term_size_bytes"`
	LongTermEntries  int   `json:"long_term_entries"`
	DailyLogCount    int   `json:"daily_log_count"`
	UserProfileSize  int64 `json:"user_profile_size_bytes"`
	IndexEntryCount  int   `json:"index_entry_count"`
	EntriesDirSize   int64 `json:"entries_dir_size_bytes"`
}

// Stats 返回当前记忆系统的容量埋点，用于决定是否启用索引化等优化
func (m *Manager) Stats() (*Stats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s := &Stats{}

	if info, err := os.Stat(m.longTermFile); err == nil {
		s.LongTermSize = info.Size()
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat MEMORY.md: %w", err)
	}

	if data, err := os.ReadFile(m.longTermFile); err == nil {
		// 计算 ## 开头条目数（与 WriteLongTermMemory 写入格式一致）
		s.LongTermEntries = strings.Count(string(data), "\n## ")
		// 计算索引区条目数（"<!-- INDEX_START -->" 之间的列表行）
		s.IndexEntryCount = countIndexEntries(string(data))
	}

	if entries, err := os.ReadDir(m.dailyDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				s.DailyLogCount++
			}
		}
	}

	if info, err := os.Stat(m.userProfileFile); err == nil {
		s.UserProfileSize = info.Size()
	}

	entriesDir := filepath.Join(m.baseDir, "entries")
	if entries, err := os.ReadDir(entriesDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if info, err := e.Info(); err == nil {
				s.EntriesDirSize += info.Size()
			}
		}
	}

	return s, nil
}

// countIndexEntries 统计 MEMORY.md 索引区域内的条目行数。
// 索引格式见 index.go 头部说明。
func countIndexEntries(content string) int {
	const startMarker = "<!-- INDEX_START -->"
	const endMarker = "<!-- INDEX_END -->"
	startIdx := strings.Index(content, startMarker)
	if startIdx < 0 {
		return 0
	}
	endIdx := strings.Index(content[startIdx:], endMarker)
	if endIdx < 0 {
		return 0
	}
	region := content[startIdx+len(startMarker) : startIdx+endIdx]
	count := 0
	for _, line := range strings.Split(region, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "- [") {
			count++
		}
	}
	return count
}

// BaseDir 返回记忆根目录（供索引层等内部模块使用）
func (m *Manager) BaseDir() string { return m.baseDir }

// LongTermPath 返回 MEMORY.md 完整路径（供索引层使用）
func (m *Manager) LongTermPath() string { return m.longTermFile }

// ReadLongTermMemory 读取长期记忆
func (m *Manager) ReadLongTermMemory() (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	data, err := os.ReadFile(m.longTermFile)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return string(data), nil
}

// WriteLongTermMemory 追加写入长期记忆（无 scope）
func (m *Manager) WriteLongTermMemory(content string) error {
	return m.WriteLongTermMemoryScoped(Scope{}, content)
}

// WriteLongTermMemoryScoped 写入带 scope 的长期记忆。
// scope 为零值时与 WriteLongTermMemory 等价（不在标题中追加任何 scope 段）。
func (m *Manager) WriteLongTermMemoryScoped(scope Scope, content string) error {
	return m.WriteLongTermMemoryTyped(scope, TypeNone, content)
}

// WriteLongTermMemoryTyped 是 P1-9 的写入入口：
// 同时携带 scope（project/cluster）与 type（user/feedback/project/reference）。
// 标题格式：`## [timestamp] [type=xxx] (project=foo, cluster=bar)`
// 任一字段为零值时对应片段省略，保持向后兼容。
func (m *Manager) WriteLongTermMemoryTyped(scope Scope, t MemoryType, content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	f, err := os.OpenFile(m.longTermFile, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		return err
	}
	defer f.Close()

	timestamp := time.Now().Format("2006-01-02 15:04:05")
	titleSuffix := titleSuffixForType(t)
	if !scope.IsZero() {
		titleSuffix += " " + scope.String()
	}
	entry := fmt.Sprintf("\n## [%s]%s\n%s\n", timestamp, titleSuffix, strings.TrimSpace(content))
	_, err = f.WriteString(entry)
	return err
}

// ReadLongTermMemoryScoped 按 scope 过滤后读出长期记忆。零值 scope 等同于 ReadLongTermMemory。
func (m *Manager) ReadLongTermMemoryScoped(scope Scope) (string, error) {
	return m.ReadLongTermMemoryFiltered(scope, TypeNone)
}

// ReadLongTermMemoryFiltered 同时按 scope 与 type 过滤；任一为零值表示该维度不过滤。
// 这是 P1-9 推荐的读取入口；旧代码可以继续用 ReadLongTermMemory / Scoped 包装。
func (m *Manager) ReadLongTermMemoryFiltered(scope Scope, t MemoryType) (string, error) {
	content, err := m.ReadLongTermMemory()
	if err != nil {
		return content, err
	}
	if !scope.IsZero() {
		content = FilterLongTermByScope(content, scope)
	}
	if t != MemoryTypeUntyped {
		content = FilterLongTermByType(content, t)
	}
	return content, nil
}

// ReadDailyLog 读取指定日期的日志
func (m *Manager) ReadDailyLog(date string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if date == "" {
		date = time.Now().Format("2006-01-02")
	}

	filePath := filepath.Join(m.dailyDir, date+".md")
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return string(data), nil
}

// AppendDailyLog 追加到今日操作日志
func (m *Manager) AppendDailyLog(content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	date := time.Now().Format("2006-01-02")
	filePath := filepath.Join(m.dailyDir, date+".md")

	f, err := os.OpenFile(filePath, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		return err
	}
	defer f.Close()

	timestamp := time.Now().Format("15:04:05")
	entry := fmt.Sprintf("- [%s] %s\n", timestamp, strings.TrimSpace(content))
	_, err = f.WriteString(entry)
	return err
}

// ListDailyLogs 列出所有日志日期
func (m *Manager) ListDailyLogs() ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	entries, err := os.ReadDir(m.dailyDir)
	if err != nil {
		return nil, err
	}

	var dates []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			dates = append(dates, strings.TrimSuffix(e.Name(), ".md"))
		}
	}
	return dates, nil
}

// IsProfileEmpty 检查用户画像是否为空（触发 Onboarding）
func (m *Manager) IsProfileEmpty() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	info, err := os.Stat(m.userProfileFile)
	if err != nil {
		return true // 文件不存在，视为空
	}
	return info.Size() == 0
}

// ReadUserProfile 读取完整的用户画像
func (m *Manager) ReadUserProfile() (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	data, err := os.ReadFile(m.userProfileFile)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return string(data), nil
}

// WriteUserProfile 覆盖写入完整的用户画像（用于 Onboarding 初始化）
func (m *Manager) WriteUserProfile(content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := os.WriteFile(m.userProfileFile, []byte(content), 0644); err != nil {
		return fmt.Errorf("写入用户画像失败: %w", err)
	}
	klog.Infof("[Memory] 用户画像已写入: %d bytes", len(content))
	return nil
}

// UpdateProfileSection 更新用户画像的指定 section（分区覆盖写）
// sectionName 例如 "基础信息"、"沟通风格偏好"、"动态偏好"
func (m *Manager) UpdateProfileSection(sectionName string, newContent string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	data, err := os.ReadFile(m.userProfileFile)
	if err != nil {
		if os.IsNotExist(err) {
			// 文件不存在时，用默认模板初始化
			template := m.defaultProfileTemplate()
			data = []byte(template)
		} else {
			return fmt.Errorf("读取用户画像失败: %w", err)
		}
	}

	content := string(data)

	// 匹配 "## N. sectionName" 或 "## sectionName" 格式的 section 标题
	escapedName := regexp.QuoteMeta(sectionName)
	sectionPattern := regexp.MustCompile(`(?m)(^## (?:\d+\.\s*)?` + escapedName + `\s*\n)`)
	loc := sectionPattern.FindStringIndex(content)
	if loc == nil {
		return fmt.Errorf("未找到 section: %s", sectionName)
	}

	// 找到 section 标题的结束位置
	titleEnd := loc[1]

	// 找到下一个 ## 标题或文件末尾
	nextSectionPattern := regexp.MustCompile(`(?m)^## `)
	remaining := content[titleEnd:]
	nextLoc := nextSectionPattern.FindStringIndex(remaining)

	var sectionEnd int
	if nextLoc != nil {
		sectionEnd = titleEnd + nextLoc[0]
	} else {
		sectionEnd = len(content)
	}

	// 构建新内容：保留标题行 + 新内容
	titleLine := content[loc[0]:titleEnd]
	newSection := titleLine + strings.TrimSpace(newContent) + "\n\n"

	// 替换
	updatedContent := content[:loc[0]] + newSection + content[sectionEnd:]

	// 更新时间戳
	timestampPattern := regexp.MustCompile(`(?m)^_最后更新：.*_$`)
	newTimestamp := fmt.Sprintf("_最后更新：%s_", time.Now().Format("2006-01-02 15:04:05"))
	if timestampPattern.MatchString(updatedContent) {
		updatedContent = timestampPattern.ReplaceAllString(updatedContent, newTimestamp)
	}

	if err := os.WriteFile(m.userProfileFile, []byte(updatedContent), 0644); err != nil {
		return fmt.Errorf("更新用户画像失败: %w", err)
	}
	klog.Infof("[Memory] 用户画像 section [%s] 已更新", sectionName)
	return nil
}

// DefaultProfileTemplate 返回默认的用户画像模板（导出，供工具层使用）
func (m *Manager) DefaultProfileTemplate() string {
	return m.defaultProfileTemplate()
}

// defaultProfileTemplate 返回默认的用户画像模板
func (m *Manager) defaultProfileTemplate() string {
	timestamp := time.Now().Format("2006-01-02 15:04:05")
	return fmt.Sprintf(`# 用户主记忆文档
_最后更新：%s_

## 1. 基础信息
- 称呼：未设置
- 职业/领域：未设置
- 主要语言：未设置

## 2. 沟通风格偏好
- 回复风格：未设置
- 格式偏好：未设置
- 不确定处理方式：未设置

## 3. 核心使用场景
- 主要用途：未设置
- 管理的服务器/服务类型：未设置
- 常用技术栈：未设置

## 4. 行为约束
- 禁止行为：未设置
- 偏好行为：未设置

## 5. 动态偏好
（对话中自动归纳）

## 6. 重要背景信息
（用户主动提供的特殊上下文）
`, timestamp)
}
