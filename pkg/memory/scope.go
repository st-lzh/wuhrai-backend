// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package memory

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Scope 是长期记忆条目的命名空间：当前仅 project / cluster 两维。
// 设计上是 "标签集" 而非层级树，便于多维过滤；零值 = 无 scope（全局共享）。
type Scope struct {
	Project string
	Cluster string
}

// IsZero 判定是否未指定任何 scope。
func (s Scope) IsZero() bool { return s.Project == "" && s.Cluster == "" }

// String 渲染为 `(project=foo, cluster=bar)`，作为长期记忆条目标题的后缀。
// 维度按字母序输出，便于稳定 grep / 去重。
func (s Scope) String() string {
	parts := s.kvs()
	if len(parts) == 0 {
		return ""
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func (s Scope) kvs() []string {
	var kv []string
	if s.Project != "" {
		kv = append(kv, "project="+s.Project)
	}
	if s.Cluster != "" {
		kv = append(kv, "cluster="+s.Cluster)
	}
	sort.Strings(kv)
	return kv
}

// scopeRegex 解析条目标题中的 scope 段。
// 匹配的目标形如 `## [2024-01-01 12:00:00] (project=foo, cluster=bar)` 的末尾括号。
var scopeRegex = regexp.MustCompile(`\(([^()]*)\)\s*$`)

// ParseEntryScope 从一行 entry 标题里解析出 scope；找不到则返回零值 Scope。
// 设计为"宽松解析"——无法解析的部分会被忽略，绝不报错。
func ParseEntryScope(title string) Scope {
	m := scopeRegex.FindStringSubmatch(title)
	if m == nil {
		return Scope{}
	}
	inner := m[1]
	var sc Scope
	for _, part := range strings.Split(inner, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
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

// Matches 判定 entry 的 scope 是否被 filter 接受。
// filter 上每一维（Project/Cluster）若非空则要求精确匹配；
// 若 filter 该维为空，表示 "any"（不限制）。
//
// 例：filter={Project:"foo"} 接受 {Project:"foo", Cluster:任意} 和 {Project:"foo"}（cluster 不限）。
// 注意：filter={Project:""} 会接受所有 entry，即"取消该维度过滤"，而非"只取无 scope 的 entry"。
func (s Scope) Matches(filter Scope) bool {
	if filter.Project != "" && filter.Project != s.Project {
		return false
	}
	if filter.Cluster != "" && filter.Cluster != s.Cluster {
		return false
	}
	return true
}

// FilterLongTermByScope 接收 MEMORY.md 全文，按 scope 过滤 entry，返回 markdown 子集。
// 不会改写 index 区域；index_start/index_end 内容会被原样保留（因为索引本来就是跨 scope 的）。
//
// filter 为零值时 => 返回原文（性能优化路径）。
func FilterLongTermByScope(content string, filter Scope) string {
	if filter.IsZero() {
		return content
	}
	// 索引区域整段保留
	const startMarker = "<!-- INDEX_START -->"
	const endMarker = "<!-- INDEX_END -->"
	var indexBlock string
	if si := strings.Index(content, startMarker); si >= 0 {
		if ei := strings.Index(content[si:], endMarker); ei >= 0 {
			indexBlock = content[si : si+ei+len(endMarker)] + "\n"
			// 把索引段从 content 里剥出来再过滤 entries
			content = content[:si] + content[si+ei+len(endMarker):]
		}
	}

	// 切 entries：每条以 "\n## " 起始
	var out strings.Builder
	out.WriteString(fmt.Sprintf("# Long-term Memory (scope=%s)\n\n", filter.String()))
	if indexBlock != "" {
		out.WriteString(indexBlock)
	}

	lines := strings.Split(content, "\n")
	var current []string
	flush := func() {
		if len(current) == 0 {
			return
		}
		title := current[0]
		// 仅过滤以 "## " 开头的 entry；其它（如 "# 标题"）也保留首部内容
		if strings.HasPrefix(title, "## ") {
			sc := ParseEntryScope(title)
			if !sc.Matches(filter) {
				current = nil
				return
			}
		}
		for _, l := range current {
			out.WriteString(l)
			out.WriteString("\n")
		}
		current = nil
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "## ") {
			flush()
		}
		current = append(current, line)
	}
	flush()
	return strings.TrimRight(out.String(), "\n") + "\n"
}
