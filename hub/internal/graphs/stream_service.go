package graphs

// The live stream's reading side: what a stream has to send, read from the database after a
// wake-up (stream_broker.go). Writing it out is stream_http.go's business.

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// snapshotEvent is the data of the snapshot event: the client fetches the snapshot itself.
type snapshotEvent struct {
	Rev       int64            `json:"rev"`
	UpdatedAt string           `json:"updated_at"`
	WaitSince map[string]int64 `json:"wait_since"`
}

// changes returns the events graph id has for a stream that has sent s, in the order the
// protocol gives (graph, snapshot, entries), and moves s past them. gone is true when the
// graph was deleted: the last event is then deleted. base is the hub's URL for the graph's link.
func (s *Service) changes(ctx context.Context, id, base string, st *sent, now time.Time) (events [][]byte, gone bool, err error) {
	g, err := loadGraph(ctx, s.db, id)
	if errors.Is(err, ErrNotFound) {
		return [][]byte{frame("deleted", 0, []byte("{}"))}, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	if graphDue(*st, g.meta, now, s.graphEvery) {
		g.meta.URL = base + "/g/" + id
		data, err := json.Marshal(g.meta)
		if err != nil {
			return nil, false, err
		}
		events = append(events, frame("graph", 0, data))
		st.archived = g.meta.Archived
		st.owner, st.synced, st.graphAt = g.meta.Owner.ID, "", now
		if g.meta.OwnerSyncedAt != nil {
			st.synced = *g.meta.OwnerSyncedAt
		}
	}
	if g.meta.Rev > st.rev {
		data, err := json.Marshal(snapshotEvent{Rev: g.meta.Rev, UpdatedAt: g.meta.UpdatedAt, WaitSince: waitSince(g.waits)})
		if err != nil {
			return nil, false, err
		}
		events = append(events, frame("snapshot", 0, data))
		st.rev = g.meta.Rev
	}
	if g.meta.LastSeq <= st.seq {
		return events, false, nil
	}
	list, err := listEntries(ctx, s.db, id, st.seq, maxReplay+1)
	if err != nil {
		return nil, false, err
	}
	if len(list) > maxReplay { // too many to replay: the client reloads over REST
		st.seq = max(g.meta.LastSeq, list[len(list)-1].Seq)
		return append(events, frame("reset", 0, []byte("{}"))), false, nil
	}
	for _, e := range list {
		data, err := json.Marshal(e)
		if err != nil {
			return nil, false, err
		}
		events = append(events, frame("entry", e.Seq, data))
		st.seq = e.Seq
	}
	return events, false, nil
}
