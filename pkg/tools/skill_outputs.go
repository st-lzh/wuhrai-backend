// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.
//
// 此文件实现 P1-14：Skill 结构化输出契约。
// 设计目标：让一个 skill 把 stdout / stderr / exit_code 中的关键值
// 抽出来挂到 ExecResult.Outputs 上，供 pre/post hooks 与 skill chain 消费。
//
// 抽取 source 类型：
//   raw    取整段（默认）
//   line   按行号取（1 起，负数从末尾倒数）
//   regex  正则；若有捕获组取第 1 组，否则取整段匹配
//   json   将字段视为 JSON，按点号路径取（如 "data.items.0.name"）

package tools

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// 抽取来源（From）
const (
	OutputFromStdout   = "stdout"
	OutputFromStderr   = "stderr"
	OutputFromExitCode = "exit_code"
)

// 抽取方式（Source）
const (
	OutputSourceRaw   = "raw"
	OutputSourceLine  = "line"
	OutputSourceRegex = "regex"
	OutputSourceJSON  = "json"
)

// 目标类型（Type，可选）
const (
	OutputTypeString  = "string"
	OutputTypeInteger = "integer"
	OutputTypeNumber  = "number"
	OutputTypeBoolean = "boolean"
)

// 合法 output 名：与 SkillParameter 同源（字母/下划线开头，限制后续字符）
var validOutputName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,63}$`)

// SkillOutput 描述一次抽取规则。
type SkillOutput struct {
	Name    string `json:"name" yaml:"name"`
	From    string `json:"from,omitempty" yaml:"from,omitempty"`       // stdout(默认)|stderr|exit_code
	Source  string `json:"source,omitempty" yaml:"source,omitempty"`   // raw(默认)|line|regex|json
	Pattern string `json:"pattern,omitempty" yaml:"pattern,omitempty"` // line/regex/json 需要
	Type    string `json:"type,omitempty" yaml:"type,omitempty"`       // string(默认)|integer|number|boolean
	Default any    `json:"default,omitempty" yaml:"default,omitempty"`
}

// validateOutputs 在 NewSkillTool 阶段做静态校验，提前暴露配置错误。
func validateOutputs(skillName string, outputs []SkillOutput) ([]SkillOutput, error) {
	if len(outputs) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(outputs))
	normalized := make([]SkillOutput, 0, len(outputs))
	for i, o := range outputs {
		if !validOutputName.MatchString(o.Name) {
			return nil, fmt.Errorf("skill %q: outputs[%d] name %q 不合法（需匹配 [a-zA-Z_][a-zA-Z0-9_]{0,63}）", skillName, i, o.Name)
		}
		if seen[o.Name] {
			return nil, fmt.Errorf("skill %q: outputs[%d] name %q 重复", skillName, i, o.Name)
		}
		seen[o.Name] = true

		switch o.From {
		case "", OutputFromStdout:
			o.From = OutputFromStdout
		case OutputFromStderr, OutputFromExitCode:
			// ok
		default:
			return nil, fmt.Errorf("skill %q: outputs[%d] from %q 非法（允许 stdout/stderr/exit_code）", skillName, i, o.From)
		}

		switch o.Source {
		case "", OutputSourceRaw:
			o.Source = OutputSourceRaw
		case OutputSourceLine:
			if o.Pattern == "" {
				return nil, fmt.Errorf("skill %q: outputs[%d] source=line 需要 pattern（行号）", skillName, i)
			}
			if _, err := strconv.Atoi(strings.TrimSpace(o.Pattern)); err != nil {
				return nil, fmt.Errorf("skill %q: outputs[%d] source=line 的 pattern %q 不是整数", skillName, i, o.Pattern)
			}
		case OutputSourceRegex:
			if o.Pattern == "" {
				return nil, fmt.Errorf("skill %q: outputs[%d] source=regex 需要 pattern", skillName, i)
			}
			if _, err := regexp.Compile(o.Pattern); err != nil {
				return nil, fmt.Errorf("skill %q: outputs[%d] regex 编译失败: %w", skillName, i, err)
			}
		case OutputSourceJSON:
			// pattern 允许空 → 把整个 JSON 当作 outputs 值
		default:
			return nil, fmt.Errorf("skill %q: outputs[%d] source %q 非法（允许 raw/line/regex/json）", skillName, i, o.Source)
		}

		switch o.Type {
		case "", OutputTypeString:
			o.Type = OutputTypeString
		case OutputTypeInteger, OutputTypeNumber, OutputTypeBoolean:
			// ok
		default:
			return nil, fmt.Errorf("skill %q: outputs[%d] type %q 非法（允许 string/integer/number/boolean）", skillName, i, o.Type)
		}

		// exit_code 来源天然是 int，强制对齐 type
		if o.From == OutputFromExitCode && o.Type == OutputTypeString {
			o.Type = OutputTypeInteger
		}

		normalized = append(normalized, o)
	}
	return normalized, nil
}

// applyOutputs 在执行成功（或失败但有输出）后调用，
// 把声明的字段提取到 result.Outputs。提取失败时回退到 Default（如有），否则跳过该字段。
func applyOutputs(result *ExecResult, outputs []SkillOutput) {
	if result == nil || len(outputs) == 0 {
		return
	}
	collected := make(map[string]any)
	for _, o := range outputs {
		raw, ok := extractRaw(result, o)
		if !ok {
			if o.Default != nil {
				collected[o.Name] = o.Default
			}
			continue
		}
		casted, ok := castOutput(raw, o.Type)
		if !ok {
			if o.Default != nil {
				collected[o.Name] = o.Default
			}
			continue
		}
		collected[o.Name] = casted
	}
	if len(collected) > 0 {
		result.Outputs = collected
	}
}

// extractRaw 按 From + Source + Pattern 抽出原始值（统一返回 any）。
// 第二返回值表示"是否抽到了东西"，未抽到的情形交给 default 回退。
func extractRaw(result *ExecResult, o SkillOutput) (any, bool) {
	if o.From == OutputFromExitCode {
		return result.ExitCode, true
	}
	var text string
	switch o.From {
	case OutputFromStderr:
		text = result.Stderr
	default:
		text = result.Stdout
	}

	switch o.Source {
	case OutputSourceRaw, "":
		s := strings.TrimRight(text, "\n")
		if s == "" {
			return nil, false
		}
		return s, true

	case OutputSourceLine:
		n, _ := strconv.Atoi(strings.TrimSpace(o.Pattern))
		// 按 \n 切分；trim 末尾的换行，避免最后多出空行
		lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		if len(lines) == 0 {
			return nil, false
		}
		idx := n
		if idx < 0 {
			idx = len(lines) + idx + 1 // -1 → 最后一行
		}
		if idx < 1 || idx > len(lines) {
			return nil, false
		}
		return lines[idx-1], true

	case OutputSourceRegex:
		re, err := regexp.Compile(o.Pattern)
		if err != nil {
			return nil, false
		}
		m := re.FindStringSubmatch(text)
		if len(m) == 0 {
			return nil, false
		}
		if len(m) > 1 {
			return m[1], true
		}
		return m[0], true

	case OutputSourceJSON:
		var parsed any
		if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &parsed); err != nil {
			return nil, false
		}
		if strings.TrimSpace(o.Pattern) == "" {
			return parsed, true
		}
		return walkJSONPath(parsed, o.Pattern)
	}
	return nil, false
}

// walkJSONPath 实现极简的点号路径：a.b.c 取 map 字段，a.0.b 取 slice 下标。
// 不支持 jq 复杂语法；对生产部署类 skill 已经够用。
func walkJSONPath(node any, path string) (any, bool) {
	for _, seg := range strings.Split(path, ".") {
		if seg == "" {
			continue
		}
		switch v := node.(type) {
		case map[string]any:
			next, ok := v[seg]
			if !ok {
				return nil, false
			}
			node = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil {
				return nil, false
			}
			if idx < 0 || idx >= len(v) {
				return nil, false
			}
			node = v[idx]
		default:
			return nil, false
		}
	}
	return node, true
}

// castOutput 把抽出的原始值按 Type 转换。失败时返回 (nil,false) → 走 default。
func castOutput(raw any, typ string) (any, bool) {
	switch typ {
	case "", OutputTypeString:
		// 已是字符串就保留；否则 fmt.Sprint
		if s, ok := raw.(string); ok {
			return s, true
		}
		return fmt.Sprint(raw), true

	case OutputTypeInteger:
		switch v := raw.(type) {
		case int:
			return v, true
		case int64:
			return int(v), true
		case float64:
			return int(v), true
		case string:
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, false
			}
			return n, true
		}
		return nil, false

	case OutputTypeNumber:
		switch v := raw.(type) {
		case float64:
			return v, true
		case int:
			return float64(v), true
		case int64:
			return float64(v), true
		case string:
			n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return nil, false
			}
			return n, true
		}
		return nil, false

	case OutputTypeBoolean:
		switch v := raw.(type) {
		case bool:
			return v, true
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(strings.ToLower(v)))
			if err != nil {
				return nil, false
			}
			return b, true
		case int:
			return v != 0, true
		case float64:
			return v != 0, true
		}
		return nil, false
	}
	return raw, true
}
