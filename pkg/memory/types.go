// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package memory

import (
	"regexp"
	"strings"
)

// P1-9：让 append-only 长期记忆 (MEMORY.md) 的每条条目都带 MemoryType。
//
// 与 index.go 的关系：
//   - index.go 的 `MemoryType` 已经定义了 user / feedback / project / reference / untyped
//     并用于 .memory/entries/*.md（拆分式条目 + index）
//   - 本文件不复制类型枚举；仅给 append 写入流增加 [type=xxx] 标题段，
//     并提供基于该段的过滤函数，让 memory_read 与 ReadLongTermMemoryFiltered 复用
//
// 设计取舍：故意把 type 段写成 `[type=xxx]`，与 scope 的 `(...)` 区分；
// 缺失 type 段的旧条目被一致视为 MemoryTypeUntyped，向后兼容。

// TypeNone 是 MemoryTypeUntyped 的别名，便于本文件内的本地表达。
const TypeNone = MemoryTypeUntyped

// ValidTypes 列出所有可写入的 type；MemoryTypeUntyped 不在内（写入时若需要"不带类型"，传零值即可）。
var ValidTypes = []MemoryType{MemoryTypeUser, MemoryTypeFeedback, MemoryTypeProject, MemoryTypeReference}

// ParseEntryType 把外部传入的字符串归一化为 MemoryType；非白名单值返回 (MemoryTypeUntyped, false)。
// 空串视作合法的"无 type"输入。
func ParseEntryType(s string) (MemoryType, bool) {
	t := MemoryType(strings.ToLower(strings.TrimSpace(s)))
	if t == MemoryTypeUntyped {
		return MemoryTypeUntyped, true
	}
	for _, v := range ValidTypes {
		if t == v {
			return v, true
		}
	}
	return MemoryTypeUntyped, false
}

// IsStaleProne 表示该类型的内容陈旧风险高，使用前应先核实。
// 给系统提示词里的 "verify before recommend" 提示使用。
func IsStaleProne(t MemoryType) bool {
	switch t {
	case MemoryTypeFeedback, MemoryTypeProject:
		return true
	default:
		return false
	}
}

// typeRegex 解析 entry 标题中的 type 段：形如 `[type=feedback]`。
// 用方括号与 scope 的圆括号区分开。
var typeRegex = regexp.MustCompile(`\[type=([a-z_]+)\]`)

// ParseEntryTypeFromTitle 从条目标题中抽出 type。
// 解析失败 / 不存在 / 非白名单 → MemoryTypeUntyped（不报错）。
func ParseEntryTypeFromTitle(title string) MemoryType {
	m := typeRegex.FindStringSubmatch(title)
	if m == nil {
		return MemoryTypeUntyped
	}
	t, _ := ParseEntryType(m[1])
	return t
}

// titleSuffixForType 构造写入时附加在条目标题后的 `[type=xxx]` 段。
// MemoryTypeUntyped 时返回空串（保持旧条目格式不变）。
func titleSuffixForType(t MemoryType) string {
	if t == MemoryTypeUntyped {
		return ""
	}
	return " [type=" + string(t) + "]"
}

// FilterLongTermByType 在条目层面按 type 过滤 MEMORY.md。
// 与 FilterLongTermByScope 同样宽容：未知/无 type 段 → 视为 MemoryTypeUntyped。
//
// 行为：
//   - filter == MemoryTypeUntyped → 直接返回原文（性能 & 向后兼容）
//   - filter ∈ ValidTypes → 仅保留同 type 的条目；type 段缺失的旧条目被丢弃
func FilterLongTermByType(content string, filter MemoryType) string {
	if filter == MemoryTypeUntyped {
		return content
	}

	const startMarker = "<!-- INDEX_START -->"
	const endMarker = "<!-- INDEX_END -->"
	var indexBlock string
	if si := strings.Index(content, startMarker); si >= 0 {
		if ei := strings.Index(content[si:], endMarker); ei >= 0 {
			indexBlock = content[si:si+ei+len(endMarker)] + "\n"
			content = content[:si] + content[si+ei+len(endMarker):]
		}
	}

	var out strings.Builder
	out.WriteString("# Long-term Memory (type=" + string(filter) + ")\n\n")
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
		if strings.HasPrefix(title, "## ") {
			t := ParseEntryTypeFromTitle(title)
			if t != filter {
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
