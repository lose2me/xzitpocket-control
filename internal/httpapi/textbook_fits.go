package httpapi

import (
	"net/http"
)

// adminTextbookFits lists textbook fitting runs.
func (s *Server) adminTextbookFits(w http.ResponseWriter, r *http.Request) {
	limit, offset := queryPage(r)
	items, total, err := s.App.ListTextbookFitTasksForAdmin(r.Context(), r.URL.Query().Get("q"), limit, offset)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset})
}

// adminTextbookFitScan queues the same-name groups that have not been checked.
func (s *Server) adminTextbookFitScan(w http.ResponseWriter, r *http.Request) {
	p, ok := s.authAdmin(w, r)
	if !ok || !checkAdminCSRF(w, r) {
		return
	}
	queued, err := s.App.EnqueueTextbookFits(r.Context(), p.Admin.ID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": queued})
}

// adminTextbookFit returns one run with its prompt log.
func (s *Server) adminTextbookFit(w http.ResponseWriter, r *http.Request, id string) {
	item, err := s.App.GetTextbookFitTaskForAdmin(r.Context(), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// adminTextbookFitRetry re-queues a finished run.
func (s *Server) adminTextbookFitRetry(w http.ResponseWriter, r *http.Request, id string) {
	p, ok := s.authAdmin(w, r)
	if !ok || !checkAdminCSRF(w, r) {
		return
	}
	item, err := s.App.RetryTextbookFitTask(r.Context(), id, p.Admin.ID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// adminTextbookFitCancel stops a queued or running run.
func (s *Server) adminTextbookFitCancel(w http.ResponseWriter, r *http.Request, id string) {
	p, ok := s.authAdmin(w, r)
	if !ok || !checkAdminCSRF(w, r) {
		return
	}
	if err := s.App.CancelTextbookFitTask(r.Context(), id, p.Admin.ID); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
}
