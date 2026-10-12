// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package secrets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/nacl/secretbox"
)

const (
	// envSecretsKeyFile 指向 32 字节 master key 文件（hex 编码）。
	envSecretsKeyFile = "KUBELET_WUHRAI_SECRETS_KEY_FILE"
	// envSecretsDir 指向加密 vault 目录（每个 secret 一个文件）。
	envSecretsDir = "KUBELET_WUHRAI_SECRETS_DIR"

	// 加密文件结构：[24 字节 nonce][N 字节 secretbox 密文]
	nonceSize = 24
	keySize   = 32
)

// LocalBackend 在本地目录用 nacl/secretbox（XSalsa20-Poly1305）保存对称加密的 secret。
//
// 设计取舍：
//   - 单一 master key 文件，权限 0600，由部署人保管 / 备份
//   - 每个 secret 一个文件，名字 = secret 名（不允许含 / 或 ..）
//   - 不引入额外依赖（nacl/secretbox 已在 x/crypto 中）
//   - 启动时不强制 master key 存在；只有真正 Resolve 才报错，
//     便于不使用 secret://local 的部署完全跳过这一层
type LocalBackend struct {
	keyFile string
	dir     string

	once sync.Once
	key  *[keySize]byte
	err  error
}

// NewLocalBackend 用显式参数构造，便于测试。
func NewLocalBackend(keyFile, dir string) *LocalBackend {
	return &LocalBackend{keyFile: keyFile, dir: dir}
}

func newLocalBackendFromEnv() *LocalBackend {
	return &LocalBackend{
		keyFile: os.Getenv(envSecretsKeyFile),
		dir:     os.Getenv(envSecretsDir),
	}
}

func (b *LocalBackend) Name() string { return "local" }

// loadKey 读 master key（hex 编码 → 32 字节）。结果缓存。
func (b *LocalBackend) loadKey() (*[keySize]byte, error) {
	b.once.Do(func() {
		if b.keyFile == "" {
			b.err = fmt.Errorf("local secret backend 需要 %s 环境变量或显式 keyFile", envSecretsKeyFile)
			return
		}
		raw, err := os.ReadFile(b.keyFile)
		if err != nil {
			b.err = fmt.Errorf("读取 master key 失败 %s: %w", b.keyFile, err)
			return
		}
		// 文件存的是 hex；裁掉换行再 decode。
		hexStr := stripWhitespace(string(raw))
		decoded, err := hex.DecodeString(hexStr)
		if err != nil {
			b.err = fmt.Errorf("master key 不是有效 hex: %w", err)
			return
		}
		if len(decoded) != keySize {
			b.err = fmt.Errorf("master key 长度必须为 %d 字节（hex 解码后），got %d", keySize, len(decoded))
			return
		}
		var k [keySize]byte
		copy(k[:], decoded)
		b.key = &k
	})
	return b.key, b.err
}

// secretPath 返回某个 secret 的加密文件路径，并校验名字合法（防穿越）。
func (b *LocalBackend) secretPath(name string) (string, error) {
	if b.dir == "" {
		return "", fmt.Errorf("local secret backend 需要 %s 环境变量或显式 dir", envSecretsDir)
	}
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("非法 secret 名: %q", name)
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '-', r == '_', r == '.':
		default:
			return "", fmt.Errorf("secret 名只允许 [A-Za-z0-9_.-]: %q", name)
		}
	}
	return filepath.Join(b.dir, name+".enc"), nil
}

// Resolve 读 + 解密。
func (b *LocalBackend) Resolve(_ context.Context, ref string) (string, error) {
	key, err := b.loadKey()
	if err != nil {
		return "", err
	}
	path, err := b.secretPath(ref)
	if err != nil {
		return "", err
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读 secret 失败 %s: %w", ref, err)
	}
	if len(blob) < nonceSize+secretbox.Overhead {
		return "", fmt.Errorf("secret %s 文件损坏（太短）", ref)
	}
	var nonce [nonceSize]byte
	copy(nonce[:], blob[:nonceSize])
	plain, ok := secretbox.Open(nil, blob[nonceSize:], &nonce, key)
	if !ok {
		return "", fmt.Errorf("secret %s 解密失败：master key 不匹配或文件被篡改", ref)
	}
	return string(plain), nil
}

// Put 加密并写入一个 secret。CLI / 测试用。
func (b *LocalBackend) Put(ctx context.Context, name, plaintext string) error {
	key, err := b.loadKey()
	if err != nil {
		return err
	}
	path, err := b.secretPath(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return fmt.Errorf("创建 secrets 目录失败: %w", err)
	}

	var nonce [nonceSize]byte
	if _, err := io.ReadFull(rand.Reader, nonce[:]); err != nil {
		return fmt.Errorf("生成 nonce 失败: %w", err)
	}

	sealed := secretbox.Seal(nonce[:], []byte(plaintext), &nonce, key)

	// 落盘前先写到临时文件再 rename，避免半写状态被读到。
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return fmt.Errorf("写 secret 失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename secret 失败: %w", err)
	}
	return nil
}

// List 列出所有 secret 名（不含 .enc 后缀）。
func (b *LocalBackend) List() ([]string, error) {
	if b.dir == "" {
		return nil, fmt.Errorf("local secret backend 需要 %s 环境变量或显式 dir", envSecretsDir)
	}
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if filepath.Ext(name) != ".enc" {
			continue
		}
		out = append(out, name[:len(name)-len(".enc")])
	}
	return out, nil
}

// GenerateKey 写一份随机 master key 到 keyFile（hex 编码，0600 权限）。
//
// 已存在时返回错误避免覆盖。
func GenerateKey(keyFile string) error {
	if _, err := os.Stat(keyFile); err == nil {
		return fmt.Errorf("master key 文件已存在，拒绝覆盖：%s", keyFile)
	}
	if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
		return fmt.Errorf("创建 master key 目录失败: %w", err)
	}
	var k [keySize]byte
	if _, err := io.ReadFull(rand.Reader, k[:]); err != nil {
		return fmt.Errorf("生成 master key 失败: %w", err)
	}
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(k[:])+"\n"), 0o600); err != nil {
		return fmt.Errorf("写 master key 失败: %w", err)
	}
	return nil
}

func stripWhitespace(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			continue
		}
		out = append(out, c)
	}
	return string(out)
}
