package graphs

// HTTP handler of the history of items. Routes are listed in internal/server/routes.go.

import (
	"net/http"

	"github.com/makspost5/Flagman/hub/internal/api"
)

// ItemHistory is GET /api/v1/graphs/{id}/items/{item}/history?limit=N.
func (s *Service) ItemHistory(w http.ResponseWriter, r *http.Request) {
	_, g, ok := s.graphOf(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, ok := historyLimit(q.Get("limit"), q.Has("limit"))
	if !ok {
		api.Invalid(w, "limit", "limit must be a whole number of 1 or more")
		return
	}
	a, err := s.history(r.Context(), g.meta.ID, r.PathValue("item"), limit)
	if err != nil {
		s.fail(w, "read item history", err)
		return
	}
	api.JSON(w, http.StatusOK, a)
}
