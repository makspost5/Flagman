package graphs

// Pure rules of the live stream (protocol "Live updates (SSE)"): the wire form of an event,
// where the replay starts, and when the graph event is due. Table tests in
// stream_rules_test.go.

import (
	"strconv"
	"strings"
	"time"
)

// Limits and pace of the stream.
const (
	DefaultMaxStreams = 20 // open streams per person
	maxReplay         = 1000
	retryMillis       = 3000
	pingEvery         = 20 * time.Second // a comment line after this long without events
	recheckEvery      = time.Minute      // revoked credentials end the stream within this
	checkTimeout      = 10 * time.Second // the longest a check of the credentials may take
	graphEvery        = time.Minute      // owner_synced_at alone sends the graph event at most this often
	streamRetryAfter  = 30               // seconds, with 429 too_many_streams
	writeTimeout      = 30 * time.Second // a write to a client that does not read ends the stream
	proxyStreamLife   = 10 * time.Minute // a stream signed in through the proxy lives this long
)

// frame is one event: its name, its id (0: none) and its data, JSON on one line.
func frame(name string, id int64, data []byte) []byte {
	var b strings.Builder
	if id > 0 {
		b.WriteString("id: " + strconv.FormatInt(id, 10) + "\n")
	}
	b.WriteString("event: " + name + "\n")
	b.WriteString("data: ")
	b.Write(data)
	b.WriteString("\n\n")
	return []byte(b.String())
}

// replayFrom is the seq after which the stream replays entries: Last-Event-ID, or since when
// that header is absent, or lastSeq (no replay) when neither is given. It is never more than
// lastSeq, so entries added later are not skipped. bad names what is not a whole number.
func replayFrom(lastID string, since string, sinceGiven bool, lastSeq int64) (int64, string) {
	from := lastSeq
	switch {
	case lastID != "":
		n, ok := atLeast(strings.TrimSpace(lastID))
		if !ok {
			return 0, "Last-Event-ID"
		}
		from = n
	case sinceGiven:
		n, ok := atLeast(since)
		if !ok {
			return 0, "since"
		}
		from = n
	}
	return min(from, lastSeq), ""
}

// sent is what a stream has sent so far.
type sent struct {
	seq      int64 // the last entry, or where the replay starts
	rev      int64 // the last snapshot revision; 0: none yet
	archived bool
	owner    string    // the owner in the last graph event; "": none yet
	synced   string    // its owner_synced_at; "" for null
	graphAt  time.Time // when the last graph event went
}

// graphDue reports whether the graph event should go now: none went yet, the owner or archive state changed,
// or owner_synced_at moved and the last graph event is at least every old.
func graphDue(s sent, m metadata, now time.Time, every time.Duration) bool {
	synced := ""
	if m.OwnerSyncedAt != nil {
		synced = *m.OwnerSyncedAt
	}
	switch {
	case s.owner == "" || s.owner != m.Owner.ID || s.archived != m.Archived:
		return true
	case s.synced != synced:
		return now.Sub(s.graphAt) >= every
	}
	return false
}
