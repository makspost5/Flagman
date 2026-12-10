package graphs

import (
	"testing"
	"time"
)

func TestFrame(t *testing.T) {
	for _, c := range []struct {
		name string
		id   int64
		data string
		want string
	}{
		{"snapshot", 0, `{"rev":8}`, "event: snapshot\ndata: {\"rev\":8}\n\n"},
		{"entry", 42, `{"seq":42}`, "id: 42\nevent: entry\ndata: {\"seq\":42}\n\n"},
		{"deleted", 0, `{}`, "event: deleted\ndata: {}\n\n"},
	} {
		if got := string(frame(c.name, c.id, []byte(c.data))); got != c.want {
			t.Errorf("frame(%s, %d) = %q, want %q", c.name, c.id, got, c.want)
		}
	}
}

func TestReplayFrom(t *testing.T) {
	for _, c := range []struct {
		lastID, since string
		sinceGiven    bool
		lastSeq       int64
		want          int64
		bad           string
	}{
		{"", "", false, 7, 7, ""},    // nothing asked: no replay
		{"", "3", true, 7, 3, ""},    // since
		{"5", "3", true, 7, 5, ""},   // the header wins
		{" 5 ", "", false, 7, 5, ""}, // spaces around the header
		{"", "0", true, 7, 0, ""},    // everything
		{"", "99", true, 7, 7, ""},   // past the end: never more than last_seq
		{"99999999999999999999", "", false, 7, 7, ""},
		{"", "x", true, 7, 0, "since"},
		{"", "", true, 7, 0, "since"}, // ?since= with no value
		{"-1", "", false, 7, 0, "Last-Event-ID"},
		{"1.5", "3", true, 7, 0, "Last-Event-ID"},
	} {
		got, bad := replayFrom(c.lastID, c.since, c.sinceGiven, c.lastSeq)
		if got != c.want || bad != c.bad {
			t.Errorf("replayFrom(%q, %q, %v, %d) = %d %q, want %d %q", c.lastID, c.since, c.sinceGiven, c.lastSeq,
				got, bad, c.want, c.bad)
		}
	}
}

func TestGraphDue(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	at := "2026-12-10T11:59:00.000Z"
	later := "2026-12-10T11:59:30.000Z"
	meta := func(owner string, synced *string) metadata {
		return metadata{Owner: userObject{ID: owner}, OwnerSyncedAt: synced}
	}
	for _, c := range []struct {
		name string
		sent sent
		meta metadata
		want bool
	}{
		{"first", sent{}, meta("u1", nil), true},
		{"same", sent{owner: "u1", synced: at, graphAt: now.Add(-time.Hour)}, meta("u1", &at), false},
		{"owner changed", sent{owner: "u1", synced: at, graphAt: now}, meta("u2", &at), true},
		{"synced moved, a minute ago", sent{owner: "u1", synced: at, graphAt: now.Add(-time.Minute)}, meta("u1", &later), true},
		{"synced moved, too soon", sent{owner: "u1", synced: at, graphAt: now.Add(-59 * time.Second)}, meta("u1", &later), false},
		{"synced from null", sent{owner: "u1", graphAt: now.Add(-2 * time.Minute)}, meta("u1", &at), true},
	} {
		if got := graphDue(c.sent, c.meta, now, time.Minute); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
