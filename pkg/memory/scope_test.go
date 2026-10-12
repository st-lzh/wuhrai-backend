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

func TestScope_String(t *testing.T) {
	zero := Scope{}
	if zero.String() != "" {
		t.Errorf("zero scope should render empty")
	}
	p := Scope{Project: "foo"}
	if p.String() != "(project=foo)" {
		t.Errorf("project-only scope: got %q", p.String())
	}
	pc := Scope{Project: "foo", Cluster: "bar"}
	if pc.String() != "(cluster=bar, project=foo)" {
		t.Errorf("two-dim scope: got %q", pc.String())
	}
}

func TestParseEntryScope_Variants(t *testing.T) {
	cases := []struct {
		in   string
		want Scope
	}{
		{"## [2024-01-01]", Scope{}},
		{"## [2024-01-01] (project=foo)", Scope{Project: "foo"}},
		{"## [2024-01-01] (project=foo, cluster=bar)", Scope{Project: "foo", Cluster: "bar"}},
		{"## [2024-01-01] (cluster=prod, project=svc)", Scope{Project: "svc", Cluster: "prod"}},
		{"## ad-hoc note", Scope{}},
	}
	for _, c := range cases {
		got := ParseEntryScope(c.in)
		if got != c.want {
			t.Errorf("ParseEntryScope(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestScope_Matches(t *testing.T) {
	all := Scope{}
	prodFoo := Scope{Project: "foo", Cluster: "prod"}

	if !prodFoo.Matches(all) {
		t.Errorf("any entry should match empty filter")
	}
	if !prodFoo.Matches(Scope{Project: "foo"}) {
		t.Errorf("project filter should match")
	}
	if prodFoo.Matches(Scope{Project: "bar"}) {
		t.Errorf("different project must not match")
	}
	if !prodFoo.Matches(Scope{Cluster: "prod"}) {
		t.Errorf("cluster filter should match")
	}
	if prodFoo.Matches(Scope{Cluster: "staging"}) {
		t.Errorf("different cluster must not match")
	}
}

func TestFilterLongTermByScope(t *testing.T) {
	content := `# Long-term Memory

<!-- INDEX_START -->
- [foo](bar)
<!-- INDEX_END -->

## [2024-01-01 10:00:00] (project=foo, cluster=prod)
entry one body

## [2024-01-02 11:00:00] (project=bar)
entry two body

## [2024-01-03 12:00:00]
entry three body (unscoped)
`
	got := FilterLongTermByScope(content, Scope{Project: "foo"})
	if !strings.Contains(got, "entry one body") {
		t.Errorf("expected entry one (project=foo) to survive filter; got: %s", got)
	}
	if strings.Contains(got, "entry two body") {
		t.Errorf("entry two (project=bar) should be filtered out")
	}
	if strings.Contains(got, "entry three body") {
		t.Errorf("unscoped entry should be filtered out by explicit project filter")
	}
	if !strings.Contains(got, "INDEX_START") {
		t.Errorf("index region should be preserved")
	}

	// Zero filter returns content unchanged
	if FilterLongTermByScope(content, Scope{}) != content {
		t.Errorf("zero filter should be passthrough")
	}
}

func TestManager_WriteLongTermMemoryScoped(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := NewManager(tmp)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.WriteLongTermMemoryScoped(Scope{Project: "svcA", Cluster: "prod"}, "note A"); err != nil {
		t.Fatalf("WriteLongTermMemoryScoped: %v", err)
	}
	if err := mgr.WriteLongTermMemoryScoped(Scope{Project: "svcB"}, "note B"); err != nil {
		t.Fatalf("write B: %v", err)
	}
	if err := mgr.WriteLongTermMemory("unscoped C"); err != nil {
		t.Fatalf("write C: %v", err)
	}

	raw, _ := os.ReadFile(filepath.Join(tmp, "MEMORY.md"))
	if !strings.Contains(string(raw), "(cluster=prod, project=svcA)") {
		t.Errorf("expected scope suffix in MEMORY.md; got: %s", raw)
	}
	if !strings.Contains(string(raw), "note A") {
		t.Errorf("content note A missing")
	}

	// Filter to project=svcA
	got, err := mgr.ReadLongTermMemoryScoped(Scope{Project: "svcA"})
	if err != nil {
		t.Fatalf("ReadLongTermMemoryScoped: %v", err)
	}
	if !strings.Contains(got, "note A") {
		t.Errorf("scope=svcA should keep note A; got: %s", got)
	}
	if strings.Contains(got, "note B") || strings.Contains(got, "unscoped C") {
		t.Errorf("scope=svcA should hide B/C; got: %s", got)
	}

	// Zero-scope read returns everything
	all, _ := mgr.ReadLongTermMemoryScoped(Scope{})
	if !strings.Contains(all, "note A") || !strings.Contains(all, "note B") || !strings.Contains(all, "unscoped C") {
		t.Errorf("zero-scope read should return all entries; got: %s", all)
	}
}
