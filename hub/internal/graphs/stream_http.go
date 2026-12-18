package graphs

// The live stream's handler (protocol "Live updates (SSE)"). Routes are listed in
// internal/server/routes.go.

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/makspost5/Flagman/hub/internal/api"
)

// Stream is GET /api/v1/graphs/{id}/stream: server-sent events of the graph.
func (s *Service) Stream(w http.ResponseWriter, r *http.Request) {
	who, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	opened := s.now() // the sign-in of this request was checked just now
	q := r.URL.Query()
	from, bad := replayFrom(r.Header.Get("Last-Event-ID"), q.Get("since"), q.Has("since"), g.meta.LastSeq)
	if bad == "since" {
		api.Invalid(w, bad, "since must be a whole number")
		return
	}
	if bad != "" {
		api.Error(w, http.StatusBadRequest, "invalid", "Last-Event-ID must be a whole number")
		return
	}
	l, err := s.streams.join(g.meta.ID, who.User.ID)
	if err != nil {
		s.fail(w, "open stream", err)
		return
	}
	defer s.streams.leave(l)
	s.metrics.StreamOpened()
	defer s.metrics.StreamClosed()

	rc := http.NewResponseController(w) // the hub's server has no WriteTimeout for this
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}

	ctx := r.Context()
	base := s.base(r)
	st := sent{seq: from}
	// ping fires after pingEvery without a write: every write sets it again.
	ping := time.NewTimer(s.pingEvery)
	defer ping.Stop()
	send := func(events ...[]byte) bool {
		// A client that stops reading, or whose network went away without a word, must not
		// hold the stream (and its place under the limit) until TCP gives up.
		for _, e := range events { // each event has its own time, so a long replay is not cut
			if err := rc.SetWriteDeadline(time.Now().Add(s.writeTimeout)); err != nil {
				return false
			}
			if _, err := w.Write(e); err != nil {
				return false
			}
		}
		ping.Reset(s.pingEvery)
		if err := rc.SetWriteDeadline(time.Now().Add(s.writeTimeout)); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	// A sign-in through the proxy is the proxy's to check, and the hub sees only the headers
	// this request came with: the stream ends after proxyStreamLife, and the browser
	// reconnects through the proxy. Other credentials are checked again when the last check
	// is recheckEvery old. Nothing goes out on a check older than that: a revoked sign-in,
	// or one the hub cannot check (the database is down), ends the stream before the next
	// event, and the client reconnects through the full sign-in.
	checked := opened
	check := func() bool {
		if who.Via == "proxy" {
			return s.now().Sub(opened) < s.proxyStreamLife
		}
		now := s.now()
		if !s.stillSignedIn(r, who.User.ID) {
			return false
		}
		checked = now
		return true
	}
	fresh := func() bool {
		if who.Via != "proxy" && s.now().Sub(checked) < s.recheckEvery {
			return true
		}
		return check()
	}
	// push sends what changed; open false ends the stream.
	push := func() (wrote, open bool) {
		if !fresh() {
			return false, false
		}
		events, gone, err := s.changes(ctx, g.meta.ID, base, &st, s.now())
		if err != nil {
			if ctx.Err() == nil {
				s.log.Error("stream", "graph", g.meta.ID, "err", err) // tried again at the next wake-up or ping
			}
			return false, ctx.Err() == nil
		}
		if len(events) == 0 {
			return false, true
		}
		return true, send(events...) && !gone
	}

	if !send([]byte("retry: " + strconv.Itoa(retryMillis) + "\n\n")) {
		return
	}
	if _, open := push(); !open {
		return
	}
	// Timers run the checks above on an idle stream too.
	var end, recheck <-chan time.Time
	if who.Via == "proxy" {
		t := time.NewTimer(s.proxyStreamLife)
		defer t.Stop()
		end = t.C
	} else {
		t := time.NewTicker(s.recheckEvery)
		defer t.Stop()
		recheck = t.C
	}
	for {
		open := true
		select {
		case <-ctx.Done():
			return
		case <-l.stop:
			return
		case <-end:
			return
		case <-l.wake:
			_, open = push()
		case <-l.subgraph:
			open = fresh() && send(frame("subgraph", 0, []byte("{}")))
		case <-ping.C:
			// Also reads the graph: a graph event held back by graphEvery goes out here.
			var wrote bool
			if wrote, open = push(); open && !wrote {
				open = send([]byte(": ping\n\n"))
			}
		case <-recheck:
			open = check()
		}
		if !open {
			return
		}
	}
}

// stillSignedIn reports whether the credentials of r still sign in person userID, within
// checkTimeout. A check that fails or takes longer counts as no: the stream ends, and the
// client's reconnect goes through the full sign-in (503 while the hub cannot check).
func (s *Service) stillSignedIn(r *http.Request, userID string) bool {
	if s.identify == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.checkTimeout)
	defer cancel()
	who, err := s.identify(r.WithContext(ctx))
	if err != nil {
		if r.Context().Err() == nil {
			s.log.Warn("stream: check credentials, the stream ends", "err", err)
		}
		return false
	}
	return who.SignedIn() && who.User.ID == userID
}
