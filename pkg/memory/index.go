// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.
//
// 记忆索引层（harness engineering · just-in-time）
// ----------------------------------------------------------------------
// 当前 MEMORY.md 是 append-only 纯文本，全量注入 system prompt。
// 当 MEMORY.md 体量增长后（参考阈值 ~5KB / ~50 条），把"内容"拆分到
// entries/ 子目录，MEMORY.md 退化为索引（条目路径 + 一句话摘要），
// 由 agent 通过 memory_search / memory_read 工具按需取回。
//
// 索引格式（向后兼容旧的 ## 标题追加内容）：
//
//   # Long-term Memory
//
//   <!-- INDEX_START -->
//   - [server-prod-cluster-a](entries/server-prod-cluster-a.md) — A 集群拓扑、运维窗口、负责人
//   - [incident-2026-04-15-oom](entries/incident-2026-04-15-oom.md) — 4/15 payment-svc OOM 处理
//   <!-- INDEX_END -->
//
//   ## [legacy 2026-03-15 10:00:00]
//   旧格式 append 内容仍保留
//
// 关键设计取舍：
//   - 索引行只读取 INDEX_START..INDEX_END 之间的行，不影响旧格式
//   - 条目 ID 校验：仅允许 [a-z0-9-_]，避免路径穿越
//   - 当索引区缺失时，AddEntry 会自动初始化标记块（懒创建）

package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	indexStartMarker = "<!-- INDEX_START -->"
	indexEndMarker   = "<!-- INDEX_END -->"
	entriesDirName   = "entries"
)

// 仅允许小写字母、数字、连字符、下划线，避免文件系统注入
var validEntryID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,127}$`)

// MemoryType 标记记忆条目的语义类别，影响 agent 的"信任 / 陈旧"判定。
//
//   - MemoryTypeUntyped   ：未分类（旧条目向后兼容；新条目应明确归类）
//   - MemoryTypeUser      ：用户身份事实（注意：长期画像应走 user_profile，不进索引）
//   - MemoryTypeFeedback  ：用户偏好 / 纠错（强约束，agent 应主动遵守）
//   - MemoryTypeProject   ：项目 / 集群 / 服务当前事实（最易过期，用前必须核实）
//   - MemoryTypeReference ：不易变事实（runbook、postmortem、合规条款）
type MemoryType string

const (
	MemoryTypeUntyped   MemoryType = ""
	MemoryTypeUser      MemoryType = "user"
	MemoryTypeFeedback  MemoryType = "feedback"
	MemoryTypeProject   MemoryType = "project"
	MemoryTypeReference MemoryType = "reference"
)

// ValidateMemoryType 把外部传入的字符串校验为合法 MemoryType。
// 空串视作 MemoryTypeUntyped（向后兼容旧条目）。
func ValidateMemoryType(t string) (MemoryType, error) {
	switch MemoryType(t) {
	case MemoryTypeUntyped, MemoryTypeUser, MemoryTypeFeedback, MemoryTypeProject, MemoryTypeReference:
		return MemoryType(t), nil
	}
	return "", fmt.Errorf("invalid memory type %q (allowed: user/feedback/project/reference, or empty for legacy)", t)
}

// IndexEntry 记忆索引中一条记录
type IndexEntry struct {
	ID      string     `json:"id"`
	Path    string     `json:"path"`              // 相对 baseDir 的路径
	Type    MemoryType `json:"type,omitempty"`    // 语义类型（可能为空表示遗留条目）
	Summary string     `json:"summary"`           // 一句话摘要（用于检索 + 注入索引）
}

// Index 是 MEMORY.md 索引层的轻量封装
//
// Index 不持有锁——所有写操作通过 Manager 的方法间接调用文件 IO，
// 由 Manager.mu 提供并发安全；读操作在 Index 自身用 RLock。
type Index struct {
	manager *Manager
}

// NewIndex 构造索引（共享 Manager 的目录布局）
func NewIndex(m *Manager) *Index {
	return &Index{manager: m}
}

// EntriesDir 返回 entries 目录绝对路径，并按需创建
func (idx *Index) EntriesDir() (string, error) {
	dir := filepath.Join(idx.manager.BaseDir(), entriesDirName)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("create entries dir: %w", err)
	}
	return dir, nil
}

// List 解析当前 MEMORY.md 中索引区的所有条目
func (idx *Index) List() ([]IndexEntry, error) {
	idx.manager.mu.RLock()
	defer idx.manager.mu.RUnlock()

	data, err := os.ReadFile(idx.manager.LongTermPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read MEMORY.md: %w", err)
	}
	return parseIndexBlock(string(data)), nil
}

// AddEntry 创建或覆盖一条索引记录：写 entries/<id>.md + 在 MEMORY.md 索引区登记
//
// 行为约定：
//   - id 不合法（包含特殊字符或为空）返回错误
//   - 已存在同 ID 时覆盖正文，并刷新索引行 type / summary
//   - MEMORY.md 索引区不存在时自动插入空索引块（紧贴标题行后）
//   - memType 为空表示 legacy（未分类），新代码应总是显式传值
func (idx *Index) AddEntry(id string, memType MemoryType, summary, content string) (*IndexEntry, error) {
	if !validEntryID.MatchString(id) {
		return nil, fmt.Errorf("invalid entry id %q (allowed: [a-z0-9_-], len 1..128)", id)
	}
	if _, err := ValidateMemoryType(string(memType)); err != nil {
		return nil, err
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return nil, fmt.Errorf("summary cannot be empty")
	}

	idx.manager.mu.Lock()
	defer idx.manager.mu.Unlock()

	dir, err := idx.EntriesDir()
	if err != nil {
		return nil, err
	}

	entryPath := filepath.Join(dir, id+".md")
	relPath := filepath.Join(entriesDirName, id+".md")

	// 写正文（带元数据头）。_type: 行仅在类型非空时写出（旧条目读回仍兼容）。
	typeHeader := ""
	if memType != MemoryTypeUntyped {
		typeHeader = fmt.Sprintf("_type: %s_\n", memType)
	}
	body := fmt.Sprintf("# %s\n\n_summary: %s_\n%s_updated: %s_\n\n%s\n",
		id, summary, typeHeader, time.Now().Format("2006-01-02 15:04:05"), strings.TrimSpace(content))
	if err := os.WriteFile(entryPath, []byte(body), 0644); err != nil {
		return nil, fmt.Errorf("write entry: %w", err)
	}

	// 更新索引区
	indexData, err := os.ReadFile(idx.manager.LongTermPath())
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read MEMORY.md: %w", err)
	}
	updated, err := upsertIndexLine(string(indexData), id, relPath, memType, summary)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(idx.manager.LongTermPath(), []byte(updated), 0644); err != nil {
		return nil, fmt.Errorf("write MEMORY.md: %w", err)
	}

	return &IndexEntry{ID: id, Path: relPath, Type: memType, Summary: summary}, nil
}

// ReadEntry 读取指定条目的全文（不读索引区，只读 entries/<id>.md）
func (idx *Index) ReadEntry(id string) (string, error) {
	if !validEntryID.MatchString(id) {
		return "", fmt.Errorf("invalid entry id %q", id)
	}
	idx.manager.mu.RLock()
	defer idx.manager.mu.RUnlock()

	path := filepath.Join(idx.manager.BaseDir(), entriesDirName, id+".md")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("entry %q not found", id)
		}
		return "", fmt.Errorf("read entry: %w", err)
	}
	return string(data), nil
}

// Search 在索引区做关键词匹配（id + summary 同时匹配，大小写不敏感）。
// 多个 keyword 是 AND 关系；空 keyword 列表返回全部条目（同 List）。
// typeFilter 不为空时，仅返回该类型条目（空串放行所有类型，包含未分类条目）。
//
// 不引入向量库的理由：当前规模下 grep 已经足够；
// 当条目数 > 几百时再考虑加向量索引。
func (idx *Index) Search(keywords []string, typeFilter MemoryType) ([]IndexEntry, error) {
	all, err := idx.List()
	if err != nil {
		return nil, err
	}
	lower := make([]string, len(keywords))
	for i, k := range keywords {
		lower[i] = strings.ToLower(strings.TrimSpace(k))
	}
	var out []IndexEntry
	for _, e := range all {
		if typeFilter != MemoryTypeUntyped && e.Type != typeFilter {
			continue
		}
		hay := strings.ToLower(e.ID + " " + e.Summary)
		match := true
		for _, kw := range lower {
			if kw == "" {
				continue
			}
			if !strings.Contains(hay, kw) {
				match = false
				break
			}
		}
		if match {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// RenderForPrompt 把索引区渲染成可注入 system prompt 的紧凑形式。
//
// 这是 just-in-time 记忆访问的关键 — 只把索引（轻量指针）放进 system prompt，
// 让 agent 决定何时通过 memory_index_read 拉取具体条目。
//
// 行为：
//   - 索引为空时返回 ""
//   - 否则返回 markdown 列表 + 一段使用提示；带类型徽章
//   - 每条形如 ``- `<id>` [project] — <summary>``；未分类条目省略 `[type]`
func (idx *Index) RenderForPrompt() string {
	entries, err := idx.List()
	if err != nil || len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("The persistent memory contains the following indexed entries (id — summary). ")
	b.WriteString("Each entry has a type — **`reference`** (stable facts, high trust), **`project`** (current project / cluster state, MUST be re-verified before use), ")
	b.WriteString("**`feedback`** (user preference / past corrections — respect), **`user`** (user identity facts), or untyped (legacy).\n")
	b.WriteString("Use `memory_index_search` to filter (optionally pass `type=...`) and `memory_index_read` to load the full body of a specific entry **only when needed**:\n\n")
	for _, e := range entries {
		b.WriteString("- `")
		b.WriteString(e.ID)
		b.WriteString("`")
		if e.Type != MemoryTypeUntyped {
			b.WriteString(" [")
			b.WriteString(string(e.Type))
			b.WriteString("]")
		}
		b.WriteString(" — ")
		b.WriteString(e.Summary)
		b.WriteString("\n")
	}
	return b.String()
}

// RenderLargeMemoryHint 当 MEMORY.md 体积大但尚未索引化时，注入一段轻量提示，
// 引导 agent 用 memory_read 按需访问，并主动把重要事实迁到索引条目。
func RenderLargeMemoryHint(sizeBytes int64) string {
	return fmt.Sprintf(
		"Your persistent memory file (MEMORY.md) is large (~%d KB) but not yet split into indexed entries. "+
			"Do NOT assume its content is loaded; use `memory_read(type=\"long_term\")` to read it on demand, "+
			"and prefer `memory_index_add` to migrate important facts to indexed entries for cheaper future access.\n",
		(sizeBytes+512)/1024,
	)
}

// ----- 内部解析 / 写入辅助 -----
//
// 行格式（向后兼容）：
//
//   - [<id>](<path>) — <summary>                       // 旧（type 缺失）
//   - [<id>](<path>) `project` — <summary>             // 新（type 用反引号包裹）
//
// 解析时反引号块可选；写入时仅在 type 非空时输出。
var indexLineRe = regexp.MustCompile("^- \\[([a-z0-9][a-z0-9_-]{0,127})\\]\\(([^)]+)\\)(?:\\s+`([a-z]+)`)?\\s*(?:[—-]\\s*(.+))?$")

// parseIndexBlock 提取 INDEX_START..INDEX_END 之间的索引行
func parseIndexBlock(content string) []IndexEntry {
	startIdx := strings.Index(content, indexStartMarker)
	if startIdx < 0 {
		return nil
	}
	endIdx := strings.Index(content[startIdx:], indexEndMarker)
	if endIdx < 0 {
		return nil
	}
	region := content[startIdx+len(indexStartMarker) : startIdx+endIdx]

	var out []IndexEntry
	for _, line := range strings.Split(region, "\n") {
		line = strings.TrimSpace(line)
		m := indexLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		// 即便文件里写了非法 type，这里也容错保留为字符串；
		// 严格校验只在 AddEntry 入口做一次（避免读路径 panic）。
		var memType MemoryType
		if mt, err := ValidateMemoryType(m[3]); err == nil {
			memType = mt
		}
		out = append(out, IndexEntry{
			ID:      m[1],
			Path:    m[2],
			Type:    memType,
			Summary: strings.TrimSpace(m[4]),
		})
	}
	return out
}

// upsertIndexLine 在索引区追加或更新一行；缺失索引区时插入空块
func upsertIndexLine(content, id, path string, memType MemoryType, summary string) (string, error) {
	var newLine string
	if memType == MemoryTypeUntyped {
		newLine = fmt.Sprintf("- [%s](%s) — %s", id, path, summary)
	} else {
		newLine = fmt.Sprintf("- [%s](%s) `%s` — %s", id, path, memType, summary)
	}

	startIdx := strings.Index(content, indexStartMarker)
	endIdx := -1
	if startIdx >= 0 {
		rel := strings.Index(content[startIdx:], indexEndMarker)
		if rel >= 0 {
			endIdx = startIdx + rel
		}
	}

	if startIdx < 0 || endIdx < 0 {
		// 索引区缺失：在第一行 # 标题后插入；否则前置插入
		block := indexStartMarker + "\n" + newLine + "\n" + indexEndMarker + "\n"
		if strings.HasPrefix(content, "# ") {
			if nl := strings.Index(content, "\n"); nl >= 0 {
				return content[:nl+1] + "\n" + block + content[nl+1:], nil
			}
		}
		return block + content, nil
	}

	region := content[startIdx+len(indexStartMarker) : endIdx]
	lines := strings.Split(region, "\n")
	updated := false
	for i, line := range lines {
		t := strings.TrimSpace(line)
		m := indexLineRe.FindStringSubmatch(t)
		if m != nil && m[1] == id {
			lines[i] = newLine
			updated = true
			break
		}
	}
	if !updated {
		// 在索引区结尾插入新行（保持末尾换行整齐）
		clean := make([]string, 0, len(lines))
		for _, l := range lines {
			if strings.TrimSpace(l) != "" {
				clean = append(clean, l)
			}
		}
		clean = append(clean, newLine)
		region = "\n" + strings.Join(clean, "\n") + "\n"
	} else {
		region = strings.Join(lines, "\n")
	}

	return content[:startIdx+len(indexStartMarker)] + region + content[endIdx:], nil
}
