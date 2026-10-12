// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"context"

	"github.com/st-lzh/kubelet-wuhrai/pkg/secrets"
)

// resolveSecretValue 把 skill env 中的 value 解引用：
//   - 以 secret:// 起头 -> 调用 secrets.Default().Resolve(ctx, v)
//   - 否则原样返回（视作字面量）
//
// 该函数对空字符串宽容（直接返回 ""）。
func resolveSecretValue(ctx context.Context, v string) (string, error) {
	if v == "" {
		return "", nil
	}
	if !secrets.IsURI(v) {
		return v, nil
	}
	return secrets.Default().Resolve(ctx, v)
}
