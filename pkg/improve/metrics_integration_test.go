// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

// 验证 pkg/improve 的关键路径都正确埋点到 metrics 全局 registry。
// 这层测试不只是"调用没崩"，而是"指标真出现在 /metrics 输出里"。
//
// 注意：metrics 是进程级全局 registry，多个测试**会互相干扰**计数器值。
// 因此这里只断言"指标存在 + 单调增量"，不断绝对值。

package improve

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/st-lzh/kubelet-wuhrai/pkg/metrics"
)

// scrape 把 default registry 序列化成 Prometheus 文本格式字符串
func scrape(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	metrics.Default().WriteTo(&buf)
	return buf.String()
}

// metricLineExists 检查指标名（任意 label）是否出现。
// 兼容 counter/gauge 的 `name 1` / `name{} 1` 以及 histogram 的 `name_bucket{...}`、`name_sum`、`name_count`。
func metricLineExists(scraped, metricName string) bool {
	for _, line := range strings.Split(scraped, "\n") {
		// 跳过 HELP / TYPE 注释
		if strings.HasPrefix(line, "#") {
			continue
		}
		// counter/gauge：`name 1` / `name{labels} 1`
		if strings.HasPrefix(line, metricName+"{") || strings.HasPrefix(line, metricName+" ") {
			return true
		}
		// histogram：`name_bucket{...} / name_sum / name_count`
		for _, suffix := range []string{"_bucket{", "_sum", "_count"} {
			if strings.HasPrefix(line, metricName+suffix) {
				return true
			}
		}
	}
	return false
}

func TestMetrics_CaptureIncrementsOutcomesCounter(t *testing.T) {
	dir := t.TempDir()
	cap, err := NewCapturer(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cap.Capture(context.Background(), &Outcome{
		SkillName: "kubectl_set_image",
		ExitCode:  1,
		Status:    OutcomeFailure,
	}); err != nil {
		t.Fatal(err)
	}
	s := scrape(t)
	if !metricLineExists(s, "kubelet_wuhrai_improve_outcomes_total") {
		t.Errorf("ImproveOutcomesTotal not in scrape:\n%s", s)
	}
	// 至少包含我们刚加的 label 组合
	if !strings.Contains(s, `status="failure"`) || !strings.Contains(s, `skill="kubectl_set_image"`) {
		t.Errorf("expected status/skill labels in scrape, got:\n%s", s)
	}
}

func TestMetrics_LessonStoreAddUpdatesGauge(t *testing.T) {
	store, err := NewLessonStore(filepath.Join(t.TempDir(), "lessons.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Add(context.Background(), &Lesson{
		SkillPattern: "x", Text: "metrics-test-lesson", Severity: LessonInfo,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := scrape(t)
	if !metricLineExists(s, "kubelet_wuhrai_improve_lessons_active") {
		t.Errorf("ImproveLessonsActive not in scrape:\n%s", s)
	}
}

func TestMetrics_LessonStoreSearchRecordsHits(t *testing.T) {
	store, _ := NewLessonStore(filepath.Join(t.TempDir(), "lessons.json"), nil)
	_, _ = store.Add(context.Background(), &Lesson{
		SkillPattern: "metrics-test-skill", Text: "x", Severity: LessonInfo,
	})

	// 先拿当前 searches 计数（base）
	scrapeBefore := scrape(t)
	// 调一次 search
	_, _ = store.Search(context.Background(), SearchQuery{SkillName: "metrics-test-skill"})
	scrapeAfter := scrape(t)

	for _, name := range []string{
		"kubelet_wuhrai_improve_lesson_recall_searches_total",
		"kubelet_wuhrai_improve_lesson_recall_hits_total",
		"kubelet_wuhrai_improve_lesson_recall_duration_seconds",
	} {
		if !metricLineExists(scrapeAfter, name) {
			t.Errorf("metric %s not in scrape:\n%s", name, scrapeAfter)
		}
	}
	// before vs after 至少有差别（计数增长）
	if scrapeBefore == scrapeAfter {
		t.Errorf("scrape should differ after search call")
	}
}

func TestMetrics_AutoReflectRunCounter(t *testing.T) {
	dir := t.TempDir()
	cap, _ := NewCapturer(filepath.Join(dir, "outcomes"))
	store, _ := NewProposedLessonStore(filepath.Join(dir, "proposed.json"))

	// 灌 2 条同 sig 失败
	for i := 0; i < 2; i++ {
		_ = cap.Capture(context.Background(), &Outcome{
			SkillName: "metrics-test", Args: map[string]any{"x": "y"},
			ExitCode: 1, Status: OutcomeFailure,
		})
	}

	s := &AutoReflectScheduler{
		Capturer: cap, Store: store,
		Interval: time.Hour, MinFailures: 2, WindowDays: 7,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Start(ctx)
	defer s.Stop()

	// 等首次运行（同步发生，<100ms）
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if s.LatestStatus().TotalRuns >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	scraped := scrape(t)
	for _, name := range []string{
		"kubelet_wuhrai_improve_auto_reflect_runs_total",
		"kubelet_wuhrai_improve_auto_reflect_last_run_timestamp",
		"kubelet_wuhrai_improve_auto_reflect_proposals_added_total",
	} {
		if !metricLineExists(scraped, name) {
			t.Errorf("metric %s not in scrape:\n%s", name, scraped)
		}
	}
	// 至少有一次 success
	if !strings.Contains(scraped, `outcome="success"`) {
		t.Errorf("expected outcome=success label in scrape:\n%s", scraped)
	}
}

func TestMetrics_ProposedGaugesUpdated(t *testing.T) {
	store, _ := NewProposedLessonStore(filepath.Join(t.TempDir(), "proposed.json"))
	_, _ = store.Propose(&ProposedLesson{
		SkillPattern: "metrics-test", Text: "p1", Severity: LessonInfo,
	})

	scraped := scrape(t)
	if !metricLineExists(scraped, "kubelet_wuhrai_improve_proposed_active") {
		t.Errorf("ImproveProposedActive not in scrape:\n%s", scraped)
	}
	// 至少有 status=pending label
	if !strings.Contains(scraped, `status="pending"`) {
		t.Errorf("expected status=pending label:\n%s", scraped)
	}
}
