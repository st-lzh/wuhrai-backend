// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.
//
// 极简自研指标包：实现 P1-10 的 MVP 需求。
// ----------------------------------------------------------------------
// 设计取舍（为什么不直接引 prometheus/client_golang）：
//   - 一个 client_golang 拉进来近 5MB 依赖（含 prometheus/common + procfs），
//     当前后端只需要 < 20 个指标，不值得。
//   - Prometheus exposition 格式（text/plain v0.0.4）本身就 trivial，
//     一个文件足够。
//   - 任何时候要切到上游库都是替换实现、保留同名 var —— 没有锁死。
//
// 支持的指标类型：
//   - Counter   ：单调累加（带 label）
//   - Gauge     ：可任意增减（带 label）
//   - Histogram ：固定 bucket 直方图（带 label），输出 _bucket / _sum / _count
//
// label 用 []string 预声明顺序，调用方按顺序传 label value；不传任何 label
// 时也允许（视为 0 维）。
//
// 该包**不引外部依赖**，并发安全（每个 metric 内部用 mutex / atomic）。

package metrics

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// DefaultLatencyBuckets 通用延迟桶（秒）；覆盖 HTTP（亚秒）到 SSH/agent（多秒）量级。
var DefaultLatencyBuckets = []float64{0.005, 0.025, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120}

// TokenSizeBuckets 用于 token 数量直方图（agent context size）。
var TokenSizeBuckets = []float64{1024, 4096, 16384, 32768, 65536, 131072, 200000}

// ----- Registry -----

// Metric 是注册到 Registry 的可写出对象。
type Metric interface {
	name() string
	help() string
	kind() string
	write(w io.Writer)
}

// Registry 持有一组指标，提供 Prometheus text/plain 渲染。
type Registry struct {
	mu      sync.RWMutex
	metrics map[string]Metric
}

// NewRegistry 创建新的 Registry。
func NewRegistry() *Registry {
	return &Registry{metrics: map[string]Metric{}}
}

// Register 注册一个指标；同名注册视为覆盖（便于测试 ResetRegistry）。
// 生产路径在包初始化时调用一次即可。
func (r *Registry) Register(m Metric) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.metrics[m.name()] = m
}

// Handler 返回 /metrics 的 http.Handler。
// Content-Type 严格按 Prometheus exposition format 0.0.4 输出。
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		r.WriteTo(w)
	})
}

// WriteTo 把所有注册指标按 name 字典序写到 w。
func (r *Registry) WriteTo(w io.Writer) {
	r.mu.RLock()
	names := make([]string, 0, len(r.metrics))
	for n := range r.metrics {
		names = append(names, n)
	}
	r.mu.RUnlock()
	sort.Strings(names)

	for _, n := range names {
		r.mu.RLock()
		m := r.metrics[n]
		r.mu.RUnlock()
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", m.name(), m.help(), m.name(), m.kind())
		m.write(w)
	}
}

// 默认进程级 Registry。所有子包都向它注册。
var defaultRegistry = NewRegistry()

// Default 返回默认 Registry。
func Default() *Registry { return defaultRegistry }

// ResetForTest 仅供单测使用：替换默认 Registry 为新空 Registry。
// 调用方需在 t.Cleanup 中调用返回的 restore 函数。
func ResetForTest() (restore func()) {
	old := defaultRegistry
	defaultRegistry = NewRegistry()
	return func() { defaultRegistry = old }
}

// ----- 共享：label key 编解码 -----

// encodeKey 按 label value 顺序拼成一个稳定字符串，做 map key。
// 空字符串保留为空（避免 "a=" 与 "a=\u0000" 撞键）。
func encodeKey(values []string) string {
	if len(values) == 0 {
		return ""
	}
	// \x1f 作分隔符，几乎不可能出现在合法 label value 里。
	return strings.Join(values, "\x1f")
}

// decodeKey 还原 encodeKey 的逆操作。
func decodeKey(key string) []string {
	if key == "" {
		return nil
	}
	return strings.Split(key, "\x1f")
}

// renderLabels 把 (names, values) 渲染成 `{k="v",k2="v2"}`；空标签返回 ""。
func renderLabels(names []string, key string) string {
	if len(names) == 0 {
		return ""
	}
	values := decodeKey(key)
	if len(values) != len(names) {
		// 防御性：异常对齐时回退为单空标签集合
		return ""
	}
	var b strings.Builder
	b.WriteString("{")
	for i, n := range names {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(n)
		b.WriteString("=\"")
		b.WriteString(escapeLabel(values[i]))
		b.WriteString("\"")
	}
	b.WriteString("}")
	return b.String()
}

// renderLabelsExtra 在已有 base labels 基础上追加一对额外 label（用于 histogram bucket 的 le=）。
func renderLabelsExtra(names []string, key string, extraK, extraV string) string {
	if len(names) == 0 {
		return fmt.Sprintf("{%s=\"%s\"}", extraK, escapeLabel(extraV))
	}
	values := decodeKey(key)
	if len(values) != len(names) {
		return fmt.Sprintf("{%s=\"%s\"}", extraK, escapeLabel(extraV))
	}
	var b strings.Builder
	b.WriteString("{")
	for i, n := range names {
		b.WriteString(n)
		b.WriteString("=\"")
		b.WriteString(escapeLabel(values[i]))
		b.WriteString("\",")
	}
	b.WriteString(extraK)
	b.WriteString("=\"")
	b.WriteString(escapeLabel(extraV))
	b.WriteString("\"}")
	return b.String()
}

// escapeLabel 按 exposition format 规范转义 \ " \n
func escapeLabel(s string) string {
	if !strings.ContainsAny(s, "\\\"\n") {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString("\\\\")
		case '"':
			b.WriteString("\\\"")
		case '\n':
			b.WriteString("\\n")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ----- Counter -----

// Counter 单调累加计数器。
type Counter struct {
	n, h       string
	labelNames []string

	mu     sync.RWMutex
	values map[string]*int64
}

// NewCounter 创建并注册一个 Counter。
// labels 是预声明的 label name 顺序；不带 label 时传 nil 或 []。
func NewCounter(reg *Registry, name, help string, labels ...string) *Counter {
	c := &Counter{
		n:          name,
		h:          help,
		labelNames: labels,
		values:     map[string]*int64{},
	}
	reg.Register(c)
	return c
}

// Inc Add(1, ...)
func (c *Counter) Inc(labels ...string) { c.Add(1, labels...) }

// Add 累加；v 为负数会被忽略（Counter 单调性）。
func (c *Counter) Add(v int64, labels ...string) {
	if v < 0 {
		return
	}
	key := encodeKey(labels)
	p := c.ptr(key)
	atomic.AddInt64(p, v)
}

func (c *Counter) ptr(key string) *int64 {
	c.mu.RLock()
	p, ok := c.values[key]
	c.mu.RUnlock()
	if ok {
		return p
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if p, ok := c.values[key]; ok {
		return p
	}
	var x int64
	c.values[key] = &x
	return &x
}

func (c *Counter) name() string { return c.n }
func (c *Counter) help() string { return c.h }
func (c *Counter) kind() string { return "counter" }

func (c *Counter) write(w io.Writer) {
	c.mu.RLock()
	keys := make([]string, 0, len(c.values))
	for k := range c.values {
		keys = append(keys, k)
	}
	c.mu.RUnlock()
	sort.Strings(keys)
	for _, k := range keys {
		v := atomic.LoadInt64(c.ptr(k))
		fmt.Fprintf(w, "%s%s %d\n", c.n, renderLabels(c.labelNames, k), v)
	}
}

// ----- Gauge -----

// Gauge 可增可减的瞬时值；存为 float64 位模式。
type Gauge struct {
	n, h       string
	labelNames []string

	mu     sync.RWMutex
	values map[string]*uint64 // float64 bits
}

func NewGauge(reg *Registry, name, help string, labels ...string) *Gauge {
	g := &Gauge{
		n:          name,
		h:          help,
		labelNames: labels,
		values:     map[string]*uint64{},
	}
	reg.Register(g)
	return g
}

func (g *Gauge) Set(v float64, labels ...string) {
	atomic.StoreUint64(g.ptr(encodeKey(labels)), float64Bits(v))
}

func (g *Gauge) Add(v float64, labels ...string) {
	p := g.ptr(encodeKey(labels))
	for {
		old := atomic.LoadUint64(p)
		newV := float64Bits(bitsFloat64(old) + v)
		if atomic.CompareAndSwapUint64(p, old, newV) {
			return
		}
	}
}

func (g *Gauge) Inc(labels ...string) { g.Add(1, labels...) }
func (g *Gauge) Dec(labels ...string) { g.Add(-1, labels...) }

func (g *Gauge) ptr(key string) *uint64 {
	g.mu.RLock()
	p, ok := g.values[key]
	g.mu.RUnlock()
	if ok {
		return p
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if p, ok := g.values[key]; ok {
		return p
	}
	var x uint64
	g.values[key] = &x
	return &x
}

func (g *Gauge) name() string { return g.n }
func (g *Gauge) help() string { return g.h }
func (g *Gauge) kind() string { return "gauge" }

func (g *Gauge) write(w io.Writer) {
	g.mu.RLock()
	keys := make([]string, 0, len(g.values))
	for k := range g.values {
		keys = append(keys, k)
	}
	g.mu.RUnlock()
	sort.Strings(keys)
	for _, k := range keys {
		v := bitsFloat64(atomic.LoadUint64(g.ptr(k)))
		fmt.Fprintf(w, "%s%s %s\n", g.n, renderLabels(g.labelNames, k), formatFloat(v))
	}
}

// ----- Histogram -----

// Histogram 固定 bucket 直方图。
// 输出 <name>_bucket{le=...}, <name>_sum, <name>_count 三个序列。
type Histogram struct {
	n, h       string
	labelNames []string
	buckets    []float64 // 上边界，单调递增；+Inf 在 write 时附加

	mu     sync.Mutex
	states map[string]*histState
}

type histState struct {
	counts []uint64 // 各 bucket 累计；len == len(buckets)
	sum    float64
	total  uint64
}

func NewHistogram(reg *Registry, name, help string, buckets []float64, labels ...string) *Histogram {
	if len(buckets) == 0 {
		buckets = DefaultLatencyBuckets
	}
	// 保护：确保单调递增；若不递增就排序一份新切片
	sorted := append([]float64(nil), buckets...)
	sort.Float64s(sorted)
	h := &Histogram{
		n:          name,
		h:          help,
		labelNames: labels,
		buckets:    sorted,
		states:     map[string]*histState{},
	}
	reg.Register(h)
	return h
}

func (h *Histogram) Observe(v float64, labels ...string) {
	key := encodeKey(labels)
	h.mu.Lock()
	st, ok := h.states[key]
	if !ok {
		st = &histState{counts: make([]uint64, len(h.buckets))}
		h.states[key] = st
	}
	for i, b := range h.buckets {
		if v <= b {
			st.counts[i]++
		}
	}
	st.sum += v
	st.total++
	h.mu.Unlock()
}

func (h *Histogram) name() string { return h.n }
func (h *Histogram) help() string { return h.h }
func (h *Histogram) kind() string { return "histogram" }

func (h *Histogram) write(w io.Writer) {
	h.mu.Lock()
	keys := make([]string, 0, len(h.states))
	for k := range h.states {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// 拷贝一份避免长时间持锁
	snap := make(map[string]histState, len(keys))
	for _, k := range keys {
		s := h.states[k]
		copyCounts := make([]uint64, len(s.counts))
		copy(copyCounts, s.counts)
		snap[k] = histState{counts: copyCounts, sum: s.sum, total: s.total}
	}
	h.mu.Unlock()

	for _, k := range keys {
		st := snap[k]
		for i, b := range h.buckets {
			fmt.Fprintf(w, "%s_bucket%s %d\n", h.n, renderLabelsExtra(h.labelNames, k, "le", formatFloat(b)), st.counts[i])
		}
		fmt.Fprintf(w, "%s_bucket%s %d\n", h.n, renderLabelsExtra(h.labelNames, k, "le", "+Inf"), st.total)
		fmt.Fprintf(w, "%s_sum%s %s\n", h.n, renderLabels(h.labelNames, k), formatFloat(st.sum))
		fmt.Fprintf(w, "%s_count%s %d\n", h.n, renderLabels(h.labelNames, k), st.total)
	}
}

// ----- 小工具 -----

func formatFloat(v float64) string {
	// Prometheus exposition: 整数不带小数点；其它用 6 位精度。
	if v == float64(int64(v)) && !isInfOrNaN(v) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func isInfOrNaN(v float64) bool {
	return math.IsNaN(v) || math.IsInf(v, 0)
}

// float64Bits / bitsFloat64：薄封装 math.Float64bits / math.Float64frombits，
// 让 Gauge 的 atomic.* 函数能以 uint64 操作底层位模式。
func float64Bits(f float64) uint64 { return math.Float64bits(f) }
func bitsFloat64(b uint64) float64 { return math.Float64frombits(b) }

// ----- 测试辅助：把渲染输出回 buffer，便于 assert ----- //

// RenderForTest 把指定 Registry 的当前快照渲染为字符串。
func RenderForTest(r *Registry) string {
	var b bytes.Buffer
	r.WriteTo(&b)
	return b.String()
}
