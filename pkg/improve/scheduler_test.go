// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package improve

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---- helpers ----

func newSchedFixture(t *testing.T) (*Capturer, *ProposedLessonStore) {
	t.Helper()
	dir := t.TempDir()
	cap, err := NewCapturer(filepath.Join(dir, "outcomes"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewProposedLessonStore(filepath.Join(dir, "proposed.json"))
	if err != nil {
		t.Fatal(err)
	}
	return cap, store
}

// 灌 N 条同 sig 失败 outcome
func seedFailures(t *testing.T, c *Capturer, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := c.Capture(context.Background(), &Outcome{
			SkillName:  "kubectl_test",
			Args:       map[string]any{"x": "y"},
			ExitCode:   1,
			StderrTail: "boom",
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// ---- 不启动场景 ----

func TestScheduler_DoesNotStartIfIntervalZero(t *testing.T) {
	cap, store := newSchedFixture(t)
	s := &AutoReflectScheduler{Capturer: cap, Store: store, Interval: 0}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		s.Start(ctx)
		close(done)
	}()
	select {
	case <-done:
		// good，立刻返回
	case <-time.After(200 * time.Millisecond):
		t.Errorf("Start should return immediately when Interval<=0")
	}
	if s.LatestStatus().Enabled {
		t.Errorf("Enabled should be false")
	}
}

func TestScheduler_DoesNotStartIfDepsMissing(t *testing.T) {
	s := &AutoReflectScheduler{Interval: time.Hour} // nil capturer + store
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		s.Start(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Errorf("Start should return immediately on missing deps")
	}
}

// ---- 启动 + 立即第一次跑 ----

func TestScheduler_RunsImmediatelyOnStart(t *testing.T) {
	cap, store := newSchedFixture(t)
	seedFailures(t, cap, 3)

	s := &AutoReflectScheduler{
		Capturer:    cap,
		Store:       store,
		Interval:    time.Hour, // 大 interval；只跑首次
		MinFailures: 2,
		WindowDays:  7,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Start(ctx)
	defer s.Stop()

	// 等首次跑完（首跑是同步的，应该 <100ms）
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if s.LatestStatus().TotalRuns >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	st := s.LatestStatus()
	if st.TotalRuns < 1 {
		t.Fatalf("expected TotalRuns >= 1, got %d", st.TotalRuns)
	}
	if st.LastAdded < 1 {
		t.Errorf("expected at least 1 proposal added, got %d", st.LastAdded)
	}
	if st.LastError != "" {
		t.Errorf("expected no error, got %q", st.LastError)
	}
	if st.LastRunAt.IsZero() {
		t.Errorf("LastRunAt should be set")
	}
	if len(store.Pending()) < 1 {
		t.Errorf("expected pending proposals in store")
	}
}

// ---- 多次 tick ----

func TestScheduler_TicksRepeatedly(t *testing.T) {
	cap, store := newSchedFixture(t)
	seedFailures(t, cap, 2)

	s := &AutoReflectScheduler{
		Capturer:    cap,
		Store:       store,
		Interval:    30 * time.Millisecond, // 快节奏
		MinFailures: 2,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Start(ctx)
	defer s.Stop()

	// 等待至少 3 次运行
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if s.LatestStatus().TotalRuns >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := s.LatestStatus().TotalRuns; got < 3 {
		t.Errorf("expected >=3 runs in 1s, got %d", got)
	}
}

// ---- OnNewProposals 回调 ----

func TestScheduler_FiresCallbackOnNewProposals(t *testing.T) {
	cap, store := newSchedFixture(t)
	seedFailures(t, cap, 3)

	var calls int32
	var lastAdded int32
	s := &AutoReflectScheduler{
		Capturer:    cap,
		Store:       store,
		Interval:    time.Hour,
		MinFailures: 2,
		OnNewProposals: func(added, total int, newest []*ProposedLesson) {
			atomic.AddInt32(&calls, 1)
			atomic.StoreInt32(&lastAdded, int32(added))
			// 验证 newest 已被填充且不超过 5 条
			if len(newest) == 0 {
				t.Error("expected newest to be non-empty")
			}
			if len(newest) > callbackMaxNewest {
				t.Errorf("newest should be capped at %d, got %d", callbackMaxNewest, len(newest))
			}
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Start(ctx)
	defer s.Stop()

	// 等首次跑 + 回调
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if atomic.LoadInt32(&calls) >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Errorf("callback should fire exactly once for first run, got %d", calls)
	}
	if atomic.LoadInt32(&lastAdded) < 1 {
		t.Errorf("callback should receive added>=1, got %d", lastAdded)
	}
}

func TestScheduler_DoesNotFireCallbackIfNoNewProposals(t *testing.T) {
	cap, store := newSchedFixture(t)
	// 不灌 outcomes → 反思无新提案

	var calls int32
	s := &AutoReflectScheduler{
		Capturer:       cap,
		Store:          store,
		Interval:       time.Hour,
		MinFailures:    2,
		OnNewProposals: func(int, int, []*ProposedLesson) { atomic.AddInt32(&calls, 1) },
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Start(ctx)
	defer s.Stop()

	// 给点时间让首跑完成
	time.Sleep(200 * time.Millisecond)
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Errorf("callback should not fire when no new proposals; got %d", got)
	}
}

// ---- 回调 panic 不挂掉 scheduler ----

func TestScheduler_CallbackPanicDoesNotKillScheduler(t *testing.T) {
	cap, store := newSchedFixture(t)
	seedFailures(t, cap, 3)

	s := &AutoReflectScheduler{
		Capturer:    cap,
		Store:       store,
		Interval:    30 * time.Millisecond,
		MinFailures: 2,
		OnNewProposals: func(int, int, []*ProposedLesson) {
			panic("intentional test panic")
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Start(ctx)
	defer s.Stop()

	// 等多次运行
	deadline := time.Now().Add(700 * time.Millisecond)
	for time.Now().Before(deadline) {
		if s.LatestStatus().TotalRuns >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := s.LatestStatus().TotalRuns; got < 3 {
		t.Errorf("scheduler should keep running despite callback panic, got TotalRuns=%d", got)
	}
}

// ---- Stop ----

func TestScheduler_StopReturnsQuickly(t *testing.T) {
	cap, store := newSchedFixture(t)
	s := &AutoReflectScheduler{
		Capturer:    cap,
		Store:       store,
		Interval:    time.Hour,
		MinFailures: 2,
	}
	ctx := context.Background()
	go s.Start(ctx)
	// 等首跑完成
	time.Sleep(100 * time.Millisecond)

	stopDone := make(chan struct{})
	go func() {
		s.Stop()
		close(stopDone)
	}()
	select {
	case <-stopDone:
		// good
	case <-time.After(2 * time.Second):
		t.Errorf("Stop should return within 2s")
	}
}

func TestScheduler_StopBeforeStartIsNoop(t *testing.T) {
	s := &AutoReflectScheduler{}
	s.Stop() // 不应该 panic
}

// ---- SetOnNewProposals 后期挂接 ----

func TestScheduler_SetCallbackAfterStart(t *testing.T) {
	cap, store := newSchedFixture(t)
	seedFailures(t, cap, 3)

	s := &AutoReflectScheduler{
		Capturer:    cap,
		Store:       store,
		Interval:    30 * time.Millisecond,
		MinFailures: 2,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Start(ctx)
	defer s.Stop()

	// 等首跑结束（无 cb）
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if s.LatestStatus().TotalRuns >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 后期挂接回调
	var fired int32
	s.SetOnNewProposals(func(added, total int, newest []*ProposedLesson) {
		atomic.AddInt32(&fired, 1)
	})

	// 之后几次 tick 应触发——但 added 通常为 0（同 sig 已入队，Propose 返回 false）。
	// 所以这个 case 主要验证 SetOnNewProposals 不会 race 也不 panic。
	deadline = time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if s.LatestStatus().TotalRuns >= 5 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := s.LatestStatus().TotalRuns; got < 5 {
		t.Errorf("expected >=5 runs, got %d", got)
	}
	// fired 是 0 也 ok（提案已去重）；这个 case 只是验证不 panic / 不 race
}

// ---- 并发安全：LatestStatus 与 runOnce 不打架 ----

func TestScheduler_ConcurrentStatusRead(t *testing.T) {
	cap, store := newSchedFixture(t)
	seedFailures(t, cap, 2)

	s := &AutoReflectScheduler{
		Capturer:    cap,
		Store:       store,
		Interval:    20 * time.Millisecond,
		MinFailures: 2,
	}
	ctx := context.Background()
	go s.Start(ctx)
	defer s.Stop() // 确保 TempDir 清理前 goroutine 已退出

	// 多个 reader 并发读
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = s.LatestStatus()
			}
		}()
	}
	wg.Wait()
	// 不 race 即视为通过
}
