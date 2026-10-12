// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 本文件覆盖 /api/v1/improve/* 全部 endpoint：
//   - 鉴权矩阵：未启用 → 503；未鉴权 → 401；非 admin 写 → 403；写无 X-Actor → 401
//   - happy path：CRUD round-trip
//   - 边界：错 JSON / 缺字段 / 非法 enum
//   - 状态机：proposed approve/reject 幂等

package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"

	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"github.com/st-lzh/kubelet-wuhrai/pkg/memory"
	"github.com/st-lzh/kubelet-wuhrai/pkg/tools"
)

// ---- helpers ----

// newImproveTestServer 构造一个最小可用 Server，启用 self-improving 全套。
// 不依赖真正的 HTTP 监听；通过手动调用 handler 测试。
func newImproveTestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	cap, err := improve.NewCapturer(filepath.Join(dir, "outcomes"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := improve.NewLessonStore(filepath.Join(dir, "lessons.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cap.SetLessonStore(store)
	s := &Server{
		router: mux.NewRouter(),
	}
	s.SetImprovePipeline(cap, store, 5, dir)
	// memoryManager 可选；测 memory endpoint 时再挂
	return s
}

func newImproveTestServerWithMemory(t *testing.T) *Server {
	t.Helper()
	s := newImproveTestServer(t)
	memDir := t.TempDir()
	mgr, err := memory.NewManager(memDir)
	if err != nil {
		t.Fatal(err)
	}
	s.memoryManager = mgr
	return s
}

// requestWithActor 构造一个带 actor 的 request；admin=true 表示模拟 admin role。
// 直接把 actor 注入 ctx，跳过 AuthMiddleware（单测专注 handler）。
func requestWithActor(method, url, body string, admin bool, subject string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, url, nil)
	} else {
		r = httptest.NewRequest(method, url, strings.NewReader(body))
	}
	r.Header.Set("Content-Type", "application/json")
	a := &journal.Actor{
		Subject: subject,
		Method:  journal.AuthMethodAPIKey,
		KeyID:   "test-key",
	}
	if admin {
		a.Roles = []string{"admin"}
	}
	ctx := journal.WithActor(r.Context(), a)
	return r.WithContext(ctx)
}

// requestAnonymous 构造未鉴权的 request（actor=anonymous）。
func requestAnonymous(method, url, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, url, nil)
	} else {
		r = httptest.NewRequest(method, url, strings.NewReader(body))
	}
	r.Header.Set("Content-Type", "application/json")
	ctx := journal.WithActor(r.Context(), &journal.Actor{
		Subject: "anonymous", Method: journal.AuthMethodAnonymous,
	})
	return r.WithContext(ctx)
}

// dispatch 通过 mux router 真正路由一个 request，便于测 URL 解析。
func dispatch(t *testing.T, s *Server, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	api := s.router.PathPrefix("/api").Subrouter()
	s.setupImproveRoutes(api)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, r)
	return rec
}

func decodeResp(t *testing.T, rec *httptest.ResponseRecorder) improveResponse {
	t.Helper()
	var resp improveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode resp: %v body=%s", err, rec.Body.String())
	}
	return resp
}

// ---- 鉴权矩阵：未启用 ----

func TestImprove_DisabledServer_Returns503(t *testing.T) {
	s := &Server{router: mux.NewRouter()} // 不挂 improvePipeline
	r := requestAnonymous("GET", "/api/v1/improve/lessons", "")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("want 503, got %d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeResp(t, rec)
	if resp.Code != "improve_disabled" {
		t.Errorf("expected code=improve_disabled, got %q", resp.Code)
	}
}

// ---- 鉴权矩阵：写操作要求 ----

func TestImprove_CreateLesson_AnonymousRejected(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestAnonymous("POST", "/api/v1/improve/lessons", `{"text":"x"}`)
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("want 401, got %d", rec.Code)
	}
	resp := decodeResp(t, rec)
	if resp.Code != "actor_required" {
		t.Errorf("expected code=actor_required, got %q", resp.Code)
	}
}

func TestImprove_CreateLesson_NonAdminRejected(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("POST", "/api/v1/improve/lessons", `{"text":"x"}`, false, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusForbidden {
		t.Errorf("want 403, got %d", rec.Code)
	}
	resp := decodeResp(t, rec)
	if resp.Code != "admin_role_required" {
		t.Errorf("expected code=admin_role_required, got %q", resp.Code)
	}
}

// ---- Lessons CRUD round-trip ----

func TestImprove_Lessons_RoundTrip(t *testing.T) {
	s := newImproveTestServer(t)

	// 1) GET empty
	r := requestWithActor("GET", "/api/v1/improve/lessons", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET empty want 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 2) POST 创建
	r = requestWithActor("POST", "/api/v1/improve/lessons",
		`{"skill_pattern":"kubectl_set_image","text":"禁止 latest tag","severity":"warn"}`,
		true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST want 201, got %d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeResp(t, rec)
	created := resp.Data.(map[string]interface{})
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("expected id in response, got %+v", created)
	}

	// 3) GET 单条
	r = requestWithActor("GET", "/api/v1/improve/lessons/"+id, "", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET one want 200, got %d", rec.Code)
	}
	resp = decodeResp(t, rec)
	got := resp.Data.(map[string]interface{})
	if got["text"] != "禁止 latest tag" {
		t.Errorf("text mismatch: %v", got["text"])
	}

	// 4) DELETE
	r = requestWithActor("DELETE", "/api/v1/improve/lessons/"+id, "", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE want 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 5) GET 404
	r = requestWithActor("GET", "/api/v1/improve/lessons/"+id, "", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET deleted want 404, got %d", rec.Code)
	}
}

func TestImprove_CreateLesson_BadJSON(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("POST", "/api/v1/improve/lessons", `{not json}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
	if decodeResp(t, rec).Code != "bad_json" {
		t.Errorf("expected bad_json code")
	}
}

func TestImprove_CreateLesson_EmptyText(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("POST", "/api/v1/improve/lessons",
		`{"skill_pattern":"x","text":"   "}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d body=%s", rec.Code, rec.Body.String())
	}
	if decodeResp(t, rec).Code != "text_required" {
		t.Errorf("expected text_required")
	}
}

func TestImprove_CreateLesson_BadSeverity(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("POST", "/api/v1/improve/lessons",
		`{"text":"x","severity":"BOGUS"}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
	if decodeResp(t, rec).Code != "bad_severity" {
		t.Errorf("expected bad_severity")
	}
}

// ---- Proposed approve/reject 状态机 ----

func TestImprove_Proposed_ApproveRejectFlow(t *testing.T) {
	s := newImproveTestServer(t)
	// 注入 1 条 proposal
	store, _ := improve.NewProposedLessonStore(s.improveProposedFile)
	p := &improve.ProposedLesson{
		SkillPattern: "x", Text: "candidate lesson", Severity: improve.LessonWarn,
	}
	if _, err := store.Propose(p); err != nil {
		t.Fatal(err)
	}

	// 1) list pending
	r := requestWithActor("GET", "/api/v1/improve/proposed?status=pending", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("list want 200, got %d", rec.Code)
	}

	// 2) approve
	r = requestWithActor("POST", "/api/v1/improve/proposed/"+p.ID+"/approve", "{}", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve want 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 3) 再次 approve → 409 已批准
	r = requestWithActor("POST", "/api/v1/improve/proposed/"+p.ID+"/approve", "{}", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusConflict {
		t.Errorf("re-approve want 409, got %d", rec.Code)
	}

	// 4) approve 不存在的 → 404
	r = requestWithActor("POST", "/api/v1/improve/proposed/nonexistent/approve", "{}", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("approve nonexistent want 404, got %d", rec.Code)
	}
}

func TestImprove_Proposed_RejectRequiresReason(t *testing.T) {
	s := newImproveTestServer(t)
	store, _ := improve.NewProposedLessonStore(s.improveProposedFile)
	p := &improve.ProposedLesson{SkillPattern: "x", Text: "to-reject"}
	_, _ = store.Propose(p)

	// 缺 reason → 400
	r := requestWithActor("POST", "/api/v1/improve/proposed/"+p.ID+"/reject", "{}", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400 for missing reason, got %d", rec.Code)
	}

	// 提供 reason → 200
	r = requestWithActor("POST", "/api/v1/improve/proposed/"+p.ID+"/reject",
		`{"reason":"too narrow"}`, true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Errorf("want 200, got %d body=%s", rec.Code, rec.Body.String())
	}
}

// ---- Reflect ----

func TestImprove_Reflect_TriggersAndReturnsCount(t *testing.T) {
	s := newImproveTestServer(t)
	// 注入 3 条同 sig 失败 → reflect 应该产 1 条提案（MinFailures 默认 2）
	for i := 0; i < 3; i++ {
		_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{
			SkillName: "kubectl_set_image", Args: map[string]any{"x": "y"},
			ExitCode: 1, StderrTail: "fail",
		})
	}
	r := requestWithActor("POST", "/api/v1/improve/reflect",
		`{"since_seconds":3600, "min_failures":2}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("reflect want 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if data["added"].(float64) < 1 {
		t.Errorf("expected at least 1 added, got %v", data["added"])
	}
}

// ---- Outcomes + stats ----

func TestImprove_Outcomes_ListAndStats(t *testing.T) {
	s := newImproveTestServer(t)
	// 注入 5 条 outcome（3 succ 2 fail）
	for i := 0; i < 3; i++ {
		_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{
			SkillName: "kubectl_logs", ExitCode: 0,
		})
	}
	for i := 0; i < 2; i++ {
		_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{
			SkillName: "helm_upgrade", ExitCode: 1, StderrTail: "deadline exceeded",
		})
	}

	// list
	r := requestWithActor("GET", "/api/v1/improve/outcomes?since_seconds=3600", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("list want 200, got %d", rec.Code)
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if int(data["count"].(float64)) != 5 {
		t.Errorf("want 5 outcomes, got %v", data["count"])
	}

	// stats
	r = requestWithActor("GET", "/api/v1/improve/outcomes/stats?since_seconds=3600", "", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("stats want 200, got %d", rec.Code)
	}
	resp = decodeResp(t, rec)
	data = resp.Data.(map[string]interface{})
	if int(data["total"].(float64)) != 5 {
		t.Errorf("want total=5, got %v", data["total"])
	}
	if int(data["success"].(float64)) != 3 {
		t.Errorf("want success=3, got %v", data["success"])
	}
	if int(data["failure"].(float64)) != 2 {
		t.Errorf("want failure=2, got %v", data["failure"])
	}
}

// ---- Outcomes 过滤 ----

func TestImprove_Outcomes_SkillFilter(t *testing.T) {
	s := newImproveTestServer(t)
	_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{SkillName: "a", ExitCode: 0})
	_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{SkillName: "b", ExitCode: 0})

	r := requestWithActor("GET", "/api/v1/improve/outcomes?skill=a", "", true, "alice")
	rec := dispatch(t, s, r)
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if int(data["count"].(float64)) != 1 {
		t.Errorf("want 1, got %v", data["count"])
	}
}

// ---- Outcomes 导出 ----

func TestImprove_OutcomesExport_BadFormat(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("GET", "/api/v1/improve/outcomes/export?format=xml", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400 on bad format, got %d", rec.Code)
	}
	if decodeResp(t, rec).Code != "bad_format" {
		t.Errorf("expected code bad_format")
	}
}

func TestImprove_OutcomesExport_DefaultsToCSV(t *testing.T) {
	s := newImproveTestServer(t)
	// 灌 2 条 outcome
	_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{SkillName: "x", ExitCode: 0})
	_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{SkillName: "y", ExitCode: 1, StderrTail: "boom"})

	r := requestWithActor("GET", "/api/v1/improve/outcomes/export", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("want text/csv content-type, got %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, ".csv") {
		t.Errorf("want attachment .csv content-disposition, got %q", cd)
	}
	body := rec.Body.String()
	// UTF-8 BOM
	if !strings.HasPrefix(body, "\xEF\xBB\xBF") {
		t.Errorf("expected UTF-8 BOM at start")
	}
	// Header row + 2 data rows
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if len(lines) < 3 {
		t.Errorf("want >=3 lines (header + 2 data), got %d", len(lines))
	}
	if !strings.Contains(lines[0], "skill_name") {
		t.Errorf("header missing skill_name col: %q", lines[0])
	}
}

func TestImprove_OutcomesExport_JSON(t *testing.T) {
	s := newImproveTestServer(t)
	_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{SkillName: "x", ExitCode: 0})

	r := requestWithActor("GET", "/api/v1/improve/outcomes/export?format=json", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("want application/json, got %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, ".json") {
		t.Errorf("want .json content-disposition, got %q", cd)
	}
	// 直接解析（json export 不走统一 envelope；用 json.Unmarshal 直接读 top-level 对象）
	var body map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON: %v body=%s", err, rec.Body.String())
	}
	if body["count"] == nil || int(body["count"].(float64)) != 1 {
		t.Errorf("want count=1, got %v", body["count"])
	}
	if body["outcomes"] == nil {
		t.Errorf("missing outcomes array")
	}
}

func TestImprove_OutcomesExport_AppliesFilter(t *testing.T) {
	s := newImproveTestServer(t)
	_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{SkillName: "a", ExitCode: 0})
	_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{SkillName: "b", ExitCode: 1})

	// 过滤 skill=a → 仅 1 行数据
	r := requestWithActor("GET", "/api/v1/improve/outcomes/export?format=csv&skill=a", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	body := rec.Body.String()
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if len(lines) != 2 { // header + 1 data
		t.Errorf("want 2 lines, got %d", len(lines))
	}
	if !strings.Contains(body, ",a,") || strings.Contains(body, ",b,") {
		t.Errorf("CSV should contain skill=a not b, got %q", body)
	}
}

func TestImprove_OutcomesExport_NewlineInStderrEscaped(t *testing.T) {
	s := newImproveTestServer(t)
	_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{
		SkillName: "x", ExitCode: 1, StderrTail: "line1\nline2\r\nline3",
	})
	r := requestWithActor("GET", "/api/v1/improve/outcomes/export?format=csv", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	body := rec.Body.String()
	// 数据行不应含真换行（除了行尾的 \n）
	dataPart := body[strings.Index(body, "\n")+1:] // 跳过 header
	dataPart = strings.TrimRight(dataPart, "\n")
	if strings.Contains(dataPart, "\n") {
		t.Errorf("data row should not contain raw newlines:\n%s", dataPart)
	}
	if !strings.Contains(body, "⏎") {
		t.Errorf("expected ⏎ replacement marker, got %s", body)
	}
}

// ---- Patches ----

func TestImprove_Patches_ProposeAndList(t *testing.T) {
	s := newImproveTestServer(t)
	// 3 条同 sig 失败 → patch propose 出 1 条建议
	for i := 0; i < 3; i++ {
		_ = s.improveCapturer.Capture(context.Background(), &improve.Outcome{
			SkillName: "kubectl_set_image",
			Args:      map[string]any{"image": "x:v1.9"},
			ExitCode:  1, StderrTail: "ImagePullBackOff",
		})
	}
	r := requestWithActor("POST", "/api/v1/improve/patches/propose",
		`{"min_failures":3, "window_days":7}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("propose want 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// list
	r = requestWithActor("GET", "/api/v1/improve/patches", "", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("list want 200, got %d", rec.Code)
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if int(data["count"].(float64)) != 1 {
		t.Errorf("want 1 patch, got %v", data["count"])
	}
}

// ---- Skills ----

func TestImprove_Skills_ListReturnsBuiltins(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("GET", "/api/v1/improve/skills", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if int(data["count"].(float64)) == 0 {
		t.Errorf("expected non-empty builtin skill list")
	}
}

func TestImprove_Skills_GetByName(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("GET", "/api/v1/improve/skills/kubectl_set_image", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if data["name"] != "kubectl_set_image" {
		t.Errorf("name mismatch: %v", data["name"])
	}
	// 详情含 executor
	if data["executor"] == nil {
		t.Errorf("expected executor in detail")
	}
}

func TestImprove_Skills_GetNotFound(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("GET", "/api/v1/improve/skills/nonexistent", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", rec.Code)
	}
}

func TestImprove_Skills_SearchFilter(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("GET", "/api/v1/improve/skills?search=helm", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	skills := data["skills"].([]interface{})
	for _, sk := range skills {
		m := sk.(map[string]interface{})
		name := m["name"].(string)
		desc, _ := m["description"].(string)
		if !strings.Contains(strings.ToLower(name+desc), "helm") {
			t.Errorf("search=helm should not return %q", name)
		}
	}
}

// ---- Skill source ----

func TestImprove_SkillSource_BuiltinReturns422(t *testing.T) {
	s := newImproveTestServer(t)
	// kubectl_set_image 是 builtin
	r := requestWithActor("GET", "/api/v1/improve/skills/kubectl_set_image/source", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("builtin should give 422, got %d body=%s", rec.Code, rec.Body.String())
	}
	if decodeResp(t, rec).Code != "not_a_file_skill" {
		t.Errorf("expected code not_a_file_skill")
	}
}

func TestImprove_SkillSource_UnknownSkill404(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("GET", "/api/v1/improve/skills/nonexistent/source", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", rec.Code)
	}
}

func TestImprove_SkillSource_FileSkillReturnsRawYAML(t *testing.T) {
	s := newImproveTestServer(t)
	// 模拟一个 file skill：手动塞到 s.fileSkills（含 SourceFile 指向临时文件）
	dir := t.TempDir()
	yamlPath := dir + "/my-skill.yaml"
	yamlContent := `name: my_custom
description: 自定义技能用于测试
category: test
executor:
  type: shell
  command: "echo hello"
`
	if err := os.WriteFile(yamlPath, []byte(yamlContent), 0644); err != nil {
		t.Fatal(err)
	}
	s.fileSkills = []tools.SkillConfig{{
		Name:        "my_custom",
		Description: "自定义技能用于测试",
		Category:    "test",
		SourceFile:  yamlPath,
	}}

	r := requestWithActor("GET", "/api/v1/improve/skills/my_custom/source", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if data["name"] != "my_custom" {
		t.Errorf("name mismatch: %v", data["name"])
	}
	if data["source_file"] != yamlPath {
		t.Errorf("source_file mismatch: %v", data["source_file"])
	}
	content := data["content"].(string)
	if !strings.Contains(content, "name: my_custom") {
		t.Errorf("content should contain YAML, got %q", content)
	}
	if int(data["size_bytes"].(float64)) != len(yamlContent) {
		t.Errorf("size_bytes wrong: %v vs %d", data["size_bytes"], len(yamlContent))
	}
}

func TestImprove_SkillSource_MissingFileReturns410(t *testing.T) {
	s := newImproveTestServer(t)
	// SourceFile 指向不存在的路径
	s.fileSkills = []tools.SkillConfig{{
		Name:       "gone",
		SourceFile: "/nonexistent/path/skill.yaml",
	}}
	r := requestWithActor("GET", "/api/v1/improve/skills/gone/source", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusGone {
		t.Errorf("want 410 for missing file, got %d body=%s", rec.Code, rec.Body.String())
	}
	if decodeResp(t, rec).Code != "source_file_missing" {
		t.Errorf("expected code source_file_missing")
	}
}

// ---- Skill source 写入 ----

// writeSkillTestFixture 准备一个真实可读写的 file skill：
// 在临时目录里放一个 YAML 文件 + 在 s.fileSkills 注册其指针。
// 返回 (yamlPath, 初始 content)
func writeSkillTestFixture(t *testing.T, s *Server, name string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	yamlPath := dir + "/" + name + ".yaml"
	content := "name: " + name + "\n" +
		"description: 测试用 file skill\n" +
		"category: test\n" +
		"executor:\n" +
		"  type: shell\n" +
		"  command: \"echo v1\"\n"
	if err := os.WriteFile(yamlPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	s.fileSkills = []tools.SkillConfig{{
		Name:        name,
		Description: "测试用 file skill",
		Category:    "test",
		Executor:    tools.SkillExecutor{Type: "shell", Command: "echo v1"},
		SourceFile:  yamlPath,
	}}
	return yamlPath, content
}

func TestImprove_UpdateSkillSource_RequiresAdmin(t *testing.T) {
	s := newImproveTestServer(t)
	writeSkillTestFixture(t, s, "my_skill")
	r := requestWithActor("PUT", "/api/v1/improve/skills/my_skill/source",
		`{"content":"name: my_skill\n..."}`, false, "alice") // 非 admin
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusForbidden {
		t.Errorf("non-admin should get 403, got %d", rec.Code)
	}
}

func TestImprove_UpdateSkillSource_BuiltinRejected(t *testing.T) {
	s := newImproveTestServer(t)
	// 不放任何 file skill → kubectl_set_image 是 builtin
	r := requestWithActor("PUT", "/api/v1/improve/skills/kubectl_set_image/source",
		`{"content":"name: kubectl_set_image\ndescription: x\nexecutor:\n  type: shell\n  command: echo\n"}`,
		true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("builtin should be 422, got %d body=%s", rec.Code, rec.Body.String())
	}
	if decodeResp(t, rec).Code != "not_a_file_skill" {
		t.Errorf("expected code not_a_file_skill")
	}
}

func TestImprove_UpdateSkillSource_UnknownSkill404(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("PUT", "/api/v1/improve/skills/nonexistent/source",
		`{"content":"name: nonexistent\ndescription: x\nexecutor:\n  type: shell\n  command: echo\n"}`,
		true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", rec.Code)
	}
}

func TestImprove_UpdateSkillSource_BadJSON(t *testing.T) {
	s := newImproveTestServer(t)
	writeSkillTestFixture(t, s, "my_skill")
	r := requestWithActor("PUT", "/api/v1/improve/skills/my_skill/source",
		`{not json}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
}

func TestImprove_UpdateSkillSource_EmptyContent(t *testing.T) {
	s := newImproveTestServer(t)
	writeSkillTestFixture(t, s, "my_skill")
	r := requestWithActor("PUT", "/api/v1/improve/skills/my_skill/source",
		`{"content":"   "}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
	if decodeResp(t, rec).Code != "empty_content" {
		t.Errorf("expected empty_content code")
	}
}

func TestImprove_UpdateSkillSource_InvalidYAML(t *testing.T) {
	s := newImproveTestServer(t)
	writeSkillTestFixture(t, s, "my_skill")
	// 注意：JSON 转义后传给后端的 content 是 "name: [unclosed bracket"
	r := requestWithActor("PUT", "/api/v1/improve/skills/my_skill/source",
		`{"content":"name: [unclosed bracket"}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d body=%s", rec.Code, rec.Body.String())
	}
	if decodeResp(t, rec).Code != "validation_failed" {
		t.Errorf("expected validation_failed, got %v", decodeResp(t, rec).Code)
	}
}

func TestImprove_UpdateSkillSource_NameMismatchRejected(t *testing.T) {
	s := newImproveTestServer(t)
	writeSkillTestFixture(t, s, "my_skill")
	// content 里 name 改成 renamed → 拒绝
	r := requestWithActor("PUT", "/api/v1/improve/skills/my_skill/source",
		`{"content":"name: renamed\ndescription: x\ncategory: test\nexecutor:\n  type: shell\n  command: echo\n"}`,
		true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d body=%s", rec.Code, rec.Body.String())
	}
	if decodeResp(t, rec).Code != "name_mismatch" {
		t.Errorf("expected name_mismatch")
	}
}

// 验证 SkillDiscoveryMode 下，Web PUT 后 SkillRegistry 也热重载（重要边界）
func TestImprove_UpdateSkillSource_HotReloadsRegistry(t *testing.T) {
	s := newImproveTestServer(t)
	yamlPath, _ := writeSkillTestFixture(t, s, "my_skill")

	// 模拟启用了 SkillDiscoveryMode：建一个 registry 装 my_skill v1
	registry := tools.NewSkillRegistry()
	registry.AddConfigs(s.fileSkills, nil)
	s.skillRegistry = registry
	if registry.Get("my_skill") == nil {
		t.Fatalf("setup broken: my_skill not in registry")
	}
	v1 := registry.Get("my_skill").Config().Executor.Command
	if v1 != "echo v1" {
		t.Fatalf("registry v1 wrong: %q", v1)
	}

	// PUT 改成 v2
	newContent := "name: my_skill\n" +
		"description: 更新后\n" +
		"category: test\n" +
		"executor:\n" +
		"  type: shell\n" +
		"  command: \"echo v2\"\n"
	body, _ := json.Marshal(map[string]string{"content": newContent})
	r := requestWithActor("PUT", "/api/v1/improve/skills/my_skill/source",
		string(body), true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 关键断言：registry 已被热重载，看到 v2
	got := registry.Get("my_skill")
	if got == nil {
		t.Fatal("my_skill should still be in registry after hot reload")
	}
	if cmd := got.Config().Executor.Command; cmd != "echo v2" {
		t.Errorf("registry not hot-reloaded; want v2 got %q", cmd)
	}
	// builtin 也应该还在
	if registry.Get("kubectl_set_image") == nil {
		t.Error("builtin skills should still be in registry after hot reload")
	}
	_ = yamlPath
}

func TestImprove_UpdateSkillSource_HappyPath(t *testing.T) {
	s := newImproveTestServer(t)
	yamlPath, _ := writeSkillTestFixture(t, s, "my_skill")

	newContent := "name: my_skill\n" +
		"description: 更新后的描述\n" +
		"category: test\n" +
		"executor:\n" +
		"  type: shell\n" +
		"  command: \"echo v2\"\n"

	// JSON-encode the content properly (with all internal quotes escaped)
	body, _ := json.Marshal(map[string]string{"content": newContent})
	r := requestWithActor("PUT", "/api/v1/improve/skills/my_skill/source",
		string(body), true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 验证磁盘真的写了
	got, err := os.ReadFile(yamlPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != newContent {
		t.Errorf("disk content mismatch:\nwant=%q\ngot=%q", newContent, string(got))
	}

	// 验证 reload：s.fileSkills 现在有新内容
	s.fileSkillsMu.RLock()
	defer s.fileSkillsMu.RUnlock()
	if len(s.fileSkills) != 1 {
		t.Fatalf("expected 1 file skill after reload, got %d", len(s.fileSkills))
	}
	if s.fileSkills[0].Description != "更新后的描述" {
		t.Errorf("description not reloaded: %v", s.fileSkills[0].Description)
	}
	if s.fileSkills[0].Executor.Command != "echo v2" {
		t.Errorf("command not reloaded: %v", s.fileSkills[0].Executor.Command)
	}
}

// ---- Memory ----

func TestImprove_Memory_DisabledReturns503(t *testing.T) {
	s := newImproveTestServer(t) // 不挂 memoryManager
	r := requestWithActor("GET", "/api/v1/improve/memory", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("want 503, got %d", rec.Code)
	}
}

func TestImprove_Memory_WriteAndList(t *testing.T) {
	s := newImproveTestServerWithMemory(t)
	r := requestWithActor("POST", "/api/v1/improve/memory",
		`{"content":"helm 升级前先 helm get values 备份","type":"reference","cluster":"prod","project":"billing"}`,
		true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusCreated {
		t.Fatalf("write want 201, got %d body=%s", rec.Code, rec.Body.String())
	}

	// read
	r = requestWithActor("GET", "/api/v1/improve/memory?cluster=prod", "", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("read want 200, got %d", rec.Code)
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if !strings.Contains(data["content"].(string), "helm get values") {
		t.Errorf("memory content not found: %q", data["content"])
	}
}

func TestImprove_Memory_BadType(t *testing.T) {
	s := newImproveTestServerWithMemory(t)
	r := requestWithActor("POST", "/api/v1/improve/memory",
		`{"content":"x","type":"WEIRD"}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
}

// ---- Memory entry-level CRUD ----

func TestImprove_MemoryEntries_ListAndDelete(t *testing.T) {
	s := newImproveTestServerWithMemory(t)

	// 写 2 条
	r := requestWithActor("POST", "/api/v1/improve/memory",
		`{"content":"条目甲","type":"feedback"}`, true, "alice")
	dispatch(t, s, r)
	r = requestWithActor("POST", "/api/v1/improve/memory",
		`{"content":"条目乙","type":"project","cluster":"prod"}`, true, "alice")
	dispatch(t, s, r)

	// list entries
	r = requestWithActor("GET", "/api/v1/improve/memory/entries", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("list entries want 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if int(data["count"].(float64)) != 2 {
		t.Fatalf("want 2 entries, got %v", data["count"])
	}
	entries := data["entries"].([]interface{})
	firstID := entries[0].(map[string]interface{})["id"].(string)
	if firstID == "" {
		t.Fatal("expected non-empty id")
	}

	// delete first
	r = requestWithActor("DELETE", "/api/v1/improve/memory/entries/"+firstID, "", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete want 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 再 list 应剩 1
	r = requestWithActor("GET", "/api/v1/improve/memory/entries", "", true, "alice")
	rec = dispatch(t, s, r)
	resp = decodeResp(t, rec)
	data = resp.Data.(map[string]interface{})
	if int(data["count"].(float64)) != 1 {
		t.Errorf("after delete want 1, got %v", data["count"])
	}

	// delete 不存在的 → 404
	r = requestWithActor("DELETE", "/api/v1/improve/memory/entries/deadbeef00000000", "", true, "alice")
	rec = dispatch(t, s, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("delete missing want 404, got %d", rec.Code)
	}
}

func TestImprove_MemoryEntries_Filter(t *testing.T) {
	s := newImproveTestServerWithMemory(t)
	dispatch(t, s, requestWithActor("POST", "/api/v1/improve/memory",
		`{"content":"a","type":"feedback","cluster":"prod"}`, true, "alice"))
	dispatch(t, s, requestWithActor("POST", "/api/v1/improve/memory",
		`{"content":"b","type":"project","cluster":"staging"}`, true, "alice"))

	r := requestWithActor("GET", "/api/v1/improve/memory/entries?cluster=prod", "", true, "alice")
	rec := dispatch(t, s, r)
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if int(data["count"].(float64)) != 1 {
		t.Errorf("cluster=prod want 1, got %v", data["count"])
	}
}

func TestImprove_MemoryEntries_DeleteRequiresAdmin(t *testing.T) {
	s := newImproveTestServerWithMemory(t)
	r := requestWithActor("DELETE", "/api/v1/improve/memory/entries/x", "", false, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusForbidden {
		t.Errorf("non-admin delete want 403, got %d", rec.Code)
	}
}

// ---- Skill dry-run ----

func TestImprove_SkillDryRun_HappyPath(t *testing.T) {
	s := newImproveTestServer(t)
	// 用一个 builtin skill（kubectl_set_image 之类）；测试参数全填
	r := requestWithActor("POST", "/api/v1/improve/skills/kubectl_set_image/dry-run",
		`{"args":{"namespace":"billing","kind":"deployment","name":"payment","container":"app","image":"x:v1.4"}}`,
		false, "alice") // 不需要 admin
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("dry-run want 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if data["skill"] != "kubectl_set_image" {
		t.Errorf("skill name mismatch: %v", data["skill"])
	}
	// result 应是 ExecResult，至少含 dry_run=true
	result := data["result"].(map[string]interface{})
	if result["dry_run"] != true {
		t.Errorf("expected dry_run=true in result, got %v", result)
	}
}

func TestImprove_SkillDryRun_UnknownSkill(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("POST", "/api/v1/improve/skills/nonexistent/dry-run",
		`{"args":{}}`, false, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("want 404, got %d", rec.Code)
	}
}

func TestImprove_SkillDryRun_BadJSON(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("POST", "/api/v1/improve/skills/kubectl_set_image/dry-run",
		`{not json}`, false, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
}

// ---- Effectiveness 批量查询 ----

func TestImprove_LessonsEffectivenessBatch_EmptyStore(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("GET", "/api/v1/improve/lessons/effectiveness", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if int(data["count"].(float64)) != 0 {
		t.Errorf("empty store want 0, got %v", data["count"])
	}
}

func TestImprove_LessonsEffectivenessBatch_ReturnsItems(t *testing.T) {
	s := newImproveTestServer(t)
	// 加 2 条 lesson
	dispatch(t, s, requestWithActor("POST", "/api/v1/improve/lessons",
		`{"skill_pattern":"kubectl_set_image","text":"l1","severity":"warn"}`, true, "alice"))
	dispatch(t, s, requestWithActor("POST", "/api/v1/improve/lessons",
		`{"skill_pattern":"helm_upgrade","text":"l2","severity":"info"}`, true, "alice"))

	r := requestWithActor("GET", "/api/v1/improve/lessons/effectiveness?baseline_days=7", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeResp(t, rec)
	data := resp.Data.(map[string]interface{})
	if int(data["count"].(float64)) != 2 {
		t.Errorf("want 2 items, got %v", data["count"])
	}
	if int(data["baseline_days"].(float64)) != 7 {
		t.Errorf("baseline_days passthrough wrong: %v", data["baseline_days"])
	}
	items := data["items"].([]interface{})
	if len(items) != 2 {
		t.Fatalf("want 2 items in list, got %d", len(items))
	}
	for _, it := range items {
		m := it.(map[string]interface{})
		if m["lesson"] == nil || m["effectiveness"] == nil {
			t.Errorf("item missing lesson or effectiveness: %v", m)
		}
		// 全新 lesson，没 outcome → verdict 应为 too_recent 或 inconclusive
		eff := m["effectiveness"].(map[string]interface{})
		verdict := eff["verdict"].(string)
		if verdict != "too_recent" && verdict != "inconclusive" {
			t.Errorf("new lesson should be too_recent/inconclusive, got %q", verdict)
		}
	}
}

// 验证路由顺序：/lessons/effectiveness 不被 /lessons/{id} 误捕
func TestImprove_LessonsEffectivenessBatch_NotShadowedByIDRoute(t *testing.T) {
	s := newImproveTestServer(t)
	r := requestWithActor("GET", "/api/v1/improve/lessons/effectiveness", "", true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code == http.StatusNotFound {
		t.Errorf("batch route should not be shadowed; got 404 (likely matched /lessons/{id}). body=%s", rec.Body.String())
	}
	if rec.Code != http.StatusOK {
		t.Errorf("want 200 from batch handler, got %d", rec.Code)
	}
}

// 同样：/lessons/re-embed POST 不应被 /lessons/{id} DELETE 之类抢
func TestImprove_LessonsReEmbed_NotShadowedByIDRoute(t *testing.T) {
	s := newImproveTestServer(t)
	// re-embed 期望 400（缺 model）；如果被 /lessons/{id} 匹配会是 405 method not allowed 或 404
	r := requestWithActor("POST", "/api/v1/improve/lessons/re-embed",
		`{"base_url":"https://x.com"}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400 (bad params), got %d body=%s", rec.Code, rec.Body.String())
	}
}

// ---- Re-embed ----

func TestImprove_ReEmbed_ParamValidation(t *testing.T) {
	s := newImproveTestServer(t)
	// 缺 base_url
	r := requestWithActor("POST", "/api/v1/improve/lessons/re-embed",
		`{"model":"text-embedding-3-small"}`, true, "alice")
	rec := dispatch(t, s, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("want 400, got %d", rec.Code)
	}
}

// 注：re-embed happy path 需要真实 embedding API，留到集成测试。
// 这里只验证参数校验。

// ---- 工具：避免 unused warning ----

var _ = bytes.NewReader
