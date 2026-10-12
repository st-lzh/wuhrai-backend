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

// ---- matchSkill ----

func TestLesson_MatchSkill(t *testing.T) {
	cases := []struct {
		pattern string
		skill   string
		want    bool
	}{
		{"", "anything", true},
		{"kubectl_set_image", "kubectl_set_image", true},
		{"kubectl_set_image", "kubectl_scale", false},
		{"kubectl_*", "kubectl_set_image", true},
		{"kubectl_*", "helm_upgrade", false},
		{"*_rollback", "helm_rollback", true},
		{"*_rollback", "kubectl_scale", false},
		{"db_*_v2", "db_migrate_v2", true},
		{"db_*_v2", "db_migrate_v1", false},
	}
	for _, c := range cases {
		l := Lesson{SkillPattern: c.pattern}
		if got := l.matchSkill(c.skill); got != c.want {
			t.Errorf("pattern=%q skill=%q: want %v got %v", c.pattern, c.skill, c.want, got)
		}
	}
}

func TestLesson_MatchScope(t *testing.T) {
	cases := []struct {
		lp, lc, qp, qc string
		want           bool
	}{
		{"", "", "any", "any", true},     // 全局
		{"billing", "", "billing", "", true},
		{"billing", "", "checkout", "", false}, // 项目不匹配
		{"", "prod", "any", "prod", true},
		{"", "prod", "any", "staging", false}, // 集群不匹配
		{"billing", "prod", "billing", "prod", true},
		{"billing", "prod", "billing", "staging", false},
	}
	for _, c := range cases {
		l := Lesson{ScopeProject: c.lp, ScopeCluster: c.lc}
		if got := l.matchScope(c.qp, c.qc); got != c.want {
			t.Errorf("scope lesson(%s,%s) query(%s,%s): want %v got %v", c.lp, c.lc, c.qp, c.qc, c.want, got)
		}
	}
}

// ---- Store CRUD ----

func newTempStore(t *testing.T, embedder EmbeddingClient) *LessonStore {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lessons.json")
	s, err := NewLessonStore(path, embedder)
	if err != nil {
		t.Fatalf("NewLessonStore: %v", err)
	}
	return s
}

func TestLessonStore_AddPersistsAndAutoFills(t *testing.T) {
	s := newTempStore(t, nil)
	l, err := s.Add(context.Background(), &Lesson{
		SkillPattern: "kubectl_set_image",
		Text:         "禁止 latest tag",
	})
	if err != nil {
		t.Fatal(err)
	}
	if l.ID == "" {
		t.Error("ID should be auto-filled")
	}
	if l.Severity != LessonInfo {
		t.Errorf("severity default should be info, got %q", l.Severity)
	}
	if l.Source != LessonSourceUser {
		t.Errorf("source default should be user, got %q", l.Source)
	}
	if l.CreatedAt.IsZero() {
		t.Error("CreatedAt should be auto-filled")
	}

	// reload
	s2, _ := NewLessonStore(s.Path(), nil)
	all := s2.All()
	if len(all) != 1 || all[0].Text != "禁止 latest tag" {
		t.Errorf("persistence broken: %v", all)
	}
}

func TestLessonStore_AddSameIDReplaces(t *testing.T) {
	s := newTempStore(t, nil)
	first, _ := s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "v1"})
	// 同 SkillPattern + 同 Text → 同 ID → 应该被替换不是追加
	second, _ := s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "v1", Severity: LessonWarn})
	if first.ID != second.ID {
		t.Errorf("expected same ID, first=%s second=%s", first.ID, second.ID)
	}
	if len(s.All()) != 1 {
		t.Errorf("expected 1 lesson after replace, got %d", len(s.All()))
	}
	if s.All()[0].Severity != LessonWarn {
		t.Error("expected severity updated to warn")
	}
}

func TestLessonStore_Delete(t *testing.T) {
	s := newTempStore(t, nil)
	l, _ := s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "to-be-deleted"})
	if err := s.Delete(l.ID); err != nil {
		t.Fatal(err)
	}
	if len(s.All()) != 0 {
		t.Errorf("expected 0 after delete, got %d", len(s.All()))
	}
	if err := s.Delete("nonexistent"); err == nil {
		t.Error("expected error deleting nonexistent")
	}
}

// ---- Search ----

func TestLessonStore_Search_SkillFilter(t *testing.T) {
	s := newTempStore(t, nil)
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "kubectl_set_image", Text: "lesson A"})
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "helm_*", Text: "lesson B"})
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "", Text: "lesson C"}) // 全局

	res, err := s.Search(context.Background(), SearchQuery{SkillName: "kubectl_set_image"})
	if err != nil {
		t.Fatal(err)
	}
	// A 精确命中 + C 全局命中 = 2 条；B 不匹配
	if len(res) != 2 {
		t.Errorf("expected 2 results, got %d: %v", len(res), res)
	}
}

func TestLessonStore_Search_ArgsSignatureBoosts(t *testing.T) {
	s := newTempStore(t, nil)
	_, _ = s.Add(context.Background(), &Lesson{
		SkillPattern:  "kubectl_set_image",
		ArgsSignature: "deadbeef00000000",
		Text:          "exact-match lesson",
	})
	_, _ = s.Add(context.Background(), &Lesson{
		SkillPattern: "kubectl_set_image",
		Text:         "generic lesson",
	})
	res, err := s.Search(context.Background(), SearchQuery{
		SkillName:     "kubectl_set_image",
		ArgsSignature: "deadbeef00000000",
	})
	if err != nil || len(res) < 1 {
		t.Fatalf("Search: %v / %v", err, res)
	}
	if res[0].Lesson.Text != "exact-match lesson" {
		t.Errorf("expected exact-match lesson first, got %q", res[0].Lesson.Text)
	}
}

func TestLessonStore_Search_CriticalSortsFirst(t *testing.T) {
	s := newTempStore(t, nil)
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "info one", Severity: LessonInfo})
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "critical one", Severity: LessonCritical})
	res, _ := s.Search(context.Background(), SearchQuery{SkillName: "x"})
	if len(res) != 2 {
		t.Fatalf("want 2, got %d", len(res))
	}
	if res[0].Lesson.Severity != LessonCritical {
		t.Errorf("critical should sort first, got %q", res[0].Lesson.Severity)
	}
}

func TestLessonStore_Search_ScopeFilter(t *testing.T) {
	s := newTempStore(t, nil)
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "global"})
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "prod-only", ScopeCluster: "prod"})
	res, _ := s.Search(context.Background(), SearchQuery{SkillName: "x", Cluster: "staging"})
	if len(res) != 1 || res[0].Lesson.Text != "global" {
		t.Errorf("expected only 'global' when querying staging, got %v", res)
	}
	res2, _ := s.Search(context.Background(), SearchQuery{SkillName: "x", Cluster: "prod"})
	if len(res2) != 2 {
		t.Errorf("expected 2 (global+prod-only) when querying prod, got %d", len(res2))
	}
}

func TestLessonStore_Search_TopK(t *testing.T) {
	s := newTempStore(t, nil)
	for i := 0; i < 10; i++ {
		_, _ = s.Add(context.Background(), &Lesson{
			SkillPattern: "x",
			Text:         "lesson " + string(rune('a'+i)), // 不同 Text → 不同 ID
		})
	}
	res, _ := s.Search(context.Background(), SearchQuery{SkillName: "x", TopK: 3})
	if len(res) != 3 {
		t.Errorf("expected TopK=3, got %d", len(res))
	}
}

// ---- Embedding integration ----

// fakeEmbedder 给每个文本配一个可控向量，便于断言排序
type fakeEmbedder struct {
	mapping map[string][]float32
}

func (e *fakeEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		if v, ok := e.mapping[t]; ok {
			out[i] = v
		} else {
			out[i] = []float32{0, 0, 0}
		}
	}
	return out, nil
}
func (e *fakeEmbedder) Model() string { return "fake" }

func TestLessonStore_Search_EmbeddingRanksBySimilarity(t *testing.T) {
	emb := &fakeEmbedder{
		mapping: map[string][]float32{
			"k8s ImagePullBackOff":     {1, 0, 0},
			"latest tag bad":           {0.9, 0.1, 0}, // 与查询高度相似
			"helm rollback timeout":    {0, 1, 0},     // 不相关
			"completely unrelated lol": {0, 0, 1},
		},
	}
	s := newTempStore(t, emb)
	// 不设 Trigger：embeddingInput() == Text，能命中 fakeEmbedder 的 mapping
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "latest tag bad"})
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "helm rollback timeout"})
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "completely unrelated lol"})

	res, err := s.Search(context.Background(), SearchQuery{SkillName: "x", FreeText: "k8s ImagePullBackOff", TopK: 3})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Lesson.Text != "latest tag bad" {
		t.Errorf("expected 'latest tag bad' first, got order: %v", lessonTexts(res))
	}
}

func lessonTexts(rs []SearchResult) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Lesson.Text)
	}
	return out
}

// ---- FormatForPrompt ----

func TestFormatForPrompt_Empty(t *testing.T) {
	if got := FormatForPrompt(nil); got != "" {
		t.Errorf("expected empty for nil, got %q", got)
	}
}

func TestFormatForPrompt_RendersOrder(t *testing.T) {
	results := []SearchResult{
		{Lesson: &Lesson{Severity: LessonCritical, Text: "never X", Trigger: "after deploy"}},
		{Lesson: &Lesson{Severity: LessonWarn, Text: "be careful with Y"}},
	}
	got := FormatForPrompt(results)
	if !strings.Contains(got, "Recalled Lessons (2)") {
		t.Errorf("expected header with count, got:\n%s", got)
	}
	if !strings.Contains(got, "[critical]") {
		t.Errorf("expected severity label, got:\n%s", got)
	}
	if !strings.Contains(got, "(trigger: after deploy)") {
		t.Errorf("expected trigger annotation, got:\n%s", got)
	}
}

// ---- Usage counter ----

// ---- ReEmbedAll ----

func TestLessonStore_ReEmbedAll_NullEmbedderSkips(t *testing.T) {
	s := newTempStore(t, nil)
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "any"})
	rec, skip, err := s.ReEmbedAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rec != 0 || skip != 1 {
		t.Errorf("null embedder: expected rec=0 skip=1, got rec=%d skip=%d", rec, skip)
	}
}

func TestLessonStore_ReEmbedAll_HappyPath(t *testing.T) {
	emb := &fakeEmbedder{mapping: map[string][]float32{
		"alpha": {1, 0, 0},
		"beta":  {0, 1, 0},
	}}
	s := newTempStore(t, emb)
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "alpha"})
	_, _ = s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "beta"})
	// 模拟换模型：换成新 embedder 后旧 embedding 失效
	emb2 := &fakeEmbedder{mapping: map[string][]float32{
		"alpha": {0.5, 0.5, 0},
		"beta":  {0.1, 0.9, 0},
	}}
	s.SetEmbedder(emb2)
	rec, _, err := s.ReEmbedAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rec != 2 {
		t.Errorf("expected rec=2, got %d", rec)
	}
	for _, l := range s.All() {
		if l.EmbeddingModel != "fake" {
			t.Errorf("expected model=fake after re-embed, got %q", l.EmbeddingModel)
		}
	}
	// 第一条 embedding 已变（从 {1,0,0} 变成 {0.5,0.5,0}）
	for _, l := range s.All() {
		if l.Text == "alpha" && l.Embedding[0] != 0.5 {
			t.Errorf("expected embedding[0]=0.5 after re-embed, got %v", l.Embedding)
		}
	}
}

func TestLessonStore_UsageIncrementsSync(t *testing.T) {
	s := newTempStore(t, nil)
	l, _ := s.Add(context.Background(), &Lesson{SkillPattern: "x", Text: "tracked"})
	for i := 0; i < 3; i++ {
		_, _ = s.Search(context.Background(), SearchQuery{SkillName: "x"})
	}
	if got := s.All()[0].UsageCount; got != 3 {
		t.Errorf("expected UsageCount=3 for %s, got %d", l.ID, got)
	}
}
