// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package agent

import (
	"testing"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
)

func TestEstimateTokensASCII(t *testing.T) {
	// 8 ASCII chars -> ~2 tokens
	got := EstimateTokens("abcdefgh")
	if got != 2 {
		t.Errorf("expected 2, got %d", got)
	}
}

func TestEstimateTokensCJK(t *testing.T) {
	// 4 个汉字 -> ~4 tokens
	got := EstimateTokens("你好世界")
	if got != 4 {
		t.Errorf("expected 4, got %d", got)
	}
}

func TestEstimateTokensMixed(t *testing.T) {
	// "hello 世界": 5 ASCII + 1 space + 2 CJK -> 6/4 + 2 = 1+2 = 3
	got := EstimateTokens("hello 世界")
	if got < 2 || got > 5 {
		t.Errorf("expected ~3, got %d", got)
	}
}

func TestEstimateTokensEmpty(t *testing.T) {
	if got := EstimateTokens(""); got != 0 {
		t.Errorf("empty string should be 0 tokens, got %d", got)
	}
}

func TestEstimateTokensSingleByte(t *testing.T) {
	if got := EstimateTokens("a"); got != 1 {
		t.Errorf("non-empty short string should round up to 1, got %d", got)
	}
}

func TestEstimateContents(t *testing.T) {
	contents := []any{
		"hello world",
		gollm.FunctionCallResult{
			ID:   "1",
			Name: "bash",
			Result: map[string]any{
				"output": "lots of disk usage data here",
			},
		},
	}
	got := EstimateContents(contents)
	if got <= 0 {
		t.Errorf("expected positive token count, got %d", got)
	}
	// 至少应该能反映出函数调用结果占了 token
	if got < EstimateTokens("hello world") {
		t.Errorf("contents total %d should be >= string-only %d", got, EstimateTokens("hello world"))
	}
}
