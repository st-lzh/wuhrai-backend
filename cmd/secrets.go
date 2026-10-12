// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/st-lzh/kubelet-wuhrai/pkg/secrets"
	"golang.org/x/term"
)

// newSecretsCommand 构造 `kubelet-wuhrai secrets` 子命令。
//
// 包括 init / put / get / list 四个操作，所有都针对 local 加密 vault；
// env / file / vault 三个 backend 不需要 CLI（用环境变量或外部系统管理）。
func newSecretsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secrets",
		Short: "管理本地加密 secret vault（与 secret://local/ 引用配套）",
		Long: `本地加密 vault 用 nacl/secretbox（XSalsa20-Poly1305）。

工作流：
  1) kubelet-wuhrai secrets init   --key-file /etc/kubelet-wuhrai/master.key
  2) export KUBELET_WUHRAI_SECRETS_KEY_FILE=/etc/kubelet-wuhrai/master.key
     export KUBELET_WUHRAI_SECRETS_DIR=/etc/kubelet-wuhrai/secrets
  3) kubelet-wuhrai secrets put prod-ssh-key < ~/.ssh/id_ed25519
  4) hosts.yaml 里写 keyPath: secret://local/prod-ssh-key

master.key 是唯一明文凭据，建议 0600 权限，离线备份；丢了等同于丢失全部 secret。`,
	}

	keyFileEnv := os.Getenv("KUBELET_WUHRAI_SECRETS_KEY_FILE")
	dirEnv := os.Getenv("KUBELET_WUHRAI_SECRETS_DIR")

	// secrets init
	{
		var keyFile string
		init := &cobra.Command{
			Use:   "init",
			Short: "生成新的 master key 文件（已存在时拒绝覆盖）",
			RunE: func(cmd *cobra.Command, args []string) error {
				path := keyFile
				if path == "" {
					path = keyFileEnv
				}
				if path == "" {
					return fmt.Errorf("必须传 --key-file 或设置 KUBELET_WUHRAI_SECRETS_KEY_FILE")
				}
				if err := secrets.GenerateKey(path); err != nil {
					return err
				}
				fmt.Fprintf(os.Stdout, "[secrets] 已生成 master key：%s（权限 0600，请离线备份）\n", path)
				return nil
			},
		}
		init.Flags().StringVar(&keyFile, "key-file", "", "master key 输出路径（hex 编码 32 字节）")
		cmd.AddCommand(init)
	}

	// secrets put <name>
	{
		var keyFile, dir, valueFlag string
		var fromStdin bool
		put := &cobra.Command{
			Use:   "put <name>",
			Short: "加密并保存一个 secret（值从 --value 或 stdin 读）",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				name := args[0]
				kf, d, err := resolveSecretsConfig(keyFile, dir, keyFileEnv, dirEnv)
				if err != nil {
					return err
				}

				value, err := readSecretValue(valueFlag, fromStdin)
				if err != nil {
					return err
				}
				if value == "" {
					return fmt.Errorf("secret 值不能为空")
				}

				backend := secrets.NewLocalBackend(kf, d)
				if err := backend.Put(context.Background(), name, value); err != nil {
					return err
				}
				fmt.Fprintf(os.Stdout, "[secrets] 已保存：%s（路径在 %s）\n", name, d)
				return nil
			},
		}
		put.Flags().StringVar(&keyFile, "key-file", "", "master key 路径（默认读 KUBELET_WUHRAI_SECRETS_KEY_FILE）")
		put.Flags().StringVar(&dir, "dir", "", "vault 目录（默认读 KUBELET_WUHRAI_SECRETS_DIR）")
		put.Flags().StringVar(&valueFlag, "value", "", "直接传 secret 值（不安全；shell history 会留痕）")
		put.Flags().BoolVar(&fromStdin, "stdin", false, "从 stdin 读 secret 值（推荐：cat key.pem | secrets put name --stdin）")
		cmd.AddCommand(put)
	}

	// secrets get <name>
	{
		var keyFile, dir string
		get := &cobra.Command{
			Use:   "get <name>",
			Short: "解密并打印一个 secret（注意：明文写到 stdout，慎用）",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				kf, d, err := resolveSecretsConfig(keyFile, dir, keyFileEnv, dirEnv)
				if err != nil {
					return err
				}
				backend := secrets.NewLocalBackend(kf, d)
				val, err := backend.Resolve(context.Background(), args[0])
				if err != nil {
					return err
				}
				fmt.Fprint(os.Stdout, val)
				return nil
			},
		}
		get.Flags().StringVar(&keyFile, "key-file", "", "master key 路径（默认读环境变量）")
		get.Flags().StringVar(&dir, "dir", "", "vault 目录（默认读环境变量）")
		cmd.AddCommand(get)
	}

	// secrets list
	{
		var keyFile, dir string
		list := &cobra.Command{
			Use:   "list",
			Short: "列出本地 vault 中所有 secret 名",
			RunE: func(cmd *cobra.Command, args []string) error {
				_, d, err := resolveSecretsConfig(keyFile, dir, keyFileEnv, dirEnv)
				if err != nil {
					return err
				}
				backend := secrets.NewLocalBackend(keyFile, d)
				names, err := backend.List()
				if err != nil {
					return err
				}
				sort.Strings(names)
				for _, n := range names {
					fmt.Fprintln(os.Stdout, n)
				}
				return nil
			},
		}
		list.Flags().StringVar(&keyFile, "key-file", "", "master key 路径（list 不需要 key，仅校验配置）")
		list.Flags().StringVar(&dir, "dir", "", "vault 目录（默认读环境变量）")
		cmd.AddCommand(list)
	}

	return cmd
}

// resolveSecretsConfig 把 CLI flag 和环境变量 fallback 合并；任一缺失就报错。
func resolveSecretsConfig(keyFile, dir, keyFileEnv, dirEnv string) (string, string, error) {
	if keyFile == "" {
		keyFile = keyFileEnv
	}
	if dir == "" {
		dir = dirEnv
	}
	if keyFile == "" {
		return "", "", fmt.Errorf("必须传 --key-file 或设置 KUBELET_WUHRAI_SECRETS_KEY_FILE")
	}
	if dir == "" {
		return "", "", fmt.Errorf("必须传 --dir 或设置 KUBELET_WUHRAI_SECRETS_DIR")
	}
	return keyFile, dir, nil
}

// readSecretValue 从 --value 或 stdin 取值。
//
// 优先级：--value > --stdin > 交互式 hidden prompt（仅 TTY）。
func readSecretValue(valueFlag string, fromStdin bool) (string, error) {
	if valueFlag != "" {
		return valueFlag, nil
	}
	if fromStdin {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		return strings.TrimRight(string(data), "\n\r"), nil
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "secret value: ")
		raw, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		return string(raw), nil
	}
	return "", fmt.Errorf("无法读取 secret 值：未传 --value/--stdin 且非交互式终端")
}
