// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 本文件实现 MEMORY.md 的"条目级"读写，供前端/CLI 做 entry-level CRUD。
// 旧接口 ReadLongTermMemoryFiltered 返回合并后的 markdown，写入只能追加；
// 这里增加：
//   - ParseEntries(content) → []Entry  解析所有条目
//   - Manager.ListLongTermEntries(scope, type) → []Entry, error
//   - Manager.DeleteLongTermEntry(id) → error  按 stable ID 删一条
//
// Entry 的 ID 是 (title + body) 的 sha256 前 16 字节 hex，
// 同内容条目 ID 稳定；用户做 delete 不会因为时间戳偏移而失效。

package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// Entry 是 MEMORY.md 中的一条解析后的条目。
type Entry struct {
	ID        string     `json:"id"`               // sha256(title+body)[:16]
	Title     string     `json:"title"`            // "## [2026-05-30 ...] [type=feedback] (cluster=prod)"
	Body      string     `json:"body"`             // 标题下方的所有正文（去尾空白）
	Type      MemoryType `json:"type"`             // 从 title 解析；缺失 → MemoryTypeUntyped
	Scope     Scope      `json:"scope"`            // 从 title 解析；缺失 → 零值
	Timestamp *time.Time `json:"timestamp,omitempty"` // 从 [yyyy-mm-dd ...] 段解析，失败 nil
}

// entriesParseRegex 等用于本文件内的解析；marker 常量来自 index.go 不在本文件重复声明。
var (
	timestampRegex = regexp.MustCompile(`^## \[([^\]]+)\]`)
)

// ParseEntries 把整个 MEMORY.md 文件内容解析成条目列表。
// 已知约定：
//   - 每个条目以 `## ` 开头的标题行起始，到下一个 `## ` 标题或文件结尾
//   - 文件头部的 `# Long-term Memory` 不计为条目
//   - `<!-- INDEX_START --> ... <!-- INDEX_END -->` 区段不计为条目
//
// 失败处理：完全 robust——任何怪格式的部分都跳过；返回非 nil（可能为空）切片。
func ParseEntries(content string) []*Entry {
	// 切除 INDEX 块
	if si := strings.Index(content, indexStartMarker); si >= 0 {
		if ei := strings.Index(content[si:], indexEndMarker); ei >= 0 {
			content = content[:si] + content[si+ei+len(indexEndMarker):]
		}
	}

	var entries []*Entry
	lines := strings.Split(content, "\n")
	var cur []string
	flush := func() {
		if len(cur) == 0 {
			return
		}
		title := cur[0]
		if !strings.HasPrefix(title, "## ") {
			// 不是条目（文件头 / 散文本），丢弃
			cur = nil
			return
		}
		body := strings.TrimSpace(strings.Join(cur[1:], "\n"))
		e := &Entry{
			Title: title,
			Body:  body,
			Type:  ParseEntryTypeFromTitle(title),
			Scope: parseScopeFromTitle(title),
		}
		if ts := parseTimestampFromTitle(title); ts != nil {
			e.Timestamp = ts
		}
		e.ID = entryID(title, body)
		entries = append(entries, e)
		cur = nil
	}
	for _, ln := range lines {
		if strings.HasPrefix(ln, "## ") {
			flush()
		}
		cur = append(cur, ln)
	}
	flush()
	return entries
}

// entryID 是条目稳定 ID：sha256(title + "\n" + body) 前 16 字节 hex。
// 同内容条目 ID 一致；变标题或正文 → 新 ID。
func entryID(title, body string) string {
	h := sha256.Sum256([]byte(title + "\n" + body))
	return hex.EncodeToString(h[:8])
}

// parseTimestampFromTitle 尝试从 `## [yyyy-mm-dd HH:MM:SS] ...` 抽时间。失败返回 nil。
func parseTimestampFromTitle(title string) *time.Time {
	m := timestampRegex.FindStringSubmatch(title)
	if m == nil {
		return nil
	}
	// 常见格式：2026-05-30 12:34:56 或 RFC3339
	for _, layout := range []string{
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05Z07:00",
		time.RFC3339,
	} {
		if t, err := time.Parse(layout, m[1]); err == nil {
			return &t
		}
	}
	return nil
}

// parseScopeFromTitle 调用已有 scope 解析逻辑。
// scope.go 提供了 parseScopeFromLine 私有函数；这里直接复用 Filter 系列的入口。
func parseScopeFromTitle(title string) Scope {
	// 找最后一段括号 (project=foo, cluster=bar)
	open := strings.LastIndex(title, "(")
	close := strings.LastIndex(title, ")")
	if open < 0 || close < open {
		return Scope{}
	}
	pairs := strings.Split(title[open+1:close], ",")
	var sc Scope
	for _, p := range pairs {
		kv := strings.SplitN(strings.TrimSpace(p), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch strings.TrimSpace(kv[0]) {
		case "project":
			sc.Project = strings.TrimSpace(kv[1])
		case "cluster":
			sc.Cluster = strings.TrimSpace(kv[1])
		}
	}
	return sc
}

// ListLongTermEntries 列出 MEMORY.md 中匹配 scope+type 的条目。
//   - 任一 scope 字段为空 → 不限定（不像 LLM 检索那样精确匹配）
//   - type==MemoryTypeUntyped → 不按 type 过滤
//
// 实现简单：读全文件 → ParseEntries → 内存过滤。规模到几千条仍 OK。
func (m *Manager) ListLongTermEntries(scope Scope, t MemoryType) ([]*Entry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, err := os.ReadFile(m.longTermFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read MEMORY.md: %w", err)
	}
	all := ParseEntries(string(b))
	out := make([]*Entry, 0, len(all))
	for _, e := range all {
		if scope.Project != "" && e.Scope.Project != scope.Project {
			continue
		}
		if scope.Cluster != "" && e.Scope.Cluster != scope.Cluster {
			continue
		}
		if t != MemoryTypeUntyped && e.Type != t {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// DeleteLongTermEntry 按 ID 删一条；不存在 → 错误。
//
// 原子性：先读 → 修改内存切片 → 用临时文件 + rename 替换原文件，保证写半截不会损坏。
func (m *Manager) DeleteLongTermEntry(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := os.ReadFile(m.longTermFile)
	if err != nil {
		return fmt.Errorf("read MEMORY.md: %w", err)
	}
	content := string(b)

	// 保留 INDEX 块
	var indexBlock string
	if si := strings.Index(content, indexStartMarker); si >= 0 {
		if ei := strings.Index(content[si:], indexEndMarker); ei >= 0 {
			indexBlock = content[si : si+ei+len(indexEndMarker)]
			content = content[:si] + content[si+ei+len(indexEndMarker):]
		}
	}

	// 保留文件头（第一个 ## 之前的所有内容）
	firstHash := strings.Index(content, "\n## ")
	var header string
	if firstHash >= 0 {
		header = content[:firstHash+1] // 包含换行
	} else {
		header = content
		content = ""
	}
	if firstHash >= 0 {
		content = content[firstHash+1:]
	}

	// 解析剩下的条目
	entries := ParseEntries("## " + content) // ParseEntries 期望 ## 开头
	// 上一行有 bug：如果 content 本来就是空字符串就坏了。改成：
	if strings.TrimSpace(content) == "" {
		entries = nil
	} else {
		// 处理：content 第一个非空行可能不是 ##，要 robust
		trimmed := strings.TrimLeft(content, "\n")
		if !strings.HasPrefix(trimmed, "## ") {
			entries = ParseEntries(trimmed)
		} else {
			entries = ParseEntries(trimmed)
		}
	}

	// 过滤
	found := false
	kept := make([]*Entry, 0, len(entries))
	for _, e := range entries {
		if e.ID == id {
			found = true
			continue
		}
		kept = append(kept, e)
	}
	if !found {
		return fmt.Errorf("entry %s not found", id)
	}

	// 重组
	var out strings.Builder
	out.WriteString(header)
	if indexBlock != "" {
		// 把 INDEX 放在文件头之后、所有条目之前
		out.WriteString(indexBlock)
		out.WriteString("\n")
	}
	for _, e := range kept {
		out.WriteString("\n")
		out.WriteString(e.Title)
		out.WriteString("\n")
		out.WriteString(e.Body)
		out.WriteString("\n")
	}

	// 原子写
	tmp := m.longTermFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(out.String()), 0644); err != nil {
		return fmt.Errorf("write tmp: %w", err)
	}
	if err := os.Rename(tmp, m.longTermFile); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}
