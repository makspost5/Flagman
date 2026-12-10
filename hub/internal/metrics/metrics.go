// Package metrics counts what the hub does and writes it in the Prometheus text format
// for GET /metrics. It has no dependencies: the format is a few lines of text, and every
// library is one more thing for the companies that run the hub to audit.
package metrics

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ContentType is the Prometheus text exposition format, version 0.0.4.
const ContentType = "text/plain; version=0.0.4; charset=utf-8"

// buckets are the upper bounds of the request duration histogram, in seconds.
var buckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// Metrics holds the hub's counters. The zero value is not usable; call New. A nil *Metrics
// is: every method does nothing, so tests and packages that do not count need no setup.
type Metrics struct {
	version string
	start   time.Time

	mu       sync.Mutex
	requests map[requestKey]uint64
	duration map[string]*histogram // by route

	streams atomic.Int64

	gauges []gauge
}

type requestKey struct {
	route string
	code  int
}

type histogram struct {
	counts []uint64 // per bucket, not cumulative; the last one is +Inf
	sum    float64
	count  uint64
}

type gauge struct {
	name, help string
	value      func() (float64, error)
}

// New returns empty metrics for a hub of this version.
func New(version string, now time.Time) *Metrics {
	return &Metrics{
		version:  version,
		start:    now,
		requests: map[requestKey]uint64{},
		duration: map[string]*histogram{},
	}
}

// Request counts one answered request. route is the pattern of routes.go that served it,
// such as "GET /api/v1/graphs/{id}", never the path: paths hold ids, and a label per id
// would grow without bound.
func (m *Metrics) Request(route string, code int, d time.Duration) {
	if m == nil {
		return
	}
	if route == "" {
		route = "none"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[requestKey{route, code}]++
	h := m.duration[route]
	if h == nil {
		h = &histogram{counts: make([]uint64, len(buckets)+1)}
		m.duration[route] = h
	}
	s := d.Seconds()
	i := sort.SearchFloat64s(buckets, s) // the first bound >= s
	h.counts[i]++
	h.sum += s
	h.count++
}

// StreamOpened and StreamClosed count the open event streams (SSE).
func (m *Metrics) StreamOpened() {
	if m != nil {
		m.streams.Add(1)
	}
}

// StreamClosed: see StreamOpened.
func (m *Metrics) StreamClosed() {
	if m != nil {
		m.streams.Add(-1)
	}
}

// Gauge adds a value that is read at each scrape, such as the size of the database. name
// must be a valid metric name; an error from value leaves the metric out of that scrape.
// Call it before the hub serves.
func (m *Metrics) Gauge(name, help string, value func() (float64, error)) {
	if m != nil {
		m.gauges = append(m.gauges, gauge{name, help, value})
	}
}

// Write writes every metric in the text format. now is the time of the scrape. The text is
// put together in memory first: the lock that every request takes is never held while
// writing to a client, which may stop reading.
func (m *Metrics) Write(w io.Writer, now time.Time) error {
	var b bytes.Buffer
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }

	p("# HELP flagman_hub_build_info The version of this hub.\n")
	p("# TYPE flagman_hub_build_info gauge\n")
	p("flagman_hub_build_info{version=%s} 1\n", quote(m.version))

	p("# HELP flagman_hub_start_time_seconds When the hub started, in Unix time.\n")
	p("# TYPE flagman_hub_start_time_seconds gauge\n")
	p("flagman_hub_start_time_seconds %s\n", num(float64(m.start.UnixMilli())/1000))
	p("# HELP flagman_hub_uptime_seconds How long the hub has been running.\n")
	p("# TYPE flagman_hub_uptime_seconds gauge\n")
	p("flagman_hub_uptime_seconds %s\n", num(now.Sub(m.start).Seconds()))

	m.mu.Lock()
	keys := make([]requestKey, 0, len(m.requests))
	for k := range m.requests {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].route != keys[j].route {
			return keys[i].route < keys[j].route
		}
		return keys[i].code < keys[j].code
	})
	p("# HELP flagman_hub_http_requests_total Answered HTTP requests by route and status code.\n")
	p("# TYPE flagman_hub_http_requests_total counter\n")
	for _, k := range keys {
		p("flagman_hub_http_requests_total{route=%s,code=\"%d\"} %d\n", quote(k.route), k.code, m.requests[k])
	}

	routes := make([]string, 0, len(m.duration))
	for r := range m.duration {
		routes = append(routes, r)
	}
	sort.Strings(routes)
	p("# HELP flagman_hub_http_request_duration_seconds Time to answer HTTP requests, by route.\n")
	p("# TYPE flagman_hub_http_request_duration_seconds histogram\n")
	for _, r := range routes {
		h := m.duration[r]
		var cum uint64
		for i, le := range buckets {
			cum += h.counts[i]
			p("flagman_hub_http_request_duration_seconds_bucket{route=%s,le=\"%s\"} %d\n", quote(r), num(le), cum)
		}
		p("flagman_hub_http_request_duration_seconds_bucket{route=%s,le=\"+Inf\"} %d\n", quote(r), h.count)
		p("flagman_hub_http_request_duration_seconds_sum{route=%s} %s\n", quote(r), num(h.sum))
		p("flagman_hub_http_request_duration_seconds_count{route=%s} %d\n", quote(r), h.count)
	}
	m.mu.Unlock()

	p("# HELP flagman_hub_event_streams Open event streams (SSE) of fm and web pages.\n")
	p("# TYPE flagman_hub_event_streams gauge\n")
	p("flagman_hub_event_streams %d\n", m.streams.Load())

	for _, g := range m.gauges {
		v, err := g.value()
		if err != nil {
			continue
		}
		p("# HELP %s %s\n", g.name, g.help)
		p("# TYPE %s gauge\n", g.name)
		p("%s %s\n", g.name, num(v))
	}
	_, err := w.Write(b.Bytes())
	return err
}

// quote writes a label value: in double quotes, with \, " and newlines escaped.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

func num(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "+Inf"
	case math.IsInf(f, -1):
		return "-Inf"
	case math.IsNaN(f):
		return "NaN"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}
