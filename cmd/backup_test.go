// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 端到端：备份 → 解压到全新目录树 → 验证内容一致。
func TestBackupRestore_RoundTrip(t *testing.T) {
	src := t.TempDir()

	memDir := filepath.Join(src, "memory")
	skillsDir := filepath.Join(src, "skills")
	hostsFile := filepath.Join(src, "hosts.yaml")
	apiKeysFile := filepath.Join(src, "api-keys.yaml")
	cronFile := filepath.Join(src, "cron.yaml")
	journalFile := filepath.Join(src, "journal.txt")

	mustWrite(t, filepath.Join(memDir, "MEMORY.md"), "# long term\nentry-1\n")
	mustWrite(t, filepath.Join(memDir, "daily", "2026-05-09.md"), "today: ran rolling update\n")
	mustWrite(t, filepath.Join(skillsDir, "x.yaml"), "name: x\nexecutor:\n  type: shell\n  command: echo hi\n")
	mustWrite(t, hostsFile, "hosts:\n  - name: web1\n    address: 10.0.0.1\n")
	mustWrite(t, apiKeysFile, "keys:\n  - id: ops\n    secret: $REDACTED\n")
	mustWrite(t, cronFile, "tasks: []\n")
	mustWrite(t, journalFile, "trace event 1\ntrace event 2\n")

	out := filepath.Join(t.TempDir(), "backup.tar.gz")
	bopt := &backupOptions{
		OutPath:     out,
		MemoryDir:   memDir,
		HostsFile:   hostsFile,
		SkillsDir:   skillsDir,
		APIKeysFile: apiKeysFile,
		CronFile:    cronFile,
		JournalFile: journalFile,
	}
	if err := runBackup(bopt); err != nil {
		t.Fatalf("backup: %v", err)
	}

	if info, err := os.Stat(out); err != nil {
		t.Fatalf("output missing: %v", err)
	} else if info.Size() == 0 {
		t.Fatalf("output empty")
	}

	// 还原到一个全新的根目录，避免污染原路径。
	target := t.TempDir()
	ropt := &restoreOptions{InPath: out, TargetBase: target}
	if err := runRestore(ropt); err != nil {
		t.Fatalf("restore: %v", err)
	}

	// 还原后的路径 = target + 原绝对路径（去前导 /）。
	checks := map[string]string{
		filepath.Join(target, strings.TrimPrefix(memDir, "/"), "MEMORY.md"):                    "# long term\nentry-1\n",
		filepath.Join(target, strings.TrimPrefix(memDir, "/"), "daily", "2026-05-09.md"):       "today: ran rolling update\n",
		filepath.Join(target, strings.TrimPrefix(skillsDir, "/"), "x.yaml"):                    "name: x\nexecutor:\n  type: shell\n  command: echo hi\n",
		filepath.Join(target, strings.TrimPrefix(hostsFile, "/")):                              "hosts:\n  - name: web1\n    address: 10.0.0.1\n",
		filepath.Join(target, strings.TrimPrefix(apiKeysFile, "/")):                            "keys:\n  - id: ops\n    secret: $REDACTED\n",
		filepath.Join(target, strings.TrimPrefix(cronFile, "/")):                               "tasks: []\n",
		filepath.Join(target, strings.TrimPrefix(journalFile, "/")):                            "trace event 1\ntrace event 2\n",
	}
	for path, want := range checks {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("missing restored file %s: %v", path, err)
			continue
		}
		if string(got) != want {
			t.Errorf("content mismatch at %s: got %q want %q", path, got, want)
		}
	}
}

// 没有任何输入时应当报错而不是产出空 archive。
func TestBackup_RequiresAtLeastOneInput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "empty.tar.gz")
	err := runBackup(&backupOptions{OutPath: out})
	if err == nil {
		t.Errorf("expected error for empty backup, got nil")
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Errorf("empty backup should not create file")
	}
}

// 不存在的路径要被跳过而不是中断备份。
func TestBackup_SkipsMissingComponents(t *testing.T) {
	src := t.TempDir()
	memDir := filepath.Join(src, "memory")
	mustWrite(t, filepath.Join(memDir, "MEMORY.md"), "ok\n")

	out := filepath.Join(t.TempDir(), "backup.tar.gz")
	err := runBackup(&backupOptions{
		OutPath:   out,
		MemoryDir: memDir,
		HostsFile: filepath.Join(src, "definitely-not-here.yaml"),
	})
	if err != nil {
		t.Fatalf("backup should succeed despite missing hosts file, got %v", err)
	}
	if info, statErr := os.Stat(out); statErr != nil || info.Size() == 0 {
		t.Errorf("backup file should exist and be non-empty")
	}
}

// 默认不覆盖；同名文件已存在时报错。--overwrite 后允许覆盖。
func TestRestore_RespectsOverwriteFlag(t *testing.T) {
	src := t.TempDir()
	memDir := filepath.Join(src, "memory")
	mustWrite(t, filepath.Join(memDir, "MEMORY.md"), "v1\n")

	out := filepath.Join(t.TempDir(), "backup.tar.gz")
	if err := runBackup(&backupOptions{OutPath: out, MemoryDir: memDir}); err != nil {
		t.Fatalf("backup: %v", err)
	}

	target := t.TempDir()
	conflict := filepath.Join(target, strings.TrimPrefix(memDir, "/"), "MEMORY.md")
	mustWrite(t, conflict, "preexisting\n")

	// 第一次：不覆盖 → 报错。
	err := runRestore(&restoreOptions{InPath: out, TargetBase: target})
	if err == nil {
		t.Errorf("expected error when target already exists without --overwrite")
	}

	// 第二次：加 --overwrite → 成功且内容被覆盖。
	if err := runRestore(&restoreOptions{InPath: out, TargetBase: target, Overwrite: true}); err != nil {
		t.Fatalf("restore with overwrite: %v", err)
	}
	got, err := os.ReadFile(conflict)
	if err != nil {
		t.Fatalf("read after overwrite: %v", err)
	}
	if string(got) != "v1\n" {
		t.Errorf("expected overwritten content v1, got %q", string(got))
	}
}

func TestRestore_RejectsNonBackupArchive(t *testing.T) {
	// 一个不带 manifest 的随机文件应当被拒绝。
	bogus := filepath.Join(t.TempDir(), "bogus.tar.gz")
	mustWrite(t, bogus, "not a real archive\n")
	err := runRestore(&restoreOptions{InPath: bogus})
	if err == nil {
		t.Errorf("expected error for invalid archive")
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
