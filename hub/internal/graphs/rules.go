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
	key, title  *string
	total, done int
}

// summarize reads the task's key and title and counts the items of a snapshot the hub
// accepted, and those done. A snapshot it cannot read counts as empty, without a title.
func summarize(body string) summary {
	var snap struct {
		Task *struct {
			Key   *string `json:"key"`
			Title *string `json:"title"`
		} `json:"task"`
		Items []struct {
			Status string `json:"status"`
		} `json:"items"`
	}
	var s summary
	if err := json.Unmarshal([]byte(body), &snap); err != nil {
		return s
	}
	if snap.Task != nil {
		s.key, s.title = nonEmpty(snap.Task.Key), nonEmpty(snap.Task.Title)
	}
	s.total = len(snap.Items)
	for _, it := range snap.Items {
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

// subItem is what the status rule reads of an item of a subgraph.
type subItem struct {
	Status string
	Stage  int
}

// subSummary is the state of a subgraph as its parent's item shows it.
type subSummary struct {
	Status  string `json:"status"`
	Total   int    `json:"total"`
	Done    int    `json:"done"`
	Waiting int    `json:"waiting"`
}

// subStatus is the status of a subgraph from its items (shared fixture subgraph-status.json,
// the same rule as sub_status in fm): no items or nothing started is todo; all done is done;
// all done or review with at least one review is review; anything else started is doing.
// A todo item with a stage of 0 or more counts as started. wait-me items are only counted:
// a parent never gets wait-me from a subgraph.
func subStatus(items []subItem) subSummary {
	s := subSummary{Total: len(items)}
	review, started := 0, false
	for _, it := range items {
		switch it.Status {
		case "done":
			s.Done++
		case "review":
			review++
		case "wait-me":
			s.Waiting++
		}
		if it.Status != "todo" || it.Stage >= 0 {
			started = true
		}
	}
	switch {
	case s.Total == 0:
		s.Status = "todo"
	case s.Done == s.Total:
		s.Status = "done"
	case s.Done+review == s.Total:
		s.Status = "review"
	case started:
		s.Status = "doing"
	default:
		s.Status = "todo"
	}
	return s
}

// subLinks is the subgraph links of snap: item id to the hub graph id in its sub field. Items
// without a usable sub are left out.
func subLinks(snap any) map[string]string {
	out := map[string]string{}
	obj, _ := snap.(map[string]any)
	items, _ := obj["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		id, _ := m["id"].(string)
		sub, _ := m["sub"].(string)
		if id != "" && sub != "" {
			out[id] = sub
		}
	}
	return out
}

// linkedItem reports whether item of the stored snapshot body links to a subgraph.
func linkedItem(body, item string) bool {
	for _, it := range snapItems(body) {
		if it.ID == item {
			return it.Sub != ""
		}
	}
	return false
}

// snapItem is what subgraph summaries read of an item of a snapshot.
type snapItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Sub   string `json:"sub"`
	subItem
}

// snapItems reads the items of a snapshot the hub accepted, in their order. A snapshot it
// cannot read has none.
func snapItems(body string) []snapItem {
	var snap struct {
		Items []struct {
			ID     string   `json:"id"`
			Title  string   `json:"title"`
			Sub    string   `json:"sub"`
			Status string   `json:"status"`
			Stage  *float64 `json:"stage"` // required by the hub; missing is -1, as in fm
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &snap); err != nil {
		return nil
	}
	out := make([]snapItem, len(snap.Items))
	for i, it := range snap.Items {
		stage := -1
		if it.Stage != nil {
			stage = int(*it.Stage)
		}
		out[i] = snapItem{ID: it.ID, Title: it.Title, Sub: it.Sub, subItem: subItem{Status: it.Status, Stage: stage}}
	}
	return out
}
