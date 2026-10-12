// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsGitSource(t *testing.T) {
	cases := map[string]bool{
		"":                           false,
		"/etc/skills":                false,
		"file:///etc/skills":         false,
		"git+https://x.com/a.git":    true,
		"git+ssh://git@x.com:a.git":  true,
		"git+http://x.com/a.git":     true,
		"https://x.com/a.git":        false, // 必须显式 git+ 才走 git
		"  git+https://x.com/a.git ": true,  // 容忍前后空白
	}
	for in, want := range cases {
		if got := IsGitSource(in); got != want {
			t.Errorf("IsGitSource(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestParseGitSkillSource_RefAndPath(t *testing.T) {
	cleanURL, ref, sub, err := parseGitSkillSource("git+https://github.com/org/repo.git?ref=v1.2.3&path=skills/prod")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cleanURL != "https://github.com/org/repo.git" {
		t.Errorf("cleanURL=%q", cleanURL)
	}
	if ref != "v1.2.3" {
		t.Errorf("ref=%q", ref)
	}
	if sub != "skills/prod" {
		t.Errorf("sub=%q", sub)
	}
}

func TestParseGitSkillSource_DefaultRef(t *testing.T) {
	_, ref, sub, err := parseGitSkillSource("git+ssh://git@example.com/org/repo.git")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if ref != "main" {
		t.Errorf("expected default ref=main, got %q", ref)
	}
	if sub != "" {
		t.Errorf("expected empty sub, got %q", sub)
	}
}

func TestParseGitSkillSource_TrimsSlashes(t *testing.T) {
	_, _, sub, err := parseGitSkillSource("git+https://x.com/r.git?path=/a/b/")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if sub != "a/b" {
		t.Errorf("path should be trimmed of leading/trailing slashes, got %q", sub)
	}
}

func TestCacheKey_StableAndDifferent(t *testing.T) {
	k1 := cacheKey("https://x/a.git", "main")
	k2 := cacheKey("https://x/a.git", "main")
	if k1 != k2 {
		t.Errorf("cacheKey not deterministic: %s vs %s", k1, k2)
	}
	if cacheKey("https://x/a.git", "main") == cacheKey("https://x/a.git", "dev") {
		t.Errorf("cacheKey should distinguish refs")
	}
	if len(k1) != 16 {
		t.Errorf("cacheKey should be 16 hex chars, got %d", len(k1))
	}
}

func TestResolveSkillSource_Empty(t *testing.T) {
	src, err := ResolveSkillSource("", "")
	if err != nil {
		t.Fatalf("empty source should not error, got %v", err)
	}
	if src != nil {
		t.Errorf("empty source should yield nil, got %+v", src)
	}
}

func TestResolveSkillSource_LocalPath(t *testing.T) {
	dir := t.TempDir()
	// 落几个 skill 文件确保目录被识别。
	if err := os.WriteFile(filepath.Join(dir, "x.yaml"), []byte("name: x\nexecutor:\n  type: shell\n  command: echo hi\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	src, err := ResolveSkillSource(dir, "")
	if err != nil {
		t.Fatalf("ResolveSkillSource(local): %v", err)
	}
	if src == nil || src.LocalDir != dir {
		t.Errorf("local source should return dir, got %+v", src)
	}
	if src.IsGit {
		t.Errorf("local source should not be git")
	}
}

func TestResolveSkillSource_FileScheme(t *testing.T) {
	dir := t.TempDir()
	src, err := ResolveSkillSource("file://"+dir, "")
	if err != nil {
		t.Fatalf("file:// source: %v", err)
	}
	if src.LocalDir != dir {
		t.Errorf("file:// should be stripped to %s, got %s", dir, src.LocalDir)
	}
}

func TestResolveSkillSource_LocalMissing(t *testing.T) {
	_, err := ResolveSkillSource("/definitely/not/here/skills-xyz", "")
	if err == nil {
		t.Errorf("expected error for missing path")
	}
}

func TestResolveSkillSource_LocalIsFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("hi"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, err := ResolveSkillSource(file, "")
	if err == nil {
		t.Errorf("expected error when source points to a file, not dir")
	}
}

func TestResolveCacheRoot_Custom(t *testing.T) {
	custom := filepath.Join(t.TempDir(), "deep", "nested")
	got, err := resolveCacheRoot(custom)
	if err != nil {
		t.Fatalf("resolveCacheRoot: %v", err)
	}
	if got != custom {
		t.Errorf("got %s want %s", got, custom)
	}
	if info, err := os.Stat(custom); err != nil || !info.IsDir() {
		t.Errorf("custom cache dir should be created")
	}
}
