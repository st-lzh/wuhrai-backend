// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package secrets

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// fileBackend 从明文文件读取 secret，主要用于兼容旧的 KeyPath 写法。
//
// URI: secret://file/<absolute-path>
//
// 注意 ParseURI 对 file backend 保留了路径前导 /，所以这里直接 ReadFile。
type fileBackend struct{}

func (fileBackend) Name() string { return "file" }

func (fileBackend) Resolve(_ context.Context, ref string) (string, error) {
	if ref == "" {
		return "", fmt.Errorf("file backend 需要绝对路径")
	}
	data, err := os.ReadFile(ref)
	if err != nil {
		return "", fmt.Errorf("读取 secret 文件失败 %s: %w", ref, err)
	}
	// 大多数密码 / token 文件末尾带换行，去掉再返回。
	// 私钥含换行不能 trim，但 file backend 通常不直接读私钥（私钥用 KeyPath 字段更直接）。
	return strings.TrimRight(string(data), "\n\r"), nil
}
