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

func TestIndexAddAndList(t *testing.T) {
	mgr := newTestManager(t)
	idx := NewIndex(mgr)

	entry, err := idx.AddEntry("server-prod-a", MemoryTypeProject, "A 集群拓扑", "拓扑描述与负责人信息")
	if err != nil {
		t.Fatalf("AddEntry: %v", err)
	}
	if entry.ID != "server-prod-a" {
		t.Errorf("expected id server-prod-a, got %q", entry.ID)
	}
	if entry.Type != MemoryTypeProject {
		t.Errorf("expected type project, got %q", entry.Type)
	}

	all, err := idx.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 1 || all[0].ID != "server-prod-a" {
		t.Errorf("expected 1 entry server-prod-a, got %v", all)
	}
	if all[0].Type != MemoryTypeProject {
		t.Errorf("expected parsed type=project, got %q", all[0].Type)
	}

	// 实体文件应存在
	body, err := idx.ReadEntry("server-prod-a")
	if err != nil {
		t.Fatalf("ReadEntry: %v", err)
	}
	if !strings.Contains(body, "拓扑描述与负责人信息") {
		t.Errorf("expected entry body to contain content, got: %q", body)
	}
	if !strings.Contains(body, "_summary:") {
		t.Errorf("expected metadata header, got: %q", body)
	}
	if !strings.Contains(body, "_type: project_") {
		t.Errorf("expected type header in body, got: %q", body)
	}
}

func TestIndexUpsert(t *testing.T) {
	mgr := newTestManager(t)
	idx := NewIndex(mgr)

	if _, err := idx.AddEntry("inc-001", MemoryTypeReference, "first version", "old body"); err != nil {
		t.Fatalf("AddEntry first: %v", err)
	}
	if _, err := idx.AddEntry("inc-001", MemoryTypeReference, "second version", "new body"); err != nil {
		t.Fatalf("AddEntry second: %v", err)
	}

	all, err := idx.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 1 {
		t.Errorf("expected 1 entry after upsert, got %d", len(all))
	}
	if all[0].Summary != "second version" {
		t.Errorf("expected updated summary, got %q", all[0].Summary)
	}

	body, _ := idx.ReadEntry("inc-001")
	if !strings.Contains(body, "new body") {
		t.Errorf("expected new body, got %q", body)
	}
	if strings.Contains(body, "old body") {
		t.Errorf("old body should be overwritten, got %q", body)
	}
}

func TestIndexSearch(t *testing.T) {
	mgr := newTestManager(t)
	idx := NewIndex(mgr)

	_, _ = idx.AddEntry("server-a", MemoryTypeProject, "A 集群拓扑", "")
	_, _ = idx.AddEntry("server-b", MemoryTypeProject, "B 集群拓扑", "")
	_, _ = idx.AddEntry("incident-oom", MemoryTypeReference, "支付服务 OOM 事故", "")

	got, err := idx.Search([]string{"server"}, MemoryTypeUntyped)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 2 {
		t.Errorf("expected 2 server entries, got %d: %v", len(got), got)
	}

	got, _ = idx.Search([]string{"OOM"}, MemoryTypeUntyped)
	if len(got) != 1 || got[0].ID != "incident-oom" {
		t.Errorf("expected incident-oom, got %v", got)
	}

	got, _ = idx.Search([]string{"集群", "B"}, MemoryTypeUntyped)
	if len(got) != 1 || got[0].ID != "server-b" {
		t.Errorf("AND search expected server-b only, got %v", got)
	}

	// 空 keyword = list all
	got, _ = idx.Search(nil, MemoryTypeUntyped)
	if len(got) != 3 {
		t.Errorf("nil keywords should return all, got %d", len(got))
	}

	// 按 type 过滤
	got, _ = idx.Search(nil, MemoryTypeReference)
	if len(got) != 1 || got[0].ID != "incident-oom" {
		t.Errorf("type=reference filter expected incident-oom only, got %v", got)
	}
	got, _ = idx.Search(nil, MemoryTypeProject)
	if len(got) != 2 {
		t.Errorf("type=project filter expected 2 entries, got %d", len(got))
	}
	got, _ = idx.Search([]string{"OOM"}, MemoryTypeProject)
	if len(got) != 0 {
		t.Errorf("keyword OOM + type=project should yield 0, got %v", got)
	}
}

func TestIndexInvalidID(t *testing.T) {
	mgr := newTestManager(t)
	idx := NewIndex(mgr)

	cases := []string{
		"",
		"../escape",
		"With Space",
		"UPPERCASE",
		"path/sep",
		strings.Repeat("a", 200),
	}
	for _, id := range cases {
		_, err := idx.AddEntry(id, MemoryTypeProject, "summary", "body")
		if err == nil {
			t.Errorf("expected error for invalid id %q", id)
		}
	}

	// 非法 type 也应被拒
	if _, err := idx.AddEntry("legit-id", MemoryType("bogus"), "summary", "body"); err == nil {
		t.Errorf("expected error for invalid memory type")
	}
}

func TestIndexCoexistsWithLegacy(t *testing.T) {
	mgr := newTestManager(t)
	idx := NewIndex(mgr)

	// 模拟旧的 append-only 内容（## 标题）
	if err := mgr.WriteLongTermMemory("legacy fact"); err != nil {
		t.Fatalf("WriteLongTermMemory: %v", err)
	}

	// 索引化新条目
	if _, err := idx.AddEntry("new-1", MemoryTypeProject, "新条目", "正文"); err != nil {
		t.Fatalf("AddEntry: %v", err)
	}

	content, err := mgr.ReadLongTermMemory()
	if err != nil {
		t.Fatalf("ReadLongTermMemory: %v", err)
	}
	if !strings.Contains(content, "legacy fact") {
		t.Errorf("legacy content should be preserved, got %q", content)
	}
	if !strings.Contains(content, indexStartMarker) {
		t.Errorf("index markers should be inserted, got %q", content)
	}
	if !strings.Contains(content, "new-1") {
		t.Errorf("new index entry should appear, got %q", content)
	}

	// Stats 现在应同时识别索引和 legacy
	s, err := mgr.Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if s.IndexEntryCount != 1 {
		t.Errorf("expected 1 index entry, got %d", s.IndexEntryCount)
	}
	if s.LongTermEntries < 1 {
		t.Errorf("expected legacy ## entry to still be counted, got %d", s.LongTermEntries)
	}
}

func TestEntriesDirIsCreatedLazily(t *testing.T) {
	mgr := newTestManager(t)
	idx := NewIndex(mgr)

	dir, err := idx.EntriesDir()
	if err != nil {
		t.Fatalf("EntriesDir: %v", err)
	}
	if !strings.HasSuffix(dir, "entries") {
		t.Errorf("expected entries suffix, got %s", dir)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("entries dir should be created, got: %v", err)
	}
	// 防止编译器警告
	_ = filepath.Join(dir, "x")
}

func TestParseIndexBlockNoMarkers(t *testing.T) {
	got := parseIndexBlock("# Long-term Memory\n\nno markers here\n")
	if len(got) != 0 {
		t.Errorf("expected 0 entries when no markers, got %v", got)
	}
}

// 兼容旧索引行（无 `<type>` 标记）— 必须能解析，Type 留空。
func TestParseIndexBlockLegacyUntyped(t *testing.T) {
	raw := "# Long-term Memory\n\n" + indexStartMarker + "\n" +
		"- [legacy-a](entries/legacy-a.md) — 旧条目无 type\n" +
		"- [new-b](entries/new-b.md) `project` — 新条目带 type\n" +
		indexEndMarker + "\n"
	got := parseIndexBlock(raw)
	if len(got) != 2 {
		t.Fatalf("expected 2 entries, got %d: %v", len(got), got)
	}
	if got[0].ID != "legacy-a" || got[0].Type != MemoryTypeUntyped {
		t.Errorf("legacy line should parse with empty type, got %+v", got[0])
	}
	if got[1].ID != "new-b" || got[1].Type != MemoryTypeProject {
		t.Errorf("new line should parse with type=project, got %+v", got[1])
	}
}
