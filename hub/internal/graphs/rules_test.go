package graphs

import (
	"reflect"
	"testing"
	"time"

	"github.com/makspost5/Flagman/hub/internal/store"
)

func TestDecideWrite(t *testing.T) {
	a, b := []byte(`{"version":1}`), []byte(`{"version":2}`)
	cases := []struct {
		name         string
		stored, sent []byte
		rev, baseRev int64
		want         write
	}{
		{"next revision", a, b, 3, 3, writeNew},
		{"same content on the current rev", a, a, 3, 3, writeSame},
		{"same content on an old rev: a repeat", a, a, 3, 1, writeSame},
		{"same content on a future rev", a, a, 3, 9, writeSame},
		{"other content on an old rev", a, b, 3, 2, writeConflict},
		{"other content on a future rev", a, b, 3, 4, writeConflict},
	}
	for _, c := range cases {
		if got := decideWrite(c.stored, c.sent, c.rev, c.baseRev); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestNextWaits(t *testing.T) {
	item := func(id, status string, wait any) map[string]any {
		m := map[string]any{"id": id, "status": status}
		if wait != nil {
			m["wait"] = wait
		}
		return m
	}
	snap := func(items ...map[string]any) any {
		list := make([]any, len(items))
		for i, it := range items {
			list[i] = it
		}
		return map[string]any{"items": list}
	}
	old := map[string]wait{"A": {Wait: "which db?", Since: 4}, "B": {Wait: "", Since: 2}}
	cases := []struct {
		name string
		snap any
		want map[string]wait
	}{
		{"same question keeps its since", snap(item("A", "wait-me", "which db?")),
			map[string]wait{"A": {"which db?", 4}}},
		{"another question starts at last_seq", snap(item("A", "wait-me", "which port?")),
			map[string]wait{"A": {"which port?", 10}}},
		{"absent and empty wait are the same", snap(item("B", "wait-me", nil)),
			map[string]wait{"B": {"", 2}}},
		{"no longer waiting is forgotten", snap(item("A", "doing", "which db?")),
			map[string]wait{}},
		{"a new wait-me item starts at last_seq", snap(item("C", "wait-me", "ok?")),
			map[string]wait{"C": {"ok?", 10}}},
		{"no items", map[string]any{}, map[string]wait{}},
	}
	for _, c := range cases {
		if got := nextWaits(old, c.snap, 10); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSyncedDue(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *string { s := store.Stamp(now.Add(-d)); return &s }
	bad := "not a time"
	cases := []struct {
		name string
		last *string
		want bool
	}{
		{"never synced", nil, true},
		{"just now", at(0), false},
		{"inside the step", at(syncedStep - time.Second), false},
		{"exactly the step", at(syncedStep), true},
		{"long ago", at(time.Hour), true},
		{"unreadable", &bad, true},
	}
	for _, c := range cases {
		if got := syncedDue(c.last, now); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestNewGraphID(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		id := newGraphID()
		if !graphID.MatchString(id) || len(id) != 12 || seen[id] {
			t.Fatalf("bad or repeated id %q", id)
		}
		seen[id] = true
	}
}

func TestSummarize(t *testing.T) {
	if s := summarize([]byte("not json")); s.title != nil || s.total != 0 {
		t.Fatalf("not json: %+v", s)
	}
	s := summarize([]byte(`{"task":{"key":"","title":"T"},"items":[{"status":"review"},{"status":"done"},{"status":"wait-me"},{}]}`))
	if s.key != nil || s.title == nil || *s.title != "T" || s.total != 4 || s.done != 1 || s.waiting != 1 {
		t.Fatalf("summary: %+v", s)
	}
}

// The status rule is shared with fm: both run docs/hub/fixtures/subgraph-status.json.
func TestSubStatusFixture(t *testing.T) {
	var cases []struct {
		Name  string `json:"name"`
		Items []struct {
			Status string `json:"status"`
			Stage  *int   `json:"stage"` // omitted for done and doing items: -1
		} `json:"items"`
		Want subSummary `json:"want"`
	}
	readFixture(t, "subgraph-status.json", &cases)
	for _, c := range cases {
		items := []subItem{}
		for _, it := range c.Items {
			stage := -1
			if it.Stage != nil {
				stage = *it.Stage
			}
			items = append(items, subItem{Status: it.Status, Stage: stage})
		}
		if got := subStatus(items); got != c.Want {
			t.Errorf("%s: got %+v, want %+v", c.Name, got, c.Want)
		}
	}
}
