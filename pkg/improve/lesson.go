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

// LessonSeverity 教训严重程度，影响展示样式与是否强提示给 LLM。
type LessonSeverity string

const (
	LessonInfo     LessonSeverity = "info"     // 普通提示
	LessonWarn     LessonSeverity = "warn"     // 应该注意
	LessonCritical LessonSeverity = "critical" // 必须遵守，违反就拒绝执行
)

// LessonSource 教训来源，便于"我为啥被劝阻"溯源。
type LessonSource string

const (
	LessonSourceUser       LessonSource = "user"            // 人工 memory_write
	LessonSourceReflection LessonSource = "auto-reflection" // C 阶段 LLM 复盘起草
	LessonSourceFailure    LessonSource = "skill-failure"   // A 阶段失败直接转写
	LessonSourcePatch      LessonSource = "skill-patch"     // D 阶段补丁附带产出
)

// Lesson 一条可检索的经验/规则。
//
// 检索 key：
//   - SkillPattern：精确名 (kubectl_set_image) 或 glob (kubectl_*)；空字符串匹配所有 skill
//   - ArgsSignature：可选，强制匹配特定 args 组合（来自 A 阶段失败 outcome 的签名）
//   - ScopeProject / ScopeCluster：与 memory.Scope 一致，允许跨 cluster 共享空，prod-only 写 prod
//   - Embedding：(Trigger + Text) 的向量；NullEmbeddingClient 模式下不参与排序
type Lesson struct {
	ID             string         `json:"id"`              // sha256 prefix of (skill_pattern + args_sig + text)
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at,omitempty"`
	SkillPattern   string         `json:"skill_pattern,omitempty"`
	ArgsSignature  string         `json:"args_signature,omitempty"`
	Trigger        string         `json:"trigger,omitempty"` // 人类可读的"什么时候用"
	Text           string         `json:"text"`              // 教训本身
	Severity       LessonSeverity `json:"severity"`
	Source         LessonSource   `json:"source"`
	ScopeProject   string         `json:"scope_project,omitempty"`
	ScopeCluster   string         `json:"scope_cluster,omitempty"`
	UsageCount     int            `json:"usage_count,omitempty"` // 被 retrieval 命中的次数
	Embedding      []float32      `json:"embedding,omitempty"`
	EmbeddingModel string         `json:"embedding_model,omitempty"` // 用哪个模型算的，model 变了重算
}

// MakeID 生成稳定 ID。
func (l *Lesson) MakeID() string {
	h := sha256.Sum256([]byte(l.SkillPattern + "|" + l.ArgsSignature + "|" + l.Text))
	return hex.EncodeToString(h[:8])
}

// embeddingInput 是教训的可嵌入文本（Trigger + Text）。
// 把它单独抽出来便于增量重算（embedding model 升级时只重算这一段，不影响检索 schema）。
func (l *Lesson) embeddingInput() string {
	if l.Trigger == "" {
		return l.Text
	}
	return l.Trigger + "\n" + l.Text
}

// matchSkill 判断 lesson 是否适用于给定 skill 名。
//   - SkillPattern == ""        → 匹配所有 skill
//   - SkillPattern 不含 *       → 精确匹配
//   - SkillPattern 含 *         → glob 前/后/中匹配（kubectl_* / *_rollback / db_*_v2）
func (l *Lesson) matchSkill(skillName string) bool {
	if l.SkillPattern == "" {
		return true
	}
	if !strings.Contains(l.SkillPattern, "*") {
		return l.SkillPattern == skillName
	}
	parts := strings.Split(l.SkillPattern, "*")
	idx := 0
	for i, p := range parts {
		if p == "" {
			continue
		}
		pos := strings.Index(skillName[idx:], p)
		if pos < 0 {
			return false
		}
		// 第一段必须 prefix
		if i == 0 && pos != 0 {
			return false
		}
		idx += pos + len(p)
	}
	// 最后一段必须 suffix
	last := parts[len(parts)-1]
	if last != "" && !strings.HasSuffix(skillName, last) {
		return false
	}
	return true
}

// matchScope 判断 lesson 适用于给定 (project, cluster)。
//   - lesson.ScopeX == ""       → 不限制（全局）
//   - 否则必须与 query 完全匹配（查询里也得带这个 scope，否则视为不命中）
func (l *Lesson) matchScope(project, cluster string) bool {
	if l.ScopeProject != "" && l.ScopeProject != project {
		return false
	}
	if l.ScopeCluster != "" && l.ScopeCluster != cluster {
		return false
	}
	return true
}

// LessonStore 是一个 JSON 文件后端的 Lesson 仓库。
// 单文件简单可靠：lessons.json + 互斥锁；规模到几千条仍然够用。
type LessonStore struct {
	path     string
	mu       sync.RWMutex
	lessons  []*Lesson
	loaded   bool
	embedder EmbeddingClient // 可选；nil 时不算 embedding，retrieval 退化为关键字
}

// NewLessonStore 创建（或加载）一个 LessonStore。
// path 是 lessons.json 完整路径；目录不存在会自动创建。
// embedder 可为 nil，此时 Add/Update 不计算 embedding，Search 不做语义打分。
func NewLessonStore(path string, embedder EmbeddingClient) (*LessonStore, error) {
	if path == "" {
		return nil, fmt.Errorf("improve.NewLessonStore: empty path")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", dir, err)
	}
	s := &LessonStore{path: path, embedder: embedder}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// Path 返回底层 json 文件路径（测试 / 备份用）。
func (s *LessonStore) Path() string { return s.path }

// SetEmbedder 替换 embedding 客户端（如启动后才决定降级到 Null）。
func (s *LessonStore) SetEmbedder(e EmbeddingClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.embedder = e
}

func (s *LessonStore) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded {
		return nil
	}
	b, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		s.lessons = []*Lesson{}
		s.loaded = true
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", s.path, err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		s.lessons = []*Lesson{}
	} else if err := json.Unmarshal(b, &s.lessons); err != nil {
		return fmt.Errorf("decode %s: %w", s.path, err)
	}
	s.loaded = true
	return nil
}

func (s *LessonStore) persistLocked() error {
	tmp := s.path + ".tmp"
	b, err := json.MarshalIndent(s.lessons, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal lessons: %w", err)
	}
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return fmt.Errorf("write tmp: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}

// All 返回当前所有 lesson（按 CreatedAt 倒序）。供反思统计与展示用。
func (s *LessonStore) All() []*Lesson {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Lesson, len(s.lessons))
	copy(out, s.lessons)
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// Add 写入一条 lesson；如果同 ID 已存在则用新版覆盖（UpdatedAt 自动刷新）。
// 当 embedder 不为 nil 时，会尝试为新 lesson 算 embedding（失败不阻塞写入，仅置空）。
func (s *LessonStore) Add(ctx context.Context, l *Lesson) (*Lesson, error) {
	if l == nil {
		return nil, fmt.Errorf("Add: nil lesson")
	}
	if l.Text == "" {
		return nil, fmt.Errorf("Add: empty text")
	}
	if l.Severity == "" {
		l.Severity = LessonInfo
	}
	if l.Source == "" {
		l.Source = LessonSourceUser
	}
	if l.CreatedAt.IsZero() {
		l.CreatedAt = time.Now()
	}
	l.UpdatedAt = time.Now()
	if l.ID == "" {
		l.ID = l.MakeID()
	}

	// 算 embedding（best-effort；不阻塞写入）
	if s.embedder != nil && len(l.Embedding) == 0 {
		if vecs, err := s.embedder.Embed(ctx, []string{l.embeddingInput()}); err == nil && len(vecs) == 1 {
			l.Embedding = vecs[0]
			l.EmbeddingModel = s.embedder.Model()
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// 同 ID 替换
	replaced := false
	for i, existing := range s.lessons {
		if existing.ID == l.ID {
			l.CreatedAt = existing.CreatedAt // 保留原创建时间
			l.UsageCount = existing.UsageCount
			s.lessons[i] = l
			replaced = true
			break
		}
	}
	if !replaced {
		s.lessons = append(s.lessons, l)
	}
	if err := s.persistLocked(); err != nil {
		return nil, err
	}
	// 埋点：active lessons 数量（gauge）。replaced=true 时数量不变，但 Set 一次也无所谓
	metrics.ImproveLessonsActive.Set(float64(len(s.lessons)))
	return l, nil
}

// Delete 按 ID 删除一条 lesson。
func (s *LessonStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, l := range s.lessons {
		if l.ID == id {
			s.lessons = append(s.lessons[:i], s.lessons[i+1:]...)
			if err := s.persistLocked(); err != nil {
				return err
			}
			metrics.ImproveLessonsActive.Set(float64(len(s.lessons)))
			return nil
		}
	}
	return fmt.Errorf("Delete: id %q not found", id)
}

// SearchQuery 描述一次 lesson 检索。所有字段可选。
type SearchQuery struct {
	SkillName     string  // 当前要执行的 skill 名（用于 matchSkill）
	ArgsSignature string  // 当前 args 签名（精确匹配会被加分）
	FreeText      string  // 自由文本（embedding 时使用；空则不参与语义打分）
	Project       string  // memory scope
	Cluster       string  // memory scope
	TopK          int     // 返回前 K 条；<=0 → 5
	MinSimilarity float32 // 余弦阈值；<=0 → 不过滤
}

// SearchResult 单条命中。
type SearchResult struct {
	Lesson     *Lesson
	Similarity float32 // cosine([-1,1])；Null embedder 模式下永远为 0
	Reason     string  // 命中原因摘要（"exact args match" / "skill glob" / "scope match" 等），调试可见
}

// Search 按 SkillName + Scope 过滤候选，可选用 embedding 对 FreeText 打分，返回 TopK。
//
// 排序规则（高优先级在前）：
//  1. ArgsSignature 精确匹配 → 直接顶到前面（critical lesson 同样高优先级）
//  2. cosine 相似度（有 embedding 时）
//  3. CreatedAt 时间倒序（无 embedding 时）
//
// MinSimilarity 仅在有 embedding 时生效（避免 NullEmbedder 0 分被全过滤）。
func (s *LessonStore) Search(ctx context.Context, q SearchQuery) ([]SearchResult, error) {
	start := time.Now()
	metrics.ImproveLessonRecallSearchesTotal.Inc()
	defer func() {
		metrics.ImproveLessonRecallDuration.Observe(time.Since(start).Seconds())
	}()

	topK := q.TopK
	if topK <= 0 {
		topK = 5
	}

	s.mu.RLock()
	candidates := make([]*Lesson, 0, len(s.lessons))
	for _, l := range s.lessons {
		if q.SkillName != "" && !l.matchSkill(q.SkillName) {
			continue
		}
		if !l.matchScope(q.Project, q.Cluster) {
			continue
		}
		candidates = append(candidates, l)
	}
	s.mu.RUnlock()

	if len(candidates) == 0 {
		return nil, nil
	}

	// 算查询向量（仅当有 embedder + 有 FreeText）
	var queryVec []float32
	useEmbedding := false
	if s.embedder != nil && strings.TrimSpace(q.FreeText) != "" {
		if vecs, err := s.embedder.Embed(ctx, []string{q.FreeText}); err == nil && len(vecs) == 1 {
			queryVec = vecs[0]
			useEmbedding = true
		}
	}

	results := make([]SearchResult, 0, len(candidates))
	for _, l := range candidates {
		var sim float32
		reason := ""
		// 精确 args 签名匹配：最高加分（虚拟"+0.5"，与 cosine 兼容排序）
		if q.ArgsSignature != "" && l.ArgsSignature == q.ArgsSignature {
			sim = 1.0
			reason = "exact args_signature match"
		} else if useEmbedding && len(l.Embedding) > 0 {
			sim = Cosine(queryVec, l.Embedding)
			if q.MinSimilarity > 0 && sim < q.MinSimilarity {
				continue
			}
			reason = "semantic"
		} else {
			// 退化：按时间 + critical 加成
			reason = "fallback recency"
		}
		// critical 永远顶到很前
		if l.Severity == LessonCritical {
			sim += 1.5
			reason = strings.TrimSpace(reason + " +critical")
		}
		results = append(results, SearchResult{Lesson: l, Similarity: sim, Reason: reason})
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].Similarity != results[j].Similarity {
			return results[i].Similarity > results[j].Similarity
		}
		// tiebreak：时间倒序
		return results[i].Lesson.CreatedAt.After(results[j].Lesson.CreatedAt)
	})

	if len(results) > topK {
		results = results[:topK]
	}

	// 埋点：返回的 lesson 数（命中数分子；分母是 Searches）
	metrics.ImproveLessonRecallHitsTotal.Add(int64(len(results)))

	// 把命中计数 +1。同步完成（避免与测试 TempDir 清理 race），开销可忽略——
	// 一条 store 几千条 lesson 上限，json 重写在 ms 级别。
	if len(results) > 0 {
		s.incrementUsage(extractIDs(results))
	}

	return results, nil
}

func extractIDs(rs []SearchResult) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Lesson.ID)
	}
	return out
}

func (s *LessonStore) incrementUsage(ids []string) {
	if len(ids) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idset := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idset[id] = struct{}{}
	}
	for _, l := range s.lessons {
		if _, ok := idset[l.ID]; ok {
			l.UsageCount++
		}
	}
	_ = s.persistLocked()
}

// ReEmbedAll 用当前 embedder 重算所有 lesson 的 embedding。
// 适用于：切换 embedding 模型（model 字符串变了，旧向量与新模型不在同一空间）。
// 返回 (重算成功条数, 跳过条数, 错误)。
//
// 失败处理：单条算失败仅 klog，不阻塞其他；返回错误只在批量 Embed 全失败时发生。
// 调用方应在 store.SetEmbedder(new) 之后立即调用。
func (s *LessonStore) ReEmbedAll(ctx context.Context) (recomputed, skipped int, err error) {
	s.mu.RLock()
	emb := s.embedder
	if emb == nil || emb.Model() == "null" {
		s.mu.RUnlock()
		return 0, len(s.lessons), nil // null embedder 不需要重算
	}
	// 收集所有 input；不持有锁去做网络
	type job struct {
		idx   int
		input string
	}
	var jobs []job
	for i, l := range s.lessons {
		input := l.embeddingInput()
		if input == "" {
			continue
		}
		jobs = append(jobs, job{idx: i, input: input})
	}
	s.mu.RUnlock()

	if len(jobs) == 0 {
		return 0, 0, nil
	}
	inputs := make([]string, len(jobs))
	for k, j := range jobs {
		inputs[k] = j.input
	}
	vecs, err := emb.Embed(ctx, inputs)
	if err != nil {
		return 0, 0, fmt.Errorf("ReEmbedAll: batch embed: %w", err)
	}
	if len(vecs) != len(inputs) {
		return 0, 0, fmt.Errorf("ReEmbedAll: count mismatch got=%d want=%d", len(vecs), len(inputs))
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for k, j := range jobs {
		if j.idx >= len(s.lessons) {
			continue // 期间被删除
		}
		s.lessons[j.idx].Embedding = vecs[k]
		s.lessons[j.idx].EmbeddingModel = emb.Model()
		s.lessons[j.idx].UpdatedAt = time.Now()
		recomputed++
	}
	if err := s.persistLocked(); err != nil {
		return recomputed, len(s.lessons) - recomputed, err
	}
	return recomputed, len(s.lessons) - recomputed, nil
}

// FormatForPrompt 把搜索结果格式化成可直接拼到 system prompt 的 markdown 段。
// 空结果 → 返回空字符串（调用方按需省略整段）。
// 输出格式：
//
//	## Recalled Lessons (3)
//
//	1. [critical] 千万别 ... [trigger=...]
//	2. [warn]    根据上次的失败，... [trigger=...]
//	3. [info]    可以参考 ...
//
// 调用方负责加 header 包装（如 "RECALLED LESSONS — based on past outcomes"）。
func FormatForPrompt(results []SearchResult) string {
	if len(results) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## Recalled Lessons (%d)\n\n", len(results))
	for i, r := range results {
		l := r.Lesson
		fmt.Fprintf(&b, "%d. [%s] %s", i+1, l.Severity, strings.TrimSpace(l.Text))
		if l.Trigger != "" {
			fmt.Fprintf(&b, " *(trigger: %s)*", l.Trigger)
		}
		b.WriteString("\n")
	}
	return b.String()
}
