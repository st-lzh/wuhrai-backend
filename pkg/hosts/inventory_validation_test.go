// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package hosts

import (
	"strings"
	"testing"
)

func TestLoadFromFile_StrictPassesValidFile(t *testing.T) {
	body := `
hosts:
  - name: web-1
    ip: 10.0.0.1
    labels: {env: prod}
defaults:
  username: ubuntu
  authType: key
  keyPath: /tmp/x
`
	inv, err := LoadFromFile(writeYAML(t, body))
	if err != nil {
		t.Fatalf("strict load failed: %v", err)
	}
	if len(inv.AllHosts()) != 1 {
		t.Errorf("expected 1 host; got %d", len(inv.AllHosts()))
	}
}

func TestLoadFromFile_StrictRejectsDuplicateHost(t *testing.T) {
	body := `
hosts:
  - name: web-1
    ip: 10.0.0.1
  - name: web-1
    ip: 10.0.0.2
`
	_, err := LoadFromFile(writeYAML(t, body))
	if err == nil {
		t.Fatalf("expected duplicate host error")
	}
	if !strings.Contains(err.Error(), "重复") {
		t.Errorf("error should mention duplication; got %v", err)
	}
}

func TestLoadFromFile_StrictRejectsMissingIP(t *testing.T) {
	body := `
hosts:
  - name: web-1
`
	_, err := LoadFromFile(writeYAML(t, body))
	if err == nil || !strings.Contains(err.Error(), "缺 ip") {
		t.Errorf("expected missing-ip error; got %v", err)
	}
}

func TestLoadFromFile_StrictRejectsBadAuthType(t *testing.T) {
	body := `
hosts:
  - name: web-1
    ip: 10.0.0.1
    authType: voodoo
`
	_, err := LoadFromFile(writeYAML(t, body))
	if err == nil || !strings.Contains(err.Error(), "authType") {
		t.Errorf("expected bad authType error; got %v", err)
	}
}

func TestLoadFromFile_StrictRejectsBadPort(t *testing.T) {
	body := `
hosts:
  - name: web-1
    ip: 10.0.0.1
    port: 99999
`
	_, err := LoadFromFile(writeYAML(t, body))
	if err == nil || !strings.Contains(err.Error(), "port") {
		t.Errorf("expected port range error; got %v", err)
	}
}

func TestLoadFromFile_StrictRejectsDanglingJumpHost(t *testing.T) {
	body := `
hosts:
  - name: web-1
    ip: 10.0.0.1
    jumpHost: missing-bastion
`
	_, err := LoadFromFile(writeYAML(t, body))
	if err == nil || !strings.Contains(err.Error(), "未定义的 jumphost") {
		t.Errorf("expected dangling jumphost error; got %v", err)
	}
}

func TestLoadFromFile_StrictAcceptsResolvedJumpHost(t *testing.T) {
	body := `
hosts:
  - name: web-1
    ip: 10.0.0.1
    jumpHost: bastion-1
jumphosts:
  - name: bastion-1
    ip: 1.2.3.4
`
	inv, err := LoadFromFile(writeYAML(t, body))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(inv.JumpHosts()) != 1 {
		t.Errorf("expected 1 jumphost registered; got %d", len(inv.JumpHosts()))
	}
}

func TestLoadFromFile_LenientToleratesDuplicates(t *testing.T) {
	body := `
hosts:
  - name: web-1
    ip: 10.0.0.1
  - name: web-1
    ip: 10.0.0.2
`
	inv, err := LoadFromFileLenient(writeYAML(t, body))
	if err != nil {
		t.Errorf("lenient mode should not error on duplicate; got %v", err)
	}
	if inv == nil || len(inv.AllHosts()) != 2 {
		t.Errorf("lenient should still load both rows; got %v", inv)
	}
}
