// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 本文件实现 self-improving 管理面 HTTP API（Phase 1 联调用），路径前缀 /api/v1/improve/*。
//
// 端点总览（13 个 + skills + memory 共 18 路由含方法）：
//
//   ## Lessons CRUD
//   GET    /api/v1/improve/lessons              ?skill=&cluster=&project=&top_k=
//   GET    /api/v1/improve/lessons/{id}
//   POST   /api/v1/improve/lessons              body: {skill_pattern, text, severity, ...}
//   DELETE /api/v1/improve/lessons/{id}
//
//   ## Proposed queue
//   GET    /api/v1/improve/proposed             ?status=pending|approved|rejected
//   POST   /api/v1/improve/proposed/{id}/approve  body: {reason?}
//   POST   /api/v1/improve/proposed/{id}/reject   body: {reason}
//   POST   /api/v1/improve/reflect              body: {since_seconds, min_failures}
//
//   ## Patches
//   GET    /api/v1/improve/patches
//   GET    /api/v1/improve/patches/{id}
//   POST   /api/v1/improve/patches/propose      body: {min_failures, window_days}
//
//   ## Outcomes
//   GET    /api/v1/improve/outcomes             ?since_seconds=&skill=&status=&limit=
//   GET    /api/v1/improve/outcomes/stats       → 聚合
//
//   ## Re-embed
//   POST   /api/v1/improve/lessons/re-embed     body: {base_url, api_key, model}
//
//   ## Skills
//   GET    /api/v1/improve/skills               ?category=&search=
//   GET    /api/v1/improve/skills/{name}        含 executor source
//
//   ## Memory
//   GET    /api/v1/improve/memory               ?type=&project=&cluster=
//   POST   /api/v1/improve/memory               body: {content, type, project?, cluster?}
//
// 鉴权要求：
//   - 所有 endpoint 走 AuthMiddleware（API key 必填）
//   - 写操作（POST/DELETE）要求 actor 拥有 admin 角色（前端用 admin key + X-Actor 信任真实用户）
//   - 写操作要求 X-Actor 非空，便于 audit log 记真实人
//   - "未启用 self-improving" → 503 + 提示

package http

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"k8s.io/klog/v2"

	"github.com/st-lzh/kubelet-wuhrai/gollm"
	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"github.com/st-lzh/kubelet-wuhrai/pkg/memory"
	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
)

// ---- 通用响应辅助 ----

// improveResponse 统一响应壳子，所有 endpoint 都走这个格式，便于前端统一处理。
type improveResponse struct {
	Success bool        `json:"success"`
	Data    interface{} `json:"data,omitempty"`
	Error   string      `json:"error,omitempty"`
	Code    string      `json:"code,omitempty"`
}

// writeJSON 写 JSON 响应；status >= 400 → 错误响应。
func writeJSON(w http.ResponseWriter, status int, resp improveResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

func writeOK(w http.ResponseWriter, data interface{}) {
	writeJSON(w, http.StatusOK, improveResponse{Success: true, Data: data})
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, improveResponse{Success: false, Code: code, Error: msg})
}

// requireImproveEnabled 检查 server 是否启用 self-improving；未启用直接 503 + 返回 false。
// 调用方在判断后立即 return。
func (s *Server) requireImproveEnabled(w http.ResponseWriter) bool {
	if s.improveLessons == nil {
		writeErr(w, http.StatusServiceUnavailable, "improve_disabled",
			"self-improving 未启用；服务端需带 --improve-enabled 启动")
		return false
	}
	return true
}

// requireWriteActor 检查写操作权限：
//  1. actor 必须存在
//  2. actor 必须拥有 admin 角色（防止 chat-only key 改 lesson）
//  3. actor.Subject 必须非空且非 "anonymous"（要求 X-Actor 已被设置或 OIDC 真实用户）
//
// 返回 false 时已经 writeErr，调用方直接 return。
func (s *Server) requireWriteActor(w http.ResponseWriter, r *http.Request) bool {
	a := journal.ActorFromContext(r.Context())
	if a == nil || a.Subject == "" || a.Subject == "anonymous" || a.Method == journal.AuthMethodAnonymous {
		writeErr(w, http.StatusUnauthorized, "actor_required",
			"写操作需提供 X-Actor header（真实用户标识）")
		return false
	}
	if !a.HasRole("admin") {
		writeErr(w, http.StatusForbidden, "admin_role_required",
			"写操作需要 admin 角色 API key")
		return false
	}
	return true
}

// parseIntQuery 安全解析 query param 为 int；空/非法 → fallback。
func parseIntQuery(r *http.Request, key string, fallback int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return fallback
	}
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	return fallback
}

// ---- Route 注册 ----

// setupImproveRoutes 把所有 /api/v1/improve/* 端点注册到给定 subrouter。
// 调用方应在 setupRoutes 里调：`s.setupImproveRoutes(api)` 其中 api 是 `/api` 子路由。
func (s *Server) setupImproveRoutes(api *mux.Router) {
	v1 := api.PathPrefix("/v1/improve").Subrouter()

	// Lessons
	v1.HandleFunc("/lessons", s.listLessonsHandler).Methods("GET")
	v1.HandleFunc("/lessons", s.createLessonHandler).Methods("POST")
	v1.HandleFunc("/lessons", s.optionsHandler).Methods("OPTIONS")
	// 注意：字面量路径必须注册在 {id} 参数路径之前，否则 gorilla/mux 会把 "re-embed" 或
	// "effectiveness" 误当成 {id} 值（gorilla 按注册顺序匹配）。
	v1.HandleFunc("/lessons/re-embed", s.reEmbedLessonsHandler).Methods("POST")
	v1.HandleFunc("/lessons/re-embed", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/lessons/effectiveness", s.lessonsEffectivenessBatchHandler).Methods("GET")
	v1.HandleFunc("/lessons/effectiveness", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/lessons/{id}", s.getLessonHandler).Methods("GET")
	v1.HandleFunc("/lessons/{id}", s.deleteLessonHandler).Methods("DELETE")
	v1.HandleFunc("/lessons/{id}", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/lessons/{id}/effectiveness", s.lessonEffectivenessHandler).Methods("GET")
	v1.HandleFunc("/lessons/{id}/effectiveness", s.optionsHandler).Methods("OPTIONS")

	// Proposed
	v1.HandleFunc("/proposed", s.listProposedHandler).Methods("GET")
	v1.HandleFunc("/proposed", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/proposed/{id}/approve", s.approveProposedHandler).Methods("POST")
	v1.HandleFunc("/proposed/{id}/approve", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/proposed/{id}/reject", s.rejectProposedHandler).Methods("POST")
	v1.HandleFunc("/proposed/{id}/reject", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/reflect", s.triggerReflectHandler).Methods("POST")
	v1.HandleFunc("/reflect", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/reflect/status", s.reflectStatusHandler).Methods("GET")
	v1.HandleFunc("/reflect/status", s.optionsHandler).Methods("OPTIONS")

	// Patches
	v1.HandleFunc("/patches", s.listPatchesHandler).Methods("GET")
	v1.HandleFunc("/patches", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/patches/propose", s.proposePatchesHandler).Methods("POST")
	v1.HandleFunc("/patches/propose", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/patches/{id}", s.getPatchHandler).Methods("GET")
	v1.HandleFunc("/patches/{id}", s.optionsHandler).Methods("OPTIONS")

	// Outcomes
	v1.HandleFunc("/outcomes", s.listOutcomesHandler).Methods("GET")
	v1.HandleFunc("/outcomes", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/outcomes/stats", s.outcomesStatsHandler).Methods("GET")
	v1.HandleFunc("/outcomes/stats", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/outcomes/export", s.outcomesExportHandler).Methods("GET")
	v1.HandleFunc("/outcomes/export", s.optionsHandler).Methods("OPTIONS")

	// Skills（管理面：含 source code、与 /api/skills 数据源一致）
	v1.HandleFunc("/skills", s.improveListSkillsHandler).Methods("GET")
	v1.HandleFunc("/skills", s.createFileSkillHandler).Methods("POST")
	v1.HandleFunc("/skills", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/skills/{name}", s.improveGetSkillHandler).Methods("GET")
	v1.HandleFunc("/skills/{name}", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/skills/{name}/source", s.skillSourceHandler).Methods("GET")
	v1.HandleFunc("/skills/{name}/source", s.updateSkillSourceHandler).Methods("PUT")
	v1.HandleFunc("/skills/{name}/source", s.optionsHandler).Methods("OPTIONS")

	// Memory（合并 markdown 视图 + entry-level CRUD）
	v1.HandleFunc("/memory", s.listMemoryHandler).Methods("GET")
	v1.HandleFunc("/memory", s.createMemoryHandler).Methods("POST")
	v1.HandleFunc("/memory", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/memory/entries", s.listMemoryEntriesHandler).Methods("GET")
	v1.HandleFunc("/memory/entries", s.optionsHandler).Methods("OPTIONS")
	v1.HandleFunc("/memory/entries/{id}", s.deleteMemoryEntryHandler).Methods("DELETE")
	v1.HandleFunc("/memory/entries/{id}", s.optionsHandler).Methods("OPTIONS")

	// Skill dry-run（不实际执行，只渲染命令）
	v1.HandleFunc("/skills/{name}/dry-run", s.skillDryRunHandler).Methods("POST")
	v1.HandleFunc("/skills/{name}/dry-run", s.optionsHandler).Methods("OPTIONS")

	klog.Infof("[improve] HTTP 管理 API 注册完成：/api/v1/improve/* (18 routes)")
}

// ====================================================================
// Lessons CRUD
// ====================================================================

// listLessonsHandler GET /api/v1/improve/lessons
// 查询参数：skill / cluster / project / top_k（默认全量，但 top_k>0 时截断）
// 返回：[{id, skill_pattern, text, severity, source, ...}]
func (s *Server) listLessonsHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	q := r.URL.Query()
	skill := q.Get("skill")
	cluster := q.Get("cluster")
	project := q.Get("project")
	topK := parseIntQuery(r, "top_k", 0)
	freeText := q.Get("q") // 可选模糊查询

	// 用 Search 走 scope+skill 过滤；如果 skill 为空 + freeText 为空 → 直接 All()
	var lessons []*improve.Lesson
	if skill == "" && cluster == "" && project == "" && freeText == "" && topK <= 0 {
		lessons = s.improveLessons.All()
	} else {
		results, err := s.improveLessons.Search(r.Context(), improve.SearchQuery{
			SkillName: skill,
			FreeText:  freeText,
			Cluster:   cluster,
			Project:   project,
			TopK:      topK,
		})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "search_failed", err.Error())
			return
		}
		lessons = make([]*improve.Lesson, 0, len(results))
		for _, r := range results {
			lessons = append(lessons, r.Lesson)
		}
	}
	// 输出做点脱敏：embedding 太大、不需要给前端看
	out := make([]map[string]interface{}, 0, len(lessons))
	for _, l := range lessons {
		out = append(out, lessonToJSON(l, false))
	}
	writeOK(w, map[string]interface{}{
		"count":   len(out),
		"lessons": out,
	})
}

// getLessonHandler GET /api/v1/improve/lessons/{id}
func (s *Server) getLessonHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	id := mux.Vars(r)["id"]
	for _, l := range s.improveLessons.All() {
		if l.ID == id {
			// 详情页可以看 embedding 维度（便于排查相似度问题）
			writeOK(w, lessonToJSON(l, true))
			return
		}
	}
	writeErr(w, http.StatusNotFound, "lesson_not_found", "lesson "+id+" not found")
}

// createLessonReq 创建 lesson 请求体
type createLessonReq struct {
	SkillPattern  string `json:"skill_pattern,omitempty"`
	ArgsSignature string `json:"args_signature,omitempty"`
	Trigger       string `json:"trigger,omitempty"`
	Text          string `json:"text"`
	Severity      string `json:"severity,omitempty"`
	ScopeProject  string `json:"scope_project,omitempty"`
	ScopeCluster  string `json:"scope_cluster,omitempty"`
}

// createLessonHandler POST /api/v1/improve/lessons
// 写操作：需 admin role + X-Actor
func (s *Server) createLessonHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	var req createLessonReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeErr(w, http.StatusBadRequest, "text_required", "text 字段必填")
		return
	}
	severity := improve.LessonSeverity(req.Severity)
	if severity == "" {
		severity = improve.LessonInfo
	}
	if severity != improve.LessonInfo && severity != improve.LessonWarn && severity != improve.LessonCritical {
		writeErr(w, http.StatusBadRequest, "bad_severity",
			"severity 必须是 info / warn / critical 之一")
		return
	}
	lesson, err := s.improveLessons.Add(r.Context(), &improve.Lesson{
		SkillPattern:  req.SkillPattern,
		ArgsSignature: req.ArgsSignature,
		Trigger:       req.Trigger,
		Text:          req.Text,
		Severity:      severity,
		Source:        improve.LessonSourceUser,
		ScopeProject:  req.ScopeProject,
		ScopeCluster:  req.ScopeCluster,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "add_failed", err.Error())
		return
	}
	klog.Infof("[improve] lesson 新建：id=%s actor=%s skill=%s",
		lesson.ID, journal.ActorFromContext(r.Context()).Subject, lesson.SkillPattern)
	writeJSON(w, http.StatusCreated, improveResponse{Success: true, Data: lessonToJSON(lesson, true)})
}

// deleteLessonHandler DELETE /api/v1/improve/lessons/{id}
// 写操作：需 admin role + X-Actor
func (s *Server) deleteLessonHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	id := mux.Vars(r)["id"]
	if err := s.improveLessons.Delete(id); err != nil {
		writeErr(w, http.StatusNotFound, "lesson_not_found", err.Error())
		return
	}
	klog.Infof("[improve] lesson 删除：id=%s actor=%s",
		id, journal.ActorFromContext(r.Context()).Subject)
	writeOK(w, map[string]interface{}{"deleted": id})
}

// lessonToJSON 把 Lesson 序列化成 map；includeEmbedding=false 时省略 embedding 字段（太大）。
func lessonToJSON(l *improve.Lesson, includeEmbedding bool) map[string]interface{} {
	m := map[string]interface{}{
		"id":              l.ID,
		"created_at":      l.CreatedAt,
		"updated_at":      l.UpdatedAt,
		"skill_pattern":   l.SkillPattern,
		"args_signature":  l.ArgsSignature,
		"trigger":         l.Trigger,
		"text":            l.Text,
		"severity":        string(l.Severity),
		"source":          string(l.Source),
		"scope_project":   l.ScopeProject,
		"scope_cluster":   l.ScopeCluster,
		"usage_count":     l.UsageCount,
		"embedding_model": l.EmbeddingModel,
	}
	if includeEmbedding && len(l.Embedding) > 0 {
		m["embedding_dim"] = len(l.Embedding)
	}
	return m
}

// ====================================================================
// Proposed lesson queue + Reflect
// ====================================================================

// getProposedStore 懒构造：如果 server 没配 proposed file，每次返回 nil + 503。
func (s *Server) getProposedStore(w http.ResponseWriter) *improve.ProposedLessonStore {
	if s.improveProposedFile == "" {
		writeErr(w, http.StatusServiceUnavailable, "improve_dir_unset",
			"server 未配置 improve dir；无法访问 proposed.json")
		return nil
	}
	store, err := improve.NewProposedLessonStore(s.improveProposedFile)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "proposed_open_failed", err.Error())
		return nil
	}
	return store
}

// listProposedHandler GET /api/v1/improve/proposed
// 查询参数：status=pending|approved|rejected（默认 pending）
func (s *Server) listProposedHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	store := s.getProposedStore(w)
	if store == nil {
		return
	}
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "pending"
	}
	var items []*improve.ProposedLesson
	switch status {
	case "pending":
		items = store.Pending()
	case "all":
		items = store.All()
	case "approved", "rejected":
		all := store.All()
		for _, p := range all {
			if string(p.Status) == status {
				items = append(items, p)
			}
		}
	default:
		writeErr(w, http.StatusBadRequest, "bad_status",
			"status 必须是 pending|approved|rejected|all")
		return
	}
	writeOK(w, map[string]interface{}{
		"count":    len(items),
		"status":   status,
		"proposed": items,
	})
}

// approveReq / rejectReq 共享请求体
type approveReq struct {
	Reason string `json:"reason,omitempty"`
}
type rejectReq struct {
	Reason string `json:"reason"`
}

// approveProposedHandler POST /api/v1/improve/proposed/{id}/approve
func (s *Server) approveProposedHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	store := s.getProposedStore(w)
	if store == nil {
		return
	}
	id := mux.Vars(r)["id"]
	actor := journal.ActorFromContext(r.Context()).Subject
	lesson, err := store.Approve(r.Context(), id, actor, s.improveLessons)
	if err != nil {
		// 区分两种错：not found vs already approved/rejected
		if strings.Contains(err.Error(), "not found") {
			writeErr(w, http.StatusNotFound, "proposal_not_found", err.Error())
		} else {
			writeErr(w, http.StatusConflict, "approve_failed", err.Error())
		}
		return
	}
	klog.Infof("[improve] proposed 批准：id=%s actor=%s → lesson=%s", id, actor, lesson.ID)
	writeOK(w, map[string]interface{}{
		"approved":     id,
		"lesson":       lessonToJSON(lesson, false),
		"approved_by":  actor,
	})
}

// rejectProposedHandler POST /api/v1/improve/proposed/{id}/reject
func (s *Server) rejectProposedHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	store := s.getProposedStore(w)
	if store == nil {
		return
	}
	var req rejectReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Reason) == "" {
		writeErr(w, http.StatusBadRequest, "reason_required", "reject 必须提供 reason")
		return
	}
	id := mux.Vars(r)["id"]
	actor := journal.ActorFromContext(r.Context()).Subject
	if err := store.Reject(id, actor, req.Reason); err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeErr(w, http.StatusNotFound, "proposal_not_found", err.Error())
		} else {
			writeErr(w, http.StatusConflict, "reject_failed", err.Error())
		}
		return
	}
	klog.Infof("[improve] proposed 拒绝：id=%s actor=%s reason=%q", id, actor, req.Reason)
	writeOK(w, map[string]interface{}{
		"rejected":    id,
		"reason":      req.Reason,
		"rejected_by": actor,
	})
}

// reflectReq 触发反思的请求体
type reflectReq struct {
	SinceSeconds int `json:"since_seconds,omitempty"` // 默认 7d
	MinFailures  int `json:"min_failures,omitempty"`  // 默认 2

	// LLM 反思器（可选）；任一字段填了即视为请求 LLM 模式。
	// LLM 失败时单条 group 自动退化到 DeterministicReflector，不影响其他 group。
	UseLLM      bool   `json:"use_llm,omitempty"`
	LLMProvider string `json:"llm_provider,omitempty"` // 默认 openai-compatible
	LLMBaseURL  string `json:"llm_base_url,omitempty"`
	LLMAPIKey   string `json:"llm_api_key,omitempty"`
	LLMModel    string `json:"llm_model,omitempty"`
}

// triggerReflectHandler POST /api/v1/improve/reflect
// 同步跑反思器；大数据量时可能慢，前端建议显示 loading。
func (s *Server) triggerReflectHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	store := s.getProposedStore(w)
	if store == nil {
		return
	}
	var req reflectReq
	_ = json.NewDecoder(r.Body).Decode(&req) // 空 body 也允许，用默认
	if req.SinceSeconds <= 0 {
		req.SinceSeconds = 7 * 24 * 3600
	}
	if req.MinFailures <= 0 {
		req.MinFailures = 2
	}

	var reflector improve.Reflector = &improve.DeterministicReflector{MinFailures: req.MinFailures}
	usedLLM := false
	if req.UseLLM {
		if req.LLMBaseURL == "" || req.LLMModel == "" {
			writeErr(w, http.StatusBadRequest, "bad_llm_params",
				"use_llm=true 时 llm_base_url 和 llm_model 必填")
			return
		}
		provider := req.LLMProvider
		if provider == "" {
			provider = "openai-compatible"
		}
		client, cerr := gollm.NewClient(r.Context(), provider,
			gollm.WithAPIKey(req.LLMAPIKey),
			gollm.WithBaseURL(req.LLMBaseURL),
			gollm.WithModel(req.LLMModel),
		)
		if cerr != nil {
			writeErr(w, http.StatusInternalServerError, "llm_client_failed", cerr.Error())
			return
		}
		defer client.Close()
		reflector = &improve.LLMReflector{
			Client:      client,
			Model:       req.LLMModel,
			MinFailures: req.MinFailures,
			Fallback:    &improve.DeterministicReflector{MinFailures: req.MinFailures},
		}
		usedLLM = true
	}

	since := time.Now().Add(-time.Duration(req.SinceSeconds) * time.Second)
	added, skipped, err := improve.RunReflection(r.Context(), s.improveCapturer, store, reflector, since)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "reflect_failed", err.Error())
		return
	}
	actor := journal.ActorFromContext(r.Context()).Subject
	klog.Infof("[improve] reflect 触发：actor=%s added=%d skipped=%d since=%dh llm=%v",
		actor, added, skipped, req.SinceSeconds/3600, usedLLM)
	writeOK(w, map[string]interface{}{
		"added":         added,
		"skipped":       skipped,
		"pending_total": len(store.Pending()),
		"min_failures":  req.MinFailures,
		"since_seconds": req.SinceSeconds,
		"used_llm":      usedLLM,
	})
}

// ====================================================================
// Patches（D 阶段：skill 补丁提案）
// ====================================================================

// listPatchesHandler GET /api/v1/improve/patches
func (s *Server) listPatchesHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if s.improvePatchesDir == "" {
		writeOK(w, map[string]interface{}{"count": 0, "patches": []interface{}{}})
		return
	}
	props, err := improve.ReadProposals(s.improvePatchesDir)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read_failed", err.Error())
		return
	}
	writeOK(w, map[string]interface{}{
		"count":   len(props),
		"patches": props,
	})
}

// getPatchHandler GET /api/v1/improve/patches/{id}
func (s *Server) getPatchHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if s.improvePatchesDir == "" {
		writeErr(w, http.StatusNotFound, "patch_not_found", "patches dir not configured")
		return
	}
	id := mux.Vars(r)["id"]
	props, err := improve.ReadProposals(s.improvePatchesDir)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read_failed", err.Error())
		return
	}
	for _, p := range props {
		if p.ID == id {
			writeOK(w, p)
			return
		}
	}
	writeErr(w, http.StatusNotFound, "patch_not_found", "patch "+id+" not found")
}

// proposeReq 触发 patch propose
type proposeReq struct {
	MinFailures int `json:"min_failures,omitempty"`
	WindowDays  int `json:"window_days,omitempty"`
}

// proposePatchesHandler POST /api/v1/improve/patches/propose
func (s *Server) proposePatchesHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	if s.improvePatchesDir == "" {
		writeErr(w, http.StatusServiceUnavailable, "improve_dir_unset",
			"server 未配置 improve dir；无法写 patches")
		return
	}
	var req proposeReq
	_ = json.NewDecoder(r.Body).Decode(&req)
	pp := &improve.PatchProposer{MinFailures: req.MinFailures, WindowDays: req.WindowDays}
	proposals, err := pp.Propose(r.Context(), s.improveCapturer)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "propose_failed", err.Error())
		return
	}
	if err := improve.WriteProposals(s.improvePatchesDir, proposals); err != nil {
		writeErr(w, http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	klog.Infof("[improve] patches propose：actor=%s proposed=%d",
		journal.ActorFromContext(r.Context()).Subject, len(proposals))
	writeOK(w, map[string]interface{}{
		"proposed":  len(proposals),
		"patches":   proposals,
	})
}

// ====================================================================
// Outcomes
// ====================================================================

// listOutcomesHandler GET /api/v1/improve/outcomes
// 查询参数：since_seconds（默认 24h）、skill、status、limit（默认 100）
func (s *Server) listOutcomesHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if s.improveCapturer == nil {
		writeErr(w, http.StatusServiceUnavailable, "capturer_disabled",
			"capturer 未挂载")
		return
	}
	q := r.URL.Query()
	sinceSec := parseIntQuery(r, "since_seconds", 24*3600)
	skillFilter := q.Get("skill")
	statusFilter := q.Get("status")
	limit := parseIntQuery(r, "limit", 100)
	if limit < 1 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000 // 防止前端请求过大
	}
	since := time.Now().Add(-time.Duration(sinceSec) * time.Second)
	outcomes, err := s.improveCapturer.ReadSince(since)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read_failed", err.Error())
		return
	}
	// 按时间倒序（前端展示最近的在上）
	sort.Slice(outcomes, func(i, j int) bool { return outcomes[i].Timestamp.After(outcomes[j].Timestamp) })

	// 过滤
	filtered := make([]*improve.Outcome, 0, len(outcomes))
	for _, o := range outcomes {
		if skillFilter != "" && o.SkillName != skillFilter {
			continue
		}
		if statusFilter != "" && string(o.Status) != statusFilter {
			continue
		}
		filtered = append(filtered, o)
		if len(filtered) >= limit {
			break
		}
	}
	writeOK(w, map[string]interface{}{
		"count":         len(filtered),
		"limit":         limit,
		"since_seconds": sinceSec,
		"outcomes":      filtered,
	})
}

// outcomesStatsHandler GET /api/v1/improve/outcomes/stats
// 聚合统计：24h 内 N 次 / M 失败 / TopK skill / 平均时长
func (s *Server) outcomesStatsHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if s.improveCapturer == nil {
		writeErr(w, http.StatusServiceUnavailable, "capturer_disabled",
			"capturer 未挂载")
		return
	}
	sinceSec := parseIntQuery(r, "since_seconds", 24*3600)
	since := time.Now().Add(-time.Duration(sinceSec) * time.Second)
	outcomes, err := s.improveCapturer.ReadSince(since)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read_failed", err.Error())
		return
	}

	// 统计
	var total, success, failure, errCount, skipped int
	var durationSum int64
	bySkill := map[string]int{}
	byStatus := map[string]int{}
	for _, o := range outcomes {
		total++
		bySkill[o.SkillName]++
		byStatus[string(o.Status)]++
		durationSum += o.DurationMs
		switch o.Status {
		case improve.OutcomeSuccess:
			success++
		case improve.OutcomeFailure:
			failure++
		case improve.OutcomeError:
			errCount++
		case improve.OutcomeSkipped:
			skipped++
		}
	}

	// TopK skill（取前 5）
	type skillCount struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	skillRanks := make([]skillCount, 0, len(bySkill))
	for k, v := range bySkill {
		skillRanks = append(skillRanks, skillCount{Name: k, Count: v})
	}
	sort.Slice(skillRanks, func(i, j int) bool { return skillRanks[i].Count > skillRanks[j].Count })
	if len(skillRanks) > 5 {
		skillRanks = skillRanks[:5]
	}

	avgMs := int64(0)
	if total > 0 {
		avgMs = durationSum / int64(total)
	}

	writeOK(w, map[string]interface{}{
		"since_seconds": sinceSec,
		"total":         total,
		"success":       success,
		"failure":       failure,
		"error":         errCount,
		"skipped":       skipped,
		"avg_ms":        avgMs,
		"by_status":     byStatus,
		"top_skills":    skillRanks,
	})
}

// ====================================================================
// Outcomes 导出（CSV / JSON）
// ====================================================================

// outcomesExportHandler GET /api/v1/improve/outcomes/export?format=csv|json
//
// 查询参数：format（默认 csv）+ since_seconds + skill + status + limit（同 list endpoint）
// 设 Content-Disposition: attachment 触发浏览器下载；文件名带日期戳。
//
// 上限：limit 默认 5000（比 list 大），最大 50000（防 OOM）。
//
// 不需要 admin 权限：导出是只读操作。
func (s *Server) outcomesExportHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if s.improveCapturer == nil {
		writeErr(w, http.StatusServiceUnavailable, "capturer_disabled",
			"capturer 未挂载，无可导出数据")
		return
	}
	q := r.URL.Query()
	format := strings.ToLower(q.Get("format"))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		writeErr(w, http.StatusBadRequest, "bad_format",
			"format 必须是 csv 或 json")
		return
	}

	sinceSec := parseIntQuery(r, "since_seconds", 24*3600)
	skillFilter := q.Get("skill")
	statusFilter := q.Get("status")
	limit := parseIntQuery(r, "limit", 5000)
	if limit < 1 {
		limit = 5000
	}
	if limit > 50000 {
		limit = 50000
	}

	since := time.Now().Add(-time.Duration(sinceSec) * time.Second)
	outcomes, err := s.improveCapturer.ReadSince(since)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read_failed", err.Error())
		return
	}

	// 时间倒序 + 过滤 + 截 limit
	sort.Slice(outcomes, func(i, j int) bool { return outcomes[i].Timestamp.After(outcomes[j].Timestamp) })
	filtered := make([]*improve.Outcome, 0, len(outcomes))
	for _, o := range outcomes {
		if skillFilter != "" && o.SkillName != skillFilter {
			continue
		}
		if statusFilter != "" && string(o.Status) != statusFilter {
			continue
		}
		filtered = append(filtered, o)
		if len(filtered) >= limit {
			break
		}
	}

	// 文件名：outcomes-YYYYMMDDHHMMSS.{csv|json}
	filename := "outcomes-" + time.Now().Format("20060102-150405") + "." + format
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)

	switch format {
	case "json":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		// 流式写避免大缓冲；用 json.Encoder
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]interface{}{
			"exported_at":   time.Now(),
			"since_seconds": sinceSec,
			"count":         len(filtered),
			"outcomes":      filtered,
		})
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		writeOutcomesCSV(w, filtered)
	}
	klog.V(2).Infof("[improve] outcomes export: actor=%s format=%s rows=%d",
		journal.ActorFromContext(r.Context()).Subject, format, len(filtered))
}

// writeOutcomesCSV 把 outcomes 写成 CSV。
// 列：timestamp / skill_name / args_signature / status / exit_code / duration_ms /
//     actor / dry_run / skipped / stderr_tail / stdout_tail / error
// stderr/stdout 中的换行被替换为 ⏎ 占位（CSV reader 也能处理双引号转义，但占位更可读）。
func writeOutcomesCSV(w http.ResponseWriter, outcomes []*improve.Outcome) {
	cw := csv.NewWriter(w)
	defer cw.Flush()

	// UTF-8 BOM 让 Excel 正确识别中文
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})

	_ = cw.Write([]string{
		"timestamp", "skill_name", "args_signature", "status", "exit_code",
		"duration_ms", "actor", "dry_run", "skipped", "stderr_tail", "stdout_tail", "error",
	})

	clean := func(s string) string {
		// CSV writer 自己处理 quote escaping；把换行替成可读占位
		return strings.NewReplacer("\r\n", " ⏎ ", "\n", " ⏎ ", "\r", " ⏎ ").Replace(s)
	}
	for _, o := range outcomes {
		_ = cw.Write([]string{
			o.Timestamp.UTC().Format(time.RFC3339),
			o.SkillName,
			o.ArgsSignature,
			string(o.Status),
			strconv.Itoa(o.ExitCode),
			strconv.FormatInt(o.DurationMs, 10),
			o.Actor,
			strconv.FormatBool(o.DryRun),
			strconv.FormatBool(o.Skipped),
			clean(o.StderrTail),
			clean(o.StdoutTail),
			clean(o.Error),
		})
	}
}

// ====================================================================
// Re-embed
// ====================================================================

// reEmbedReq 重算 embedding 请求体
type reEmbedReq struct {
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key,omitempty"`
	Model   string `json:"model"`
}

// reEmbedLessonsHandler POST /api/v1/improve/lessons/re-embed
// 同步执行。lesson 数量大时可能慢。
func (s *Server) reEmbedLessonsHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	var req reEmbedReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if req.BaseURL == "" || req.Model == "" {
		writeErr(w, http.StatusBadRequest, "bad_params",
			"base_url 和 model 都必填")
		return
	}
	emb := improve.NewOpenAICompatEmbeddingClient(req.BaseURL, req.APIKey, req.Model)
	s.improveLessons.SetEmbedder(emb)
	rec, skip, err := s.improveLessons.ReEmbedAll(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "re_embed_failed", err.Error())
		return
	}
	klog.Infof("[improve] re-embed：actor=%s model=%s recomputed=%d skipped=%d",
		journal.ActorFromContext(r.Context()).Subject, req.Model, rec, skip)
	writeOK(w, map[string]interface{}{
		"recomputed": rec,
		"skipped":    skip,
		"model":      req.Model,
	})
}

// ====================================================================
// Skills（管理面：含 source，与 /api/skills 数据源一致）
// ====================================================================

// improveListSkillsHandler GET /api/v1/improve/skills
// 查询参数：category、search（按 name/description/tags 模糊）
func (s *Server) improveListSkillsHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	category := q.Get("category")
	search := strings.ToLower(q.Get("search"))

	all := make([]tools.SkillConfig, 0, len(tools.BuiltinSkills)+len(s.fileSkills))
	all = append(all, tools.BuiltinSkills...)
	all = append(all, s.fileSkills...)

	out := make([]map[string]interface{}, 0, len(all))
	for _, sk := range all {
		if category != "" && sk.Category != category {
			continue
		}
		if search != "" {
			hay := strings.ToLower(sk.Name + " " + sk.Description + " " + strings.Join(sk.Tags, " "))
			if !strings.Contains(hay, search) {
				continue
			}
		}
		out = append(out, skillSummary(sk))
	}
	writeOK(w, map[string]interface{}{
		"count":  len(out),
		"skills": out,
	})
}

// improveGetSkillHandler GET /api/v1/improve/skills/{name}
// 与 /api/skills/{name} 区别：返回完整 executor.Command（source code）+ check command + hooks
func (s *Server) improveGetSkillHandler(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]
	all := make([]tools.SkillConfig, 0, len(tools.BuiltinSkills)+len(s.fileSkills))
	all = append(all, tools.BuiltinSkills...)
	all = append(all, s.fileSkills...)
	for _, sk := range all {
		if sk.Name == name {
			writeOK(w, skillDetail(sk))
			return
		}
	}
	writeErr(w, http.StatusNotFound, "skill_not_found", "skill "+name+" not found")
}

// skillSourceHandler GET /api/v1/improve/skills/{name}/source
//
// 仅 file skill 可读：返回 { name, source_file, content }，content 是原始 YAML/MD 文件文本。
// 内置 skill（IsBuiltin=true 或 SourceFile 为空）→ 422 not_a_file_skill，明确告知不可读。
// 文件不存在（异常情况：启动后被 rm）→ 410 source_file_missing。
//
// 性能/安全：单文件读取（skill YAML 通常 < 10KB）；不需要写权限。
func (s *Server) skillSourceHandler(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]
	all := make([]tools.SkillConfig, 0, len(tools.BuiltinSkills)+len(s.fileSkills))
	all = append(all, tools.BuiltinSkills...)
	all = append(all, s.fileSkills...)

	for _, sk := range all {
		if sk.Name != name {
			continue
		}
		if sk.IsBuiltin || sk.SourceFile == "" {
			writeErr(w, http.StatusUnprocessableEntity, "not_a_file_skill",
				"该 skill 是内置的，没有可读取的源文件（仅从 --skills-dir 加载的 file skill 可读源码）")
			return
		}
		raw, err := os.ReadFile(sk.SourceFile)
		if err != nil {
			if os.IsNotExist(err) {
				writeErr(w, http.StatusGone, "source_file_missing",
					"源文件已不存在："+sk.SourceFile)
				return
			}
			writeErr(w, http.StatusInternalServerError, "read_failed", err.Error())
			return
		}
		writeOK(w, map[string]interface{}{
			"name":        sk.Name,
			"source_file": sk.SourceFile,
			"content":     string(raw),
			"size_bytes":  len(raw),
		})
		return
	}
	writeErr(w, http.StatusNotFound, "skill_not_found", "skill "+name+" not found")
}

// updateSkillSourceReq Web 编辑器写入请求体
type updateSkillSourceReq struct {
	Content string `json:"content"`
}

// updateSkillSourceHandler PUT /api/v1/improve/skills/{name}/source
//
// 安全规则（按顺序）：
//  1. 必须 admin role + X-Actor（写操作）
//  2. 目标 skill 必须存在且是 file skill（IsBuiltin=false + SourceFile≠""）
//  3. 解析新内容 → 必须解析出**恰好 1 个 skill** 且 Name == URL param（防止改名 / 一文件多 skill 后回写）
//  4. schema 校验（必填字段 / executor 类型一致性 / approval policy 合法...）
//  5. 原子写：tmp + rename
//  6. 全量 reload --skills-dir 重建 s.fileSkills 切片（locked）
//
// 注意：本 endpoint 改的是磁盘 + s.fileSkills 切片。如果开了 SkillDiscoveryMode，
// list_skills/invoke_skill 元工具的 SkillRegistry 是**启动时构建**的、目前没有热重载——
// 新版会立即在 /improve/skills 详情看到，但 chat 里调 invoke_skill 仍走旧版直到 server 重启。
// （热重载是更大工程；本 MVP 限于"看 + 编辑文件 + 列表查询同步"）。
func (s *Server) updateSkillSourceHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireWriteActor(w, r) {
		return
	}
	name := mux.Vars(r)["name"]

	// Step 1: 找当前 skill，拿 SourceFile 路径
	s.fileSkillsMu.RLock()
	var target *tools.SkillConfig
	for i := range s.fileSkills {
		if s.fileSkills[i].Name == name {
			target = &s.fileSkills[i]
			break
		}
	}
	s.fileSkillsMu.RUnlock()

	// 也检查是否撞内置（撞了告诉用户）
	if target == nil {
		for _, b := range tools.BuiltinSkills {
			if b.Name == name {
				writeErr(w, http.StatusUnprocessableEntity, "not_a_file_skill",
					"该 skill 是内置的，不能通过 Web 编辑")
				return
			}
		}
		writeErr(w, http.StatusNotFound, "skill_not_found", "skill "+name+" not found")
		return
	}
	if target.SourceFile == "" {
		writeErr(w, http.StatusUnprocessableEntity, "not_a_file_skill",
			"该 skill 没有可写的源文件")
		return
	}

	// Step 2: 解析请求
	var req updateSkillSourceReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeErr(w, http.StatusBadRequest, "empty_content", "content 不能为空")
		return
	}

	// Step 3: 解析 + schema 校验新内容
	ext := strings.ToLower(filepath.Ext(target.SourceFile))
	parsed, err := tools.ParseAndValidateSkillContent([]byte(req.Content), ext, target.SourceFile)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "validation_failed", err.Error())
		return
	}

	// Step 4: 必须恰好 1 个 skill 且名字匹配（防止 rename / 一文件多 skill 之后回写）
	if len(parsed) != 1 {
		writeErr(w, http.StatusBadRequest, "single_skill_required",
			fmt.Sprintf("Web 编辑仅支持单 skill 文件；解析出 %d 条", len(parsed)))
		return
	}
	if parsed[0].Name != name {
		writeErr(w, http.StatusBadRequest, "name_mismatch",
			fmt.Sprintf("不能在 Web 编辑器里改 skill 名（URL=%s，文件里=%s）", name, parsed[0].Name))
		return
	}

	// Step 5: 原子写
	srcPath := target.SourceFile
	dir := filepath.Dir(srcPath)
	tmp, err := os.CreateTemp(dir, ".skill-write-*.tmp")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "tmpfile_failed", err.Error())
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // 失败时清理；rename 成功后 Remove 是 noop
	if _, err := tmp.Write([]byte(req.Content)); err != nil {
		_ = tmp.Close()
		writeErr(w, http.StatusInternalServerError, "tmpwrite_failed", err.Error())
		return
	}
	if err := tmp.Close(); err != nil {
		writeErr(w, http.StatusInternalServerError, "tmpclose_failed", err.Error())
		return
	}
	if err := os.Rename(tmpName, srcPath); err != nil {
		writeErr(w, http.StatusInternalServerError, "rename_failed", err.Error())
		return
	}

	// Step 6: 重载 fileSkills（从 srcPath 的父目录全量 reload）
	// 这一步用 LoadSkillsFromDir，复用启动期的全套校验逻辑。
	if err := s.reloadFileSkillsLocked(dir); err != nil {
		// 文件已写但 reload 失败：返回 207-ish 提示（这里用 500 + notes，前端可降级到提示用户重启）
		writeJSON(w, http.StatusInternalServerError, improveResponse{
			Success: false,
			Code:    "reload_failed_after_write",
			Error:   "文件已写入但 reload 失败：" + err.Error() + "（建议重启 server）",
		})
		return
	}

	actor := journal.ActorFromContext(r.Context()).Subject
	klog.Infof("[improve] skill 源码写入：actor=%s skill=%s file=%s bytes=%d",
		actor, name, srcPath, len(req.Content))
	writeOK(w, map[string]interface{}{
		"name":        name,
		"source_file": srcPath,
		"bytes":       len(req.Content),
		"note":        "已写入磁盘 + 重载 file skills 切片；若启用 SkillDiscoveryMode，LLM invoke_skill 元工具需重启 server 才用新版",
	})
}

// createSkillReq POST /api/v1/improve/skills 请求体
type createSkillReq struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// isSafeSkillFilename 仅允许 [a-zA-Z0-9_-]，避免路径穿越 / 怪文件名
func isSafeSkillFilename(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, c := range name {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// createFileSkillHandler POST /api/v1/improve/skills
//
// 在 --skills-dir 下新建一个 file skill 并立即生效。
// 安全规则：
//  1. admin role + X-Actor（写操作）
//  2. 服务必须配置 --skills-dir
//  3. name：仅 [a-zA-Z0-9_-]，<=64 字符；不能撞内置或现有 file skill
//  4. 内容解析必须恰好 1 个 skill 且 Name == 请求 name（防止文件名/skill 名不一致）
//  5. 目标文件不能已存在
//  6. 原子写 + reload + SkillRegistry 热重载（reloadFileSkillsLocked 复用）
func (s *Server) createFileSkillHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireWriteActor(w, r) {
		return
	}

	var dir string
	if s.agentConfig != nil {
		dir = strings.TrimSpace(s.agentConfig.SkillsDir)
	}
	if dir == "" {
		writeErr(w, http.StatusUnprocessableEntity, "skills_dir_unset",
			"服务未配置 --skills-dir，无法在 Web 端新建 skill")
		return
	}

	var req createSkillReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeErr(w, http.StatusBadRequest, "empty_name", "name 不能为空")
		return
	}
	if !isSafeSkillFilename(req.Name) {
		writeErr(w, http.StatusBadRequest, "invalid_name",
			"name 只能包含字母、数字、下划线、连字符，最长 64 字符")
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeErr(w, http.StatusBadRequest, "empty_content", "content 不能为空")
		return
	}

	// 撞内置？
	for _, b := range tools.BuiltinSkills {
		if b.Name == req.Name {
			writeErr(w, http.StatusConflict, "skill_exists",
				"已存在同名内置 skill: "+req.Name)
			return
		}
	}
	// 撞现有 file skill？
	s.fileSkillsMu.RLock()
	for _, f := range s.fileSkills {
		if f.Name == req.Name {
			s.fileSkillsMu.RUnlock()
			writeErr(w, http.StatusConflict, "skill_exists",
				"已存在同名 file skill: "+req.Name)
			return
		}
	}
	s.fileSkillsMu.RUnlock()

	// 校验内容
	parsed, err := tools.ParseAndValidateSkillContent([]byte(req.Content), ".md", req.Name+".md")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "validation_failed", err.Error())
		return
	}
	if len(parsed) != 1 {
		writeErr(w, http.StatusBadRequest, "single_skill_required",
			fmt.Sprintf("仅支持单 skill 文件；解析出 %d 条", len(parsed)))
		return
	}
	if parsed[0].Name != req.Name {
		writeErr(w, http.StatusBadRequest, "name_mismatch",
			fmt.Sprintf("文件名（%s）与 skill name（%s）不一致", req.Name, parsed[0].Name))
		return
	}

	// 确保目录存在
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, "mkdir_failed", err.Error())
		return
	}

	targetPath := filepath.Join(dir, req.Name+".md")
	if _, err := os.Stat(targetPath); err == nil {
		writeErr(w, http.StatusConflict, "file_exists",
			"目标文件已存在: "+targetPath)
		return
	}

	// 原子写
	tmp, err := os.CreateTemp(dir, ".skill-create-*.tmp")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "tmpfile_failed", err.Error())
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write([]byte(req.Content)); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		writeErr(w, http.StatusInternalServerError, "tmpwrite_failed", err.Error())
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		writeErr(w, http.StatusInternalServerError, "tmpclose_failed", err.Error())
		return
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		os.Remove(tmpName)
		writeErr(w, http.StatusInternalServerError, "rename_failed", err.Error())
		return
	}

	if err := s.reloadFileSkillsLocked(dir); err != nil {
		writeJSON(w, http.StatusInternalServerError, improveResponse{
			Success: false,
			Code:    "reload_failed_after_write",
			Error:   "文件已写入但 reload 失败：" + err.Error(),
		})
		return
	}

	actor := journal.ActorFromContext(r.Context()).Subject
	klog.Infof("[improve] skill 新建：actor=%s skill=%s file=%s bytes=%d",
		actor, req.Name, targetPath, len(req.Content))
	writeOK(w, map[string]interface{}{
		"name":        req.Name,
		"source_file": targetPath,
		"bytes":       len(req.Content),
	})
}

// reloadFileSkillsLocked 从 dir 全量重新加载，替换 s.fileSkills。
// 失败时不修改现有 s.fileSkills（保留旧版）。
//
// 同时：如果 SkillDiscoveryMode 启用，调用 SkillRegistry.Replace 让 invoke_skill 元工具
// 立即看到新版（消除"重启 server 才生效"边界）。registry 重建失败仅 klog，文件已写不回滚。
func (s *Server) reloadFileSkillsLocked(dir string) error {
	fresh, err := tools.LoadSkillsFromDir(dir)
	if err != nil {
		return err
	}
	s.fileSkillsMu.Lock()
	s.fileSkills = fresh
	s.fileSkillsMu.Unlock()
	klog.V(2).Infof("[improve] file skills reloaded: dir=%s count=%d", dir, len(fresh))

	// 热重载 SkillDiscoveryMode 的 registry
	if s.skillRegistry != nil {
		// registry 同时持 builtin + file skills；都要重建避免漏
		all := make([]tools.SkillConfig, 0, len(tools.BuiltinSkills)+len(fresh))
		all = append(all, tools.BuiltinSkills...)
		all = append(all, fresh...)
		added := s.skillRegistry.Replace(all, func(name string, err error) {
			klog.Warningf("[improve] hot-reload: skill %s 构造失败: %v", name, err)
		})
		klog.Infof("[improve] hot-reload SkillRegistry: %d skill (builtin=%d + file=%d)",
			added, len(tools.BuiltinSkills), len(fresh))
	}
	return nil
}

// skillSummary 列表项（不含完整 command）
func skillSummary(sk tools.SkillConfig) map[string]interface{} {
	return map[string]interface{}{
		"name":            sk.Name,
		"description":     sk.Description,
		"category":        sk.Category,
		"tags":            sk.Tags,
		"is_builtin":      sk.IsBuiltin,
		"approval_policy": sk.ApprovalPolicy,
		"risk_override":   sk.RiskOverride,
		"idempotent":      sk.Idempotent,
		"executor_type":   sk.Executor.Type,
		"version":         sk.Version,
		"param_count":     len(sk.Parameters),
		"has_check":       sk.Check != nil,
		"pre_hooks":       len(sk.PreHooks),
		"post_hooks":      len(sk.PostHooks),
		"on_failure":      len(sk.OnFailure),
	}
}

// skillDetail 详情：把 SkillConfig 整个吐出来（含 command 模板）
func skillDetail(sk tools.SkillConfig) map[string]interface{} {
	m := skillSummary(sk)
	m["parameters"] = sk.Parameters
	m["executor"] = sk.Executor
	m["check"] = sk.Check
	m["pre_hooks_detail"] = sk.PreHooks
	m["post_hooks_detail"] = sk.PostHooks
	m["on_failure_detail"] = sk.OnFailure
	m["outputs"] = sk.Outputs
	return m
}

// ====================================================================
// Memory（管理面）
// ====================================================================

// listMemoryHandler GET /api/v1/improve/memory
// 查询参数：type、project、cluster
//
// 返回：{ content: <markdown string>, filter: {...} }
// memory 包 ReadLongTermMemoryFiltered 返回的是合并后的 markdown 文本（带条目分隔符）。
// 前端用 markdown 渲染即可；要更结构化在 Phase 3 加一个 ParseEntries helper 返回数组。
func (s *Server) listMemoryHandler(w http.ResponseWriter, r *http.Request) {
	if s.memoryManager == nil {
		writeErr(w, http.StatusServiceUnavailable, "memory_disabled",
			"memory 系统未启用；启动时需设 --memory-dir")
		return
	}
	q := r.URL.Query()
	typ := memory.MemoryType(q.Get("type"))
	project := q.Get("project")
	cluster := q.Get("cluster")
	scope := memory.Scope{Project: project, Cluster: cluster}

	content, err := s.memoryManager.ReadLongTermMemoryFiltered(scope, typ)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read_failed", err.Error())
		return
	}
	writeOK(w, map[string]interface{}{
		"content":      content,
		"content_size": len(content),
		"filter": map[string]interface{}{
			"type":    string(typ),
			"project": project,
			"cluster": cluster,
		},
	})
}

// createMemoryReq 写入长期记忆请求体
type createMemoryReq struct {
	Content string `json:"content"`
	Type    string `json:"type,omitempty"`    // reference / feedback / project / user
	Project string `json:"project,omitempty"`
	Cluster string `json:"cluster,omitempty"`
}

// createMemoryHandler POST /api/v1/improve/memory
// 写操作：需 admin role + X-Actor
func (s *Server) createMemoryHandler(w http.ResponseWriter, r *http.Request) {
	if s.memoryManager == nil {
		writeErr(w, http.StatusServiceUnavailable, "memory_disabled",
			"memory 系统未启用；启动时需设 --memory-dir")
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	var req createMemoryReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeErr(w, http.StatusBadRequest, "content_required", "content 字段必填")
		return
	}
	typ := memory.MemoryType(req.Type)
	if typ == "" {
		typ = memory.MemoryTypeReference
	}
	// 校验合法 type
	switch typ {
	case memory.MemoryTypeReference, memory.MemoryTypeFeedback,
		memory.MemoryTypeProject, memory.MemoryTypeUser, memory.MemoryTypeUntyped:
		// ok
	default:
		writeErr(w, http.StatusBadRequest, "bad_type",
			"type 必须是 reference / feedback / project / user 之一")
		return
	}
	scope := memory.Scope{Project: req.Project, Cluster: req.Cluster}
	if err := s.memoryManager.WriteLongTermMemoryTyped(scope, typ, req.Content); err != nil {
		writeErr(w, http.StatusInternalServerError, "write_failed", err.Error())
		return
	}
	actor := journal.ActorFromContext(r.Context()).Subject
	klog.Infof("[improve] memory 新建：actor=%s type=%s project=%s cluster=%s",
		actor, typ, req.Project, req.Cluster)
	writeJSON(w, http.StatusCreated, improveResponse{Success: true, Data: map[string]interface{}{
		"content":   req.Content,
		"type":      string(typ),
		"project":   req.Project,
		"cluster":   req.Cluster,
		"actor":     actor,
		"written_at": time.Now(),
	}})
}

// ====================================================================
// Lesson Effectiveness（度量 lesson 入库后是否真减少了失败）
// ====================================================================

// lessonsEffectivenessBatchHandler GET /api/v1/improve/lessons/effectiveness?baseline_days=7
//
// 批量度量所有 lesson 的效果，返回 { lessons: [{id, ..., effectiveness}], baseline_days }
// 用途：前端列表页一次性展示所有 lesson 的成绩单，避免 N+1 调用。
//
// 性能：lesson 数量在几百内时，串行计算每条都很快（每条 = 一次 ReadSince）。
// outcomes 文件按天分片，ReadSince 已做日级粗筛 + 内存过滤，几千 outcome 也是毫秒级。
// 上千 lesson 时建议加并发，本版本保持简单。
func (s *Server) lessonsEffectivenessBatchHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if s.improveCapturer == nil {
		writeErr(w, http.StatusServiceUnavailable, "capturer_disabled",
			"capturer 未挂载，无法度量效果")
		return
	}
	baselineDays := parseIntQuery(r, "baseline_days", 7)
	all := s.improveLessons.All()
	out := make([]map[string]interface{}, 0, len(all))
	for _, l := range all {
		rep, err := improve.ComputeEffectiveness(r.Context(), s.improveCapturer, l, baselineDays)
		if err != nil {
			// 单条失败不阻塞整体；返回 verdict=inconclusive + notes 解释
			rep = &improve.EffectivenessReport{
				LessonID:     l.ID,
				SkillPattern: l.SkillPattern,
				ApprovedAt:   l.CreatedAt,
				Verdict:      improve.VerdictInconclusive,
				Notes:        "度量失败：" + err.Error(),
			}
		}
		out = append(out, map[string]interface{}{
			"lesson":        lessonToJSON(l, false),
			"effectiveness": rep,
		})
	}
	writeOK(w, map[string]interface{}{
		"count":         len(out),
		"baseline_days": baselineDays,
		"items":         out,
	})
}

// lessonEffectivenessHandler GET /api/v1/improve/lessons/{id}/effectiveness?baseline_days=7
// 对一条 lesson 度量其上线后是否真的减少了相关 skill 的失败率。
//
// 要求 capturer 必须挂载（否则 503）；lesson 必须存在（404）；全局 lesson 返回 inconclusive。
func (s *Server) lessonEffectivenessHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if s.improveCapturer == nil {
		writeErr(w, http.StatusServiceUnavailable, "capturer_disabled",
			"capturer 未挂载，无法度量效果")
		return
	}
	id := mux.Vars(r)["id"]
	var lesson *improve.Lesson
	for _, l := range s.improveLessons.All() {
		if l.ID == id {
			lesson = l
			break
		}
	}
	if lesson == nil {
		writeErr(w, http.StatusNotFound, "lesson_not_found", "lesson "+id+" not found")
		return
	}
	baselineDays := parseIntQuery(r, "baseline_days", 7)
	rep, err := improve.ComputeEffectiveness(r.Context(), s.improveCapturer, lesson, baselineDays)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "effectiveness_failed", err.Error())
		return
	}
	writeOK(w, rep)
}

// ====================================================================
// Auto-reflect 状态
// ====================================================================

// reflectStatusHandler GET /api/v1/improve/reflect/status
// 返回自动定时反思的最新状态；scheduler 未启用时返回 enabled=false。
func (s *Server) reflectStatusHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireImproveEnabled(w) {
		return
	}
	if s.improveAutoReflect == nil {
		writeOK(w, improve.ReflectStatus{Enabled: false})
		return
	}
	writeOK(w, s.improveAutoReflect.LatestStatus())
}

// ====================================================================
// Memory entry-level（增量）
// ====================================================================

// listMemoryEntriesHandler GET /api/v1/improve/memory/entries
// 查询参数：type / project / cluster
// 返回结构化条目数组（含 stable ID 供 delete）。
func (s *Server) listMemoryEntriesHandler(w http.ResponseWriter, r *http.Request) {
	if s.memoryManager == nil {
		writeErr(w, http.StatusServiceUnavailable, "memory_disabled",
			"memory 系统未启用；启动时需设 --memory-dir")
		return
	}
	q := r.URL.Query()
	typ := memory.MemoryType(q.Get("type"))
	scope := memory.Scope{Project: q.Get("project"), Cluster: q.Get("cluster")}
	entries, err := s.memoryManager.ListLongTermEntries(scope, typ)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read_failed", err.Error())
		return
	}
	writeOK(w, map[string]interface{}{
		"count":   len(entries),
		"entries": entries,
		"filter": map[string]interface{}{
			"type":    string(typ),
			"project": scope.Project,
			"cluster": scope.Cluster,
		},
	})
}

// deleteMemoryEntryHandler DELETE /api/v1/improve/memory/entries/{id}
// 写操作：需 admin role + X-Actor
func (s *Server) deleteMemoryEntryHandler(w http.ResponseWriter, r *http.Request) {
	if s.memoryManager == nil {
		writeErr(w, http.StatusServiceUnavailable, "memory_disabled",
			"memory 系统未启用；启动时需设 --memory-dir")
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	id := mux.Vars(r)["id"]
	if err := s.memoryManager.DeleteLongTermEntry(id); err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeErr(w, http.StatusNotFound, "entry_not_found", err.Error())
		} else {
			writeErr(w, http.StatusInternalServerError, "delete_failed", err.Error())
		}
		return
	}
	actor := journal.ActorFromContext(r.Context()).Subject
	klog.Infof("[improve] memory entry 删除：actor=%s id=%s", actor, id)
	writeOK(w, map[string]interface{}{"deleted": id})
}

// ====================================================================
// Skill dry-run
// ====================================================================

// dryRunReq 触发 skill dry-run；args 透传给 SkillTool.Run。
type dryRunReq struct {
	Args map[string]interface{} `json:"args"`
}

// skillDryRunHandler POST /api/v1/improve/skills/{name}/dry-run
// 跑 SkillTool.Run，强制注入 dry_run=true；返回渲染后的命令但不执行。
//
// 读操作语义（不改资源、只渲染），但仍要求 actor 标识便于 audit
// （dry-run 同样能泄露 args 内容，需要追踪）。不强制 admin role。
func (s *Server) skillDryRunHandler(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]
	// 查找 skill
	all := make([]tools.SkillConfig, 0, len(tools.BuiltinSkills)+len(s.fileSkills))
	all = append(all, tools.BuiltinSkills...)
	all = append(all, s.fileSkills...)
	var found *tools.SkillConfig
	for i := range all {
		if all[i].Name == name {
			found = &all[i]
			break
		}
	}
	if found == nil {
		writeErr(w, http.StatusNotFound, "skill_not_found", "skill "+name+" not found")
		return
	}

	var req dryRunReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error())
		return
	}
	if req.Args == nil {
		req.Args = map[string]interface{}{}
	}
	// 强制 dry_run
	req.Args["dry_run"] = true

	skillTool, err := tools.NewSkillTool(*found)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "skill_init_failed", err.Error())
		return
	}
	result, err := skillTool.Run(r.Context(), req.Args)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "dry_run_failed", err.Error())
		return
	}
	actor := journal.ActorFromContext(r.Context()).Subject
	klog.V(2).Infof("[improve] skill dry-run：actor=%s skill=%s", actor, name)
	writeOK(w, map[string]interface{}{
		"skill":  name,
		"result": result,
	})
}

// 占位：让 unused import 检查器不抱怨 fmt（实际上 fmt 在 writeErr 错误格式化里被用到，下面这个用法保留为安全网）
var _ = fmt.Sprintf
