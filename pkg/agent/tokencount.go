// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.
//
// Token 估算（轻量、provider-agnostic）
// ----------------------------------------------------------------------
// 我们刻意不引入 tiktoken 等大依赖：
//   - 13 个 LLM provider 各家分词不同，没有真正"准确"的本地 tokenizer
//   - 估算的目的是触发 compaction / 埋点，不是计费
//   - 经验法则：英文 ~ 4 chars/token；中文 ~ 1 char/token
//
// 估算误差通常在 ±20% 内，足以做阈值判断。

package agent

import (
	"encoding/json"
	"fmt"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
)

// EstimateTokens 估算字符串 token 数（按 ASCII / 非 ASCII 分别系数）
func EstimateTokens(s string) int {
	asciiCount, nonAsciiCount := 0, 0
	for _, r := range s {
		if r < 128 {
			asciiCount++
		} else {
			nonAsciiCount++
		}
	}
	// ASCII: 4 字符 ≈ 1 token；非 ASCII（中日韩等）：1 字符 ≈ 1 token
	tokens := asciiCount/4 + nonAsciiCount
	if tokens == 0 && len(s) > 0 {
		return 1
	}
	return tokens
}

// EstimateContents 估算 chat content 列表的总 token 数。
// 与 conversation.go 中 currChatContent []any 对齐：
//   - string：直接估算
//   - gollm.FunctionCallResult：序列化后估算
//   - 其它结构：用 fmt.Sprintf("%v") 兜底
func EstimateContents(contents []any) int {
	total := 0
	for _, c := range contents {
		switch v := c.(type) {
		case string:
			total += EstimateTokens(v)
		case gollm.FunctionCallResult:
			if b, err := json.Marshal(v); err == nil {
				total += EstimateTokens(string(b))
			} else {
				total += EstimateTokens(fmt.Sprintf("%v", v))
			}
		default:
			if b, err := json.Marshal(v); err == nil {
				total += EstimateTokens(string(b))
			} else {
				total += EstimateTokens(fmt.Sprintf("%v", v))
			}
		}
	}
	return total
}
