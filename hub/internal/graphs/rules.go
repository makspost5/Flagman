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
		Groups    []previewGroup    `json:"groups"`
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
	s.preview = makePreview(snap.Items, snap.Conflicts, snap.Groups)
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
	Group  string `json:"group"`
	Status string `json:"status"`
	Deps   []struct {
		ID string `json:"id"`
	} `json:"deps"`
}

type previewConflict struct {
	A string `json:"a"`
	B string `json:"b"`
}

type previewGroup struct {
	ID    string   `json:"id"`
	Frame int      `json:"frame"`
	After []string `json:"after"`
}

func makePreview(items []previewItem, conflicts []previewConflict, groups []previewGroup) *preview {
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
	for _, e := range waveEdges(items[:n], groups, p.Edges) {
		if len(p.Edges) == previewLinks {
			p.Partial = true
			break
		}
		p.Edges = append(p.Edges, e)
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

// waveEdges stands for the arrows between frames, which a drawing of single items lacks. The items
// a wave ends with (nothing in it comes after them) lead to those the next one starts with: the
// last of the ends to every start, so that all of them are drawn after the wave, and the other
// ends to the first start.
func waveEdges(items []previewItem, groups []previewGroup, deps [][2]int) [][2]int {
	members := map[string][]int{}
	for _, g := range groups {
		if g.Frame != 0 {
			members[g.ID] = nil
		}
	}
	for i, it := range items {
		if m, ok := members[it.Group]; ok {
			members[it.Group] = append(m, i)
		}
	}
	depth, starts, ends := make([]int, len(items)), make([]bool, len(items)), make([]bool, len(items))
	for i := range items {
		starts[i], ends[i] = true, true
	}
	for range items { // enough rounds for the longest chain, and a cycle stops too
		for _, e := range deps {
			if items[e[0]].Group == items[e[1]].Group {
				ends[e[0]], starts[e[1]] = false, false
				depth[e[1]] = max(depth[e[1]], depth[e[0]]+1)
			}
		}
	}
	pick := func(group string, from []bool) []int {
		var out []int
		for _, i := range members[group] {
			if from[i] {
				out = append(out, i)
			}
		}
		if out == nil { // a cycle has no end
			return members[group]
		}
		return out
	}
	var out [][2]int
	for _, g := range groups {
		if len(members[g.ID]) == 0 {
			continue
		}
		first := pick(g.ID, starts)
		for _, before := range g.After {
			if before == g.ID || len(members[before]) == 0 {
				continue
			}
			last := pick(before, ends)
			deepest := last[0]
			for _, i := range last {
				if depth[i] > depth[deepest] {
					deepest = i
				}
			}
			for _, i := range last {
				if i != deepest {
					out = append(out, [2]int{i, first[0]})
				}
			}
			for _, i := range first {
				out = append(out, [2]int{deepest, i})
			}
		}
	}
	return out
}
