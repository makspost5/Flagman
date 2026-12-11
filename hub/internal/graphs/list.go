package graphs

// The list of graphs (GET /api/v1/graphs, #101): every graph a signed-in person can open, with
// what the hub's main page shows of it. Today a signed-in person can open every graph, so the
// list is all of them; "mine" marks the ones the person owns.

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/makspost5/Flagman/hub/internal/api"
	"github.com/makspost5/Flagman/hub/internal/auth"
)

// listEntry is one graph of the list.
type listEntry struct {
	metadata
	Key   *string   `json:"key"`
	Title *string   `json:"title"`
	Mine  bool      `json:"mine"`
	Items itemCount `json:"items"`
}

// itemCount is how far a graph is: its items, those done, and those waiting on a person.
type itemCount struct {
	Total   int `json:"total"`
	Done    int `json:"done"`
	Waiting int `json:"waiting"`
}

// summary is what the list shows of a snapshot.
type summary struct {
	key, title *string
	items      itemCount
}

// summarize reads the task's key and title and counts the items of a snapshot the hub
// accepted. A snapshot it cannot read counts as empty, without a title.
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
	for _, it := range snap.Items {
		s.items.Total++
		switch it.Status {
		case "done":
			s.items.Done++
		case "wait-me":
			s.items.Waiting++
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

// list returns the graphs who can open, the newest change first.
func (s *Service) list(ctx context.Context, who auth.Identity, base string) ([]listEntry, error) {
	rows, err := listGraphs(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := make([]listEntry, 0, len(rows))
	for _, r := range rows {
		sum := summarize(r.body)
		r.meta.URL = base + "/g/" + r.meta.ID
		out = append(out, listEntry{metadata: r.meta, Key: sum.key, Title: sum.title,
			Mine: r.meta.Owner.ID == who.User.ID, Items: sum.items})
	}
	return out, nil
}

// List is GET /api/v1/graphs.
func (s *Service) List(w http.ResponseWriter, r *http.Request) {
	who := auth.FromContext(r.Context())
	if !who.SignedIn() {
		api.Unauthorized(w)
		return
	}
	graphs, err := s.list(r.Context(), who, s.base(r))
	if err != nil {
		s.fail(w, "list graphs", err)
		return
	}
	api.JSON(w, http.StatusOK, struct {
		Graphs []listEntry `json:"graphs"`
	}{graphs})
}
