// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestCounterAddRender(t *testing.T) {
	reg := NewRegistry()
	c := NewCounter(reg, "test_counter_total", "test", "route", "method")
	c.Inc("/api/x", "GET")
	c.Inc("/api/x", "GET")
	c.Add(3, "/api/y", "POST")
	c.Add(-1, "/api/y", "POST") // 负数被忽略

	out := RenderForTest(reg)
	if !strings.Contains(out, `test_counter_total{route="/api/x",method="GET"} 2`) {
		t.Errorf("missing counter line for x:GET, got:\n%s", out)
	}
	if !strings.Contains(out, `test_counter_total{route="/api/y",method="POST"} 3`) {
		t.Errorf("missing counter line for y:POST, got:\n%s", out)
	}
	if !strings.Contains(out, "# TYPE test_counter_total counter") {
		t.Errorf("missing TYPE header, got:\n%s", out)
	}
}

func TestGaugeSetIncDec(t *testing.T) {
	reg := NewRegistry()
	g := NewGauge(reg, "test_gauge", "test")
	g.Set(5)
	g.Inc()
	g.Inc()
	g.Dec()
	g.Add(0.5)

	out := RenderForTest(reg)
	if !strings.Contains(out, "test_gauge 6.5") {
		t.Errorf("expected gauge = 6.5, got:\n%s", out)
	}
}

func TestHistogramObserve(t *testing.T) {
	reg := NewRegistry()
	h := NewHistogram(reg, "test_hist_seconds", "test", []float64{0.1, 1, 10}, "route")
	h.Observe(0.05, "/a")
	h.Observe(0.5, "/a")
	h.Observe(5, "/a")
	h.Observe(50, "/a") // 落入 +Inf

	out := RenderForTest(reg)
	// 累计 bucket：le=0.1 → 1; le=1 → 2; le=10 → 3; +Inf → 4
	want := []string{
		`test_hist_seconds_bucket{route="/a",le="0.1"} 1`,
		`test_hist_seconds_bucket{route="/a",le="1"} 2`,
		`test_hist_seconds_bucket{route="/a",le="10"} 3`,
		`test_hist_seconds_bucket{route="/a",le="+Inf"} 4`,
		`test_hist_seconds_sum{route="/a"} 55.55`,
		`test_hist_seconds_count{route="/a"} 4`,
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in output:\n%s", w, out)
		}
	}
}

func TestHandlerContentType(t *testing.T) {
	reg := NewRegistry()
	NewCounter(reg, "x_total", "x").Inc()
	srv := httptest.NewServer(reg.Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
		t.Errorf("wrong content-type %q", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "# TYPE x_total counter") {
		t.Errorf("missing TYPE line, got:\n%s", body)
	}
}

func TestEscapeLabel(t *testing.T) {
	reg := NewRegistry()
	c := NewCounter(reg, "esc_total", "esc", "msg")
	c.Inc("hello\n\"world\\")
	out := RenderForTest(reg)
	if !strings.Contains(out, `msg="hello\n\"world\\"`) {
		t.Errorf("escape wrong, got:\n%s", out)
	}
}

func TestConcurrentCounter(t *testing.T) {
	reg := NewRegistry()
	c := NewCounter(reg, "race_total", "race", "k")
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				c.Inc("a")
			}
		}()
	}
	wg.Wait()
	out := RenderForTest(reg)
	if !strings.Contains(out, `race_total{k="a"} 100000`) {
		t.Errorf("race counter wrong, got:\n%s", out)
	}
}

func TestResetForTest(t *testing.T) {
	restore := ResetForTest()
	defer restore()
	// 在重置后的 default 上注册一个，验证 default 是新的
	NewCounter(Default(), "fresh_total", "fresh").Inc()
	out := RenderForTest(Default())
	if !strings.Contains(out, "fresh_total 1") {
		t.Errorf("expected fresh counter in default registry, got:\n%s", out)
	}
}
