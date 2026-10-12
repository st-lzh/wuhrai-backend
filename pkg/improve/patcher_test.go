// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package improve

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassifyFailure(t *testing.T) {
	cases := []struct {
		stderr string
		want   FailureCategory
	}{
		{"context deadline exceeded", FailureTimeout},
		{"ImagePullBackOff", FailureImagePull},
		{"403 Forbidden", FailurePermission},
		{"permission denied", FailurePermission},
		{"Service not found", FailureNotFound},
		{"is invalid: spec.replicas", FailureValidation},
		{"429 Too Many Requests", FailureRateLimit},
		{"connection refused", FailureNetwork},
		{"EOF reading from server", FailureNetwork},
		{"random nonsense", FailureUnknown},
	}
	for _, c := range cases {
		t.Run(c.stderr, func(t *testing.T) {
			if got := classifyFailure(c.stderr); got != c.want {
				t.Errorf("classifyFailure(%q) = %q, want %q", c.stderr, got, c.want)
			}
		})
	}
}

func TestSuggestChangesFor_NonEmpty(t *testing.T) {
	// 所有 category 都应该返回至少一条建议
	cats := []FailureCategory{
		FailureTimeout, FailureImagePull, FailurePermission, FailureNotFound,
		FailureValidation, FailureRateLimit, FailureNetwork, FailureUnknown,
	}
	for _, cat := range cats {
		got := suggestChangesFor(cat, &Outcome{})
		if len(got) == 0 {
			t.Errorf("category %q should have at least 1 suggestion", cat)
		}
		for _, s := range got {
			if s.Field == "" || s.Rationale == "" {
				t.Errorf("category %q has incomplete suggestion: %+v", cat, s)
			}
		}
	}
}

func TestPatchProposer_HappyPath(t *testing.T) {
	dir := t.TempDir()
	cap, _ := NewCapturer(filepath.Join(dir, "outcomes"))

	// 3 次同 sig 的 ImagePullBackOff
	for i := 0; i < 3; i++ {
		_ = cap.Capture(context.Background(), &Outcome{
			SkillName:  "kubectl_set_image",
			Args:       map[string]any{"image": "registry/x:v1.9"},
			ExitCode:   1,
			StderrTail: "ImagePullBackOff: image not found",
		})
	}

	proposer := &PatchProposer{MinFailures: 3, WindowDays: 7}
	props, err := proposer.Propose(context.Background(), cap)
	if err != nil {
		t.Fatal(err)
	}
	if len(props) != 1 {
		t.Fatalf("expected 1 proposal, got %d", len(props))
	}
	p := props[0]
	if p.FailureCategory != FailureImagePull {
		t.Errorf("expected ImagePull category, got %q", p.FailureCategory)
	}
	if p.FailureCount != 3 {
		t.Errorf("expected 3 failures, got %d", p.FailureCount)
	}
	if len(p.SuggestedChanges) == 0 {
		t.Error("expected suggested changes")
	}
	if !strings.Contains(p.SuggestedChanges[0].Suggestion, "Check") {
		t.Errorf("expected Check suggestion for ImagePull, got %q", p.SuggestedChanges[0].Suggestion)
	}
}

func TestPatchProposer_BelowThreshold(t *testing.T) {
	dir := t.TempDir()
	cap, _ := NewCapturer(filepath.Join(dir, "outcomes"))
	// 2 次 < threshold=3
	for i := 0; i < 2; i++ {
		_ = cap.Capture(context.Background(), &Outcome{
			SkillName: "x", ExitCode: 1, StderrTail: "x",
		})
	}
	proposer := &PatchProposer{MinFailures: 3, WindowDays: 7}
	props, _ := proposer.Propose(context.Background(), cap)
	if len(props) != 0 {
		t.Errorf("expected 0 proposals, got %d", len(props))
	}
}

func TestWriteAndReadProposals_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	patchDir := filepath.Join(dir, "patches")

	originals := []*SkillPatchProposal{
		{ID: "p1", SkillName: "kubectl_set_image", ArgsSignature: "sig1", FailureCount: 5, FailureCategory: FailureImagePull, SuggestedChanges: []SuggestedChange{{Field: "check.command", Operation: "add", Rationale: "x", Suggestion: "y"}}},
		{ID: "p2", SkillName: "helm_upgrade", ArgsSignature: "sig2", FailureCount: 3, FailureCategory: FailureTimeout, SuggestedChanges: []SuggestedChange{{Field: "executor.timeout", Operation: "increase", Rationale: "x", Suggestion: "y"}}},
	}
	if err := WriteProposals(patchDir, originals); err != nil {
		t.Fatal(err)
	}
	got, err := ReadProposals(patchDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 read back, got %d", len(got))
	}
	// 按失败次数倒序
	if got[0].FailureCount != 5 {
		t.Errorf("expected highest failure count first, got %d", got[0].FailureCount)
	}
}

func TestSanitizeFile(t *testing.T) {
	cases := map[string]string{
		"helm_upgrade":  "helm_upgrade",
		"kubectl-scale": "kubectl-scale",
		"weird/name!":   "weird_name_",
		"foo bar":       "foo_bar",
	}
	for in, want := range cases {
		if got := sanitizeFile(in); got != want {
			t.Errorf("sanitizeFile(%q) = %q, want %q", in, got, want)
		}
	}
}
