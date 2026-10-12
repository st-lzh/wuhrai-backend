package http

import (
	"net/http"

	"github.com/gorilla/mux"
	"github.com/st-lzh/kubelet-wuhrai/pkg/approval"
	"k8s.io/klog/v2"
)

// ApprovalRequest 表示批准/拒绝请求
type ApprovalRequest struct {
	Reason     string `json:"reason,omitempty"`
	ApproveAll bool   `json:"approveAll,omitempty"` // 本次会话全部批准
}

// ApprovalResponseData 表示批准API的响应
type ApprovalResponseData struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
}

// commandApproveHandler 处理命令批准请求
func (s *Server) commandApproveHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(2).Info("📥 [API] 收到命令批准请求")

	// 从URL路径参数获取approvalId
	vars := mux.Vars(r)
	approvalID := vars["approvalId"]

	if approvalID == "" {
		s.sendErrorResponse(w, "approvalId is required in URL path", http.StatusBadRequest)
		return
	}

	// 解析请求体，获取 approveAll 标记
	var req ApprovalRequest
	_ = s.parseJSONRequest(r, &req) // 允许空 body

	reason := req.Reason
	if req.ApproveAll {
		reason = "approve_all"
		klog.V(2).Infof("🔓 [API] 用户选择本次会话全部批准: approvalId=%s", approvalID)
	}

	klog.V(2).Infof("🔍 [API] 处理批准请求: approvalId=%s, approveAll=%v", approvalID, req.ApproveAll)

	manager := approval.GetManager()
	if err := manager.RespondToApproval(approvalID, true, reason); err != nil {
		klog.Errorf("❌ [API] 响应批准失败: %v", err)
		s.sendErrorResponse(w, err.Error(), http.StatusNotFound)
		return
	}

	response := ApprovalResponseData{
		Success: true,
		Message: "Approval response recorded",
	}

	klog.V(2).Infof("✅ [API] 批准请求处理成功: approvalId=%s", approvalID)
	s.sendJSONResponse(w, response, http.StatusOK)
}

// commandRejectHandler 处理命令拒绝请求
func (s *Server) commandRejectHandler(w http.ResponseWriter, r *http.Request) {
	klog.V(2).Info("📥 [API] 收到命令拒绝请求")

	// 🔥 从URL路径参数获取approvalId
	vars := mux.Vars(r)
	approvalID := vars["approvalId"]

	if approvalID == "" {
		s.sendErrorResponse(w, "approvalId is required in URL path", http.StatusBadRequest)
		return
	}

	// 从请求体获取reason（可选）
	var req ApprovalRequest
	reason := ""
	if err := s.parseJSONRequest(r, &req); err == nil {
		reason = req.Reason
	}

	klog.V(2).Infof("🔍 [API] 处理拒绝请求: approvalId=%s, reason=%s", approvalID, reason)

	manager := approval.GetManager()
	if err := manager.RespondToApproval(approvalID, false, reason); err != nil {
		klog.Errorf("❌ [API] 响应拒绝失败: %v", err)
		s.sendErrorResponse(w, err.Error(), http.StatusNotFound)
		return
	}

	response := ApprovalResponseData{
		Success: true,
		Message: "Rejection response recorded",
	}

	klog.V(2).Infof("✅ [API] 拒绝请求处理成功: approvalId=%s", approvalID)
	s.sendJSONResponse(w, response, http.StatusOK)
}
