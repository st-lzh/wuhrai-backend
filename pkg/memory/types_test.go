// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package memory

import (
	"strings"
	"testing"
)

func TestParseEntryType_All(t *testing.T) {
	cases := []struct {
		in   string
		out  MemoryType
		want bool
	}{
		{"", MemoryTypeUntyped, true},
		{"USER", MemoryTypeUser, true},
		{"  feedback  ", MemoryTypeFeedback, true},
		{"project", MemoryTypeProject, true},
		{"reference", MemoryTypeReference, true},
		{"wormhole", MemoryTypeUntyped, false},
	}
	for _, c := range cases {
		got, ok := ParseEntryType(c.in)
		if ok != c.want || got != c.out {
			t.Errorf("ParseEntryType(%q): got (%v,%v) want (%v,%v)", c.in, got, ok, c.out, c.want)
		}
	}
}

func TestIsStaleProne(t *testing.T) {
	if !IsStaleProne(MemoryTypeFeedback) || !IsStaleProne(MemoryTypeProject) {
		t.Errorf("feedback/project should be stale-prone")
	}
	if IsStaleProne(MemoryTypeReference) || IsStaleProne(MemoryTypeUser) || IsStaleProne(MemoryTypeUntyped) {
		t.Errorf("reference/user/untyped should NOT be stale-prone")
	}
}

func TestParseEntryTypeFromTitle(t *testing.T) {
	cases := map[string]MemoryType{
		"## [2026-05-16 10:00:00]":                                              MemoryTypeUntyped,
		"## [2026-05-16 10:00:00] [type=feedback]":                              MemoryTypeFeedback,
		"## [2026-05-16 10:00:00] [type=project] (project=foo, cluster=prod)":   MemoryTypeProject,
		"## [2026-05-16 10:00:00] (project=foo) [type=reference]":               MemoryTypeReference,
		"## [2026-05-16 10:00:00] [type=bogus]":                                 MemoryTypeUntyped,
		"## something without timestamp [type=user]":                            MemoryTypeUser,
	}
	for title, want := range cases {
		if got := ParseEntryTypeFromTitle(title); got != want {
			t.Errorf("title %q → got %v want %v", title, got, want)
		}
	}
}

func TestFilterLongTermByType_KeepsOnlyMatching(t *testing.T) {
	src := `# Long-term Memory

## [2026-01-01 09:00:00] [type=feedback]
不要再用 latest tag

## [2026-02-01 09:00:00] [type=project] (cluster=prod)
prod 用 helm 部署，namespace=billing

## [2026-03-01 09:00:00]
旧条目无 type 段，应被 type 过滤丢弃
`
	out := FilterLongTermByType(src, MemoryTypeProject)
	if !strings.Contains(out, "prod 用 helm 部署") {
		t.Errorf("filter project lost matching entry:\n%s", out)
	}
	if strings.Contains(out, "不要再用 latest tag") {
		t.Errorf("filter project leaked feedback entry:\n%s", out)
	}
	if strings.Contains(out, "旧条目无 type 段") {
		t.Errorf("filter project leaked untyped entry:\n%s", out)
	}
}

func TestFilterLongTermByType_NoneReturnsOriginal(t *testing.T) {
	src := "# Long-term Memory\n\n## [t] [type=feedback]\nbody"
	if FilterLongTermByType(src, MemoryTypeUntyped) != src {
		t.Errorf("untyped filter should be no-op")
	}
}

func TestFilterLongTermByType_PreservesIndex(t *testing.T) {
	src := `# Long-term Memory

<!-- INDEX_START -->
- id1 - summary one
- id2 - summary two
<!-- INDEX_END -->

## [t1] [type=project]
content one

## [t2] [type=feedback]
content two
`
	out := FilterLongTermByType(src, MemoryTypeProject)
	if !strings.Contains(out, "INDEX_START") || !strings.Contains(out, "INDEX_END") {
		t.Errorf("index block must be preserved:\n%s", out)
	}
	if !strings.Contains(out, "content one") {
		t.Errorf("matching content lost")
	}
	if strings.Contains(out, "content two") {
		t.Errorf("non-matching content leaked")
	}
}

func TestTitleSuffixForType(t *testing.T) {
	if titleSuffixForType(MemoryTypeUntyped) != "" {
		t.Errorf("untyped should produce empty suffix")
	}
	if got := titleSuffixForType(MemoryTypeFeedback); got != " [type=feedback]" {
		t.Errorf("feedback suffix wrong: %q", got)
	}
}

// 端到端：写两条不同 type，读取时按 type 过滤拿回各自。
func TestManager_WriteAndReadFilteredByType(t *testing.T) {
	m, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err := m.WriteLongTermMemoryTyped(Scope{}, MemoryTypeFeedback, "禁止用 latest tag"); err != nil {
		t.Fatal(err)
	}
	if err := m.WriteLongTermMemoryTyped(Scope{}, MemoryTypeProject, "billing 用 helm"); err != nil {
		t.Fatal(err)
	}
	if err := m.WriteLongTermMemoryTyped(Scope{}, MemoryTypeReference, "https://feishu.cn/api"); err != nil {
		t.Fatal(err)
	}

	// 按 type=feedback 取
	out, err := m.ReadLongTermMemoryFiltered(Scope{}, MemoryTypeFeedback)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "禁止用 latest tag") {
		t.Errorf("feedback entry not retrieved:\n%s", out)
	}
	if strings.Contains(out, "billing 用 helm") {
		t.Errorf("project entry leaked into feedback read:\n%s", out)
	}

	// 不传 type → 全量
	full, _ := m.ReadLongTermMemoryFiltered(Scope{}, MemoryTypeUntyped)
	for _, must := range []string{"禁止用 latest tag", "billing 用 helm", "https://feishu.cn/api"} {
		if !strings.Contains(full, must) {
			t.Errorf("untyped read missing %q\n%s", must, full)
		}
	}
}

// 同时验证 scope + type 双过滤（cluster=prod && type=project）
func TestManager_FilterScopeAndType(t *testing.T) {
	m, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = m.WriteLongTermMemoryTyped(Scope{Cluster: "prod"}, MemoryTypeProject, "prod 用 helm")
	_ = m.WriteLongTermMemoryTyped(Scope{Cluster: "prod"}, MemoryTypeFeedback, "prod 上次回滚教训")
	_ = m.WriteLongTermMemoryTyped(Scope{Cluster: "staging"}, MemoryTypeProject, "staging 用 helm")
	_ = m.WriteLongTermMemoryTyped(Scope{}, MemoryTypeProject, "无 scope 的项目说明")

	out, err := m.ReadLongTermMemoryFiltered(Scope{Cluster: "prod"}, MemoryTypeProject)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "prod 用 helm") {
		t.Errorf("expected matching entry; got\n%s", out)
	}
	for _, leaky := range []string{"prod 上次回滚教训", "staging 用 helm", "无 scope 的项目说明"} {
		if strings.Contains(out, leaky) {
			t.Errorf("scope+type filter leaked %q\n%s", leaky, out)
		}
	}
}
