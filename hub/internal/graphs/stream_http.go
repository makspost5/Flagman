package graphs

// The live stream's handler (protocol "Live updates (SSE)"). Routes are listed in
// internal/server/routes.go.

import (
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
	send := func(events ...[]byte) bool {
		for _, e := range events {
			if _, err := w.Write(e); err != nil {
				return false
			}
		}
		return rc.Flush() == nil
	}
	// push sends what changed; false ends the stream.
	push := func() (wrote, open bool) {
		events, gone, err := s.changes(ctx, g.meta.ID, base, &st, time.Now())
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
	ping := time.NewTicker(s.pingEvery)
	defer ping.Stop()
	recheck := time.NewTicker(s.recheckEvery)
	defer recheck.Stop()
	quiet := true // nothing went since the last ping tick
	for {
		var open bool
		select {
		case <-ctx.Done():
			return
		case <-l.stop:
			return
		case <-l.wake:
			var wrote bool
			wrote, open = push()
			quiet = quiet && !wrote
		case <-ping.C:
			// Also reads the graph: a graph event held back by graphEvery goes out here.
			var wrote bool
			if wrote, open = push(); open && !wrote && quiet {
				open = send([]byte(": ping\n\n"))
			}
			quiet = true
		case <-recheck.C:
			open = s.stillSignedIn(r, who.User.ID)
		}
		if !open {
			return
		}
	}
}

// stillSignedIn reports whether the credentials of r still sign in person userID. When the
// check itself fails (the database is busy), the stream stays open.
func (s *Service) stillSignedIn(r *http.Request, userID string) bool {
	if s.identify == nil {
		return true
	}
	who, err := s.identify(r)
	if err != nil {
		s.log.Warn("stream: check credentials", "err", err)
		return true
	}
	return who.SignedIn() && who.User.ID == userID
}
