// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// helper：构造一个最小可用的 SkillConfig（shell 执行器）
func makeSkillConfig(name, cmd string) SkillConfig {
	return SkillConfig{
		Name:        name,
		Description: "test skill " + name,
		Category:    "test",
		Executor:    SkillExecutor{Type: "shell", Command: cmd},
	}
}

func TestSkillRegistry_AddAndGet(t *testing.T) {
	r := NewSkillRegistry()
	if r.Len() != 0 {
		t.Errorf("new registry should be empty, got len=%d", r.Len())
	}
	added := r.AddConfigs([]SkillConfig{makeSkillConfig("a", "echo a")}, nil)
	if added != 1 {
		t.Errorf("expected 1 added, got %d", added)
	}
	if r.Get("a") == nil {
		t.Error("Get('a') should return non-nil")
	}
	if r.Get("nonexistent") != nil {
		t.Error("Get('nonexistent') should be nil")
	}
}

// Replace 应该完全替换旧的；旧 skill 不再存在
func TestSkillRegistry_Replace_ReplacesAll(t *testing.T) {
	r := NewSkillRegistry()
	r.AddConfigs([]SkillConfig{
		makeSkillConfig("old1", "echo old1"),
		makeSkillConfig("old2", "echo old2"),
	}, nil)
	if r.Len() != 2 {
		t.Fatalf("setup broken, want 2 got %d", r.Len())
	}

	// Replace 改成完全不同的 3 个
	added := r.Replace([]SkillConfig{
		makeSkillConfig("new1", "echo new1"),
		makeSkillConfig("new2", "echo new2"),
		makeSkillConfig("new3", "echo new3"),
	}, nil)
	if added != 3 {
		t.Errorf("Replace added=%d, want 3", added)
	}
	if r.Len() != 3 {
		t.Errorf("after Replace len=%d, want 3", r.Len())
	}
	// 旧的全没了
	if r.Get("old1") != nil || r.Get("old2") != nil {
		t.Error("old skills should be gone after Replace")
	}
	// 新的都在
	if r.Get("new1") == nil || r.Get("new2") == nil || r.Get("new3") == nil {
		t.Error("new skills should be present after Replace")
	}
}

// Replace 带同名 skill 时取新版（用 command 区分）
func TestSkillRegistry_Replace_OverridesByName(t *testing.T) {
	r := NewSkillRegistry()
	r.AddConfigs([]SkillConfig{makeSkillConfig("dup", "echo v1")}, nil)
	r.Replace([]SkillConfig{makeSkillConfig("dup", "echo v2")}, nil)

	got := r.Get("dup")
	if got == nil {
		t.Fatal("dup should still exist after Replace")
	}
	if got.config.Executor.Command != "echo v2" {
		t.Errorf("expected v2 after Replace, got %q", got.config.Executor.Command)
	}
}

// Replace 用空 list 清空 registry
func TestSkillRegistry_Replace_EmptyClears(t *testing.T) {
	r := NewSkillRegistry()
	r.AddConfigs([]SkillConfig{makeSkillConfig("a", "echo a")}, nil)
	added := r.Replace(nil, nil)
	if added != 0 {
		t.Errorf("Replace(nil) added=%d, want 0", added)
	}
	if r.Len() != 0 {
		t.Errorf("after Replace(nil) len=%d, want 0", r.Len())
	}
}

// Replace 失败条目回调 + 继续处理其他
func TestSkillRegistry_Replace_FailureCallback(t *testing.T) {
	r := NewSkillRegistry()
	var failed []string
	cb := func(name string, err error) { failed = append(failed, name) }
	// 故意造一个无效配置（缺 executor type）
	bad := SkillConfig{Name: "bad", Description: "x"}
	good := makeSkillConfig("good", "echo ok")
	added := r.Replace([]SkillConfig{bad, good}, cb)
	if added != 1 {
		t.Errorf("expected 1 added (the good one), got %d", added)
	}
	if len(failed) != 1 || failed[0] != "bad" {
		t.Errorf("expected bad to be in failed callback, got %v", failed)
	}
}

// 并发：读 Get/All 与 Replace 并行不应该 panic / 看到中间态
func TestSkillRegistry_Replace_ConcurrentSafe(t *testing.T) {
	r := NewSkillRegistry()
	// 起始：5 个
	configs := make([]SkillConfig, 5)
	for i := range configs {
		configs[i] = makeSkillConfig("init"+string(rune('a'+i)), "echo init")
	}
	r.AddConfigs(configs, nil)

	var wg sync.WaitGroup
	stop := atomic.Bool{}

	// 多个 reader 并发读
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				_ = r.All()
				_ = r.Len()
				_ = r.Get("inita")
			}
		}()
	}

	// 一个 writer 不断 Replace
	wg.Add(1)
	go func() {
		defer wg.Done()
		for k := 0; k < 100; k++ {
			next := []SkillConfig{
				makeSkillConfig("a", "echo a"),
				makeSkillConfig("b", "echo b"),
			}
			r.Replace(next, nil)
		}
	}()

	time.Sleep(100 * time.Millisecond)
	stop.Store(true)
	wg.Wait()

	// 跑完后 registry 应该是最后一次 Replace 的状态：2 个
	if r.Len() != 2 {
		t.Errorf("after concurrent test want len=2, got %d", r.Len())
	}
}
