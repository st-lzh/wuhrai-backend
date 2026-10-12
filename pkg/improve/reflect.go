// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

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

	"github.com/st-lzh/kubelet-wuhrai/pkg/metrics"
)

// ProposedStatus 提案 lesson 在审批队列里的状态机。
type ProposedStatus string

const (
	ProposedPending  ProposedStatus = "pending"  // 等待审批
	ProposedApproved ProposedStatus = "approved" // 已批准（已写进 LessonStore）
	ProposedRejected ProposedStatus = "rejected" // 已拒绝（记录在册防重复提案）
)

// ProposedLesson 反思阶段（C）产出的 lesson 草稿，等待人工审批后转 LessonStore。
//
// 字段与 Lesson 几乎一致，多出 ProposedAt / Status / RejectReason / EvidenceOutcomes
// 用于审批阶段展示"这条 lesson 是基于哪几次失败提出的"。
type ProposedLesson struct {
	ID                string         `json:"id"`
	ProposedAt        time.Time      `json:"proposed_at"`
	Status            ProposedStatus `json:"status"`
	Source            LessonSource   `json:"source"`     // 一般是 auto-reflection
	SkillPattern      string         `json:"skill_pattern,omitempty"`
	ArgsSignature     string         `json:"args_signature,omitempty"`
	Trigger           string         `json:"trigger,omitempty"`
	Text              string         `json:"text"`
	Severity          LessonSeverity `json:"severity"`
	ScopeProject      string         `json:"scope_project,omitempty"`
	ScopeCluster      string         `json:"scope_cluster,omitempty"`
	EvidenceOutcomeIDs []string      `json:"evidence_outcome_ids,omitempty"` // 反思时引用的 outcome 时间戳串
	ApprovedAt        time.Time      `json:"approved_at,omitempty"`
	ApprovedBy        string         `json:"approved_by,omitempty"`
	RejectedAt        time.Time      `json:"rejected_at,omitempty"`
	RejectedBy        string         `json:"rejected_by,omitempty"`
	RejectReason      string         `json:"reject_reason,omitempty"`
}

// MakeID 同 Lesson.MakeID 风格：基于 SkillPattern+ArgsSignature+Text 算稳定 ID，
// 便于重复反思时去重（已提案过的同内容直接覆盖刷新 ProposedAt）。
func (p *ProposedLesson) MakeID() string {
	h := sha256.Sum256([]byte(p.SkillPattern + "|" + p.ArgsSignature + "|" + p.Text))
	return "p-" + hex.EncodeToString(h[:8])
}

// ProposedLessonStore 是 JSON 文件后端的 ProposedLesson 队列。
//
// 设计选择：单文件 + 互斥；规模到几百条上限够用（pending 多了说明审批没人理）。
// 已 approved / rejected 的提案保留，避免反思器反复重新提同一条。
type ProposedLessonStore struct {
	path    string
	mu      sync.RWMutex
	items   []*ProposedLesson
	loaded  bool
}

// NewProposedLessonStore 创建（或加载）提案队列。
func NewProposedLessonStore(path string) (*ProposedLessonStore, error) {
	if path == "" {
		return nil, fmt.Errorf("NewProposedLessonStore: empty path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, fmt.Errorf("mkdir: %w", err)
	}
	s := &ProposedLessonStore{path: path}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// Path 返回底层 json 文件路径。
func (s *ProposedLessonStore) Path() string { return s.path }

func (s *ProposedLessonStore) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded {
		return nil
	}
	b, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		s.items = []*ProposedLesson{}
		s.loaded = true
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", s.path, err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		s.items = []*ProposedLesson{}
	} else if err := json.Unmarshal(b, &s.items); err != nil {
		return fmt.Errorf("decode %s: %w", s.path, err)
	}
	s.loaded = true
	return nil
}

func (s *ProposedLessonStore) persistLocked() error {
	tmp := s.path + ".tmp"
	b, _ := json.MarshalIndent(s.items, "", "  ")
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Propose 把一条 ProposedLesson 加入队列；同 ID 已存在则按 status 决定：
//   - existing.Status == pending  → 更新内容 + 刷 ProposedAt（视作"重新反思"）
//   - existing.Status == approved → 跳过（已批准过，不再重复打扰）
//   - existing.Status == rejected → 跳过（已拒绝过，反思器应该学到教训）
//
// 返回是否真的入队（用于反思器统计 "新增 N 条 / 跳过 M 条"）。
func (s *ProposedLessonStore) Propose(p *ProposedLesson) (bool, error) {
	if p == nil || p.Text == "" {
		return false, fmt.Errorf("Propose: empty proposal")
	}
	if p.Severity == "" {
		p.Severity = LessonInfo
	}
	if p.Source == "" {
		p.Source = LessonSourceReflection
	}
	if p.ProposedAt.IsZero() {
		p.ProposedAt = time.Now()
	}
	if p.Status == "" {
		p.Status = ProposedPending
	}
	if p.ID == "" {
		p.ID = p.MakeID()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for i, existing := range s.items {
		if existing.ID == p.ID {
			if existing.Status != ProposedPending {
				return false, nil // 已 approved/rejected，不再重复
			}
			// pending → 刷
			p.ProposedAt = time.Now()
			s.items[i] = p
			err := s.persistLocked()
			if err == nil {
				s.recordProposedGaugesLocked()
			}
			return true, err
		}
	}
	s.items = append(s.items, p)
	err := s.persistLocked()
	if err == nil {
		s.recordProposedGaugesLocked()
	}
	return true, err
}

// Pending 返回所有待审批的提案，按 ProposedAt 倒序。
// recordProposedGaugesLocked 重算 3 个状态的 gauge。**须在持锁状态下调**。
// 嵌入到 Propose / Approve / Reject 末尾，让 Prometheus 看到实时积压。
func (s *ProposedLessonStore) recordProposedGaugesLocked() {
	var p, a, rj int
	for _, it := range s.items {
		switch it.Status {
		case ProposedPending:
			p++
		case ProposedApproved:
			a++
		case ProposedRejected:
			rj++
		}
	}
	metrics.ImproveProposedActive.Set(float64(p), "pending")
	metrics.ImproveProposedActive.Set(float64(a), "approved")
	metrics.ImproveProposedActive.Set(float64(rj), "rejected")
}

func (s *ProposedLessonStore) Pending() []*ProposedLesson {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*ProposedLesson, 0)
	for _, p := range s.items {
		if p.Status == ProposedPending {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProposedAt.After(out[j].ProposedAt) })
	return out
}

// All 返回所有提案（含已批准/拒绝），按 ProposedAt 倒序。
func (s *ProposedLessonStore) All() []*ProposedLesson {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*ProposedLesson, len(s.items))
	copy(out, s.items)
	sort.Slice(out, func(i, j int) bool { return out[i].ProposedAt.After(out[j].ProposedAt) })
	return out
}

// Get 按 ID 拿一个提案。
func (s *ProposedLessonStore) Get(id string) (*ProposedLesson, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.items {
		if p.ID == id {
			return p, true
		}
	}
	return nil, false
}

// Approve 把一条提案标记为 approved 并写到 lessonStore。actor 为操作人标识。
// 同时返回写入 LessonStore 后的 Lesson，便于 caller 立即展示。
//
// 错误：
//   - 提案不存在 / 非 pending → ErrNotPending
//   - LessonStore.Add 失败  → 透传
func (s *ProposedLessonStore) Approve(ctx context.Context, id, actor string, lessonStore *LessonStore) (*Lesson, error) {
	if lessonStore == nil {
		return nil, fmt.Errorf("Approve: nil lessonStore")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.items {
		if p.ID != id {
			continue
		}
		if p.Status != ProposedPending {
			return nil, fmt.Errorf("Approve: proposal %s already %s", id, p.Status)
		}
		// 释放锁去操作 LessonStore（它有自己的锁）
		s.mu.Unlock()
		lesson := &Lesson{
			SkillPattern:  p.SkillPattern,
			ArgsSignature: p.ArgsSignature,
			Trigger:       p.Trigger,
			Text:          p.Text,
			Severity:      p.Severity,
			Source:        p.Source,
			ScopeProject:  p.ScopeProject,
			ScopeCluster:  p.ScopeCluster,
		}
		added, err := lessonStore.Add(ctx, lesson)
		s.mu.Lock()
		if err != nil {
			return nil, fmt.Errorf("Approve: lesson add: %w", err)
		}
		p.Status = ProposedApproved
		p.ApprovedAt = time.Now()
		p.ApprovedBy = actor
		if err := s.persistLocked(); err != nil {
			return added, fmt.Errorf("Approve: persist queue: %w", err)
		}
		s.recordProposedGaugesLocked()
		return added, nil
	}
	return nil, fmt.Errorf("Approve: proposal %s not found", id)
}

// Reject 把一条提案标记为 rejected。reason 必填（提示反思器后续别再提）。
func (s *ProposedLessonStore) Reject(id, actor, reason string) error {
	if reason == "" {
		reason = "(no reason given)"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.items {
		if p.ID != id {
			continue
		}
		if p.Status != ProposedPending {
			return fmt.Errorf("Reject: proposal %s already %s", id, p.Status)
		}
		p.Status = ProposedRejected
		p.RejectedAt = time.Now()
		p.RejectedBy = actor
		p.RejectReason = reason
		err := s.persistLocked()
		if err == nil {
			s.recordProposedGaugesLocked()
		}
		return err
	}
	return fmt.Errorf("Reject: proposal %s not found", id)
}

// ---- Reflector ----

// Reflector 把一批 Outcome 反思成 ProposedLesson 列表。
//
// 当前实现：DeterministicReflector（无 LLM 依赖）。
// 后续可扩展：LLMReflector（调 gollm.Chat 让模型把 outcome 总结成"教训"）。
type Reflector interface {
	Reflect(ctx context.Context, outcomes []*Outcome) ([]*ProposedLesson, error)
}

// DeterministicReflector 是规则式反思器：
//   - 按 ArgsSignature 分组失败 outcome；
//   - 若同一签名失败 >= MinFailures（默认 2），输出一条 lesson 提案；
//   - 提案 Text 引用最近一次失败的 stderr 头部 + 失败次数。
//
// 优点：无 LLM 依赖，纯本地，可在离线环境跑。
// 缺点：教训文本"工程感"强，不如 LLM 概括得人话。生产建议两个 Reflector 同时跑（dedup 走 MakeID）。
type DeterministicReflector struct {
	MinFailures int // 默认 2
}

func (r *DeterministicReflector) Reflect(ctx context.Context, outcomes []*Outcome) ([]*ProposedLesson, error) {
	minFails := r.MinFailures
	if minFails <= 0 {
		minFails = 2
	}
	g := map[string][]*Outcome{}
	for _, o := range outcomes {
		if o.Status != OutcomeFailure && o.Status != OutcomeError {
			continue
		}
		g[o.ArgsSignature] = append(g[o.ArgsSignature], o)
	}
	var props []*ProposedLesson
	for sig, fails := range g {
		if len(fails) < minFails {
			continue
		}
		// 排序取最新一次
		sort.Slice(fails, func(i, j int) bool { return fails[i].Timestamp.After(fails[j].Timestamp) })
		latest := fails[0]
		stderrHead := latest.StderrTail
		if len(stderrHead) > 300 {
			stderrHead = stderrHead[:300] + "..."
		}
		text := fmt.Sprintf("skill=%s 在相同参数下已失败 %d 次（最近一次 exit=%d）。错误特征：%s",
			latest.SkillName, len(fails), latest.ExitCode, strings.TrimSpace(stderrHead))
		ids := make([]string, 0, len(fails))
		for _, f := range fails {
			ids = append(ids, f.Timestamp.UTC().Format(time.RFC3339Nano))
		}
		props = append(props, &ProposedLesson{
			SkillPattern:      latest.SkillName,
			ArgsSignature:     sig,
			Trigger:           fmt.Sprintf("args_signature=%s 累计 %d 次失败", sig, len(fails)),
			Text:              text,
			Severity:          LessonWarn,
			Source:            LessonSourceReflection,
			EvidenceOutcomeIDs: ids,
		})
	}
	return props, nil
}

// RunReflection 是端到端入口：从 Capturer 读 since 之后的 outcome，跑 Reflector，
// 把所有提案 Propose 到 ProposedLessonStore。返回 (新增数, 跳过数, 错误)。
//
// 用法示例（CLI 子命令调用）：
//
//	added, skipped, err := improve.RunReflection(ctx, cap, store, &DeterministicReflector{}, time.Now().Add(-7*24*time.Hour))
func RunReflection(ctx context.Context, cap *Capturer, store *ProposedLessonStore, reflector Reflector, since time.Time) (added, skipped int, err error) {
	if cap == nil || store == nil || reflector == nil {
		return 0, 0, fmt.Errorf("RunReflection: nil dependency")
	}
	outcomes, err := cap.ReadSince(since)
	if err != nil {
		return 0, 0, fmt.Errorf("RunReflection: read outcomes: %w", err)
	}
	props, err := reflector.Reflect(ctx, outcomes)
	if err != nil {
		return 0, 0, fmt.Errorf("RunReflection: reflect: %w", err)
	}
	for _, p := range props {
		ok, perr := store.Propose(p)
		if perr != nil {
			return added, skipped, fmt.Errorf("RunReflection: propose: %w", perr)
		}
		if ok {
			added++
		} else {
			skipped++
		}
	}
	return added, skipped, nil
}
