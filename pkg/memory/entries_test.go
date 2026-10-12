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

// ---- ParseEntries ----

func TestParseEntries_HappyPath(t *testing.T) {
	content := `# Long-term Memory

## [2026-05-30 10:00:00] [type=feedback] (cluster=prod)
禁止用 latest tag

## [2026-05-30 11:00:00] [type=project] (project=billing, cluster=prod)
billing 走 helm 部署

## [2026-05-30 12:00:00]
无 type / 无 scope 的旧条目
`
	entries := ParseEntries(content)
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}
	if entries[0].Type != MemoryTypeFeedback {
		t.Errorf("first entry type=%q", entries[0].Type)
	}
	if entries[0].Scope.Cluster != "prod" {
		t.Errorf("first entry cluster=%q", entries[0].Scope.Cluster)
	}
	if entries[1].Scope.Project != "billing" {
		t.Errorf("second entry project=%q", entries[1].Scope.Project)
	}
	if entries[2].Type != MemoryTypeUntyped {
		t.Errorf("third entry should be untyped, got %q", entries[2].Type)
	}
	// 时间戳解析
	if entries[0].Timestamp == nil {
		t.Errorf("expected timestamp parsed")
	}
	// ID 稳定（同输入两次 ID 相等）
	again := ParseEntries(content)
	if entries[0].ID != again[0].ID {
		t.Errorf("ID should be stable across reads")
	}
	// 不同条目 ID 不同
	if entries[0].ID == entries[1].ID {
		t.Errorf("different entries should have different IDs")
	}
}

func TestParseEntries_IgnoresIndexBlock(t *testing.T) {
	content := `# Long-term Memory

<!-- INDEX_START -->
- id-1: 第一条索引
- id-2: 第二条索引
<!-- INDEX_END -->

## [2026-05-30 10:00:00] [type=reference]
正文一
`
	entries := ParseEntries(content)
	if len(entries) != 1 {
		t.Fatalf("INDEX block should be skipped; got %d entries\n%v", len(entries),
			func() []string {
				out := []string{}
				for _, e := range entries {
					out = append(out, e.Title)
				}
				return out
			}())
	}
}

func TestParseEntries_Empty(t *testing.T) {
	if got := ParseEntries(""); len(got) != 0 {
		t.Errorf("empty content should give 0 entries, got %d", len(got))
	}
	if got := ParseEntries("# Long-term Memory\n\n"); len(got) != 0 {
		t.Errorf("header-only should give 0 entries, got %d", len(got))
	}
}

// ---- Manager.ListLongTermEntries ----

func newTempManager(t *testing.T) *Manager {
	t.Helper()
	mgr, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return mgr
}

func TestManager_ListLongTermEntries_AfterTypedWrite(t *testing.T) {
	mgr := newTempManager(t)
	// 写 3 条
	_ = mgr.WriteLongTermMemoryTyped(Scope{Project: "billing", Cluster: "prod"}, MemoryTypeFeedback, "禁止 latest tag")
	_ = mgr.WriteLongTermMemoryTyped(Scope{Cluster: "prod"}, MemoryTypeProject, "prod helm 部署")
	_ = mgr.WriteLongTermMemoryTyped(Scope{}, MemoryTypeReference, "通用规范")

	all, err := mgr.ListLongTermEntries(Scope{}, MemoryTypeUntyped)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Errorf("expected 3 entries, got %d", len(all))
	}

	// 按 cluster 过滤
	prodOnly, _ := mgr.ListLongTermEntries(Scope{Cluster: "prod"}, MemoryTypeUntyped)
	if len(prodOnly) != 2 {
		t.Errorf("cluster=prod expected 2, got %d", len(prodOnly))
	}

	// 按 type 过滤
	feedbackOnly, _ := mgr.ListLongTermEntries(Scope{}, MemoryTypeFeedback)
	if len(feedbackOnly) != 1 {
		t.Errorf("type=feedback expected 1, got %d", len(feedbackOnly))
	}

	// 组合过滤
	combo, _ := mgr.ListLongTermEntries(Scope{Cluster: "prod"}, MemoryTypeProject)
	if len(combo) != 1 {
		t.Errorf("project+cluster combo expected 1, got %d", len(combo))
	}
}

// ---- Manager.DeleteLongTermEntry ----

func TestManager_DeleteLongTermEntry_RemovesOnly_Target(t *testing.T) {
	mgr := newTempManager(t)
	_ = mgr.WriteLongTermMemoryTyped(Scope{}, MemoryTypeFeedback, "条目甲")
	_ = mgr.WriteLongTermMemoryTyped(Scope{}, MemoryTypeProject, "条目乙")
	_ = mgr.WriteLongTermMemoryTyped(Scope{}, MemoryTypeReference, "条目丙")

	before, _ := mgr.ListLongTermEntries(Scope{}, MemoryTypeUntyped)
	if len(before) != 3 {
		t.Fatalf("expected 3 before delete, got %d", len(before))
	}

	// 删中间那条
	targetID := before[1].ID
	if err := mgr.DeleteLongTermEntry(targetID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	after, _ := mgr.ListLongTermEntries(Scope{}, MemoryTypeUntyped)
	if len(after) != 2 {
		t.Errorf("expected 2 after delete, got %d", len(after))
	}
	// 余下两条不应包含被删的 ID
	for _, e := range after {
		if e.ID == targetID {
			t.Errorf("deleted entry %s still present", targetID)
		}
	}
	// 还能找到"条目甲""条目丙"
	bodies := map[string]bool{}
	for _, e := range after {
		bodies[e.Body] = true
	}
	if !bodies["条目甲"] || !bodies["条目丙"] {
		t.Errorf("unexpected remaining bodies: %v", bodies)
	}
}

func TestManager_DeleteLongTermEntry_NotFound(t *testing.T) {
	mgr := newTempManager(t)
	_ = mgr.WriteLongTermMemoryTyped(Scope{}, MemoryTypeFeedback, "存在")
	err := mgr.DeleteLongTermEntry("deadbeef00000000")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("expected not found error, got %v", err)
	}
}

func TestManager_DeleteLongTermEntry_PersistsToFile(t *testing.T) {
	mgr := newTempManager(t)
	_ = mgr.WriteLongTermMemoryTyped(Scope{}, MemoryTypeFeedback, "to-delete")
	entries, _ := mgr.ListLongTermEntries(Scope{}, MemoryTypeUntyped)
	if len(entries) != 1 {
		t.Fatalf("setup broken")
	}
	if err := mgr.DeleteLongTermEntry(entries[0].ID); err != nil {
		t.Fatal(err)
	}
	// 重新读文件，确保 disk-persisted
	b, _ := os.ReadFile(filepath.Join(mgr.BaseDir(), "MEMORY.md"))
	if strings.Contains(string(b), "to-delete") {
		t.Errorf("body 'to-delete' should be gone from file:\n%s", string(b))
	}
}
