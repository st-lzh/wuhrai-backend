// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestManager 创建一个临时目录的 Manager，t.Cleanup 自动清理
func newTestManager(t *testing.T) *Manager {
	t.Helper()
	dir := t.TempDir()
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	return mgr
}

func TestNewManagerCreatesScaffold(t *testing.T) {
	mgr := newTestManager(t)

	if _, err := os.Stat(mgr.longTermFile); err != nil {
		t.Errorf("MEMORY.md should be created, got: %v", err)
	}
	if _, err := os.Stat(mgr.dailyDir); err != nil {
		t.Errorf("daily dir should be created, got: %v", err)
	}
}

func TestWriteAndReadLongTerm(t *testing.T) {
	mgr := newTestManager(t)

	if err := mgr.WriteLongTermMemory("first fact"); err != nil {
		t.Fatalf("WriteLongTermMemory failed: %v", err)
	}
	if err := mgr.WriteLongTermMemory("second fact"); err != nil {
		t.Fatalf("WriteLongTermMemory failed: %v", err)
	}

	content, err := mgr.ReadLongTermMemory()
	if err != nil {
		t.Fatalf("ReadLongTermMemory failed: %v", err)
	}
	if !strings.Contains(content, "first fact") || !strings.Contains(content, "second fact") {
		t.Errorf("expected both facts in MEMORY.md, got: %q", content)
	}
}

func TestAppendDailyLog(t *testing.T) {
	mgr := newTestManager(t)

	if err := mgr.AppendDailyLog("checked disk"); err != nil {
		t.Fatalf("AppendDailyLog failed: %v", err)
	}

	content, err := mgr.ReadDailyLog("")
	if err != nil {
		t.Fatalf("ReadDailyLog failed: %v", err)
	}
	if !strings.Contains(content, "checked disk") {
		t.Errorf("expected daily log entry, got: %q", content)
	}

	dates, err := mgr.ListDailyLogs()
	if err != nil {
		t.Fatalf("ListDailyLogs failed: %v", err)
	}
	if len(dates) != 1 {
		t.Errorf("expected 1 daily log, got: %d", len(dates))
	}
}

func TestStatsEmpty(t *testing.T) {
	mgr := newTestManager(t)

	s, err := mgr.Stats()
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	// 新建仓库初始状态
	if s.LongTermSize == 0 {
		t.Errorf("expected MEMORY.md to have header, got 0 bytes")
	}
	if s.LongTermEntries != 0 {
		t.Errorf("expected 0 entries on fresh repo, got %d", s.LongTermEntries)
	}
	if s.DailyLogCount != 0 {
		t.Errorf("expected 0 daily logs, got %d", s.DailyLogCount)
	}
	if s.IndexEntryCount != 0 {
		t.Errorf("expected 0 index entries, got %d", s.IndexEntryCount)
	}
}

func TestStatsAfterWrites(t *testing.T) {
	mgr := newTestManager(t)

	_ = mgr.WriteLongTermMemory("fact 1")
	_ = mgr.WriteLongTermMemory("fact 2")
	_ = mgr.AppendDailyLog("today log")

	s, err := mgr.Stats()
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if s.LongTermEntries != 2 {
		t.Errorf("expected 2 long-term entries, got %d", s.LongTermEntries)
	}
	if s.DailyLogCount != 1 {
		t.Errorf("expected 1 daily log, got %d", s.DailyLogCount)
	}
}

func TestStatsCountsIndexEntries(t *testing.T) {
	mgr := newTestManager(t)

	// 手动写入索引格式
	indexed := `# Long-term Memory

<!-- INDEX_START -->
- [server-a](entries/server-a.md) — A 集群信息
- [incident-1](entries/incident-1.md) — 一次事故
<!-- INDEX_END -->

## [legacy 2026-04-01]
some legacy content
`
	if err := os.WriteFile(mgr.longTermFile, []byte(indexed), 0644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	s, err := mgr.Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if s.IndexEntryCount != 2 {
		t.Errorf("expected 2 index entries, got %d", s.IndexEntryCount)
	}
	if s.LongTermEntries != 1 {
		t.Errorf("expected 1 legacy ## entry, got %d", s.LongTermEntries)
	}
}

func TestProfileSectionUpdate(t *testing.T) {
	mgr := newTestManager(t)

	// 先写一个有 section 的画像（用默认模板）
	if err := mgr.WriteUserProfile(mgr.DefaultProfileTemplate()); err != nil {
		t.Fatalf("WriteUserProfile: %v", err)
	}

	if err := mgr.UpdateProfileSection("基础信息", "- 称呼：lzh\n- 职业：DevOps\n"); err != nil {
		t.Fatalf("UpdateProfileSection: %v", err)
	}

	got, err := mgr.ReadUserProfile()
	if err != nil {
		t.Fatalf("ReadUserProfile: %v", err)
	}
	if !strings.Contains(got, "称呼：lzh") {
		t.Errorf("expected updated section, got: %q", got)
	}
}

func TestBaseDirAndLongTermPath(t *testing.T) {
	mgr := newTestManager(t)

	if mgr.BaseDir() == "" {
		t.Error("BaseDir should not be empty")
	}
	if !strings.HasSuffix(mgr.LongTermPath(), "MEMORY.md") {
		t.Errorf("LongTermPath should end with MEMORY.md, got: %s", mgr.LongTermPath())
	}
	// path 应该在 base dir 之下
	if !strings.HasPrefix(mgr.LongTermPath(), mgr.BaseDir()) {
		t.Errorf("LongTermPath %s should be under BaseDir %s", mgr.LongTermPath(), mgr.BaseDir())
	}
	// 防止编译器警告
	_ = filepath.Join(mgr.BaseDir(), "x")
}
