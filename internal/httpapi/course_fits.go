package httpapi

import (
	"net/http"
)

// adminCourseFits lists course fitting runs.
func (s *Server) adminCourseFits(w http.ResponseWriter, r *http.Request) {
	limit, offset := queryPage(r)
	items, total, err := s.App.ListCourseFitTasksForAdmin(r.Context(), r.URL.Query().Get("q"), limit, offset)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset})
}

// adminCourseFitScan queues the same-name groups that have not been checked.
func (s *Server) adminCourseFitScan(w http.ResponseWriter, r *http.Request) {
	p, ok := s.authAdmin(w, r)
	if !ok || !checkAdminCSRF(w, r) {
		return
	}
	queued, err := s.App.EnqueueCourseFits(r.Context(), p.Admin.ID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": queued})
}

// adminCourseFit returns one run with its prompt log.
func (s *Server) adminCourseFit(w http.ResponseWriter, r *http.Request, id string) {
	item, err := s.App.GetCourseFitTaskForAdmin(r.Context(), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// adminCourseFitRetry re-queues a finished run.
func (s *Server) adminCourseFitRetry(w http.ResponseWriter, r *http.Request, id string) {
	p, ok := s.authAdmin(w, r)
	if !ok || !checkAdminCSRF(w, r) {
		return
	}
	item, err := s.App.RetryCourseFitTask(r.Context(), id, p.Admin.ID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// adminCourseFitCancel stops a queued or running run.
func (s *Server) adminCourseFitCancel(w http.ResponseWriter, r *http.Request, id string) {
	p, ok := s.authAdmin(w, r)
	if !ok || !checkAdminCSRF(w, r) {
		return
	}
	if err := s.App.CancelCourseFitTask(r.Context(), id, p.Admin.ID); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
}

// adminCourseFitRun drains the queued runs once, outside the AI window.
func (s *Server) adminCourseFitRun(w http.ResponseWriter, r *http.Request) {
	p, ok := s.authAdmin(w, r)
	if !ok || !checkAdminCSRF(w, r) {
		return
	}
	queued, err := s.App.RunCourseFitsNow(r.Context(), p.Admin.ID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": queued, "started": queued > 0})
}
