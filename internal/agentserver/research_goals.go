package agentserver

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

func (s *server) researchGoals(w http.ResponseWriter, r *http.Request) {
	if len(r.URL.RawQuery) > 1024 {
		problem(w, 400, "invalid_request")
		return
	}
	query := r.URL.Query()
	for key, values := range query {
		if (key != "goal_id" && key != "before" && key != "limit") || len(values) != 1 {
			problem(w, 400, "invalid_request")
			return
		}
	}
	limit := 64
	if raw := query.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 64 {
			problem(w, 400, "invalid_request")
			return
		}
		limit = n
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	goals, err := s.store.ResearchGoals(ctx)
	if err != nil {
		storeError(w, err)
		return
	}
	runs, err := s.store.ResearchRuns(ctx, query.Get("goal_id"), query.Get("before"), limit)
	if err != nil {
		storeError(w, err)
		return
	}
	next := ""
	if len(runs) == limit {
		next = runs[len(runs)-1].ID
	}
	respond(w, 200, map[string]any{"goals": goals, "runs": runs, "next_cursor": next})
}

func (s *server) controlResearchGoal(w http.ResponseWriter, r *http.Request, id, action string) {
	var input struct {
		Generation *int64 `json:"generation"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.Generation == nil || *input.Generation < 1 {
		problem(w, 400, "invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var err error
	if action == "pause" {
		err = s.store.PauseResearchGoal(ctx, id, *input.Generation)
	} else {
		err = s.store.ResumeResearchGoal(ctx, id, *input.Generation)
	}
	if err != nil {
		storeError(w, err)
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
