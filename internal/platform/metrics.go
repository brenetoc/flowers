package platform

// Минимальная реализация метрик в формате Prometheus (text exposition format 0.0.4)
// без внешних зависимостей: счётчики, гистограммы и gauge-функции с метками.

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
)

type metric interface {
	write(b *strings.Builder)
}

var (
	regMu    sync.Mutex
	registry = map[string]metric{}
)

func register(name string, m metric) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := registry[name]; dup {
		panic("metric registered twice: " + name)
	}
	registry[name] = m
}

// MetricsHandler отдаёт все метрики для Prometheus (GET /metrics).
func MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		regMu.Lock()
		names := make([]string, 0, len(registry))
		for n := range registry {
			names = append(names, n)
		}
		sort.Strings(names)
		var b strings.Builder
		for _, n := range names {
			registry[n].write(&b)
		}
		regMu.Unlock()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(b.String()))
	})
}

func labelString(names, values []string) string {
	if len(names) == 0 {
		return ""
	}
	parts := make([]string, len(names))
	for i, n := range names {
		v := ""
		if i < len(values) {
			v = values[i]
		}
		v = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`).Replace(v)
		parts[i] = fmt.Sprintf(`%s="%s"`, n, v)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func fmtFloat(v float64) string {
	if math.IsInf(v, 1) {
		return "+Inf"
	}
	return fmt.Sprintf("%g", v)
}

// ---------- Counter ----------

// CounterVec — монотонно растущий счётчик с метками.
type CounterVec struct {
	name, help string
	labels     []string
	mu         sync.Mutex
	values     map[string]float64
	keys       map[string][]string
}

func NewCounter(name, help string, labels ...string) *CounterVec {
	c := &CounterVec{name: name, help: help, labels: labels, values: map[string]float64{}, keys: map[string][]string{}}
	register(name, c)
	return c
}

func (c *CounterVec) Add(v float64, labelValues ...string) {
	k := strings.Join(labelValues, "\xff")
	c.mu.Lock()
	c.values[k] += v
	if _, ok := c.keys[k]; !ok {
		c.keys[k] = append([]string(nil), labelValues...)
	}
	c.mu.Unlock()
}

func (c *CounterVec) Inc(labelValues ...string) { c.Add(1, labelValues...) }

func (c *CounterVec) write(b *strings.Builder) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s counter\n", c.name, c.help, c.name)
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]string, 0, len(c.values))
	for k := range c.values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "%s%s %s\n", c.name, labelString(c.labels, c.keys[k]), fmtFloat(c.values[k]))
	}
}

// ---------- Histogram ----------

// HistogramVec — распределение величин (например, времени ответа) по корзинам.
type HistogramVec struct {
	name, help string
	labels     []string
	buckets    []float64
	mu         sync.Mutex
	series     map[string]*histSeries
}

type histSeries struct {
	labelValues []string
	counts      []uint64 // кумулятивно не храним, считаем при выводе
	sum         float64
	count       uint64
}

// DefaultLatencyBuckets — корзины для времени ответа HTTP в секундах.
var DefaultLatencyBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

func NewHistogram(name, help string, buckets []float64, labels ...string) *HistogramVec {
	h := &HistogramVec{name: name, help: help, labels: labels, buckets: buckets, series: map[string]*histSeries{}}
	register(name, h)
	return h
}

func (h *HistogramVec) Observe(v float64, labelValues ...string) {
	k := strings.Join(labelValues, "\xff")
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.series[k]
	if !ok {
		s = &histSeries{labelValues: append([]string(nil), labelValues...), counts: make([]uint64, len(h.buckets))}
		h.series[k] = s
	}
	for i, ub := range h.buckets {
		if v <= ub {
			s.counts[i]++
			break
		}
	}
	s.sum += v
	s.count++
}

func (h *HistogramVec) write(b *strings.Builder) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s histogram\n", h.name, h.help, h.name)
	h.mu.Lock()
	defer h.mu.Unlock()
	keys := make([]string, 0, len(h.series))
	for k := range h.series {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s := h.series[k]
		var cum uint64
		for i, ub := range h.buckets {
			cum += s.counts[i]
			lbl := labelString(append(append([]string{}, h.labels...), "le"), append(append([]string{}, s.labelValues...), fmtFloat(ub)))
			fmt.Fprintf(b, "%s_bucket%s %d\n", h.name, lbl, cum)
		}
		lbl := labelString(append(append([]string{}, h.labels...), "le"), append(append([]string{}, s.labelValues...), "+Inf"))
		fmt.Fprintf(b, "%s_bucket%s %d\n", h.name, lbl, s.count)
		fmt.Fprintf(b, "%s_sum%s %s\n", h.name, labelString(h.labels, s.labelValues), fmtFloat(s.sum))
		fmt.Fprintf(b, "%s_count%s %d\n", h.name, labelString(h.labels, s.labelValues), s.count)
	}
}

// ---------- Gauge (вычисляемый) ----------

type gaugeFunc struct {
	name, help string
	fn         func() float64
}

// NewGaugeFunc — gauge, значение которого вычисляется в момент сбора метрик.
func NewGaugeFunc(name, help string, fn func() float64) {
	register(name, &gaugeFunc{name: name, help: help, fn: fn})
}

func (g *gaugeFunc) write(b *strings.Builder) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s gauge\n%s %s\n", g.name, g.help, g.name, g.name, fmtFloat(g.fn()))
}
