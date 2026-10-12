package security

import (
	"path/filepath"
	"testing"
)

func TestDefaultSecurityConfigPathUsesEnvironmentOverride(t *testing.T) {
	want := filepath.Join(t.TempDir(), "security.json")
	t.Setenv("KUBELET_WUHRAI_SECURITY_CONFIG", want)

	if got := defaultSecurityConfigPath(); got != want {
		t.Fatalf("配置路径不一致: got %q, want %q", got, want)
	}
}

func TestConfigManagerPersistsAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "security.json")
	manager := NewConfigManager(path)
	config := manager.GetConfig()
	config.Enabled = true
	config.RequireApproval = true
	config.MaxConcurrentSessions = 23

	if err := manager.UpdateConfig(config); err != nil {
		t.Fatalf("保存安全配置失败: %v", err)
	}

	reloaded := NewConfigManager(path).GetConfig()
	if !reloaded.Enabled || !reloaded.RequireApproval || reloaded.MaxConcurrentSessions != 23 {
		t.Fatalf("安全配置未持久化: %+v", reloaded)
	}
}
