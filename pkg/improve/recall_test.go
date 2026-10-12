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

func TestRecallForSkill_NilStore(t *testing.T) {
	if got := RecallForSkill(context.Background(), nil, "x", nil, "", "", "", DefaultRecallOptions()); got != "" {
		t.Errorf("nil store should return empty, got %q", got)
	}
}

func TestRecallForSkill_NoMatch(t *testing.T) {
	s, _ := NewLessonStore(filepath.Join(t.TempDir(), "lessons.json"), nil)
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "helm_upgrade", Text: "irrelevant"})
	got := RecallForSkill(context.Background(), s, "kubectl_set_image", nil, "", "", "", DefaultRecallOptions())
	if got != "" {
		t.Errorf("no match should return empty, got %q", got)
	}
}

func TestRecallForSkill_RendersHeader(t *testing.T) {
	s, _ := NewLessonStore(filepath.Join(t.TempDir(), "lessons.json"), nil)
	_, _ = s.Add(context.Background(), &Lesson{
		SkillPattern: "kubectl_set_image",
		Text:         "禁止 latest tag",
		Severity:     LessonCritical,
	})
	got := RecallForSkill(context.Background(), s, "kubectl_set_image", nil, "", "", "", DefaultRecallOptions())
	if !strings.Contains(got, "Recalled Lessons (1)") {
		t.Errorf("expected formatted block, got:\n%s", got)
	}
	if !strings.Contains(got, "[critical]") {
		t.Errorf("expected severity, got:\n%s", got)
	}
}

func TestLessonFromOutcome_NilSafe(t *testing.T) {
	if got := LessonFromOutcome(nil); got != nil {
		t.Errorf("nil outcome should give nil lesson, got %v", got)
	}
}

func TestLessonFromOutcome_FillsCoreFields(t *testing.T) {
	o := &Outcome{
		Timestamp:     time.Now(),
		SkillName:     "kubectl_set_image",
		ArgsSignature: "deadbeef00000000",
		ExitCode:      1,
		StderrTail:    "ImagePullBackOff: registry.example.com/x:v1.9 not found",
		Status:        OutcomeFailure,
	}
	l := LessonFromOutcome(o)
	if l == nil {
		t.Fatal("expected non-nil lesson")
	}
	if l.SkillPattern != "kubectl_set_image" {
		t.Errorf("SkillPattern=%q", l.SkillPattern)
	}
	if l.ArgsSignature != "deadbeef00000000" {
		t.Errorf("ArgsSignature=%q", l.ArgsSignature)
	}
	if l.Severity != LessonWarn {
		t.Errorf("expected warn severity, got %q", l.Severity)
	}
	if l.Source != LessonSourceFailure {
		t.Errorf("expected skill-failure source, got %q", l.Source)
	}
	if !strings.Contains(l.Text, "ImagePullBackOff") {
		t.Errorf("expected stderr in text, got %q", l.Text)
	}
	if !strings.Contains(l.Trigger, "deadbeef") {
		t.Errorf("expected sig in trigger, got %q", l.Trigger)
	}
}

func TestLessonFromOutcome_LongStderrTruncates(t *testing.T) {
	huge := strings.Repeat("X", 2000)
	o := &Outcome{
		SkillName:  "s",
		StderrTail: huge,
		ExitCode:   1,
	}
	l := LessonFromOutcome(o)
	if !strings.Contains(l.Text, "...") {
		t.Errorf("expected truncation marker for long stderr, got %q", l.Text)
	}
	if len(l.Text) > 700 {
		t.Errorf("expected lesson text bounded, got len=%d", len(l.Text))
	}
}
