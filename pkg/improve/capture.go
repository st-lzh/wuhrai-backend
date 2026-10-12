// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://github.com/st-lzh/kubelet-wuhrai/blob/main/LICENSE
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.

// Package improve 实现 self-improving agent 的四阶段管线：
//
//	A. Capture  — 每次 skill 执行后，把 (skill, args_signature, exit_code, stderr_tail, status)
//	              落到本地 outcomes/YYYY-MM-DD.jsonl，同时写一条 journal 事件 action=skill.outcome。
//	B. Recall   — 执行前用 (skill, args) 检索相关 lesson，注入到 LLM prompt。
//	C. Reflect  — 定时/手动让 LLM 复盘最近 outcome，起草 lesson 提案，走审批进库。
//	D. Patch    — 同一 args_signature 连续失败 N 次时，起草 skill patch 提案。
//
// 本文件覆盖 A：Capturer + Outcome + ArgsSignature + 上下文传递。
package improve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"github.com/st-lzh/kubelet-wuhrai/pkg/metrics"
)

// OutcomeStatus 是一次 skill 执行的最终判定。
type OutcomeStatus string

const (
	OutcomeSuccess OutcomeStatus = "success" // ExitCode==0 && Error==""
	OutcomeFailure OutcomeStatus = "failure" // ExitCode!=0 (命令本身退出非零)
	OutcomeError   OutcomeStatus = "error"   // 工具/审批/渲染失败（命令未真正跑或未跑完）
	OutcomeSkipped OutcomeStatus = "skipped" // Idempotent + Check 短路
)

// 默认的输出截断阈值——保留尾部（错误一般在最后几行）。
const (
	DefaultStderrTailBytes = 2048
	DefaultStdoutTailBytes = 1024
)

// JournalActionSkillOutcome 是写入 journal 的 action 名。
// 反思阶段（C）/ 上线验收脚本可以靠这个 grep。
const JournalActionSkillOutcome = "skill.outcome"

// Outcome 是一次 skill 执行的最终结果摘要。
//
// 落地路径：
//  1. 本地 jsonl: <dir>/<UTC-YYYY-MM-DD>.jsonl 每行一条 JSON（追加，互斥写）
//  2. journal:    Action=skill.outcome 的事件（best-effort，不阻塞 jsonl）
//
// 安全说明：
//   - Args 原样保存（含 secret:// URI），但**不**包含密钥解析后的明文。
//   - StderrTail / StdoutTail 截尾，保留最后 DefaultStderrTailBytes / DefaultStdoutTailBytes 字节。
type Outcome struct {
	Timestamp     time.Time      `json:"timestamp"`
	SessionID     string         `json:"session_id,omitempty"`
	Actor         string         `json:"actor,omitempty"`
	SkillName     string         `json:"skill_name"`
	ArgsSignature string         `json:"args_signature"` // sha256-prefix of (skill+sorted args)
	Args          map[string]any `json:"args,omitempty"`
	ExitCode      int            `json:"exit_code"`
	DryRun        bool           `json:"dry_run,omitempty"`
	Skipped       bool           `json:"skipped,omitempty"`
	StderrTail    string         `json:"stderr_tail,omitempty"`
	StdoutTail    string         `json:"stdout_tail,omitempty"`
	Error         string         `json:"error,omitempty"`
	Status        OutcomeStatus  `json:"status"`
	DurationMs    int64          `json:"duration_ms,omitempty"`
}

// truncateTail 把字符串截到 max 字节，保留尾部。前面加截断标记便于阅读。
// max<=0 → 原样返回；len<=max → 原样返回。
func truncateTail(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return "...(truncated)...\n" + s[len(s)-max:]
}

// ArgsSignature 把 skill name + 排序后的参数序列化成稳定 hash（16 hex chars）。
//
// 设计选择：
//   - 值参与 hash（不是只看 key 集合）：替换镜像版本 v1.4→v1.5 应该被视为"新签名"，
//     免得"上次失败"被误伤到无关执行。
//   - dry_run 元参数不参与 hash：dry-run 和真实执行视为同一签名（dry-run 也有学习价值）。
//   - 值经 json.Marshal 规范化：避免 int(2) vs float(2.0) 产生两个签名。
func ArgsSignature(skillName string, args map[string]any) string {
	cleaned := make(map[string]any, len(args))
	for k, v := range args {
		if k == "dry_run" {
			continue
		}
		cleaned[k] = v
	}
	keys := make([]string, 0, len(cleaned))
	for k := range cleaned {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString(skillName)
	for _, k := range keys {
		b.WriteString("|")
		b.WriteString(k)
		b.WriteString("=")
		if vb, err := json.Marshal(cleaned[k]); err == nil {
			b.Write(vb)
		} else {
			b.WriteString(fmt.Sprintf("%v", cleaned[k]))
		}
	}
	h := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(h[:8])
}

// inferStatus 根据 (Skipped/Error/ExitCode) 派生 OutcomeStatus。
// 显式传入的 Status 不会被覆盖（仅当 Status=="" 时调用）。
func inferStatus(o *Outcome) OutcomeStatus {
	if o.Skipped {
		return OutcomeSkipped
	}
	if o.Error != "" {
		return OutcomeError
	}
	if o.ExitCode != 0 {
		return OutcomeFailure
	}
	return OutcomeSuccess
}

// Capturer 持有一个本地 outcomes 目录，所有 skill 执行结果按天分文件追加写。
//
// 可选挂载 LessonStore（SetLessonStore）：当 outcome 状态为 failure/error 时，
// 自动 Add(LessonFromOutcome(o))。这是 self-improving "自动闭环"——
// 第一次失败立即入库，第二次相似任务前自动被 Recall 注入到 prompt。
type Capturer struct {
	dir         string
	mu          sync.Mutex
	now         func() time.Time // 测试钩子
	lessons     *LessonStore     // 可选；非 nil 时失败 outcome 自动转 lesson
	autoPromote bool             // 默认 true；置 false 可关闭自动转写
}

// NewCapturer 创建 Capturer 并确保目录存在。dir 为空时返回错误。
func NewCapturer(dir string) (*Capturer, error) {
	if dir == "" {
		return nil, fmt.Errorf("improve.NewCapturer: empty dir")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", dir, err)
	}
	return &Capturer{dir: dir, now: time.Now, autoPromote: true}, nil
}

// SetLessonStore 挂上一个 LessonStore；失败/错误 outcome 会自动转 lesson 入库。
// 传 nil 关闭这一行为（仅做 outcomes 持久化）。
func (c *Capturer) SetLessonStore(s *LessonStore) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lessons = s
}

// SetAutoPromote 控制是否自动把失败 outcome 转写为 lesson。默认 true。
// 关掉之后失败 outcome 只进 outcomes/，需走 C 阶段反思流程才进 lesson store。
func (c *Capturer) SetAutoPromote(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.autoPromote = on
}

// Dir 返回 outcomes 持久化目录。
func (c *Capturer) Dir() string { return c.dir }

// SetNow 仅供测试使用：覆盖时间源。
func (c *Capturer) SetNow(f func() time.Time) {
	if f != nil {
		c.now = f
	}
}

// Capture 把 Outcome 写到 journal（best-effort）+ jsonl 文件（必须成功）。
//
// 调用方一般这样填字段：
//   - SkillName / Args 必填
//   - 来自 ExecResult 的字段（ExitCode / Stdout / Stderr / Skipped / DryRun / Error）有就填
//   - Actor / SessionID 由上层 context 派生
//
// 未填的字段会自动派生：
//   - Timestamp == zero → 用 c.now()
//   - Status == ""     → inferStatus(o)
//   - ArgsSignature ""  → ArgsSignature(SkillName, Args)
//   - Stdout/Stderr 超长 → 自动截尾
func (c *Capturer) Capture(ctx context.Context, o *Outcome) error {
	if o == nil {
		return fmt.Errorf("improve.Capturer.Capture: nil outcome")
	}
	if o.SkillName == "" {
		return fmt.Errorf("improve.Capturer.Capture: empty skill_name")
	}
	if o.Timestamp.IsZero() {
		o.Timestamp = c.now()
	}
	if o.Status == "" {
		o.Status = inferStatus(o)
	}
	if o.ArgsSignature == "" {
		o.ArgsSignature = ArgsSignature(o.SkillName, o.Args)
	}
	o.StderrTail = truncateTail(o.StderrTail, DefaultStderrTailBytes)
	o.StdoutTail = truncateTail(o.StdoutTail, DefaultStdoutTailBytes)

	// Journal: best-effort。即便 recorder nil 或写失败也不阻塞 jsonl 持久化。
	if rec := journal.RecorderFromContext(ctx); rec != nil {
		_ = rec.Write(ctx, &journal.Event{
			Timestamp: o.Timestamp,
			Action:    JournalActionSkillOutcome,
			Actor:     o.Actor,
			SkillName: o.SkillName,
			Payload:   o,
		})
	}

	// 持久化到本地 jsonl
	fname := o.Timestamp.UTC().Format("2006-01-02") + ".jsonl"
	path := filepath.Join(c.dir, fname)

	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	b, err := json.Marshal(o)
	if err != nil {
		return fmt.Errorf("marshal outcome: %w", err)
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	// 埋点：outcome counter（best-effort，metrics 包永远不返回 error）
	metrics.ImproveOutcomesTotal.Inc(string(o.Status), o.SkillName)

	// 自动闭环：失败/错误 outcome → 立即生成 lesson 草稿入库。
	// 注意：这里释放主锁后才操作 LessonStore（避免重入死锁）。
	// 读 c.lessons / c.autoPromote 在锁外是安全的：写入这两个字段也走 mu，且
	// 读到旧值最多导致这一次 outcome 错过自动转写——A 阶段 best-effort，不阻塞。
	if c.autoPromote && c.lessons != nil &&
		(o.Status == OutcomeFailure || o.Status == OutcomeError) {
		// 释放主锁
		c.mu.Unlock()
		draft := LessonFromOutcome(o)
		if draft != nil {
			if _, err := c.lessons.Add(ctx, draft); err != nil {
				// best-effort：写失败不冒泡
				_ = err
			}
		}
		c.mu.Lock() // 恢复，便于 defer Unlock 配对
	}
	return nil
}

// ReadSince 返回 since 之后捕获的所有 outcome，按时间升序。
// 用于反思阶段（C）+ skill auto-patcher（D）扫描历史。
//
// 实现细节：
//   - 文件名 YYYY-MM-DD.jsonl 做粗筛（跨日存留少量冗余无伤大雅）
//   - 单行解析失败不会让整批读取失败——会被静默跳过（防止脏数据卡住反思）
func (c *Capturer) ReadSince(since time.Time) ([]*Outcome, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return nil, fmt.Errorf("readdir %s: %w", c.dir, err)
	}
	var out []*Outcome
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		dayStr := strings.TrimSuffix(e.Name(), ".jsonl")
		day, err := time.Parse("2006-01-02", dayStr)
		if err != nil {
			continue
		}
		// 文件覆盖整天，加一天得到该文件可能含的最晚时间；早于 since 整天的文件跳过。
		if day.AddDate(0, 0, 1).Before(since) {
			continue
		}
		path := filepath.Join(c.dir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var o Outcome
			if err := json.Unmarshal([]byte(line), &o); err != nil {
				continue
			}
			if o.Timestamp.Before(since) {
				continue
			}
			out = append(out, &o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp.Before(out[j].Timestamp) })
	return out, nil
}

// FailuresBySignature 把已捕获的 outcome 按 ArgsSignature 分组，仅返回失败次数 >= minFail 的组。
// 失败定义：Status==failure 或 Status==error（skipped/success 不计）。
// 用于 D 阶段：检测"同一 skill+args 连续失败"模式。
func (c *Capturer) FailuresBySignature(since time.Time, minFail int) (map[string][]*Outcome, error) {
	all, err := c.ReadSince(since)
	if err != nil {
		return nil, err
	}
	g := map[string][]*Outcome{}
	for _, o := range all {
		if o.Status == OutcomeFailure || o.Status == OutcomeError {
			g[o.ArgsSignature] = append(g[o.ArgsSignature], o)
		}
	}
	for k, v := range g {
		if len(v) < minFail {
			delete(g, k)
		}
	}
	return g, nil
}

// ---- Context 传递 ----

type capturerCtxKey struct{}

// ContextWithCapturer 把 Capturer 放进 context；允许 nil（取出即 noop）。
func ContextWithCapturer(ctx context.Context, c *Capturer) context.Context {
	return context.WithValue(ctx, capturerCtxKey{}, c)
}

// CapturerFromContext 取出 Capturer；不存在返回 nil。
// 调用方应该在调用 .Capture 前 nil 检查。
func CapturerFromContext(ctx context.Context) *Capturer {
	c, _ := ctx.Value(capturerCtxKey{}).(*Capturer)
	return c
}
