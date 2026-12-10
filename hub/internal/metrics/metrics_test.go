package metrics

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func scrape(t *testing.T, m *Metrics, now time.Time) string {
	t.Helper()
	var b strings.Builder
	if err := m.Write(&b, now); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestWrite(t *testing.T) {
	start := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	m := New("2.0.0", start)
	m.Request("GET /api/v1/graphs/{id}", 200, 3*time.Millisecond)
	m.Request("GET /api/v1/graphs/{id}", 200, 300*time.Millisecond)
	m.Request("GET /api/v1/graphs/{id}", 404, 20*time.Second)
	m.Request("", 405, time.Millisecond)
	m.StreamOpened()
	m.StreamOpened()
	m.StreamClosed()
	m.Gauge("flagman_hub_database_size_bytes", "Bytes.", func() (float64, error) { return 4096, nil })
	m.Gauge("flagman_hub_broken", "Fails.", func() (float64, error) { return 0, errors.New("no") })

	got := scrape(t, m, start.Add(90*time.Second))
	for _, want := range []string{
		`flagman_hub_build_info{version="2.0.0"} 1`,
		`flagman_hub_start_time_seconds 1.7968932e+09`,
		`flagman_hub_uptime_seconds 90`,
		`flagman_hub_http_requests_total{route="GET /api/v1/graphs/{id}",code="200"} 2`,
		`flagman_hub_http_requests_total{route="GET /api/v1/graphs/{id}",code="404"} 1`,
		`flagman_hub_http_requests_total{route="none",code="405"} 1`,
		// cumulative buckets: 3ms in le=0.005, 300ms in le=0.5, 20s only in +Inf
		`flagman_hub_http_request_duration_seconds_bucket{route="GET /api/v1/graphs/{id}",le="0.005"} 1`,
		`flagman_hub_http_request_duration_seconds_bucket{route="GET /api/v1/graphs/{id}",le="0.25"} 1`,
		`flagman_hub_http_request_duration_seconds_bucket{route="GET /api/v1/graphs/{id}",le="0.5"} 2`,
		`flagman_hub_http_request_duration_seconds_bucket{route="GET /api/v1/graphs/{id}",le="10"} 2`,
		`flagman_hub_http_request_duration_seconds_bucket{route="GET /api/v1/graphs/{id}",le="+Inf"} 3`,
		`flagman_hub_http_request_duration_seconds_sum{route="GET /api/v1/graphs/{id}"} 20.303`,
		`flagman_hub_http_request_duration_seconds_count{route="GET /api/v1/graphs/{id}"} 3`,
		"# TYPE flagman_hub_http_request_duration_seconds histogram",
		`flagman_hub_event_streams 1`,
		"# TYPE flagman_hub_database_size_bytes gauge\nflagman_hub_database_size_bytes 4096\n",
	} {
		if !strings.Contains(got, want+"\n") && !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "flagman_hub_broken") {
		t.Errorf("a gauge that failed was written:\n%s", got)
	}
	if !strings.HasSuffix(got, "\n") {
		t.Error("the exposition must end with a newline")
	}
}

// TestFormat checks every line against the text format, so Prometheus will parse it.
func TestFormat(t *testing.T) {
	m := New("v\"2\\\n", time.Unix(0, 0))
	m.Request("GET /x", 200, time.Millisecond)
	got := scrape(t, m, time.Unix(1, 0))
	if !strings.Contains(got, `flagman_hub_build_info{version="v\"2\\\n"} 1`) {
		t.Errorf("label value not escaped:\n%s", got)
	}
	typed := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
		if name, ok := strings.CutPrefix(line, "# TYPE "); ok {
			typed[strings.Fields(name)[0]] = true
			continue
		}
		if strings.HasPrefix(line, "# HELP ") {
			continue
		}
		name := line[:strings.IndexAny(line, "{ ")]
		base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, "_bucket"), "_sum"), "_count")
		if !typed[name] && !typed[base] {
			t.Errorf("sample before its TYPE line: %q", line)
		}
		if !strings.HasPrefix(name, "flagman_hub_") {
			t.Errorf("metric outside the hub's namespace: %q", line)
		}
	}
}

func TestNilMetricsDoNothing(t *testing.T) {
	var m *Metrics
	m.Request("GET /", 200, time.Second)
	m.StreamOpened()
	m.StreamClosed()
	m.Gauge("x", "y", func() (float64, error) { return 1, nil })
}

// blockedWriter is a client that stopped reading. entered is closed when a write reaches it.
type blockedWriter struct{ entered, release chan struct{} }

func (b blockedWriter) Write(p []byte) (int, error) {
	close(b.entered)
	<-b.release
	return len(p), nil
}

// A scrape whose client does not read must not hold up the requests that count themselves.
func TestScrapeDoesNotBlockRequests(t *testing.T) {
	m := New("2.0.0", time.Now())
	for i := 0; i < 100; i++ {
		m.Request("GET /x"+strings.Repeat("y", i), 200, time.Millisecond)
	}
	w := blockedWriter{entered: make(chan struct{}), release: make(chan struct{})}
	done := make(chan struct{})
	go func() { m.Write(w, time.Now()); close(done) }()
	<-w.entered // the scrape is stuck writing to the client
	counted := make(chan struct{})
	go func() {
		m.Request("GET /x", 200, time.Millisecond)
		close(counted)
	}()
	select {
	case <-counted:
	case <-time.After(5 * time.Second):
		t.Fatal("a request waited for a scrape that cannot write")
	}
	close(w.release)
	<-done
}
