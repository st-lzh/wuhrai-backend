// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package secrets

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsURI(t *testing.T) {
	cases := map[string]bool{
		"":                              false,
		"plain":                         false,
		"secret://":                     false, // 缺 backend，不算合法 URI
		"secret://env/X":                true,
		"  secret://local/foo  ":       true,
		"https://x":                     false,
	}
	for in, want := range cases {
		if got := IsURI(in); got != want {
			t.Errorf("IsURI(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestParseURI(t *testing.T) {
	cases := []struct {
		uri          string
		wantBackend  string
		wantRef      string
		wantErr      bool
	}{
		{"secret://env/PROD_DB_PASSWORD", "env", "PROD_DB_PASSWORD", false},
		{"secret://local/prod-key", "local", "prod-key", false},
		{"secret://file//etc/keys/prod.pem", "file", "/etc/keys/prod.pem", false},
		{"secret://vault/kv/data/prod#field", "vault", "kv/data/prod#field", false},
		{"secret:///missing-backend", "", "", true},
		{"secret://env/", "", "", true},  // 缺 ref
		{"secret://file/relative", "", "", true}, // file 必须绝对路径
		{"plain", "", "", true},
	}
	for _, tc := range cases {
		b, r, err := ParseURI(tc.uri)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseURI(%q) expected error, got backend=%q ref=%q", tc.uri, b, r)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseURI(%q) unexpected err: %v", tc.uri, err)
			continue
		}
		if b != tc.wantBackend || r != tc.wantRef {
			t.Errorf("ParseURI(%q) = (%q, %q), want (%q, %q)", tc.uri, b, r, tc.wantBackend, tc.wantRef)
		}
	}
}

func TestResolver_PassThroughForPlainStrings(t *testing.T) {
	r := NewResolver()
	got, err := r.Resolve(context.Background(), "plaintext-password")
	if err != nil {
		t.Fatalf("plain pass-through err: %v", err)
	}
	if got != "plaintext-password" {
		t.Errorf("plain string should be returned as-is, got %q", got)
	}
}

func TestResolver_UnknownBackend(t *testing.T) {
	r := NewResolver()
	_, err := r.Resolve(context.Background(), "secret://nope/x")
	if err == nil || !strings.Contains(err.Error(), "未注册的 secret backend") {
		t.Errorf("expected unknown-backend error, got %v", err)
	}
}

func TestEnvBackend(t *testing.T) {
	const k = "TEST_SECRETS_ENV_FIXTURE"
	t.Setenv(k, "shhh")

	r := NewResolver()
	r.Register(envBackend{})
	val, err := r.Resolve(context.Background(), "secret://env/"+k)
	if err != nil {
		t.Fatalf("env resolve: %v", err)
	}
	if val != "shhh" {
		t.Errorf("env val = %q", val)
	}

	// 未设置
	_, err = r.Resolve(context.Background(), "secret://env/DEFINITELY_NOT_SET_XYZ")
	if err == nil {
		t.Errorf("expected error for unset env var")
	}
}

func TestFileBackend(t *testing.T) {
	dir := t.TempDir()
	keyfile := filepath.Join(dir, "creds.txt")
	if err := os.WriteFile(keyfile, []byte("api-token-1234\n"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	r := NewResolver()
	r.Register(fileBackend{})

	// file backend 要求双斜杠：secret://file//abs/path
	val, err := r.Resolve(context.Background(), "secret://file/"+keyfile)
	if err != nil {
		t.Fatalf("file resolve: %v", err)
	}
	if val != "api-token-1234" {
		t.Errorf("file val = %q (trailing newline should be stripped)", val)
	}
}

func TestLocalBackend_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "master.key")

	if err := GenerateKey(keyFile); err != nil {
		t.Fatalf("generate key: %v", err)
	}
	// 第二次 generate 应当被拒绝
	if err := GenerateKey(keyFile); err == nil {
		t.Errorf("expected GenerateKey to refuse overwriting existing key")
	}

	vaultDir := filepath.Join(dir, "vault")
	be := NewLocalBackend(keyFile, vaultDir)

	if err := be.Put(context.Background(), "prod-ssh-passphrase", "hunter2"); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := be.Resolve(context.Background(), "prod-ssh-passphrase")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got != "hunter2" {
		t.Errorf("round-trip mismatch: got %q", got)
	}

	// 落盘文件应当不可识别为明文
	enc, err := os.ReadFile(filepath.Join(vaultDir, "prod-ssh-passphrase.enc"))
	if err != nil {
		t.Fatalf("read encrypted: %v", err)
	}
	if strings.Contains(string(enc), "hunter2") {
		t.Errorf("encrypted file leaks plaintext")
	}

	names, err := be.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(names) != 1 || names[0] != "prod-ssh-passphrase" {
		t.Errorf("list = %v", names)
	}
}

func TestLocalBackend_RejectsBadName(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "master.key")
	if err := GenerateKey(keyFile); err != nil {
		t.Fatalf("generate: %v", err)
	}
	be := NewLocalBackend(keyFile, filepath.Join(dir, "vault"))

	for _, bad := range []string{"", ".", "..", "with/slash", "../escape", "ok name"} {
		if err := be.Put(context.Background(), bad, "x"); err == nil {
			t.Errorf("expected Put to reject name %q", bad)
		}
	}
}

func TestLocalBackend_TamperedFileFailsAuth(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "master.key")
	vaultDir := filepath.Join(dir, "vault")
	if err := GenerateKey(keyFile); err != nil {
		t.Fatalf("gen: %v", err)
	}
	be := NewLocalBackend(keyFile, vaultDir)
	if err := be.Put(context.Background(), "x", "secret-payload"); err != nil {
		t.Fatalf("put: %v", err)
	}

	// 翻转密文中间一个字节
	path := filepath.Join(vaultDir, "x.enc")
	data, _ := os.ReadFile(path)
	data[len(data)/2] ^= 0xff
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("tamper: %v", err)
	}

	if _, err := be.Resolve(context.Background(), "x"); err == nil {
		t.Errorf("tampered ciphertext should fail auth")
	}
}

func TestLocalBackend_WrongMasterKey(t *testing.T) {
	dir := t.TempDir()
	vaultDir := filepath.Join(dir, "vault")

	// 用 key A 写入
	keyA := filepath.Join(dir, "a.key")
	if err := GenerateKey(keyA); err != nil {
		t.Fatalf("gen A: %v", err)
	}
	beA := NewLocalBackend(keyA, vaultDir)
	if err := beA.Put(context.Background(), "x", "v1"); err != nil {
		t.Fatalf("put with A: %v", err)
	}

	// 用 key B 读 → 必失败
	keyB := filepath.Join(dir, "b.key")
	if err := GenerateKey(keyB); err != nil {
		t.Fatalf("gen B: %v", err)
	}
	beB := NewLocalBackend(keyB, vaultDir)
	if _, err := beB.Resolve(context.Background(), "x"); err == nil {
		t.Errorf("decrypt with wrong key should fail")
	}
}

func TestVaultBackend_Stub(t *testing.T) {
	r := NewResolver()
	r.Register(vaultBackend{})

	// 未设置 VAULT_ADDR → 报"未配置"
	t.Setenv("VAULT_ADDR", "")
	_, err := r.Resolve(context.Background(), "secret://vault/kv/data/prod")
	if err == nil || !strings.Contains(err.Error(), "未配置") {
		t.Errorf("expected unconfigured error, got %v", err)
	}

	// 设置后报"暂未实装"，确认占位边界
	t.Setenv("VAULT_ADDR", "http://localhost:8200")
	_, err = r.Resolve(context.Background(), "secret://vault/kv/data/prod")
	if err == nil || !strings.Contains(err.Error(), "暂未实装") {
		t.Errorf("expected unimplemented error, got %v", err)
	}
}
