// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package tools

import (
	"sort"
	"strings"
	"sync"
)

// SkillRegistry 是 skill 发现子代理模式下的独立 skill 仓库。
//
// 与 Tools 对比：当 skill 数量增长时，把每个 skill 都注册成 LLM 顶层 tool 会让
// system prompt 体积爆炸。Discovery 模式只注册 list_skills + invoke_skill
// 两个元工具到 Tools，真正的 SkillTool 实例放在这里。
type SkillRegistry struct {
	mu     sync.RWMutex
	skills map[string]*SkillTool
}

// NewSkillRegistry 创建空的 SkillRegistry。
func NewSkillRegistry() *SkillRegistry {
	return &SkillRegistry{skills: make(map[string]*SkillTool)}
}

// Add 把一个已构造好的 SkillTool 注入仓库。同名 skill 后插入者覆盖前者，
// 与 Tools.RegisterTool 的"重名 panic"语义不同——文件 skill 与内置 skill
// 同名时业务上希望"用户/文件覆盖内置"。
func (r *SkillRegistry) Add(tool *SkillTool) {
	if tool == nil {
		return
	}
	r.mu.Lock()
	r.skills[tool.config.Name] = tool
	r.mu.Unlock()
}

// AddConfigs 批量构造并加入 SkillRegistry，构造失败的条目被跳过。
// 返回成功添加的数量。
func (r *SkillRegistry) AddConfigs(configs []SkillConfig, addErrCallback func(name string, err error)) int {
	added := 0
	for _, cfg := range configs {
		t, err := NewSkillTool(cfg)
		if err != nil {
			if addErrCallback != nil {
				addErrCallback(cfg.Name, err)
			}
			continue
		}
		r.Add(t)
		added++
	}
	return added
}

// Replace 原子重建整个 registry：所有现有条目被清掉，然后用 configs 重建。
// 用于 Web 编辑器写入后让 invoke_skill 元工具立即看到新版（热重载）。
//
// 原子性：在新 map 构建完成后才替换；并发读永远看到完整状态（旧或新）。
// 失败处理：单个 config 构造失败被跳过（与 AddConfigs 一致）；其他正常加。
// 返回成功添加的数量。
func (r *SkillRegistry) Replace(configs []SkillConfig, addErrCallback func(name string, err error)) int {
	newMap := make(map[string]*SkillTool, len(configs))
	added := 0
	for _, cfg := range configs {
		t, err := NewSkillTool(cfg)
		if err != nil {
			if addErrCallback != nil {
				addErrCallback(cfg.Name, err)
			}
			continue
		}
		newMap[t.config.Name] = t
		added++
	}
	r.mu.Lock()
	r.skills = newMap
	r.mu.Unlock()
	return added
}

// Get 按名字查找 SkillTool，没有返回 nil。
func (r *SkillRegistry) Get(name string) *SkillTool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.skills[name]
}

// All 返回按 name 排序的全部 SkillTool 快照。
func (r *SkillRegistry) All() []*SkillTool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*SkillTool, 0, len(r.skills))
	for _, t := range r.skills {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].config.Name < out[j].config.Name })
	return out
}

// Len 当前仓库 skill 数。
func (r *SkillRegistry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.skills)
}

// Filter 按 category 和模糊查询过滤 skill 列表。
//   - category 为空时不限定分类
//   - query 为空时不做关键词过滤；否则在 name/description/tags 中做不区分大小写的子串匹配
func (r *SkillRegistry) Filter(category, query string) []*SkillTool {
	all := r.All()
	if category == "" && query == "" {
		return all
	}
	q := strings.ToLower(strings.TrimSpace(query))
	cat := strings.ToLower(strings.TrimSpace(category))

	out := make([]*SkillTool, 0, len(all))
	for _, t := range all {
		c := t.config
		if cat != "" && strings.ToLower(c.Category) != cat {
			continue
		}
		if q != "" && !skillMatchesQuery(c, q) {
			continue
		}
		out = append(out, t)
	}
	return out
}

func skillMatchesQuery(c SkillConfig, q string) bool {
	if strings.Contains(strings.ToLower(c.Name), q) {
		return true
	}
	if strings.Contains(strings.ToLower(c.Description), q) {
		return true
	}
	for _, tag := range c.Tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}
