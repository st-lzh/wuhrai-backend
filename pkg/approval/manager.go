// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://github.com/st-lzh/kubelet-wuhrai/blob/main/LICENSE
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package approval

import (
	"fmt"
	"sync"
	"time"

	"k8s.io/klog/v2"
)

// Manager 管理待批准的命令
type Manager struct {
	pendingApprovals sync.Map // approvalId -> *PendingApproval

	hookMu       sync.RWMutex
	requestHooks []RequestHook
}

// RequestHook 在 RequestApproval 创建一条待审批后被调用。
//
// 用途：把审批请求异步推送到 Lark / 其他 IM；hook 不阻塞主流程，所有 hook
// 在 goroutine 里运行，错误只打日志。hook 不应当持有锁或做长 IO。
type RequestHook func(p *PendingApproval)

// PendingApproval 表示一个待批准的命令
type PendingApproval struct {
	ID          string
	Command     string
	Description string
	Tool        string
	Timestamp   time.Time
	Response    chan Response
	Timeout     time.Duration
}

// Response 表示批准响应
type Response struct {
	Approved bool
	Reason   string
}

var globalManager = &Manager{}

// GetManager 获取全局批准管理器
func GetManager() *Manager {
	return globalManager
}

// RequestApproval 请求用户批准执行命令
func (m *Manager) RequestApproval(id, command, description, tool string, timeout time.Duration) (*Response, error) {
	responseChan := make(chan Response, 1)

	approval := &PendingApproval{
		ID:          id,
		Command:     command,
		Description: description,
		Tool:        tool,
		Timestamp:   time.Now(),
		Response:    responseChan,
		Timeout:     timeout,
	}

	m.pendingApprovals.Store(id, approval)
	defer m.pendingApprovals.Delete(id)

	klog.V(2).Infof("⏳ [CommandApproval] 等待用户批准命令: id=%s, command=%s", id, command)

	// 异步触发所有注册的 hook（lark 推送等）。hook panic / 阻塞不影响主流程。
	m.fireRequestHooks(approval)

	// 等待响应或超时
	select {
	case response := <-responseChan:
		klog.V(2).Infof("✅ [CommandApproval] 收到用户响应: id=%s, approved=%v", id, response.Approved)
		return &response, nil
	case <-time.After(timeout):
		klog.V(2).Infof("⏰ [CommandApproval] 等待超时: id=%s", id)
		return &Response{
			Approved: false,
			Reason:   "等待用户批准超时",
		}, fmt.Errorf("approval timeout after %v", timeout)
	}
}

// RegisterRequestHook 添加一个新建审批时触发的回调。可重复调用注册多个。
func (m *Manager) RegisterRequestHook(hook RequestHook) {
	if hook == nil {
		return
	}
	m.hookMu.Lock()
	defer m.hookMu.Unlock()
	m.requestHooks = append(m.requestHooks, hook)
}

// fireRequestHooks 给每个 hook 起一个 goroutine 并 recover panic，确保
// hook 异常不会污染主流程。
func (m *Manager) fireRequestHooks(p *PendingApproval) {
	m.hookMu.RLock()
	hooks := make([]RequestHook, len(m.requestHooks))
	copy(hooks, m.requestHooks)
	m.hookMu.RUnlock()

	for _, h := range hooks {
		hook := h
		go func() {
			defer func() {
				if r := recover(); r != nil {
					klog.Errorf("[CommandApproval] hook panic: %v", r)
				}
			}()
			hook(p)
		}()
	}
}

// Range 遍历所有 pending approval，主要供测试和管理 UI 使用。
// 回调返回 false 时中止遍历。
func (m *Manager) Range(fn func(id string, p *PendingApproval) bool) {
	m.pendingApprovals.Range(func(key, value any) bool {
		idStr, ok1 := key.(string)
		approval, ok2 := value.(*PendingApproval)
		if !ok1 || !ok2 {
			return true
		}
		return fn(idStr, approval)
	})
}

// RespondToApproval 响应批准请求
func (m *Manager) RespondToApproval(id string, approved bool, reason string) error {
	value, ok := m.pendingApprovals.Load(id)
	if !ok {
		return fmt.Errorf("approval request not found or already processed: %s", id)
	}

	approval, ok := value.(*PendingApproval)
	if !ok {
		return fmt.Errorf("invalid approval data type")
	}

	select {
	case approval.Response <- Response{Approved: approved, Reason: reason}:
		klog.V(2).Infof("📤 [CommandApproval] 发送响应成功: id=%s, approved=%v", id, approved)
		return nil
	default:
		return fmt.Errorf("failed to send approval response: channel may be closed")
	}
}
