// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.
//
// 此文件实现 P1-2：Skill 编排（pre / post hooks + on_failure）。
//
// 设计要点：
//   - hook 引用其它已注册的 SkillTool（不嵌套非 skill 工具，避免脱缰）
//   - hook 的 args 字符串值会经过 text/template 渲染，可以取到：
//       {{.parent.<argname>}}             — 父 skill 的原始入参
//       {{.steps.<name>.outputs.<key>}}   — 前序步骤的结构化输出（接 P1-14）
//       {{.steps.<name>.exit_code}}       — 前序步骤的退出码
//       {{.steps.<name>.error}}           — 前序步骤的 error 字段
//   - 主步骤在 chain 中名为 "main"
//   - 失败时短路：pre 失败 → 跳过 main 与 post，仍跑 onFailure
//   - 循环检测：通过 ctx 传一份正在执行的 skill name 栈，命中则拒绝
//   - dry_run 沿父透传给所有 hook
//
// 不包含的功能（留给后续）：
//   - 条件 `when:` 表达式（v1 仅支持永远运行）
//   - 并行 hook（v1 串行）
//   - hook 输出聚合到父 outputs

package tools

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"text/template"
)

// 链上调用栈在 context 里的 key —— 用于循环检测
type skillCallStackKeyT struct{}

var skillCallStackKey = skillCallStackKeyT{}

// 主步骤在 step map 中固定使用这个名字
const MainStepName = "main"

// SkillHookRef 描述一次对兄弟 skill 的调用。
type SkillHookRef struct {
	Skill string            `json:"skill" yaml:"skill"`           // 必填；目标 skill 名（必须已注册）
	Args  map[string]string `json:"args,omitempty" yaml:"args,omitempty"` // 字符串模板；渲染后传给目标 skill
}

// StepResult 是一次 hook / 主步骤执行的结果摘要，挂在 ExecResult.Steps 上。
type StepResult struct {
	Phase    string         `json:"phase"`              // "pre" | "main" | "post" | "on_failure"
	Skill    string         `json:"skill"`              // 目标 skill 名
	Outputs  map[string]any `json:"outputs,omitempty"`  // 透传自子 ExecResult.Outputs
	Stdout   string         `json:"stdout,omitempty"`   // 摘要（截断到 1KB）
	Stderr   string         `json:"stderr,omitempty"`
	Error    string         `json:"error,omitempty"`
	ExitCode int            `json:"exit_code,omitempty"`
	DryRun   bool           `json:"dry_run,omitempty"`
}

// chainState 在父 skill Run 的局部维护，hook 渲染时把它转成模板 map。
type chainState struct {
	parentArgs map[string]any
	steps      map[string]*StepResult // 按 skill name 索引；主步骤用 MainStepName
	stepsOrder []string               // 保留插入顺序，便于 ExecResult.Steps 展示
}

func newChainState(parent map[string]any) *chainState {
	return &chainState{
		parentArgs: parent,
		steps:      map[string]*StepResult{},
	}
}

func (c *chainState) recordStep(name string, sr *StepResult) {
	if _, ok := c.steps[name]; !ok {
		c.stepsOrder = append(c.stepsOrder, name)
	}
	c.steps[name] = sr
}

// asTemplateData 把 chainState 转成 hook args 模板的取值字典。
func (c *chainState) asTemplateData() map[string]any {
	stepsMap := make(map[string]any, len(c.steps))
	for name, s := range c.steps {
		stepsMap[name] = map[string]any{
			"outputs":   s.Outputs,
			"exit_code": s.ExitCode,
			"error":     s.Error,
			"stdout":    s.Stdout,
			"stderr":    s.Stderr,
		}
	}
	return map[string]any{
		"parent": c.parentArgs,
		"steps":  stepsMap,
	}
}

// validateHookRefs 在 NewSkillTool 阶段做静态校验（不能解析目标 skill 是否存在，
// 因为加载顺序未定）。运行时再 lookup。
func validateHookRefs(skillName, phase string, refs []SkillHookRef) error {
	for i, r := range refs {
		if strings.TrimSpace(r.Skill) == "" {
			return fmt.Errorf("skill %q: %s[%d] skill 字段不能为空", skillName, phase, i)
		}
		if r.Skill == skillName {
			return fmt.Errorf("skill %q: %s[%d] 不能引用自身（防止显式自递归）", skillName, phase, i)
		}
		// args 模板预编译，提前发现语法错
		for k, v := range r.Args {
			if _, err := template.New(fmt.Sprintf("hook:%s:%s:%d:%s", skillName, phase, i, k)).Parse(v); err != nil {
				return fmt.Errorf("skill %q: %s[%d] args[%s] 模板非法: %w", skillName, phase, i, k, err)
			}
		}
	}
	return nil
}

// renderHookArgs 渲染单个 hook 的 args。返回值已经是可直接传给目标 skill.Run 的 map。
func renderHookArgs(parentSkill string, phase string, idx int, ref SkillHookRef, state *chainState) (map[string]any, error) {
	data := state.asTemplateData()
	out := make(map[string]any, len(ref.Args))
	for k, v := range ref.Args {
		tmpl, err := template.New(fmt.Sprintf("hook:%s:%s:%d:%s", parentSkill, phase, idx, k)).Parse(v)
		if err != nil {
			return nil, fmt.Errorf("hook %s[%d] args[%s] 解析失败: %w", phase, idx, k, err)
		}
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			return nil, fmt.Errorf("hook %s[%d] args[%s] 渲染失败: %w", phase, idx, k, err)
		}
		out[k] = buf.String()
	}
	return out, nil
}

// hookSkillLookup 是 hook 解析时需要的最小接口；生产路径走 *Tools，测试可注入 mock。
// 与 skill_discovery 用的 *SkillRegistry 不同：那是把 skill 隔离出 Tools 注册表的
// 子代理仓库；这里只关心"按名字拿到 Tool"。
type hookSkillLookup interface {
	Lookup(name string) Tool
}

// resolveHookLookup 优先使用 ctx 注入的 lookup，缺省回退到包级 Default()。
func resolveHookLookup(ctx context.Context) hookSkillLookup {
	if v := ctx.Value(hookLookupKey); v != nil {
		if r, ok := v.(hookSkillLookup); ok {
			return r
		}
	}
	d := Default()
	return &d
}

type hookLookupKeyT struct{}

var hookLookupKey = hookLookupKeyT{}

// WithHookSkillLookup 测试钩子：把自定义 lookup 注入 ctx，hook 解析时优先使用。
func WithHookSkillLookup(ctx context.Context, r hookSkillLookup) context.Context {
	return context.WithValue(ctx, hookLookupKey, r)
}

// pushSkillCall / popSkillCall / inSkillCallStack 维护循环检测栈
func pushSkillCall(ctx context.Context, name string) context.Context {
	stack, _ := ctx.Value(skillCallStackKey).([]string)
	newStack := append(append([]string{}, stack...), name)
	return context.WithValue(ctx, skillCallStackKey, newStack)
}

func inSkillCallStack(ctx context.Context, name string) bool {
	stack, _ := ctx.Value(skillCallStackKey).([]string)
	for _, n := range stack {
		if n == name {
			return true
		}
	}
	return false
}

// runHooks 串行执行一组 hook，把每步结果记到 state 上。
// 返回 (失败的 hook 索引, error)；err != nil 表示该 hook 链失败，应短路（pre/post 路径）。
//
// dryRun 透传给所有 hook（追加 SkillDryRunArg=true）。
// 失败定义：err != nil  OR  ExecResult.Error != ""  OR  ExitCode != 0
func runHooks(ctx context.Context, parentSkill string, phase string, refs []SkillHookRef, state *chainState, dryRun bool) (int, error) {
	if len(refs) == 0 {
		return -1, nil
	}
	registry := resolveHookLookup(ctx)

	for idx, ref := range refs {
		// 循环检测：父 skill 的调用栈里已经有 ref.Skill → 拒绝
		if inSkillCallStack(ctx, ref.Skill) {
			return idx, fmt.Errorf("hook %s[%d]: 检测到循环调用 → skill %q 已在调用栈", phase, idx, ref.Skill)
		}

		target := registry.Lookup(ref.Skill)
		if target == nil {
			return idx, fmt.Errorf("hook %s[%d]: 未找到目标 skill %q", phase, idx, ref.Skill)
		}
		// 只允许 SkillTool 作为 hook 目标，避免和 bash / mcp 等非结构化工具混链
		if _, ok := target.(*SkillTool); !ok {
			return idx, fmt.Errorf("hook %s[%d]: 目标 %q 不是 SkillTool（仅允许 skill→skill 编排）", phase, idx, ref.Skill)
		}

		args, err := renderHookArgs(parentSkill, phase, idx, ref, state)
		if err != nil {
			return idx, err
		}
		if dryRun {
			args[SkillDryRunArg] = true
		}

		childCtx := pushSkillCall(ctx, ref.Skill)
		rawResult, runErr := target.Run(childCtx, args)
		stepResult := summarizeStep(phase, ref.Skill, rawResult, runErr)
		state.recordStep(ref.Skill, stepResult)

		if runErr != nil {
			return idx, fmt.Errorf("hook %s[%d] skill %q 执行错误: %w", phase, idx, ref.Skill, runErr)
		}
		if stepResult.Error != "" || stepResult.ExitCode != 0 {
			reason := stepResult.Error
			if reason == "" {
				reason = fmt.Sprintf("exit_code=%d", stepResult.ExitCode)
			}
			return idx, fmt.Errorf("hook %s[%d] skill %q 失败: %s", phase, idx, ref.Skill, reason)
		}
	}
	return -1, nil
}

// summarizeStep 把任意 Tool.Run 的返回值（生产路径下应当是 *ExecResult）拍扁成 StepResult。
func summarizeStep(phase, name string, raw any, runErr error) *StepResult {
	sr := &StepResult{Phase: phase, Skill: name}
	if runErr != nil {
		sr.Error = runErr.Error()
		return sr
	}
	if er, ok := raw.(*ExecResult); ok && er != nil {
		sr.Outputs = er.Outputs
		sr.Stdout = truncate(er.Stdout, 1024)
		sr.Stderr = truncate(er.Stderr, 1024)
		sr.Error = er.Error
		sr.ExitCode = er.ExitCode
		sr.DryRun = er.DryRun
	}
	return sr
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…(truncated)"
}

// finalizeSteps 把 chain state 转成有序的 []*StepResult 挂到主 ExecResult 上。
func finalizeSteps(state *chainState) []*StepResult {
	out := make([]*StepResult, 0, len(state.stepsOrder))
	for _, name := range state.stepsOrder {
		if name == MainStepName {
			continue // 主步骤的关键字段已经在父 ExecResult 顶层暴露，避免重复
		}
		if s, ok := state.steps[name]; ok {
			out = append(out, s)
		}
	}
	return out
}
