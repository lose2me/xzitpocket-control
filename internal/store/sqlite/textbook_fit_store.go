package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// TextbookFitTask is one AI de-duplication run over a group of same-name
// textbooks. The snapshot in ItemsJSON is what the model saw; ResultJSON keeps
// the applied merge groups so the console can explain a merge.
type TextbookFitTask struct {
	ID          string
	Scope       string
	Status      string
	Fingerprint string
	ItemCount   int
	MergedCount int
	ItemsJSON   string
	ResultJSON  string
	Error       string
	Model       string
	PromptsJSON string
	CreatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	StartedAt   time.Time
	FinishedAt  time.Time
}

// TextbookFitItem is one textbook row snapshotted on the task.
type TextbookFitItem struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Tags        string   `json:"tags"`
	CourseCodes []string `json:"course_codes,omitempty"`
}

// TextbookFitPatch updates only the fields that are set.
type TextbookFitPatch struct {
	Status      *string
	MergedCount *int
	ResultJSON  *string
	Error       *string
	Model       *string
	PromptsJSON *string
	StartedAt   *time.Time
	FinishedAt  *time.Time
}

const textbookFitColumns = "id, scope, status, fingerprint, item_count, merged_count, items_json, result_json, error, model, prompts_json, created_by, created_at, updated_at, started_at, finished_at"

func scanTextbookFitTask(row rowScanner) (TextbookFitTask, error) {
	var item TextbookFitTask
	var createdAt, updatedAt, startedAt, finishedAt int64
	err := row.Scan(&item.ID, &item.Scope, &item.Status, &item.Fingerprint, &item.ItemCount,
		&item.MergedCount, &item.ItemsJSON, &item.ResultJSON, &item.Error, &item.Model,
		&item.PromptsJSON, &item.CreatedBy, &createdAt, &updatedAt, &startedAt, &finishedAt)
	if err != nil {
		return TextbookFitTask{}, err
	}
	item.CreatedAt = time.Unix(createdAt, 0).UTC()
	item.UpdatedAt = time.Unix(updatedAt, 0).UTC()
	if startedAt > 0 {
		item.StartedAt = time.Unix(startedAt, 0).UTC()
	}
	if finishedAt > 0 {
		item.FinishedAt = time.Unix(finishedAt, 0).UTC()
	}
	return item, nil
}

// CreateTextbookFitTask queues one candidate group unless the same content was
// already checked or a run for it is still active. The returned bool reports
// whether a new row was created; checked groups are skipped so a scan pass does
// not re-ask the model on every tick.
func (s *Store) CreateTextbookFitTask(ctx context.Context, scope, fingerprint, itemsJSON string, itemCount int, actor string, now time.Time) (TextbookFitTask, bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return TextbookFitTask{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanTextbookFitTask(tx.QueryRowContext(ctx, `SELECT `+textbookFitColumns+`
		FROM textbook_fit_tasks WHERE scope = ? AND fingerprint = ?
		ORDER BY created_at DESC LIMIT 1`, scope, fingerprint))
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return TextbookFitTask{}, false, err
	}
	var active string
	err = tx.QueryRowContext(ctx, `SELECT id FROM textbook_fit_tasks
		WHERE scope = ? AND status IN ('queued', 'running') LIMIT 1`, scope).Scan(&active)
	if err == nil {
		return TextbookFitTask{}, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return TextbookFitTask{}, false, err
	}
	id, err := newStoreID("tbf")
	if err != nil {
		return TextbookFitTask{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO textbook_fit_tasks(id, scope, status, fingerprint, item_count, items_json, created_by, created_at, updated_at)
		VALUES (?, ?, 'queued', ?, ?, ?, ?, ?, ?)`,
		id, scope, fingerprint, itemCount, itemsJSON, actor, millis(now), millis(now)); err != nil {
		return TextbookFitTask{}, false, err
	}
	created, err := scanTextbookFitTask(tx.QueryRowContext(ctx, `SELECT `+textbookFitColumns+` FROM textbook_fit_tasks WHERE id = ?`, id))
	if err != nil {
		return TextbookFitTask{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return TextbookFitTask{}, false, err
	}
	return created, true, nil
}

// ListTextbookFitTasks pages through the fit history, newest first.
func (s *Store) ListTextbookFitTasks(ctx context.Context, limit, offset int, search string) ([]TextbookFitTask, int, error) {
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	where := ""
	args := make([]any, 0, 3)
	if search = strings.TrimSpace(search); search != "" {
		where = " WHERE (scope LIKE ? ESCAPE '\\' OR error LIKE ? ESCAPE '\\')"
		like := "%" + escapeLike(search) + "%"
		args = append(args, like, like)
	}
	var total int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM textbook_fit_tasks"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.DB.QueryContext(ctx, `SELECT `+textbookFitColumns+` FROM textbook_fit_tasks`+where+`
		ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]TextbookFitTask, 0, limit)
	for rows.Next() {
		item, scanErr := scanTextbookFitTask(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

func (s *Store) GetTextbookFitTask(ctx context.Context, id string) (TextbookFitTask, error) {
	item, err := scanTextbookFitTask(s.DB.QueryRowContext(ctx, `SELECT `+textbookFitColumns+` FROM textbook_fit_tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return TextbookFitTask{}, sql.ErrNoRows
	}
	return item, err
}

// ClaimNextTextbookFitTask moves the oldest queued run to running.
func (s *Store) ClaimNextTextbookFitTask(ctx context.Context) (TextbookFitTask, bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return TextbookFitTask{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	item, err := scanTextbookFitTask(tx.QueryRowContext(ctx, `SELECT `+textbookFitColumns+`
		FROM textbook_fit_tasks WHERE status = 'queued' ORDER BY created_at ASC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return TextbookFitTask{}, false, nil
	}
	if err != nil {
		return TextbookFitTask{}, false, err
	}
	now := time.Now().UTC().Unix()
	res, err := tx.ExecContext(ctx, `UPDATE textbook_fit_tasks SET status = 'running', error = '',
		started_at = CASE WHEN started_at = 0 THEN ? ELSE started_at END, updated_at = ?
		WHERE id = ? AND status = 'queued'`, now, now, item.ID)
	if err != nil {
		return TextbookFitTask{}, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return TextbookFitTask{}, false, err
	}
	if affected == 0 {
		return TextbookFitTask{}, false, nil
	}
	if err := tx.Commit(); err != nil {
		return TextbookFitTask{}, false, err
	}
	item.Status = "running"
	item.UpdatedAt = time.Unix(now, 0).UTC()
	if item.StartedAt.IsZero() {
		item.StartedAt = time.Unix(now, 0).UTC()
	}
	return item, true, nil
}

// UpdateTextbookFitTask applies a partial update.
func (s *Store) UpdateTextbookFitTask(ctx context.Context, id string, p TextbookFitPatch) error {
	sets := []string{"updated_at = ?"}
	args := []any{time.Now().UTC().Unix()}
	add := func(column string, value any) {
		sets = append(sets, column+" = ?")
		args = append(args, value)
	}
	if p.Status != nil {
		add("status", *p.Status)
	}
	if p.MergedCount != nil {
		add("merged_count", *p.MergedCount)
	}
	if p.ResultJSON != nil {
		add("result_json", *p.ResultJSON)
	}
	if p.Error != nil {
		add("error", *p.Error)
	}
	if p.Model != nil {
		add("model", *p.Model)
	}
	if p.PromptsJSON != nil {
		add("prompts_json", *p.PromptsJSON)
	}
	if p.StartedAt != nil {
		add("started_at", unixOrZero(*p.StartedAt))
	}
	if p.FinishedAt != nil {
		add("finished_at", unixOrZero(*p.FinishedAt))
	}
	args = append(args, id)
	_, err := s.DB.ExecContext(ctx, "UPDATE textbook_fit_tasks SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...)
	return err
}

// CancelTextbookFitTask stops a queued or running run. The worker checks the
// status before applying merges, so a cancel during the model call is honoured.
func (s *Store) CancelTextbookFitTask(ctx context.Context, id string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE textbook_fit_tasks SET status = 'cancelled', finished_at = ?, updated_at = ?
		WHERE id = ? AND status IN ('queued', 'running')`,
		time.Now().UTC().Unix(), time.Now().UTC().Unix(), id)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	return affected > 0, err
}

// ResetRunningTextbookFitTasks returns interrupted runs to the queue on boot.
func (s *Store) ResetRunningTextbookFitTasks(ctx context.Context) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE textbook_fit_tasks SET status = 'queued', error = '', updated_at = ?
		WHERE status = 'running'`, time.Now().UTC().Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// MergeTextbooks folds srcIDs into dstID in one transaction: course
// associations are unioned, a missing PDF/cover is taken from a source,
// download totals are added and the source rows are removed. A source whose
// asset would overwrite the destination's is skipped so no uploaded file is
// lost; the skipped ids are returned.
func (s *Store) MergeTextbooks(ctx context.Context, dstID string, srcIDs []string, now time.Time) ([]string, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var dst Textbook
	if err := tx.QueryRowContext(ctx, "SELECT "+textbookColumns+" FROM textbooks WHERE id = ?", dstID).
		Scan(&dst.ID, &dst.Name, &dst.Tags, &dst.CourseCode, &dst.PdfKey, &dst.CoverKey, &dst.DownloadCount, &dst.ContributorUserID,
			new(int64), new(int64), new(int64)); err != nil {
		return nil, err
	}
	pdfKey, coverKey, contributor := dst.PdfKey, dst.CoverKey, dst.ContributorUserID
	downloads := dst.DownloadCount

	skipped := make([]string, 0)
	for _, srcID := range srcIDs {
		if srcID == "" || srcID == dstID {
			continue
		}
		var src Textbook
		if err := tx.QueryRowContext(ctx, "SELECT "+textbookColumns+" FROM textbooks WHERE id = ?", srcID).
			Scan(&src.ID, &src.Name, &src.Tags, &src.CourseCode, &src.PdfKey, &src.CoverKey, &src.DownloadCount, &src.ContributorUserID,
				new(int64), new(int64), new(int64)); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		if src.PdfKey != "" && pdfKey != "" || src.CoverKey != "" && coverKey != "" {
			skipped = append(skipped, src.ID)
			continue
		}
		if pdfKey == "" {
			pdfKey = src.PdfKey
		}
		if coverKey == "" {
			coverKey = src.CoverKey
		}
		if contributor == "" {
			contributor = src.ContributorUserID
		}
		downloads += src.DownloadCount
		rows, err := tx.QueryContext(ctx, "SELECT course_code FROM textbook_courses WHERE textbook_id = ?", src.ID)
		if err != nil {
			return nil, err
		}
		codes := make([]string, 0, 4)
		for rows.Next() {
			var code string
			if err := rows.Scan(&code); err != nil {
				_ = rows.Close()
				return nil, err
			}
			codes = append(codes, code)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := insertTextbookCourses(ctx, tx, dstID, codes); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM textbooks WHERE id = ?", src.ID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE textbooks SET pdf_key = ?, cover_key = ?, contributor_user_id = ?,
		download_count = ?, updated_at = MAX(updated_at + 1, ?) WHERE id = ?`,
		pdfKey, coverKey, contributor, downloads, millis(now), dstID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return skipped, nil
}

// unixOrZero stores zero timestamps as 0 so a retried run does not keep a
// negative epoch.
func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UTC().Unix()
}
