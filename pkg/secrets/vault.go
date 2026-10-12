// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package secrets

import (
	"context"
	"fmt"
	"os"
)

// vaultBackend 是 HashiCorp Vault 的占位实现，仅做接口预留 + 清晰错误。
//
// 真正接入时切换到 hashicorp/vault/api 客户端、读 VAULT_ADDR / VAULT_TOKEN
// 等环境变量、按 path?key=field 取字段。
type vaultBackend struct{}

func (vaultBackend) Name() string { return "vault" }

func (vaultBackend) Resolve(_ context.Context, ref string) (string, error) {
	if os.Getenv("VAULT_ADDR") == "" {
		return "", fmt.Errorf("vault backend 未配置：当前版本仅占位，请用 secret://local 或设置 VAULT_ADDR 等环境后接入真实 client")
	}
	return "", fmt.Errorf("vault backend 暂未实装（ref=%s）；本地加密用 secret://local，环境变量用 secret://env", ref)
}
