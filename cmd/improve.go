// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 本文件把 self-improving 的三件套构造抽出来，CLI / HTTP server 共用。
// 构造逻辑：
//   1. 解析 ImproveDir（空 → ~/.kubelet-wuhrai/improve/）
//   2. 派生 outcomes/ + lessons.json + proposed.json 三个路径
//   3. 按 EmbeddingBaseURL/APIKey/Model 三件套决定挂 OpenAI-compat 还是 Null embedder
//   4. 返回 Capturer + LessonStore（已 wire 好"失败自动转 lesson"）

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"k8s.io/klog/v2"

	"github.com/st-lzh/kubelet-wuhrai/pkg/improve"
)

// ImprovePipeline 把 self-improving 的核心组件打包，便于在 agent / HTTP server 之间传递。
type ImprovePipeline struct {
	Capturer   *improve.Capturer
	Lessons    *improve.LessonStore
	Embedder   improve.EmbeddingClient // 可能是 NullEmbeddingClient
	RecallTopK int

	// AutoReflectScheduler 在后台周期性跑反思器；nil → 该功能关闭。
	// 由 buildImprovePipeline 根据 opt.ImproveAutoReflectInterval 决定是否构造。
	// 调用方应在程序退出时调 Stop()。
	AutoReflect *improve.AutoReflectScheduler
}

// buildImprovePipeline 按 Options 字段构造完整 pipeline。
// opt.ImproveEnabled == false → 返回 (nil, nil)。
// 任一步失败 → 返回错误（由调用方决定是否降级关 ImproveEnabled）。
func buildImprovePipeline(opt *Options) (*ImprovePipeline, error) {
	if !opt.ImproveEnabled {
		return nil, nil
	}
	dir := opt.ImproveDir
	if dir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home dir: %w", err)
		}
		dir = filepath.Join(h, ".kubelet-wuhrai", "improve")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("mkdir improve dir %s: %w", dir, err)
	}

	// Embedder
	var embedder improve.EmbeddingClient
	if opt.ImproveEmbeddingBaseURL != "" && opt.ImproveEmbeddingModel != "" {
		embedder = improve.NewOpenAICompatEmbeddingClient(
			opt.ImproveEmbeddingBaseURL,
			opt.ImproveEmbeddingAPIKey,
			opt.ImproveEmbeddingModel,
		)
		klog.Infof("[improve] embedding 后端：%s model=%s", opt.ImproveEmbeddingBaseURL, opt.ImproveEmbeddingModel)
	} else {
		embedder = improve.NullEmbeddingClient{}
		klog.Infof("[improve] 未配置 embedding（base_url 或 model 为空），降级为 NullEmbeddingClient")
	}

	lessons, err := improve.NewLessonStore(filepath.Join(dir, "lessons.json"), embedder)
	if err != nil {
		return nil, fmt.Errorf("init LessonStore: %w", err)
	}
	cap, err := improve.NewCapturer(filepath.Join(dir, "outcomes"))
	if err != nil {
		return nil, fmt.Errorf("init Capturer: %w", err)
	}
	// 闭环：失败 outcome 自动转 lesson（默认 autoPromote=true）
	cap.SetLessonStore(lessons)

	topK := opt.ImproveRecallTopK
	if topK <= 0 {
		topK = 5
	}

	pipeline := &ImprovePipeline{
		Capturer:   cap,
		Lessons:    lessons,
		Embedder:   embedder,
		RecallTopK: topK,
	}

	// 可选：auto-reflect scheduler
	if interval, ok := parseAutoReflectInterval(opt.ImproveAutoReflectInterval); ok {
		proposedFile := filepath.Join(dir, "proposed.json")
		store, err := improve.NewProposedLessonStore(proposedFile)
		if err != nil {
			klog.Warningf("[improve] auto-reflect: 打开 proposed.json 失败，禁用自动反思：%v", err)
		} else {
			minFails := opt.ImproveAutoReflectMinFailures
			if minFails <= 0 {
				minFails = 2
			}
			windowDays := opt.ImproveAutoReflectWindowDays
			if windowDays <= 0 {
				windowDays = 7
			}
			sched := &improve.AutoReflectScheduler{
				Capturer:    cap,
				Store:       store,
				Interval:    interval,
				MinFailures: minFails,
				WindowDays:  windowDays,
				OnNewProposals: func(added, total int, newest []*improve.ProposedLesson) {
					// 默认仅 klog；main.go 在 Lark client 就绪后会用 SetOnNewProposals 替换为飞书通知。
					klog.Infof("[auto-reflect] 🔔 新提案 %d 条，待审批共 %d 条（最新 %d 条已附）",
						added, total, len(newest))
				},
			}
			go sched.Start(context.Background())
			pipeline.AutoReflect = sched
			klog.Infof("[improve] auto-reflect 已启用：interval=%v min_failures=%d window_days=%d",
				interval, minFails, windowDays)
		}
	}

	klog.Infof("[improve] self-improving 已启用：dir=%s top_k=%d auto_promote=on auto_reflect=%v",
		dir, topK, pipeline.AutoReflect != nil)
	return pipeline, nil
}

// parseAutoReflectInterval 解析 --improve-auto-reflect-interval 字符串。
// 返回 (interval, true) 表示启用；返回 (0, false) 表示禁用。
// 接受 Go duration 语法（"24h" / "30m" / "1h30m"）；"0" / 空 / 无效 → 禁用。
func parseAutoReflectInterval(s string) (time.Duration, bool) {
	if s == "" || s == "0" {
		return 0, false
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		klog.Warningf("[improve] auto-reflect-interval %q 无效（需 Go duration 语法如 '24h'），禁用", s)
		return 0, false
	}
	return d, true
}
