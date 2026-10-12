// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package http

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/st-lzh/kubelet-wuhrai/pkg/approval"
)

// newTestLarkApprovalServer 构造一个仅注册 lark 审批回调的 Server 用于测试。
// 不真正初始化 larkClient——hook 不在测试中触发，只测 HTTP 端点行为。
func newTestLarkApprovalServer(t *testing.T, cfg *LarkApprovalConfig) *Server {
	t.Helper()
	router := mux.NewRouter()
	s := &Server{
		router: router,
		agentConfig: &AgentConfig{
			LarkApprovalConfig: cfg,
		},
	}
	api := router.PathPrefix("/api").Subrouter()
	api.HandleFunc("/approvals/lark/respond", s.handleLarkApprovalRespond).Methods("GET")
	return s
}

func TestBuildLarkRespondURL_QueryEscape(t *testing.T) {
	got := buildLarkRespondURL("https://ops.example.com/", "id with space", "approve", "tok&en")
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	if parsed.Path != "/api/approvals/lark/respond" {
		t.Fatalf("unexpected path: %s", parsed.Path)
	}
	q := parsed.Query()
	if q.Get("id") != "id with space" {
		t.Errorf("id not round-tripped, got %q", q.Get("id"))
	}
	if q.Get("token") != "tok&en" {
		t.Errorf("token not round-tripped, got %q", q.Get("token"))
	}
	if q.Get("action") != "approve" {
		t.Errorf("action wrong: %q", q.Get("action"))
	}
}

func TestHandleLarkApprovalRespond_TokenGate(t *testing.T) {
	cfg := &LarkApprovalConfig{
		ChatID:          "chat",
		CallbackBaseURL: "https://ops.example.com",
		SharedToken:     strings.Repeat("a", 40),
	}
	s := newTestLarkApprovalServer(t, cfg)

	req := httptest.NewRequest("GET", "/api/approvals/lark/respond?id=x&action=approve&token=wrong", nil)
	rr := httptest.NewRecorder()
	s.router.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestHandleLarkApprovalRespond_MissingID(t *testing.T) {
	tok := strings.Repeat("k", 40)
	cfg := &LarkApprovalConfig{ChatID: "c", CallbackBaseURL: "https://x", SharedToken: tok}
	s := newTestLarkApprovalServer(t, cfg)

	req := httptest.NewRequest("GET", "/api/approvals/lark/respond?action=approve&token="+tok, nil)
	rr := httptest.NewRecorder()
	s.router.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rr.Code)
	}
}

func TestHandleLarkApprovalRespond_BadAction(t *testing.T) {
	tok := strings.Repeat("k", 40)
	cfg := &LarkApprovalConfig{ChatID: "c", CallbackBaseURL: "https://x", SharedToken: tok}
	s := newTestLarkApprovalServer(t, cfg)

	req := httptest.NewRequest("GET", "/api/approvals/lark/respond?id=42&action=maybe&token="+tok, nil)
	rr := httptest.NewRecorder()
	s.router.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rr.Code)
	}
}

func TestHandleLarkApprovalRespond_NotConfigured(t *testing.T) {
	s := newTestLarkApprovalServer(t, nil)
	req := httptest.NewRequest("GET", "/api/approvals/lark/respond?id=x&action=approve&token=t", nil)
	rr := httptest.NewRecorder()
	s.router.ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", rr.Code)
	}
}

// TestHandleLarkApprovalRespond_FullRoundTrip 端到端：开 RequestApproval，收回调，确认主流程拿到 approve。
func TestHandleLarkApprovalRespond_FullRoundTrip(t *testing.T) {
	tok := strings.Repeat("z", 40)
	cfg := &LarkApprovalConfig{ChatID: "c", CallbackBaseURL: "https://x", SharedToken: tok}
	s := newTestLarkApprovalServer(t, cfg)

	mgr := approval.GetManager()
	approvalID := "test-approval-roundtrip"

	respCh := make(chan *approval.Response, 1)
	go func() {
		// RequestApproval 会阻塞直到 RespondToApproval 被调用或超时。
		r, err := mgr.RequestApproval(approvalID, "echo hi", "test", "shell", 3*time.Second)
		if err != nil {
			t.Errorf("RequestApproval err: %v", err)
		}
		respCh <- r
	}()

	// 给 manager 一点时间把 pending approval 写到 sync.Map，避免 race。
	time.Sleep(50 * time.Millisecond)

	req := httptest.NewRequest("GET",
		"/api/approvals/lark/respond?id="+approvalID+"&action=approve&token="+tok, nil)
	rr := httptest.NewRecorder()
	s.router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("respond endpoint returned %d body=%s", rr.Code, rr.Body.String())
	}

	select {
	case r := <-respCh:
		if r == nil || !r.Approved {
			t.Errorf("expected approved=true, got %+v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RequestApproval never returned after webhook callback")
	}
}

// TestRegisterRequestHook_FiresAsync 验证 RegisterRequestHook 注册的回调在 RequestApproval 时被调用。
func TestRegisterRequestHook_FiresAsync(t *testing.T) {
	mgr := approval.GetManager()
	called := make(chan string, 1)
	mgr.RegisterRequestHook(func(p *approval.PendingApproval) {
		called <- p.ID
	})

	approvalID := "test-hook-fires"
	go func() {
		_, _ = mgr.RequestApproval(approvalID, "ls", "", "shell", 1*time.Second)
	}()

	select {
	case id := <-called:
		if id != approvalID {
			t.Errorf("hook got id=%s want %s", id, approvalID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("hook never fired")
	}

	// 让主 goroutine 的 RequestApproval 自然超时退出，避免 goroutine 泄露。
	_ = mgr.RespondToApproval(approvalID, false, "test cleanup")
}
