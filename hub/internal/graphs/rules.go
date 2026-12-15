package graphs

// Pure rules of the snapshot channel: no HTTP, no database. Table tests in rules_test.go.

import (
	"encoding/json"
	"regexp"
	"strconv"
	"time"

	"github.com/makspost5/Flagman/hub/internal/store"
)

var (
	graphID        = regexp.MustCompile(`^[a-z0-9]{1,64}$`)
	idempotencyKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// ValidID reports whether id has the form of a graph id (protocol "Conventions"). The web
// page of a graph, /g/{id}, is served only for such ids.
func ValidID(id string) bool { return graphID.MatchString(id) }

// write is what a PUT of a snapshot does (protocol "PUT snapshot").
type write int

const (
	writeNew      write = iota // store it as the next revision
	writeSame                  // the content is already there: 200, changed=false
	writeConflict              // based on another revision: 409 rev_conflict
)

// decideWrite: the same content is accepted whatever base_rev says (a repeat after a lost
// answer); other content only on the current revision.
func decideWrite(stored, sent []byte, rev, baseRev int64) write {
	switch {
	case string(stored) == string(sent):
		return writeSame
	case baseRev != rev:
		return writeConflict
	default:
		return writeNew
	}
}

// nextWaits is wait_since after storing snap (protocol "Answers and wait-me"): an item that
// stays wait-me with the same wait text keeps its value, any other wait-me item gets lastSeq.
func nextWaits(old map[string]wait, snap any, lastSeq int64) map[string]wait {
	out := map[string]wait{}
	obj, _ := snap.(map[string]any)
	items, _ := obj["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m["status"] != "wait-me" {
			continue
		}
		id, _ := m["id"].(string)
		text, _ := m["wait"].(string) // absent, null and "" are the same question
		if o, ok := old[id]; ok && o.Wait == text {
			out[id] = o
		} else {
			out[id] = wait{Wait: text, Since: lastSeq}
		}
	}
	return out
}

func waitSince(waits map[string]wait) map[string]int64 {
	out := map[string]int64{}
	for id, w := range waits {
		out[id] = w.Since
	}
	return out
}

// syncedDue reports whether owner_synced_at (nil: never) should move to now.
func syncedDue(last *string, now time.Time) bool {
	if last == nil {
		return true
	}
	t := store.ParseStamp(*last)
	return t.IsZero() || now.Sub(t) >= syncedStep
}

func etag(rev int64) string { return `"` + strconv.FormatInt(rev, 10) + `"` }

// summary is what the list of graphs shows of a snapshot.
type summary struct {
	key, title           *string
	total, done, waiting int
	preview              *preview
}

// summarize reads the task's key and title and counts the items of a snapshot the hub
// accepted, and those done. A snapshot it cannot read counts as empty, without a title.
func summarize(body []byte) summary {
	var snap struct {
		Task *struct {
			Key   *string `json:"key"`
			Title *string `json:"title"`
		} `json:"task"`
		Items     []previewItem     `json:"items"`
		Conflicts []previewConflict `json:"conflicts"`
	}
	var s summary
	if err := json.Unmarshal(body, &snap); err != nil {
		return s
	}
	if snap.Task != nil {
		s.key, s.title = nonEmpty(snap.Task.Key), nonEmpty(snap.Task.Title)
	}
	s.total = len(snap.Items)
	s.preview = makePreview(snap.Items, snap.Conflicts)
	for _, it := range snap.Items {
		if it.Status == "wait-me" {
			s.waiting++
		}
		if it.Status == "done" {
			s.done++
		}
	}
	return s
}

func nonEmpty(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	return p
}

// Bound each drawing independently of the size of its snapshot.
// Send only positions in the sample, never item names, note text or dependency details.
const previewItems = 18
const previewLinks = 36

type preview struct {
	Notes     int64    `json:"notes"`
	Statuses  []string `json:"statuses"`
	Edges     [][2]int `json:"edges"`
	Conflicts [][2]int `json:"conflicts"`
	Partial   bool     `json:"partial"`
}

type previewItem struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Deps   []struct {
		ID string `json:"id"`
	} `json:"deps"`
}

type previewConflict struct {
	A string `json:"a"`
	B string `json:"b"`
}

func makePreview(items []previewItem, conflicts []previewConflict) *preview {
	n := min(len(items), previewItems)
	p := &preview{Statuses: make([]string, n), Edges: [][2]int{}, Conflicts: [][2]int{}, Partial: n < len(items)}
	index := make(map[string]int, n)
	for i, it := range items[:n] {
		index[it.ID] = i
		p.Statuses[i] = it.Status
	}
	for i, it := range items[:n] {
		for _, dep := range it.Deps {
			if j, ok := index[dep.ID]; ok && j != i {
				if len(p.Edges) == previewLinks {
					p.Partial = true
					break
				}
				p.Edges = append(p.Edges, [2]int{j, i})
			}
		}
	}
	for _, c := range conflicts {
		a, okA := index[c.A]
		b, okB := index[c.B]
		if okA && okB && a != b && items[a].Status != "done" && items[b].Status != "done" {
			if len(p.Conflicts) == previewLinks {
				p.Partial = true
				break
			}
			p.Conflicts = append(p.Conflicts, [2]int{a, b})
		}
	}
	return p
}
