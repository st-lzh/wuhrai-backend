// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 自动反思调度器：在后台周期性跑 RunReflection，免运维忘记。
//
// 设计：
//   - 一个 goroutine + ticker；间隔由 Interval 控制（0 → 不启动）
//   - 启动后立刻跑一次（用户希望看到马上有反馈），之后按 Interval 触发
//   - 每次跑 RunReflection 都更新 Status；通过 LatestStatus() 读取
//   - 当一轮 reflect 新增 >0 提案时，调可选的 OnNewProposals 回调
//     （未来可挂飞书/微信通知；本文件不依赖 lark 包，保持独立）
//   - Stop() 通过 ctx cancel 立刻退出 goroutine；不阻塞
//
// 失败处理：单次 reflect 失败仅 klog，不阻塞下一次。

package improve

import (
	"context"
	"sync"
	"time"

	"k8s.io/klog/v2"

	"github.com/st-lzh/kubelet-wuhrai/pkg/metrics"
)

// ReflectStatus 记录最近一次反思的结果（供 UI 展示）。
type ReflectStatus struct {
	Enabled          bool          `json:"enabled"`                 // 调度器是否启用
	Interval         time.Duration `json:"interval"`                // 间隔（纳秒；前端转换）
	IntervalSeconds  int           `json:"interval_seconds"`        // 间隔（秒；方便前端展示）
	MinFailures      int           `json:"min_failures"`            // 触发阈值
	WindowSeconds    int           `json:"window_seconds"`          // 回看窗（秒）
	LastRunAt        time.Time     `json:"last_run_at,omitempty"`   // 上次跑的时间
	LastAdded        int           `json:"last_added"`              // 上次新增提案数
	LastSkipped      int           `json:"last_skipped"`            // 上次跳过（已存在）数
	LastError        string        `json:"last_error,omitempty"`    // 上次错误信息
	NextRunAt        time.Time     `json:"next_run_at,omitempty"`   // 下次预计运行时间
	TotalRuns        int           `json:"total_runs"`              // 总运行次数（自启动起）
	TotalAdded       int           `json:"total_added"`             // 累计新增提案数
}

// NewProposalsCallback 当一轮反思新增 >0 提案时调用。
//
// 参数：
//   - added         本轮新增提案数（>0 才会触发回调）
//   - totalPending  当前队列里待审批的总数
//   - newest        队列中最新的提案（按 ProposedAt 倒序，**已截最多 5 条**）
//                   便于回调直接展示一份摘要给用户而无需再 fetch
//
// 失败安全：回调 panic 会被 recover；不阻塞 scheduler。可挂飞书/微信通知。
type NewProposalsCallback func(added int, totalPending int, newest []*ProposedLesson)

// 回调摘要里最多带几条提案（防 Lark 卡片过长）
const callbackMaxNewest = 5

// AutoReflectScheduler 在后台周期性跑反思器。
//
// 用法：
//
//	sched := &AutoReflectScheduler{
//	    Capturer:    cap,
//	    Store:       proposedStore,
//	    Interval:    24 * time.Hour,
//	    MinFailures: 2,
//	    WindowDays:  7,
//	}
//	go sched.Start(ctx)
//	defer sched.Stop()
//
//	// 任何时候：
//	status := sched.LatestStatus()
type AutoReflectScheduler struct {
	// Capturer 来源：outcomes 历史。nil → Start 会立刻报错。
	Capturer *Capturer
	// Store 目标：提案队列。nil → Start 会立刻报错。
	Store *ProposedLessonStore
	// Interval 触发间隔；<=0 → 不启动（用户没开自动）。
	Interval time.Duration
	// WindowDays 每次反思的回看时间窗（天）。<=0 → 默认 7。
	WindowDays int
	// MinFailures 同 args 签名失败至少多少次才起草。<=0 → 默认 2。
	MinFailures int
	// OnNewProposals 当 added > 0 时调用；nil 不做事。
	OnNewProposals NewProposalsCallback

	// 内部状态
	mu     sync.RWMutex
	status ReflectStatus
	cancel context.CancelFunc
	done   chan struct{}
}

// Start 启动调度器。阻塞直到 ctx 取消或 Stop 被调用。
// 应该用 `go sched.Start(ctx)` 调用。
//
// Interval <=0 → 立刻返回（不启动）。
// 必备字段缺失 → 立刻返回 + klog 警告（不 panic）。
func (s *AutoReflectScheduler) Start(parent context.Context) {
	if s.Interval <= 0 {
		klog.V(2).Info("[auto-reflect] disabled (Interval <= 0)")
		return
	}
	if s.Capturer == nil || s.Store == nil {
		klog.Warningf("[auto-reflect] missing Capturer or Store; not starting")
		return
	}

	// 默认值
	minFails := s.MinFailures
	if minFails <= 0 {
		minFails = 2
	}
	windowDays := s.WindowDays
	if windowDays <= 0 {
		windowDays = 7
	}

	ctx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	s.cancel = cancel
	s.done = make(chan struct{})
	s.status = ReflectStatus{
		Enabled:         true,
		Interval:        s.Interval,
		IntervalSeconds: int(s.Interval.Seconds()),
		MinFailures:     minFails,
		WindowSeconds:   windowDays * 86400,
	}
	s.mu.Unlock()

	defer close(s.done)

	klog.Infof("[auto-reflect] started: interval=%v window_days=%d min_failures=%d",
		s.Interval, windowDays, minFails)

	// 立刻跑一次让 UI 马上有数据
	s.runOnce(ctx, minFails, windowDays)

	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()

	for {
		// 设下次预计时间
		s.mu.Lock()
		s.status.NextRunAt = time.Now().Add(s.Interval)
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			klog.Infof("[auto-reflect] stopped")
			return
		case <-ticker.C:
			s.runOnce(ctx, minFails, windowDays)
		}
	}
}

// Stop 停止调度器；阻塞到 goroutine 实际退出（或 1 秒超时兜底）。
// 可多次安全调用；未 Start 时 noop。
func (s *AutoReflectScheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	done := s.done
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(time.Second):
			klog.Warningf("[auto-reflect] stop timed out")
		}
	}
}

// LatestStatus 返回最近一次（或当前）状态的快照（深拷贝）。
func (s *AutoReflectScheduler) LatestStatus() ReflectStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

// SetOnNewProposals 替换回调（线程安全）。允许 Start 之后再设置——
// 用于 main.go 在 Lark client 就绪后才挂接通知。
// nil → 清空回调（不再通知）。
func (s *AutoReflectScheduler) SetOnNewProposals(cb NewProposalsCallback) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.OnNewProposals = cb
}

// runOnce 跑一次反思；更新 status。
// 总是用 DeterministicReflector（不依赖 LLM 配置；CLI/HTTP 手动触发才允许 LLM）。
func (s *AutoReflectScheduler) runOnce(ctx context.Context, minFails, windowDays int) {
	since := time.Now().AddDate(0, 0, -windowDays)
	reflector := &DeterministicReflector{MinFailures: minFails}

	added, skipped, err := RunReflection(ctx, s.Capturer, s.Store, reflector, since)

	now := time.Now()
	s.mu.Lock()
	s.status.LastRunAt = now
	s.status.TotalRuns++
	if err != nil {
		s.status.LastError = err.Error()
		s.status.LastAdded = 0
		s.status.LastSkipped = 0
		s.mu.Unlock()
		klog.Warningf("[auto-reflect] run failed: %v", err)
		// 埋点：失败计数
		metrics.ImproveAutoReflectRunsTotal.Inc("error")
		return
	}
	s.status.LastError = ""
	s.status.LastAdded = added
	s.status.LastSkipped = skipped
	s.status.TotalAdded += added
	cb := s.OnNewProposals
	s.mu.Unlock()

	// 埋点
	metrics.ImproveAutoReflectRunsTotal.Inc("success")
	metrics.ImproveAutoReflectLastRunTimestamp.Set(float64(now.Unix()))
	if added > 0 {
		metrics.ImproveAutoReflectProposalsAdded.Add(int64(added))
	}

	pending := s.Store.Pending()
	pendingTotal := len(pending)
	klog.Infof("[auto-reflect] run done: added=%d skipped=%d pending_total=%d",
		added, skipped, pendingTotal)

	if cb != nil && added > 0 {
		// 截最新 N 条传给回调（便于通知卡片直接展示摘要）
		newest := pending
		if len(newest) > callbackMaxNewest {
			newest = newest[:callbackMaxNewest]
		}
		// 复制切片避免回调内部持有 store 内部数据被并发改
		copied := make([]*ProposedLesson, len(newest))
		copy(copied, newest)

		// 在 goroutine 里安全调用，防止回调 panic / 慢调用阻塞下次反思
		go func(callback NewProposalsCallback, items []*ProposedLesson) {
			defer func() {
				if r := recover(); r != nil {
					klog.Errorf("[auto-reflect] OnNewProposals panic: %v", r)
				}
			}()
			callback(added, pendingTotal, items)
		}(cb, copied)
	}
}
