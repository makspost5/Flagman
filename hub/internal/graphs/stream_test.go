package graphs

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/metrics"
)

// event is one thing read from a stream: an event, "retry", or "ping" for a comment line.
type event struct {
	name, id, data string
}

// serve puts the hub on a real port, so streams can be read as they come. tune changes the
// service before the first request.
func (h *hub) serve(tune func(*Service)) *httptest.Server {
	h.t.Helper()
	if tune != nil {
		tune(h.svc)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Proxy") != "" { // web() needs the request to come from the proxy
			r.RemoteAddr = proxy
		}
		h.h.ServeHTTP(w, r)
	}))
	h.t.Cleanup(srv.Close)
	h.t.Cleanup(h.svc.Stop) // before srv.Close, which waits for the streams
	return srv
}

type stream struct {
	t      *testing.T
	resp   *http.Response
	events chan event
	cancel context.CancelFunc
}

// open starts a stream of graph id; status is what the hub must answer.
func open(t *testing.T, srv *httptest.Server, id, query string, status int, opts ...opt) *stream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/v1/graphs/"+id+"/stream"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	for _, o := range opts {
		o(req)
	}
	if req.RemoteAddr == proxy {
		req.Header.Set("X-Test-Proxy", "1")
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != status {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("stream %s%s: %d %s, want %d", id, query, resp.StatusCode, b, status)
	}
	s := &stream{t: t, resp: resp, events: make(chan event, 100), cancel: cancel}
	if status == http.StatusOK {
		go s.read()
	}
	return s
}

func (s *stream) read() {
	defer close(s.events)
	sc := bufio.NewScanner(s.resp.Body)
	var e event
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if e.name != "" {
				s.events <- e
			}
			e = event{}
		case strings.HasPrefix(line, ":"):
			e.name = "ping"
		case strings.HasPrefix(line, "retry: "):
			e.name, e.data = "retry", strings.TrimPrefix(line, "retry: ")
		case strings.HasPrefix(line, "event: "):
			e.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "id: "):
			e.id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "data: "):
			e.data = strings.TrimPrefix(line, "data: ")
		default:
			e.name = "bad line " + line
		}
	}
}

// next returns the next event other than ping, within wait.
func (s *stream) next(wait time.Duration) event {
	s.t.Helper()
	timeout := time.After(wait)
	for {
		select {
		case e, ok := <-s.events:
			if !ok {
				s.t.Fatal("the stream ended")
			}
			if e.name != "ping" {
				return e
			}
		case <-timeout:
			s.t.Fatalf("no event within %s", wait)
		}
	}
}

// expect reads the next event and checks its name.
func (s *stream) expect(name string) event {
	s.t.Helper()
	e := s.next(2 * time.Second)
	if e.name != name {
		s.t.Fatalf("event %q (%s), want %q", e.name, e.data, name)
	}
	return e
}

// quiet checks that no event other than ping comes within wait.
func (s *stream) quiet(wait time.Duration) {
	s.t.Helper()
	timeout := time.After(wait)
	for {
		select {
		case e, ok := <-s.events:
			if !ok {
				s.t.Fatal("the stream ended")
			}
			if e.name != "ping" {
				s.t.Fatalf("unexpected event %q %s", e.name, e.data)
			}
		case <-timeout:
			return
		}
	}
}

// ends checks that the hub closes the stream within wait, and returns what came before.
func (s *stream) ends(wait time.Duration) []event {
	s.t.Helper()
	var got []event
	timeout := time.After(wait)
	for {
		select {
		case e, ok := <-s.events:
			if !ok {
				return got
			}
			if e.name != "ping" {
				got = append(got, e)
			}
		case <-timeout:
			s.t.Fatalf("the stream is still open after %s; got %v", wait, got)
		}
	}
}

// start checks the opening of a stream: retry, graph, snapshot.
func (s *stream) start(id string, rev int64) {
	s.t.Helper()
	if e := s.expect("retry"); e.data != "3000" {
		s.t.Fatalf("retry %q", e.data)
	}
	var m metadata
	decodeEvent(s.t, s.expect("graph"), &m)
	if m.ID != id || m.URL != base+"/g/"+id {
		s.t.Fatalf("graph event %+v", m)
	}
	var snap snapshotEvent
	decodeEvent(s.t, s.expect("snapshot"), &snap)
	if snap.Rev != rev || snap.UpdatedAt == "" || snap.WaitSince == nil {
		s.t.Fatalf("snapshot event %+v, want rev %d", snap, rev)
	}
}

func decodeEvent(t *testing.T, e event, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(e.data), v); err != nil {
		t.Fatalf("event %s data %q: %v", e.name, e.data, err)
	}
}

// entrySeq checks an entry event: its id is its seq.
func entrySeq(t *testing.T, e event) entry {
	t.Helper()
	if e.name != "entry" {
		t.Fatalf("event %q, want entry", e.name)
	}
	var got entry
	decodeEvent(t, e, &got)
	if e.id != strconv.FormatInt(got.Seq, 10) {
		t.Fatalf("entry event id %q, seq %d", e.id, got.Seq)
	}
	return got
}

func (h *hub) comment(id, text string, o opt) int64 {
	h.t.Helper()
	rec := h.call("POST", "/api/v1/graphs/"+id+"/entries", body(map[string]any{"kind": "comment", "body": text}), o)
	if rec.Code != http.StatusCreated {
		h.t.Fatalf("comment: %d %s", rec.Code, rec.Body)
	}
	var e entry
	mustJSON(h.t, rec, &e)
	return e.Seq
}

// TestStreamLive is issue #61's "done when": two people see a new snapshot and a new entry
// within 2 seconds.
func TestStreamLive(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	h.person("maria")
	g := h.publish(ivan, minimal)
	srv := h.serve(nil)

	browser := open(t, srv, g.ID, "", http.StatusOK, web("maria"))
	for k, v := range map[string]string{"Content-Type": "text/event-stream", "Cache-Control": "no-store", "X-Accel-Buffering": "no"} {
		if got := browser.resp.Header.Get(k); got != v {
			t.Errorf("%s: %q, want %q", k, got, v)
		}
	}
	fm := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	for _, s := range []*stream{browser, fm} {
		s.start(g.ID, 1)
	}

	put := `{"version":1,"lang":"en","stages":["plan","done"],"items":[{"id":"A1","title":"Ask","stage":0,"status":"wait-me","wait":"Which?"}]}`
	start := time.Now()
	if rec := h.call("PUT", "/api/v1/graphs/"+g.ID+"/snapshot", `{"base_rev":1,"snapshot":`+put+`}`, bearer(ivan)); rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	for _, s := range []*stream{browser, fm} {
		var snap snapshotEvent
		decodeEvent(t, s.expect("snapshot"), &snap)
		if snap.Rev != 2 || snap.WaitSince["A1"] != 0 {
			t.Fatalf("snapshot event %+v", snap)
		}
	}
	seq := h.comment(g.ID, "Looks good", web("maria"))
	for _, s := range []*stream{browser, fm} {
		if e := entrySeq(t, s.next(2*time.Second)); e.Seq != seq || orEmpty(e.Body) != "Looks good" || e.Author.Login != "maria" {
			t.Fatalf("entry event %+v", e)
		}
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %s", d)
	}

	// The same snapshot again changes nothing and sends nothing.
	if rec := h.call("PUT", "/api/v1/graphs/"+g.ID+"/snapshot", `{"base_rev":2,"snapshot":`+put+`}`, bearer(ivan)); rec.Code != http.StatusOK {
		t.Fatalf("put again: %d %s", rec.Code, rec.Body)
	}
	browser.quiet(200 * time.Millisecond)

	// Hiding sends the hide record.
	if rec := h.call("POST", fmt.Sprintf("/api/v1/graphs/%s/entries/%d/hide", g.ID, seq), `{}`, web("maria")); rec.Code != http.StatusOK {
		t.Fatalf("hide: %d %s", rec.Code, rec.Body)
	}
	for _, s := range []*stream{browser, fm} {
		if e := entrySeq(t, s.next(2*time.Second)); e.Kind != kindHide || e.ReplyTo == nil || *e.ReplyTo != seq || e.Body != nil {
			t.Fatalf("hide event %+v", e)
		}
	}
}

func TestStreamReplay(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	for i := 1; i <= 3; i++ {
		h.comment(g.ID, "note "+strconv.Itoa(i), web("maria"))
	}
	srv := h.serve(nil)
	seqs := func(s *stream, want ...int64) {
		t.Helper()
		s.start(g.ID, 1)
		for _, w := range want {
			if e := entrySeq(t, s.next(2*time.Second)); e.Seq != w {
				t.Fatalf("entry %d, want %d", e.Seq, w)
			}
		}
		s.quiet(100 * time.Millisecond)
	}
	seqs(open(t, srv, g.ID, "", http.StatusOK, bearer(ivan)))                                          // no replay
	seqs(open(t, srv, g.ID, "?since=0", http.StatusOK, bearer(ivan)), 1, 2, 3)                         //
	seqs(open(t, srv, g.ID, "?since=2", http.StatusOK, bearer(ivan)), 3)                               //
	seqs(open(t, srv, g.ID, "", http.StatusOK, bearer(ivan), header("Last-Event-ID", "1")), 2, 3)      // the browser reconnects
	seqs(open(t, srv, g.ID, "?since=0", http.StatusOK, bearer(ivan), header("Last-Event-ID", "2")), 3) // the header wins

	// since past the end: nothing now, and the next entry still comes.
	ahead := open(t, srv, g.ID, "?since=99", http.StatusOK, bearer(ivan))
	seqs(ahead)
	seq := h.comment(g.ID, "after", web("maria"))
	if e := entrySeq(t, ahead.next(2*time.Second)); e.Seq != seq {
		t.Fatalf("entry %d, want %d", e.Seq, seq)
	}

	// Bad values are refused before the stream opens.
	if e := errOf(t, recordOf(open(t, srv, g.ID, "?since=x", http.StatusBadRequest, bearer(ivan)))); e.Error.Code != "invalid" ||
		e.Error.Field == nil || *e.Error.Field != "since" {
		t.Fatalf("since=x: %+v", e)
	}
	if e := errOf(t, recordOf(open(t, srv, g.ID, "", http.StatusBadRequest, bearer(ivan), header("Last-Event-ID", "-1")))); e.Error.Code != "invalid" {
		t.Fatalf("Last-Event-ID -1: %+v", e)
	}
}

// recordOf turns the answer of a refused stream into a recorder, for errOf.
func recordOf(s *stream) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	rec.Code = s.resp.StatusCode
	_, _ = io.Copy(rec.Body, s.resp.Body)
	return rec
}

func TestStreamResetOverMaxReplay(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	var owner string
	if err := h.st.DB.QueryRow("SELECT owner_id FROM graphs WHERE id = ?", g.ID).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	tx, err := h.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	text := "x"
	for seq := int64(1); seq <= maxReplay+1; seq++ {
		if err := appendEntry(context.Background(), tx, g.ID, seq, newEntry{kind: "question", body: &text, authorID: owner,
			via: viaAgent, at: "2026-12-10T10:00:00.000Z"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	srv := h.serve(nil)

	s := open(t, srv, g.ID, "?since=0", http.StatusOK, bearer(ivan))
	s.start(g.ID, 1)
	if e := s.expect("reset"); e.data != "{}" || e.id != "" {
		t.Fatalf("reset %+v", e)
	}
	seq := h.comment(g.ID, "live", web("maria"))
	if e := entrySeq(t, s.next(2*time.Second)); e.Seq != seq || seq != maxReplay+2 {
		t.Fatalf("entry %d after reset, want %d", e.Seq, seq)
	}

	// Exactly maxReplay entries are replayed.
	s = open(t, srv, g.ID, "?since=2", http.StatusOK, bearer(ivan))
	s.start(g.ID, 1)
	for want := int64(3); want <= maxReplay+2; want++ {
		if e := entrySeq(t, s.next(2*time.Second)); e.Seq != want {
			t.Fatalf("entry %d, want %d", e.Seq, want)
		}
	}
}

func TestStreamErrorsAndLimit(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	maria := h.person("maria")
	g := h.publish(ivan, minimal)
	srv := h.serve(func(s *Service) { s.streams.max = 2 })

	if e := errOf(t, recordOf(open(t, srv, g.ID, "", http.StatusUnauthorized))); e.Error.Code != "unauthorized" {
		t.Fatalf("anonymous: %+v", e)
	}
	if e := errOf(t, recordOf(open(t, srv, "nosuchgraph1", "", http.StatusNotFound, bearer(ivan)))); e.Error.Code != "not_found" {
		t.Fatalf("no graph: %+v", e)
	}

	first := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	open(t, srv, g.ID, "", http.StatusOK, web("ivan")) // web and fm count together: the same person
	over := open(t, srv, g.ID, "", http.StatusTooManyRequests, bearer(ivan))
	if over.resp.Header.Get("Retry-After") != strconv.Itoa(streamRetryAfter) {
		t.Fatalf("Retry-After %q", over.resp.Header.Get("Retry-After"))
	}
	if e := errOf(t, recordOf(over)); e.Error.Code != "too_many_streams" {
		t.Fatalf("over the limit: %+v", e)
	}
	open(t, srv, g.ID, "", http.StatusOK, bearer(maria)) // another person has a limit of their own

	// A closed stream frees its place.
	first.cancel()
	waitFor(t, func() bool { return h.svc.streams.open() == 2 })
	open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out")
}

func TestStreamDeleted(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	srv := h.serve(nil)
	s := open(t, srv, g.ID, "", http.StatusOK, web("maria"))
	s.start(g.ID, 1)
	if rec := h.call("DELETE", "/api/v1/graphs/"+g.ID, "", bearer(ivan)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if got := s.ends(2 * time.Second); len(got) != 1 || got[0].name != "deleted" || got[0].data != "{}" {
		t.Fatalf("after delete: %v", got)
	}
	waitFor(t, func() bool { return h.svc.streams.open() == 0 })
}

func TestStreamPing(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	srv := h.serve(func(s *Service) { s.pingEvery = 30 * time.Millisecond })
	s := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	s.start(g.ID, 1)
	select {
	case e := <-s.events:
		if e.name != "ping" {
			t.Fatalf("event %q, want ping", e.name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no ping")
	}
}

func TestStreamEndsWhenCredentialsAreRevoked(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	maria := h.person("maria")
	g := h.publish(ivan, minimal)
	srv := h.serve(func(s *Service) { s.recheckEvery = 30 * time.Millisecond })
	gone := open(t, srv, g.ID, "", http.StatusOK, bearer(maria))
	kept := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	gone.start(g.ID, 1)
	kept.start(g.ID, 1)
	h.mu.Lock()
	delete(h.tokens, maria)
	h.mu.Unlock()
	gone.ends(2 * time.Second)
	kept.quiet(200 * time.Millisecond)
}

// A web session that ends (sign-out, the allowlist, expiry) ends its open stream within
// recheckEvery, as a revoked token does.
func TestStreamEndsWithTheWebSession(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	srv := h.serve(func(s *Service) { s.recheckEvery = 30 * time.Millisecond })
	c := h.session()
	gone := open(t, srv, g.ID, "", http.StatusOK, withCookie(c))
	kept := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	gone.start(g.ID, 1)
	kept.start(g.ID, 1)
	h.signOut(c)
	gone.ends(2 * time.Second)
	kept.quiet(200 * time.Millisecond)
}

// A check of the credentials that fails, or that takes longer than checkTimeout, ends the
// stream as a revoked sign-in does; a stream with good credentials goes on.
func TestStreamEndsWhenTheCheckFails(t *testing.T) {
	for _, how := range []string{"fails", "hangs"} {
		t.Run(how, func(t *testing.T) {
			h := newHub(t)
			ivan := h.person("ivan")
			maria := h.person("maria")
			g := h.publish(ivan, minimal)
			srv := h.serve(func(s *Service) {
				s.recheckEvery = 30 * time.Millisecond
				s.checkTimeout = 100 * time.Millisecond
			})
			gone := open(t, srv, g.ID, "", http.StatusOK, bearer(maria))
			kept := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
			gone.start(g.ID, 1)
			kept.start(g.ID, 1)
			h.mu.Lock()
			h.broken[maria] = how
			h.mu.Unlock()
			gone.ends(2 * time.Second)
			waitFor(t, func() bool { return h.svc.streams.open() == 1 }) // its place is free
			h.comment(g.ID, "still here", web("alice"))
			if e := kept.expect("entry"); !strings.Contains(e.data, "still here") {
				t.Fatalf("entry: %s", e.data)
			}
		})
	}
}

// Nothing goes out on a check of the credentials older than recheckEvery: the next event
// checks first, and a revoked or unchecked sign-in ends the stream without the event. The
// hub's clock moves, the timers do not fire.
func TestStreamSendsNothingOnAStaleCheck(t *testing.T) {
	for _, how := range []string{"revoked", "fails", "proxy", "cookie"} {
		t.Run(how, func(t *testing.T) {
			h := newHub(t)
			ivan := h.person("ivan")
			maria := h.person("maria")
			g := h.publish(ivan, minimal)
			srv := h.serve(func(s *Service) {
				s.recheckEvery = time.Hour
				s.proxyStreamLife = time.Hour
				s.pingEvery = time.Hour
			})
			who := bearer(maria)
			var cookie *http.Cookie
			switch how {
			case "proxy":
				who = web("maria")
			case "cookie":
				cookie = h.session()
				who = withCookie(cookie)
			}
			gone := open(t, srv, g.ID, "", http.StatusOK, who)
			kept := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
			gone.start(g.ID, 1)
			kept.start(g.ID, 1)

			h.comment(g.ID, "before", web("alice")) // a fresh check: both get it
			gone.expect("entry")
			kept.expect("entry")

			h.mu.Lock()
			h.clock = h.clock.Add(time.Hour + time.Second)
			switch how {
			case "revoked":
				delete(h.tokens, maria)
			case "fails":
				h.broken[maria] = "fails"
			}
			h.mu.Unlock()
			if cookie != nil {
				h.signOut(cookie)
			}
			h.comment(g.ID, "after", web("alice"))
			if e := kept.expect("entry"); !strings.Contains(e.data, "after") {
				t.Fatalf("kept: %s", e.data)
			}
			if got := gone.ends(2 * time.Second); len(got) != 0 {
				t.Fatalf("sent on a stale check: %v", got)
			}
		})
	}
}

func TestStreamStopsWithTheHub(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	srv := h.serve(nil)
	s := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	s.start(g.ID, 1)
	h.svc.Stop()
	s.ends(2 * time.Second)
	if e := errOf(t, recordOf(open(t, srv, g.ID, "", http.StatusServiceUnavailable, bearer(ivan)))); e.Error.Code != "unavailable" {
		t.Fatalf("after stop: %+v", e)
	}
}

// The graph event goes when owner_synced_at moves, at most once per graphEvery.
func TestStreamGraphEvent(t *testing.T) {
	for _, c := range []struct {
		name  string
		every time.Duration
		sent  bool
	}{{"due", 0, true}, {"held back", time.Hour, false}} {
		t.Run(c.name, func(t *testing.T) {
			h := newHub(t)
			ivan := h.person("ivan")
			g := h.publish(ivan, minimal)
			srv := h.serve(func(s *Service) { s.graphEvery, s.pingEvery = c.every, 30*time.Millisecond })
			s := open(t, srv, g.ID, "", http.StatusOK, web("maria"))
			s.start(g.ID, 1)
			h.mu.Lock()
			h.clock = h.clock.Add(time.Minute)
			h.mu.Unlock()
			var m metadata
			mustJSON(t, h.call("GET", "/api/v1/graphs/"+g.ID, "", bearer(ivan)), &m) // the owner's fm syncs
			if m.OwnerSyncedAt == nil || g.OwnerSyncedAt == nil || *m.OwnerSyncedAt == *g.OwnerSyncedAt {
				t.Fatalf("owner_synced_at did not move: %v", m.OwnerSyncedAt)
			}
			if !c.sent {
				s.quiet(200 * time.Millisecond)
				return
			}
			var got metadata
			decodeEvent(t, s.expect("graph"), &got)
			if got.OwnerSyncedAt == nil || *got.OwnerSyncedAt != *m.OwnerSyncedAt {
				t.Fatalf("graph event %+v", got)
			}
		})
	}
}

// The server's ReadTimeout is for reading requests: net/http lifts it once the request is read,
// so it does not end a stream.
func TestStreamOutlivesReadTimeout(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	srv := httptest.NewUnstartedServer(h.h)
	srv.Config.ReadTimeout = 100 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)
	t.Cleanup(h.svc.Stop)
	s := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	s.start(g.ID, 1)
	time.Sleep(300 * time.Millisecond)
	seq := h.comment(g.ID, "still there", web("maria"))
	if e := entrySeq(t, s.next(2*time.Second)); e.Seq != seq {
		t.Fatalf("entry %d", e.Seq)
	}
}

// A ping goes pingEvery after the last write, whatever came before it.
func TestStreamPingAfterEvent(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	const every = time.Second
	srv := h.serve(func(s *Service) { s.pingEvery = every })
	s := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	s.start(g.ID, 1)
	ping := func() time.Time {
		t.Helper()
		for {
			select {
			case e, ok := <-s.events:
				if !ok {
					t.Fatal("the stream ended")
				}
				if e.name == "ping" {
					return time.Now()
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no ping")
			}
		}
	}
	for i := 0; i < 3; i++ {
		ping()
		time.Sleep(every / 3) // an event soon after a ping
		h.comment(g.ID, "note", web("maria"))
		got := s.next(2 * time.Second)
		at := time.Now()
		entrySeq(t, got)
		if gap := ping().Sub(at); gap > every*7/5 { // a ticker would make it about 5/3
			t.Fatalf("ping %s after the event, want about %s", gap, every)
		}
	}
}

// A client that stops reading loses its stream, and its place under the limit, once a write
// waits longer than writeTimeout.
func TestStreamEndsForClientThatDoesNotRead(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	srv := h.serve(func(s *Service) { s.writeTimeout = 200 * time.Millisecond })
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /api/v1/graphs/%s/stream HTTP/1.1\r\nHost: hub\r\nAuthorization: Bearer %s\r\n\r\n", g.ID, ivan)
	waitFor(t, func() bool { return h.svc.streams.open() == 1 })
	text := strings.Repeat("x", EntryBody)
	for i := 0; i < 3000 && h.svc.streams.open() > 0; i++ {
		h.comment(g.ID, text, web("maria"))
	}
	waitFor(t, func() bool { return h.svc.streams.open() == 0 })
}

// A stream signed in through the proxy ends after proxyStreamLife; one with a token does not.
func TestStreamThroughProxyEnds(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	srv := h.serve(func(s *Service) { s.proxyStreamLife = 200 * time.Millisecond })
	viaProxy := open(t, srv, g.ID, "", http.StatusOK, web("maria"))
	withToken := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	viaProxy.start(g.ID, 1)
	withToken.start(g.ID, 1)
	viaProxy.ends(2 * time.Second)
	withToken.quiet(300 * time.Millisecond)
}

// flagman_hub_event_streams counts the open streams.
func TestStreamMetrics(t *testing.T) {
	h := newHub(t)
	ivan := h.person("ivan")
	g := h.publish(ivan, minimal)
	m := metrics.New("test", time.Now())
	srv := h.serve(func(s *Service) { s.metrics = m })
	gauge := func() string {
		var b strings.Builder
		if err := m.Write(&b, time.Now()); err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(b.String(), "\n") {
			if strings.HasPrefix(line, "flagman_hub_event_streams ") {
				return strings.TrimPrefix(line, "flagman_hub_event_streams ")
			}
		}
		t.Fatal("no flagman_hub_event_streams")
		return ""
	}
	s := open(t, srv, g.ID, "", http.StatusOK, bearer(ivan))
	s.start(g.ID, 1)
	if got := gauge(); got != "1" {
		t.Fatalf("open streams %s, want 1", got)
	}
	open(t, srv, "nosuchgraph1", "", http.StatusNotFound, bearer(ivan)) // a refused stream is not counted
	s.cancel()
	waitFor(t, func() bool { return gauge() == "0" })
}
