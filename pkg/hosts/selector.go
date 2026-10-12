// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package hosts

import (
	"fmt"
	"strings"
)

// Selector 表达一组主机标签筛选条件（多 requirement AND 连接）。
//
// 支持的语法（参照 Kubernetes 的 label selector）：
//
//	key=value           等于
//	key==value          等于（别名）
//	key!=value          不等于
//	key in (a,b,c)      key 的值在集合内
//	key notin (a,b,c)   key 的值不在集合内
//	key                 仅要求 key 存在（任意值）
//	!key                要求 key 不存在
//
// 多个 requirement 用半角逗号分隔，全部 AND；右侧也允许换行（CR/LF 折叠成空白）。
type Selector struct {
	reqs []requirement
}

// requirement 单个标签匹配子句。
type requirement struct {
	key    string
	op     selectorOp
	values []string // values 始终去重 + 去空，按出现顺序保留
}

type selectorOp string

const (
	opEquals    selectorOp = "="
	opNotEquals selectorOp = "!="
	opIn        selectorOp = "in"
	opNotIn     selectorOp = "notin"
	opExists    selectorOp = "exists"
	opNotExists selectorOp = "!"
)

// ParseSelector 解析 selector 表达式。空字符串返回 "match all" selector（不带任何 requirement）。
func ParseSelector(expr string) (*Selector, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return &Selector{}, nil
	}
	parts, err := splitTopLevel(expr, ',')
	if err != nil {
		return nil, err
	}
	s := &Selector{reqs: make([]requirement, 0, len(parts))}
	for _, raw := range parts {
		clause := strings.TrimSpace(raw)
		if clause == "" {
			continue
		}
		req, err := parseRequirement(clause)
		if err != nil {
			return nil, fmt.Errorf("invalid selector clause %q: %w", clause, err)
		}
		s.reqs = append(s.reqs, req)
	}
	return s, nil
}

// MustParseSelector ParseSelector + panic on error，便于测试。
func MustParseSelector(expr string) *Selector {
	s, err := ParseSelector(expr)
	if err != nil {
		panic(err)
	}
	return s
}

// Matches 判定一组 labels 是否满足所有 requirement。无 requirement => 始终 true。
func (s *Selector) Matches(labels map[string]string) bool {
	if s == nil || len(s.reqs) == 0 {
		return true
	}
	for _, r := range s.reqs {
		if !r.matches(labels) {
			return false
		}
	}
	return true
}

// String 重建标准化的 selector 表达式（用于审计/日志）。
func (s *Selector) String() string {
	if s == nil || len(s.reqs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(s.reqs))
	for _, r := range s.reqs {
		parts = append(parts, r.String())
	}
	return strings.Join(parts, ",")
}

// IsEmpty 没有任何 requirement => 匹配所有主机。
func (s *Selector) IsEmpty() bool {
	return s == nil || len(s.reqs) == 0
}

// ------- internal -------

func (r requirement) matches(labels map[string]string) bool {
	val, present := labels[r.key]
	switch r.op {
	case opEquals:
		return present && val == r.values[0]
	case opNotEquals:
		return !present || val != r.values[0]
	case opIn:
		if !present {
			return false
		}
		for _, v := range r.values {
			if v == val {
				return true
			}
		}
		return false
	case opNotIn:
		if !present {
			return true
		}
		for _, v := range r.values {
			if v == val {
				return false
			}
		}
		return true
	case opExists:
		return present
	case opNotExists:
		return !present
	}
	return false
}

func (r requirement) String() string {
	switch r.op {
	case opEquals:
		return r.key + "=" + r.values[0]
	case opNotEquals:
		return r.key + "!=" + r.values[0]
	case opIn:
		return r.key + " in (" + strings.Join(r.values, ",") + ")"
	case opNotIn:
		return r.key + " notin (" + strings.Join(r.values, ",") + ")"
	case opExists:
		return r.key
	case opNotExists:
		return "!" + r.key
	}
	return ""
}

// parseRequirement 解析单个 requirement clause。
func parseRequirement(clause string) (requirement, error) {
	clause = strings.TrimSpace(clause)
	// !key：存在性否定
	if strings.HasPrefix(clause, "!") {
		key := strings.TrimSpace(strings.TrimPrefix(clause, "!"))
		if !isValidLabelKey(key) {
			return requirement{}, fmt.Errorf("invalid key %q", key)
		}
		return requirement{key: key, op: opNotExists}, nil
	}

	lower := strings.ToLower(clause)
	// `key in (...)`
	if idx := strings.Index(lower, " in "); idx > 0 {
		key := strings.TrimSpace(clause[:idx])
		rest := strings.TrimSpace(clause[idx+len(" in "):])
		vals, err := parseValueSet(rest)
		if err != nil {
			return requirement{}, err
		}
		if !isValidLabelKey(key) {
			return requirement{}, fmt.Errorf("invalid key %q", key)
		}
		return requirement{key: key, op: opIn, values: vals}, nil
	}
	// `key notin (...)`
	if idx := strings.Index(lower, " notin "); idx > 0 {
		key := strings.TrimSpace(clause[:idx])
		rest := strings.TrimSpace(clause[idx+len(" notin "):])
		vals, err := parseValueSet(rest)
		if err != nil {
			return requirement{}, err
		}
		if !isValidLabelKey(key) {
			return requirement{}, fmt.Errorf("invalid key %q", key)
		}
		return requirement{key: key, op: opNotIn, values: vals}, nil
	}
	// `key!=value`
	if idx := strings.Index(clause, "!="); idx > 0 {
		key := strings.TrimSpace(clause[:idx])
		val := strings.TrimSpace(clause[idx+2:])
		if !isValidLabelKey(key) {
			return requirement{}, fmt.Errorf("invalid key %q", key)
		}
		return requirement{key: key, op: opNotEquals, values: []string{stripQuotes(val)}}, nil
	}
	// `key==value` 或 `key=value`
	if idx := strings.Index(clause, "=="); idx > 0 {
		key := strings.TrimSpace(clause[:idx])
		val := strings.TrimSpace(clause[idx+2:])
		if !isValidLabelKey(key) {
			return requirement{}, fmt.Errorf("invalid key %q", key)
		}
		return requirement{key: key, op: opEquals, values: []string{stripQuotes(val)}}, nil
	}
	if idx := strings.Index(clause, "="); idx > 0 {
		key := strings.TrimSpace(clause[:idx])
		val := strings.TrimSpace(clause[idx+1:])
		if !isValidLabelKey(key) {
			return requirement{}, fmt.Errorf("invalid key %q", key)
		}
		return requirement{key: key, op: opEquals, values: []string{stripQuotes(val)}}, nil
	}
	// 只有 key —— 存在性
	if isValidLabelKey(clause) {
		return requirement{key: clause, op: opExists}, nil
	}
	return requirement{}, fmt.Errorf("无法解析子句")
}

// parseValueSet 解析 `(a, b, c)` 形式。
func parseValueSet(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "(") || !strings.HasSuffix(s, ")") {
		return nil, fmt.Errorf("值集必须以括号包裹: %q", s)
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil, fmt.Errorf("值集为空")
	}
	parts := strings.Split(inner, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		v := stripQuotes(strings.TrimSpace(p))
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("值集去空后无元素")
	}
	return out, nil
}

// splitTopLevel 按 sep 切分，但不会切到括号内部。允许的括号: ()
func splitTopLevel(s string, sep rune) ([]string, error) {
	var (
		out   []string
		depth int
		start = 0
	)
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return nil, fmt.Errorf("括号不匹配")
			}
		case sep:
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	if depth != 0 {
		return nil, fmt.Errorf("括号未闭合")
	}
	out = append(out, s[start:])
	return out, nil
}

// stripQuotes 去掉值首尾的单/双引号（仅成对时）。
func stripQuotes(s string) string {
	if len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '"' && last == '"') || (first == '\'' && last == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// isValidLabelKey 极简校验：非空、不含空白；接近 K8s label key 规则但放宽（允许 . / -）。
func isValidLabelKey(k string) bool {
	k = strings.TrimSpace(k)
	if k == "" {
		return false
	}
	for _, r := range k {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ',' || r == '(' || r == ')' || r == '=' || r == '!' {
			return false
		}
	}
	return true
}
