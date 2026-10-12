// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package secrets

import (
	"context"
	"fmt"
	"os"
)

// envBackend 从进程环境变量读取 secret。
//
// URI: secret://env/<VAR_NAME>
type envBackend struct{}

func (envBackend) Name() string { return "env" }

func (envBackend) Resolve(_ context.Context, ref string) (string, error) {
	if ref == "" {
		return "", fmt.Errorf("env backend 需要变量名")
	}
	val, ok := os.LookupEnv(ref)
	if !ok {
		return "", fmt.Errorf("环境变量未设置: %s", ref)
	}
	if val == "" {
		return "", fmt.Errorf("环境变量为空: %s", ref)
	}
	return val, nil
}
