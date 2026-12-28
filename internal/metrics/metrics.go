// Package metrics provides zero-dependency Prometheus text exposition metrics and endpoint protection.
package metrics

import (
	"crypto/subtle"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ContentType is the Prometheus text exposition format content type.
const ContentType = "text/plain; version=0.0.4; charset=utf-8"

type metricType string

const (
	typeCounter   metricType = "counter"
	typeGauge     metricType = "gauge"
	typeHistogram metricType = "histogram"
)

type collector interface {
	name() string
	help() string
	mtype() metricType
	write(w io.Writer)
}

// Registry collects metrics from one or more Axpace components.
type Registry struct {
	mu         sync.RWMutex
	collectors map[string]collector
	children   []*Registry
}

// NewRegistry creates an empty metric registry.
func NewRegistry() *Registry {
	return &Registry{
		collectors: map[string]collector{},
	}
}

// Merge attaches child registries whose metrics are included when writing output.
func (r *Registry) Merge(other *Registry) {
	if r == nil || other == nil || other == r {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.children {
		if c == other {
			return
		}
	}
	r.children = append(r.children, other)
}

func (r *Registry) register(c collector) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.collectors[c.name()] = c
}

// WritePrometheus writes all registered metrics in Prometheus text exposition format.
func (r *Registry) WritePrometheus(w io.Writer) {
	if r == nil {
		return
	}
	all := r.snapshot()
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		c := all[n]
		fmt.Fprintf(w, "# HELP %s %s\n", c.name(), escapeHelp(c.help()))
		fmt.Fprintf(w, "# TYPE %s %s\n", c.name(), c.mtype())
		c.write(w)
	}
}

func (r *Registry) snapshot() map[string]collector {
	out := map[string]collector{}
	r.collectInto(out, map[*Registry]bool{})
	return out
}

func (r *Registry) collectInto(out map[string]collector, visited map[*Registry]bool) {
	if r == nil || visited[r] {
		return
	}
	visited[r] = true
	r.mu.RLock()
	children := append([]*Registry(nil), r.children...)
	r.mu.RUnlock()
	for _, ch := range children {
		ch.collectInto(out, visited)
	}
	r.mu.RLock()
	for k, c := range r.collectors {
		out[k] = c
	}
	r.mu.RUnlock()
}

// Handler returns an HTTP handler serving Prometheus metrics.
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", ContentType)
		w.Header().Set("Cache-Control", "no-store")
		r.WritePrometheus(w)
	})
}

// ProtectHandler wraps a metrics handler with Bearer token auth when token is set,
// or restricts access to loopback addresses when token is empty.
func ProtectHandler(h http.Handler, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" {
			got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="axpace-metrics"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
			return
		}
		if !isLoopbackRemote(r.RemoteAddr) {
			http.Error(w, "metrics endpoint restricted to loopback without AXPACE_METRICS_TOKEN", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// ProtectPrivateHandler restricts a metrics handler to loopback, link-local, and
// RFC1918/RFC4193 private network peers (for example Fly.io 6PN internal scrapers).
// It is intended for a dedicated internal-only listener that is never exposed publicly.
func ProtectPrivateHandler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isPrivateOrLoopbackRemote(r.RemoteAddr) {
			http.Error(w, "internal metrics endpoint restricted to private/loopback networks", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func isLoopbackRemote(remoteAddr string) bool {
	addr, ok := parseRemoteAddr(remoteAddr)
	return ok && addr.IsLoopback()
}

func isPrivateOrLoopbackRemote(remoteAddr string) bool {
	addr, ok := parseRemoteAddr(remoteAddr)
	return ok && (addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast())
}

func parseRemoteAddr(remoteAddr string) (netip.Addr, bool) {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// Counter is a monotonically increasing float64 counter (stored as uint64 bits).
type Counter struct {
	mName string
	mHelp string
	bits  atomic.Uint64
}

// NewCounter registers a scalar counter.
func (r *Registry) NewCounter(name, help string) *Counter {
	c := &Counter{mName: name, mHelp: help}
	r.register(c)
	return c
}

func (c *Counter) name() string      { return c.mName }
func (c *Counter) help() string      { return c.mHelp }
func (c *Counter) mtype() metricType { return typeCounter }

// Inc increments the counter by 1.
func (c *Counter) Inc() { c.Add(1) }

// Add adds v (must be >= 0) to the counter.
func (c *Counter) Add(v float64) {
	if v <= 0 || math.IsNaN(v) {
		return
	}
	atomicAddFloat64(&c.bits, v)
}

func (c *Counter) write(w io.Writer) {
	fmt.Fprintf(w, "%s %s\n", c.mName, formatFloat(math.Float64frombits(c.bits.Load())))
}

// CounterVec tracks counters partitioned by fixed label names.
type CounterVec struct {
	mName  string
	mHelp  string
	labels []string
	mu     sync.RWMutex
	values map[string]*counterSeries
}

type counterSeries struct {
	lvals []string
	bits  atomic.Uint64
}

// NewCounterVec registers a labeled counter vector.
func (r *Registry) NewCounterVec(name, help string, labels ...string) *CounterVec {
	cv := &CounterVec{
		mName:  name,
		mHelp:  help,
		labels: append([]string(nil), labels...),
		values: map[string]*counterSeries{},
	}
	r.register(cv)
	return cv
}

func (cv *CounterVec) name() string      { return cv.mName }
func (cv *CounterVec) help() string      { return cv.mHelp }
func (cv *CounterVec) mtype() metricType { return typeCounter }

// With returns a handle for the given label values.
func (cv *CounterVec) With(vals ...string) *CounterHandle {
	key := seriesKey(cv.labels, vals)
	cv.mu.RLock()
	s, ok := cv.values[key]
	cv.mu.RUnlock()
	if ok {
		return &CounterHandle{s: s}
	}
	cv.mu.Lock()
	defer cv.mu.Unlock()
	if s, ok = cv.values[key]; !ok {
		s = &counterSeries{lvals: normalizeValues(len(cv.labels), vals)}
		cv.values[key] = s
	}
	return &CounterHandle{s: s}
}

func (cv *CounterVec) write(w io.Writer) {
	cv.mu.RLock()
	keys := make([]string, 0, len(cv.values))
	for k := range cv.values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	series := make([]*counterSeries, len(keys))
	for i, k := range keys {
		series[i] = cv.values[k]
	}
	cv.mu.RUnlock()

	for _, s := range series {
		fmt.Fprintf(w, "%s%s %s\n", cv.mName, formatLabels(cv.labels, s.lvals), formatFloat(math.Float64frombits(s.bits.Load())))
	}
}

// CounterHandle increments one labeled counter series.
type CounterHandle struct {
	s *counterSeries
}

// Inc increments the series by 1.
func (h *CounterHandle) Inc() { h.Add(1) }

// Add adds v (>= 0) to the series.
func (h *CounterHandle) Add(v float64) {
	if h == nil || h.s == nil || v <= 0 || math.IsNaN(v) {
		return
	}
	atomicAddFloat64(&h.s.bits, v)
}

// Gauge tracks a numeric float64 value that can go up or down.
type Gauge struct {
	mName string
	mHelp string
	bits  atomic.Uint64
}

// NewGauge registers a scalar gauge.
func (r *Registry) NewGauge(name, help string) *Gauge {
	g := &Gauge{mName: name, mHelp: help}
	r.register(g)
	return g
}

func (g *Gauge) name() string      { return g.mName }
func (g *Gauge) help() string      { return g.mHelp }
func (g *Gauge) mtype() metricType { return typeGauge }

// Set sets the gauge value.
func (g *Gauge) Set(v float64) { g.bits.Store(math.Float64bits(v)) }

// Inc increments the gauge by 1.
func (g *Gauge) Inc() { atomicAddFloat64(&g.bits, 1) }

// Dec decrements the gauge by 1.
func (g *Gauge) Dec() { atomicAddFloat64(&g.bits, -1) }

func (g *Gauge) write(w io.Writer) {
	fmt.Fprintf(w, "%s %s\n", g.mName, formatFloat(math.Float64frombits(g.bits.Load())))
}

// GaugeVec tracks gauges partitioned by label names.
type GaugeVec struct {
	mName  string
	mHelp  string
	labels []string
	mu     sync.RWMutex
	values map[string]*gaugeSeries
}

type gaugeSeries struct {
	lvals []string
	bits  atomic.Uint64
}

// NewGaugeVec registers a labeled gauge vector.
func (r *Registry) NewGaugeVec(name, help string, labels ...string) *GaugeVec {
	gv := &GaugeVec{
		mName:  name,
		mHelp:  help,
		labels: append([]string(nil), labels...),
		values: map[string]*gaugeSeries{},
	}
	r.register(gv)
	return gv
}

func (gv *GaugeVec) name() string      { return gv.mName }
func (gv *GaugeVec) help() string      { return gv.mHelp }
func (gv *GaugeVec) mtype() metricType { return typeGauge }

// With returns a handle for the given label values.
func (gv *GaugeVec) With(vals ...string) *GaugeHandle {
	key := seriesKey(gv.labels, vals)
	gv.mu.RLock()
	s, ok := gv.values[key]
	gv.mu.RUnlock()
	if ok {
		return &GaugeHandle{s: s}
	}
	gv.mu.Lock()
	defer gv.mu.Unlock()
	if s, ok = gv.values[key]; !ok {
		s = &gaugeSeries{lvals: normalizeValues(len(gv.labels), vals)}
		gv.values[key] = s
	}
	return &GaugeHandle{s: s}
}

func (gv *GaugeVec) write(w io.Writer) {
	gv.mu.RLock()
	keys := make([]string, 0, len(gv.values))
	for k := range gv.values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	series := make([]*gaugeSeries, len(keys))
	for i, k := range keys {
		series[i] = gv.values[k]
	}
	gv.mu.RUnlock()

	for _, s := range series {
		fmt.Fprintf(w, "%s%s %s\n", gv.mName, formatLabels(gv.labels, s.lvals), formatFloat(math.Float64frombits(s.bits.Load())))
	}
}

// GaugeHandle updates one labeled gauge series.
type GaugeHandle struct {
	s *gaugeSeries
}

// Set sets the series value.
func (h *GaugeHandle) Set(v float64) {
	if h != nil && h.s != nil {
		h.s.bits.Store(math.Float64bits(v))
	}
}

// Inc increments the series by 1.
func (h *GaugeHandle) Inc() {
	if h != nil && h.s != nil {
		atomicAddFloat64(&h.s.bits, 1)
	}
}

// Dec decrements the series by 1.
func (h *GaugeHandle) Dec() {
	if h != nil && h.s != nil {
		atomicAddFloat64(&h.s.bits, -1)
	}
}

// FuncGauge computes a gauge value dynamically at scrape time.
type FuncGauge struct {
	mName string
	mHelp string
	fn    func() float64
}

// NewFuncGauge registers a callback-backed scalar gauge.
func (r *Registry) NewFuncGauge(name, help string, fn func() float64) *FuncGauge {
	fg := &FuncGauge{mName: name, mHelp: help, fn: fn}
	r.register(fg)
	return fg
}

func (fg *FuncGauge) name() string      { return fg.mName }
func (fg *FuncGauge) help() string      { return fg.mHelp }
func (fg *FuncGauge) mtype() metricType { return typeGauge }
func (fg *FuncGauge) write(w io.Writer) {
	v := 0.0
	if fg.fn != nil {
		v = fg.fn()
	}
	fmt.Fprintf(w, "%s %s\n", fg.mName, formatFloat(v))
}

// FuncGaugeVec computes labeled gauge values dynamically at scrape time.
type FuncGaugeVec struct {
	mName  string
	mHelp  string
	labels []string
	fn     func() []LabelSample
}

// LabelSample is one label-value slice and numeric value emitted by FuncGaugeVec.
type LabelSample struct {
	Labels []string
	Value  float64
}

// NewFuncGaugeVec registers a callback-backed labeled gauge vector.
func (r *Registry) NewFuncGaugeVec(name, help string, labels []string, fn func() []LabelSample) *FuncGaugeVec {
	fg := &FuncGaugeVec{
		mName:  name,
		mHelp:  help,
		labels: append([]string(nil), labels...),
		fn:     fn,
	}
	r.register(fg)
	return fg
}

func (fg *FuncGaugeVec) name() string      { return fg.mName }
func (fg *FuncGaugeVec) help() string      { return fg.mHelp }
func (fg *FuncGaugeVec) mtype() metricType { return typeGauge }
func (fg *FuncGaugeVec) write(w io.Writer) {
	if fg.fn == nil {
		return
	}
	samples := fg.fn()
	sort.Slice(samples, func(i, j int) bool {
		return seriesKey(fg.labels, samples[i].Labels) < seriesKey(fg.labels, samples[j].Labels)
	})
	for _, s := range samples {
		fmt.Fprintf(w, "%s%s %s\n", fg.mName, formatLabels(fg.labels, normalizeValues(len(fg.labels), s.Labels)), formatFloat(s.Value))
	}
}

// DefaultBuckets provides latency buckets in seconds suitable for HTTP/agent operations.
var DefaultBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

// Histogram tracks value distributions across sorted cumulative buckets.
type Histogram struct {
	mName   string
	mHelp   string
	buckets []float64
	mu      sync.Mutex
	counts  []uint64
	sum     float64
	count   uint64
}

// NewHistogram registers a scalar histogram.
func (r *Registry) NewHistogram(name, help string, buckets ...float64) *Histogram {
	b := copyBuckets(buckets)
	h := &Histogram{mName: name, mHelp: help, buckets: b, counts: make([]uint64, len(b))}
	r.register(h)
	return h
}

func (h *Histogram) name() string      { return h.mName }
func (h *Histogram) help() string      { return h.mHelp }
func (h *Histogram) mtype() metricType { return typeHistogram }

// Observe records a sample in the histogram.
func (h *Histogram) Observe(v float64) {
	if math.IsNaN(v) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count++
	h.sum += v
	for i, b := range h.buckets {
		if v <= b {
			h.counts[i]++
		}
	}
}

func (h *Histogram) write(w io.Writer) {
	h.mu.Lock()
	counts := append([]uint64(nil), h.counts...)
	sum := h.sum
	total := h.count
	h.mu.Unlock()
	writeHistogramSeries(w, h.mName, nil, nil, h.buckets, counts, sum, total)
}

// HistogramVec tracks labeled histograms.
type HistogramVec struct {
	mName   string
	mHelp   string
	labels  []string
	buckets []float64
	mu      sync.RWMutex
	values  map[string]*histSeries
}

type histSeries struct {
	lvals  []string
	mu     sync.Mutex
	counts []uint64
	sum    float64
	count  uint64
}

// NewHistogramVec registers a labeled histogram vector.
func (r *Registry) NewHistogramVec(name, help string, labels []string, buckets ...float64) *HistogramVec {
	hv := &HistogramVec{
		mName:   name,
		mHelp:   help,
		labels:  append([]string(nil), labels...),
		buckets: copyBuckets(buckets),
		values:  map[string]*histSeries{},
	}
	r.register(hv)
	return hv
}

func (hv *HistogramVec) name() string      { return hv.mName }
func (hv *HistogramVec) help() string      { return hv.mHelp }
func (hv *HistogramVec) mtype() metricType { return typeHistogram }

// With returns a handle for the given label values.
func (hv *HistogramVec) With(vals ...string) *HistogramHandle {
	key := seriesKey(hv.labels, vals)
	hv.mu.RLock()
	s, ok := hv.values[key]
	hv.mu.RUnlock()
	if ok {
		return &HistogramHandle{buckets: hv.buckets, s: s}
	}
	hv.mu.Lock()
	defer hv.mu.Unlock()
	if s, ok = hv.values[key]; !ok {
		s = &histSeries{
			lvals:  normalizeValues(len(hv.labels), vals),
			counts: make([]uint64, len(hv.buckets)),
		}
		hv.values[key] = s
	}
	return &HistogramHandle{buckets: hv.buckets, s: s}
}

func (hv *HistogramVec) write(w io.Writer) {
	hv.mu.RLock()
	keys := make([]string, 0, len(hv.values))
	for k := range hv.values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	series := make([]*histSeries, len(keys))
	for i, k := range keys {
		series[i] = hv.values[k]
	}
	hv.mu.RUnlock()

	for _, s := range series {
		s.mu.Lock()
		counts := append([]uint64(nil), s.counts...)
		sum := s.sum
		total := s.count
		s.mu.Unlock()
		writeHistogramSeries(w, hv.mName, hv.labels, s.lvals, hv.buckets, counts, sum, total)
	}
}

// HistogramHandle observes values into one labeled histogram series.
type HistogramHandle struct {
	buckets []float64
	s       *histSeries
}

// Observe records a sample in the labeled histogram series.
func (h *HistogramHandle) Observe(v float64) {
	if h == nil || h.s == nil || math.IsNaN(v) {
		return
	}
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	h.s.count++
	h.s.sum += v
	for i, b := range h.buckets {
		if v <= b {
			h.s.counts[i]++
		}
	}
}

func writeHistogramSeries(w io.Writer, name string, labels, lvals []string, buckets []float64, counts []uint64, sum float64, total uint64) {
	bLabels := append(append([]string(nil), labels...), "le")
	for i, b := range buckets {
		bVals := append(append([]string(nil), lvals...), formatFloat(b))
		fmt.Fprintf(w, "%s_bucket%s %d\n", name, formatLabels(bLabels, bVals), counts[i])
	}
	infVals := append(append([]string(nil), lvals...), "+Inf")
	fmt.Fprintf(w, "%s_bucket%s %d\n", name, formatLabels(bLabels, infVals), total)
	fmt.Fprintf(w, "%s_sum%s %s\n", name, formatLabels(labels, lvals), formatFloat(sum))
	fmt.Fprintf(w, "%s_count%s %d\n", name, formatLabels(labels, lvals), total)
}

// RegisterRuntime registers uptime and Go runtime gauges for service.
func RegisterRuntime(r *Registry, service string, startedAt time.Time) {
	if r == nil {
		return
	}
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	r.NewFuncGaugeVec("axpace_uptime_seconds", "Service uptime in seconds.", []string{"service"}, func() []LabelSample {
		return []LabelSample{{
			Labels: []string{service},
			Value:  max(time.Since(startedAt).Seconds(), 0),
		}}
	})
	r.NewFuncGauge("axpace_go_goroutines", "Number of active goroutines.", func() float64 {
		return float64(runtime.NumGoroutine())
	})
	r.NewFuncGauge("axpace_go_mem_alloc_bytes", "Number of bytes allocated and still in use.", func() float64 {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return float64(ms.Alloc)
	})
}

func copyBuckets(buckets []float64) []float64 {
	if len(buckets) == 0 {
		buckets = DefaultBuckets
	}
	out := make([]float64, len(buckets))
	copy(out, buckets)
	sort.Float64s(out)
	return out
}

func atomicAddFloat64(bits *atomic.Uint64, delta float64) {
	for {
		old := bits.Load()
		next := math.Float64bits(math.Float64frombits(old) + delta)
		if bits.CompareAndSwap(old, next) {
			return
		}
	}
}

func normalizeValues(n int, vals []string) []string {
	out := make([]string, n)
	for i := 0; i < n && i < len(vals); i++ {
		out[i] = vals[i]
	}
	return out
}

func seriesKey(labels, vals []string) string {
	var b strings.Builder
	for i := range labels {
		if i > 0 {
			b.WriteByte('\x00')
		}
		if i < len(vals) {
			b.WriteString(vals[i])
		}
	}
	return b.String()
}

func formatLabels(labels, vals []string) string {
	if len(labels) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range labels {
		if i > 0 {
			b.WriteByte(',')
		}
		v := ""
		if i < len(vals) {
			v = vals[i]
		}
		b.WriteString(k)
		b.WriteString(`="`)
		b.WriteString(escapeLabel(v))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func escapeLabel(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

func escapeHelp(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

func formatFloat(v float64) string {
	if math.IsNaN(v) {
		return "NaN"
	}
	if math.IsInf(v, 1) {
		return "+Inf"
	}
	if math.IsInf(v, -1) {
		return "-Inf"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}
