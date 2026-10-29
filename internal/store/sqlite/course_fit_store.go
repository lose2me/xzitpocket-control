package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// CourseFitTask is one AI de-duplication run over a group of same-name course
// numbers. ItemsJSON keeps the snapshot the model saw and ResultJSON the
// applied groups.
type CourseFitTask struct {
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

// CourseFitItem is one course-number snapshot row.
type CourseFitItem struct {
	ID       string   `json:"id"`
	Code     string   `json:"code"`
	Name     string   `json:"name"`
	Contexts []string `json:"contexts,omitempty"`
	Books    []string `json:"books,omitempty"`
}

const courseFitColumns = "id, scope, status, fingerprint, item_count, merged_count, items_json, result_json, error, model, prompts_json, created_by, created_at, updated_at, started_at, finished_at"

func scanCourseFitTask(row rowScanner) (CourseFitTask, error) {
	var item CourseFitTask
	var createdAt, updatedAt, startedAt, finishedAt int64
	err := row.Scan(&item.ID, &item.Scope, &item.Status, &item.Fingerprint, &item.ItemCount,
		&item.MergedCount, &item.ItemsJSON, &item.ResultJSON, &item.Error, &item.Model,
		&item.PromptsJSON, &item.CreatedBy, &createdAt, &updatedAt, &startedAt, &finishedAt)
	if err != nil {
		return CourseFitTask{}, err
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

// CreateCourseFitTask queues one candidate group unless the same content was
// already checked or a run for it is still active.
func (s *Store) CreateCourseFitTask(ctx context.Context, scope, fingerprint, itemsJSON string, itemCount int, actor string, now time.Time) (CourseFitTask, bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CourseFitTask{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanCourseFitTask(tx.QueryRowContext(ctx, `SELECT `+courseFitColumns+`
		FROM course_fit_tasks WHERE scope = ? AND fingerprint = ?
		ORDER BY created_at DESC LIMIT 1`, scope, fingerprint))
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return CourseFitTask{}, false, err
	}
	var active string
	err = tx.QueryRowContext(ctx, `SELECT id FROM course_fit_tasks
		WHERE scope = ? AND status IN ('queued', 'running') LIMIT 1`, scope).Scan(&active)
	if err == nil {
		return CourseFitTask{}, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return CourseFitTask{}, false, err
	}
	id, err := newStoreID("crf")
	if err != nil {
		return CourseFitTask{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO course_fit_tasks(id, scope, status, fingerprint, item_count, items_json, created_by, created_at, updated_at)
		VALUES (?, ?, 'queued', ?, ?, ?, ?, ?, ?)`,
		id, scope, fingerprint, itemCount, itemsJSON, actor, millis(now), millis(now)); err != nil {
		return CourseFitTask{}, false, err
	}
	created, err := scanCourseFitTask(tx.QueryRowContext(ctx, `SELECT `+courseFitColumns+` FROM course_fit_tasks WHERE id = ?`, id))
	if err != nil {
		return CourseFitTask{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return CourseFitTask{}, false, err
	}
	return created, true, nil
}

// ListCourseFitTasks pages through the fitting history, newest first.
func (s *Store) ListCourseFitTasks(ctx context.Context, limit, offset int, search string) ([]CourseFitTask, int, error) {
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
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM course_fit_tasks"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.DB.QueryContext(ctx, `SELECT `+courseFitColumns+` FROM course_fit_tasks`+where+`
		ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]CourseFitTask, 0, limit)
	for rows.Next() {
		item, scanErr := scanCourseFitTask(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

func (s *Store) GetCourseFitTask(ctx context.Context, id string) (CourseFitTask, error) {
	item, err := scanCourseFitTask(s.DB.QueryRowContext(ctx, `SELECT `+courseFitColumns+` FROM course_fit_tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return CourseFitTask{}, sql.ErrNoRows
	}
	return item, err
}

// ClaimNextCourseFitTask moves the oldest queued run to running.
func (s *Store) ClaimNextCourseFitTask(ctx context.Context) (CourseFitTask, bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CourseFitTask{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	item, err := scanCourseFitTask(tx.QueryRowContext(ctx, `SELECT `+courseFitColumns+`
		FROM course_fit_tasks WHERE status = 'queued' ORDER BY created_at ASC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return CourseFitTask{}, false, nil
	}
	if err != nil {
		return CourseFitTask{}, false, err
	}
	now := time.Now().UTC().Unix()
	res, err := tx.ExecContext(ctx, `UPDATE course_fit_tasks SET status = 'running', error = '',
		started_at = CASE WHEN started_at = 0 THEN ? ELSE started_at END, updated_at = ?
		WHERE id = ? AND status = 'queued'`, now, now, item.ID)
	if err != nil {
		return CourseFitTask{}, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return CourseFitTask{}, false, err
	}
	if affected == 0 {
		return CourseFitTask{}, false, nil
	}
	if err := tx.Commit(); err != nil {
		return CourseFitTask{}, false, err
	}
	item.Status = "running"
	item.UpdatedAt = time.Unix(now, 0).UTC()
	if item.StartedAt.IsZero() {
		item.StartedAt = time.Unix(now, 0).UTC()
	}
	return item, true, nil
}

// UpdateCourseFitTask applies a partial update.
func (s *Store) UpdateCourseFitTask(ctx context.Context, id string, p TextbookFitPatch) error {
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
	_, err := s.DB.ExecContext(ctx, "UPDATE course_fit_tasks SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...)
	return err
}

// CancelCourseFitTask stops a queued or running run.
func (s *Store) CancelCourseFitTask(ctx context.Context, id string) (bool, error) {
	now := time.Now().UTC().Unix()
	res, err := s.DB.ExecContext(ctx, `UPDATE course_fit_tasks SET status = 'cancelled', finished_at = ?, updated_at = ?
		WHERE id = ? AND status IN ('queued', 'running')`, now, now, id)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	return affected > 0, err
}

// ResetRunningCourseFitTasks returns interrupted runs to the queue on boot.
func (s *Store) ResetRunningCourseFitTasks(ctx context.Context) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE course_fit_tasks SET status = 'queued', error = '', updated_at = ?
		WHERE status = 'running'`, time.Now().UTC().Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountQueuedCourseFitTasks reports how many runs are waiting.
func (s *Store) CountQueuedCourseFitTasks(ctx context.Context) (int, error) {
	var count int
	err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM course_fit_tasks WHERE status = 'queued'").Scan(&count)
	return count, err
}
