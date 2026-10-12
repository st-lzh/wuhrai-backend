// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package improve

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newProposedStore(t *testing.T) *ProposedLessonStore {
	t.Helper()
	s, err := NewProposedLessonStore(filepath.Join(t.TempDir(), "proposed.json"))
	if err != nil {
		t.Fatalf("NewProposedLessonStore: %v", err)
	}
	return s
}

// ---- ProposedLessonStore basics ----

func TestProposedLessonStore_ProposeAndPersist(t *testing.T) {
	s := newProposedStore(t)
	ok, err := s.Propose(&ProposedLesson{SkillPattern: "x", Text: "lesson", Severity: LessonWarn})
	if err != nil || !ok {
		t.Fatalf("Propose: ok=%v err=%v", ok, err)
	}
	if len(s.Pending()) != 1 {
		t.Errorf("expected 1 pending, got %d", len(s.Pending()))
	}
	// reload
	s2, _ := NewProposedLessonStore(s.Path())
	if len(s2.Pending()) != 1 {
		t.Errorf("persistence broken")
	}
}

func TestProposedLessonStore_RejectsEmpty(t *testing.T) {
	s := newProposedStore(t)
	if _, err := s.Propose(nil); err == nil {
		t.Error("expected error for nil proposal")
	}
	if _, err := s.Propose(&ProposedLesson{}); err == nil {
		t.Error("expected error for empty Text")
	}
}

func TestProposedLessonStore_DuplicateDoesNotReproposeAfterApprovedOrRejected(t *testing.T) {
	s := newProposedStore(t)
	store, _ := NewLessonStore(filepath.Join(t.TempDir(), "lessons.json"), nil)

	p1 := &ProposedLesson{SkillPattern: "x", Text: "lesson", Severity: LessonWarn}
	_, _ = s.Propose(p1)
	// 批准之
	approved, err := s.Approve(context.Background(), p1.ID, "alice", store)
	if err != nil || approved == nil {
		t.Fatalf("Approve: %v / %v", err, approved)
	}
	// 重新提案同内容（同 ID）— 应当被跳过
	p2 := &ProposedLesson{SkillPattern: "x", Text: "lesson", Severity: LessonWarn}
	ok, err := s.Propose(p2)
	if err != nil || ok {
		t.Errorf("expected propose to skip approved duplicate, ok=%v err=%v", ok, err)
	}

	// 再来一条不同内容然后拒绝；同 ID 再提案应跳过
	p3 := &ProposedLesson{SkillPattern: "x", Text: "another", Severity: LessonWarn}
	_, _ = s.Propose(p3)
	if err := s.Reject(p3.ID, "alice", "bad idea"); err != nil {
		t.Fatal(err)
	}
	p4 := &ProposedLesson{SkillPattern: "x", Text: "another", Severity: LessonWarn}
	ok, _ = s.Propose(p4)
	if ok {
		t.Errorf("rejected duplicate should be skipped")
	}
}

func TestProposedLessonStore_ApproveMovesToLessonStore(t *testing.T) {
	s := newProposedStore(t)
	store, _ := NewLessonStore(filepath.Join(t.TempDir(), "lessons.json"), nil)
	p := &ProposedLesson{SkillPattern: "x", Text: "the lesson", Severity: LessonWarn}
	_, _ = s.Propose(p)

	got, err := s.Approve(context.Background(), p.ID, "alice", store)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Text != "the lesson" {
		t.Errorf("unexpected lesson: %v", got)
	}
	// 队列状态变化
	if pp, _ := s.Get(p.ID); pp == nil || pp.Status != ProposedApproved {
		t.Errorf("status should be approved, got %v", pp)
	}
	// LessonStore 已收到
	if len(store.All()) != 1 {
		t.Errorf("expected 1 lesson in store, got %d", len(store.All()))
	}
}

func TestProposedLessonStore_RejectMarksStatus(t *testing.T) {
	s := newProposedStore(t)
	p := &ProposedLesson{SkillPattern: "x", Text: "no good", Severity: LessonInfo}
	_, _ = s.Propose(p)
	if err := s.Reject(p.ID, "bob", "doesn't generalize"); err != nil {
		t.Fatal(err)
	}
	pp, _ := s.Get(p.ID)
	if pp.Status != ProposedRejected || pp.RejectReason != "doesn't generalize" {
		t.Errorf("reject bookkeeping wrong: %+v", pp)
	}
}

func TestProposedLessonStore_ApproveNonPendingErrors(t *testing.T) {
	s := newProposedStore(t)
	store, _ := NewLessonStore(filepath.Join(t.TempDir(), "lessons.json"), nil)
	p := &ProposedLesson{SkillPattern: "x", Text: "y"}
	_, _ = s.Propose(p)
	if _, err := s.Approve(context.Background(), p.ID, "a", store); err != nil {
		t.Fatal(err)
	}
	// 二次批准应失败
	if _, err := s.Approve(context.Background(), p.ID, "a", store); err == nil {
		t.Error("second approve should error")
	}
}

// ---- DeterministicReflector ----

func TestDeterministicReflector_SkipsBelowThreshold(t *testing.T) {
	r := &DeterministicReflector{MinFailures: 3}
	// 同 sig 失败 2 次 < 3 → 不提案
	o1 := &Outcome{SkillName: "x", ArgsSignature: "sig1", ExitCode: 1, Status: OutcomeFailure}
	o2 := &Outcome{SkillName: "x", ArgsSignature: "sig1", ExitCode: 1, Status: OutcomeFailure}
	props, err := r.Reflect(context.Background(), []*Outcome{o1, o2})
	if err != nil {
		t.Fatal(err)
	}
	if len(props) != 0 {
		t.Errorf("expected 0 proposals below threshold, got %d", len(props))
	}
}

func TestDeterministicReflector_EmitsAboveThreshold(t *testing.T) {
	r := &DeterministicReflector{MinFailures: 2}
	o1 := &Outcome{SkillName: "kubectl_set_image", ArgsSignature: "sig1", ExitCode: 1, StderrTail: "ImagePullBackOff", Status: OutcomeFailure}
	o2 := &Outcome{SkillName: "kubectl_set_image", ArgsSignature: "sig1", ExitCode: 1, StderrTail: "ImagePullBackOff", Status: OutcomeFailure, Timestamp: time.Now()}
	props, err := r.Reflect(context.Background(), []*Outcome{o1, o2})
	if err != nil {
		t.Fatal(err)
	}
	if len(props) != 1 {
		t.Fatalf("expected 1 proposal, got %d", len(props))
	}
	p := props[0]
	if p.SkillPattern != "kubectl_set_image" {
		t.Errorf("SkillPattern wrong: %q", p.SkillPattern)
	}
	if !strings.Contains(p.Text, "已失败 2 次") {
		t.Errorf("expected failure count in text, got %q", p.Text)
	}
	if !strings.Contains(p.Text, "ImagePullBackOff") {
		t.Errorf("expected stderr feature in text, got %q", p.Text)
	}
	if p.Severity != LessonWarn {
		t.Errorf("expected warn severity, got %q", p.Severity)
	}
	if len(p.EvidenceOutcomeIDs) != 2 {
		t.Errorf("expected 2 evidence IDs, got %d", len(p.EvidenceOutcomeIDs))
	}
}

func TestDeterministicReflector_SkipsSuccesses(t *testing.T) {
	r := &DeterministicReflector{MinFailures: 1}
	o1 := &Outcome{SkillName: "x", ArgsSignature: "s", ExitCode: 0, Status: OutcomeSuccess}
	props, _ := r.Reflect(context.Background(), []*Outcome{o1})
	if len(props) != 0 {
		t.Errorf("success should not produce proposal, got %d", len(props))
	}
}

// ---- RunReflection end-to-end ----

func TestRunReflection_EndToEnd(t *testing.T) {
	dir := t.TempDir()
	cap, _ := NewCapturer(filepath.Join(dir, "outcomes"))
	store, _ := NewProposedLessonStore(filepath.Join(dir, "proposed.json"))
	r := &DeterministicReflector{MinFailures: 2}

	// 写 3 条同 sig 失败
	for i := 0; i < 3; i++ {
		if err := cap.Capture(context.Background(), &Outcome{
			SkillName:  "kubectl_scale",
			Args:       map[string]any{"replicas": 0},
			ExitCode:   1,
			StderrTail: "Forbidden: cannot scale below minReplicas",
		}); err != nil {
			t.Fatal(err)
		}
	}

	added, skipped, err := RunReflection(context.Background(), cap, store, r, time.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if added != 1 || skipped != 0 {
		t.Errorf("expected added=1 skipped=0, got %d/%d", added, skipped)
	}
	if len(store.Pending()) != 1 {
		t.Errorf("expected 1 pending, got %d", len(store.Pending()))
	}

	// 再跑一次应该全是 skip（同 ID 已在 pending 状态，会刷新但 Propose 返回 true 因为更新了 ProposedAt）
	// 实际上 pending → pending 时 Propose 返回 true（视作刷新）—— 验证业务期望即可
	_, _, err = RunReflection(context.Background(), cap, store, r, time.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// pending 数量不变
	if len(store.Pending()) != 1 {
		t.Errorf("second reflection should not increase pending, got %d", len(store.Pending()))
	}
}

func TestRunReflection_NilArgs(t *testing.T) {
	if _, _, err := RunReflection(context.Background(), nil, nil, nil, time.Now()); err == nil {
		t.Error("expected error on nil deps")
	}
}
