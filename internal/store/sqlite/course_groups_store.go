package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"
)

// CourseContext is one (term, grade, college) combination that uploaded a
// course number.
type CourseContext struct {
	Term      string
	Grade     string
	College   string
	SeenCount int64
	UpdatedAt time.Time
}

// CourseGroup is a set of course numbers that describe the same course.
type CourseGroup struct {
	ID          string
	PrimaryCode string
	Codes       []string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// UpsertCourseContexts records which term/grade/college uploaded the codes.
// Empty values are skipped; an all-empty context is not stored.
func (s *Store) UpsertCourseContexts(ctx context.Context, codes []string, term, grade, college string, now time.Time) error {
	term = strings.TrimSpace(term)
	grade = strings.TrimSpace(grade)
	college = strings.TrimSpace(college)
	if term == "" && grade == "" && college == "" {
		return nil
	}
	codes = normalizeCourseCodes(codes)
	if len(codes) == 0 {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, code := range codes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO course_contexts(course_code, term, grade, college, seen_count, updated_at)
			VALUES (?, ?, ?, ?, 1, ?)
			ON CONFLICT(course_code, term, grade, college) DO UPDATE SET
				seen_count = course_contexts.seen_count + 1,
				updated_at = excluded.updated_at`,
			code, term, grade, college, millis(now)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListCourseContexts returns the contexts of the given codes.
func (s *Store) ListCourseContexts(ctx context.Context, codes []string) (map[string][]CourseContext, error) {
	grouped := make(map[string][]CourseContext, len(codes))
	if len(codes) == 0 {
		return grouped, nil
	}
	placeholders := make([]string, 0, len(codes))
	args := make([]any, 0, len(codes))
	for _, code := range codes {
		placeholders = append(placeholders, "?")
		args = append(args, code)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT course_code, term, grade, college, seen_count, updated_at
		FROM course_contexts WHERE course_code IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY course_code, updated_at DESC, term, grade, college`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var item CourseContext
		var updated int64
		if err := rows.Scan(&code, &item.Term, &item.Grade, &item.College, &item.SeenCount, &updated); err != nil {
			return nil, err
		}
		item.UpdatedAt = time.Unix(updated, 0).UTC()
		grouped[code] = append(grouped[code], item)
	}
	return grouped, rows.Err()
}

// CourseGroupCodes returns every code of the group that contains code, or just
// the code itself when it is not grouped.
func (s *Store) CourseGroupCodes(ctx context.Context, code string) ([]string, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, nil
	}
	var groupID string
	err := s.DB.QueryRowContext(ctx, "SELECT group_id FROM course_group_codes WHERE code = ?", code).Scan(&groupID)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{code}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT code FROM course_group_codes WHERE group_id = ? ORDER BY code", groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	codes := make([]string, 0, 4)
	for rows.Next() {
		var item string
		if err := rows.Scan(&item); err != nil {
			return nil, err
		}
		codes = append(codes, item)
	}
	if len(codes) == 0 {
		return []string{code}, nil
	}
	return codes, rows.Err()
}

// CourseGroupPrimaries maps every grouped code to its group's primary code.
func (s *Store) CourseGroupPrimaries(ctx context.Context) (map[string]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT gc.code, g.primary_code
		FROM course_group_codes gc JOIN course_groups g ON g.id = gc.group_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	primaries := make(map[string]string)
	for rows.Next() {
		var code, primary string
		if err := rows.Scan(&code, &primary); err != nil {
			return nil, err
		}
		primaries[code] = primary
	}
	return primaries, rows.Err()
}

// ListCourseGroups returns every group with its codes.
func (s *Store) ListCourseGroups(ctx context.Context) ([]CourseGroup, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, primary_code, created_at, updated_at FROM course_groups ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := make([]CourseGroup, 0)
	for rows.Next() {
		var item CourseGroup
		var created, updated int64
		if err := rows.Scan(&item.ID, &item.PrimaryCode, &created, &updated); err != nil {
			return nil, err
		}
		item.CreatedAt, item.UpdatedAt = time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
		groups = append(groups, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range groups {
		codes, err := s.CourseGroupCodes(ctx, groups[i].PrimaryCode)
		if err != nil {
			return nil, err
		}
		groups[i].Codes = codes
	}
	return groups, nil
}

// GroupCourses folds the given codes into one course group. Existing groups
// are merged into the largest one; a new group uses codes[0] as primary.
func (s *Store) GroupCourses(ctx context.Context, codes []string, now time.Time) (string, error) {
	codes = normalizeCourseCodes(codes)
	if len(codes) < 2 {
		return "", errors.New("course group needs at least two codes")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	placeholders := make([]string, 0, len(codes))
	args := make([]any, 0, len(codes))
	for _, code := range codes {
		placeholders = append(placeholders, "?")
		args = append(args, code)
	}
	rows, err := tx.QueryContext(ctx, `SELECT gc.group_id, COUNT(*) AS n
		FROM course_group_codes gc WHERE gc.code IN (`+strings.Join(placeholders, ",")+`)
		GROUP BY gc.group_id`, args...)
	if err != nil {
		return "", err
	}
	type groupSize struct {
		id string
		n  int
	}
	sizes := make([]groupSize, 0, 2)
	for rows.Next() {
		var item groupSize
		if err := rows.Scan(&item.id, &item.n); err != nil {
			_ = rows.Close()
			return "", err
		}
		sizes = append(sizes, item)
	}
	if err := rows.Close(); err != nil {
		return "", err
	}

	target := ""
	if len(sizes) == 0 {
		id, err := newStoreID("cgr")
		if err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO course_groups(id, primary_code, created_at, updated_at) VALUES (?, ?, ?, ?)`,
			id, codes[0], millis(now), millis(now)); err != nil {
			return "", err
		}
		target = id
	} else {
		sort.SliceStable(sizes, func(i, j int) bool { return sizes[i].n > sizes[j].n })
		target = sizes[0].id
		for _, other := range sizes[1:] {
			if _, err := tx.ExecContext(ctx, `UPDATE course_group_codes SET group_id = ? WHERE group_id = ?`, target, other.id); err != nil {
				return "", err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM course_groups WHERE id = ?`, other.id); err != nil {
				return "", err
			}
		}
	}
	for _, code := range codes {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO course_group_codes(group_id, code) VALUES (?, ?)`, target, code); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE course_groups SET updated_at = ? WHERE id = ?`, millis(now), target); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return target, nil
}

// RemoveCourseFromGroup drops one code from its group. Deleting the primary
// promotes the smallest remaining code; an empty group is removed.
func (s *Store) RemoveCourseFromGroup(ctx context.Context, code string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var groupID string
	err = tx.QueryRowContext(ctx, "SELECT group_id FROM course_group_codes WHERE code = ?", code).Scan(&groupID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM course_group_codes WHERE code = ?", code); err != nil {
		return err
	}
	var primary string
	if err := tx.QueryRowContext(ctx, "SELECT primary_code FROM course_groups WHERE id = ?", groupID).Scan(&primary); err != nil {
		return err
	}
	if primary == code {
		var next string
		err := tx.QueryRowContext(ctx, "SELECT code FROM course_group_codes WHERE group_id = ? ORDER BY code LIMIT 1", groupID).Scan(&next)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := tx.ExecContext(ctx, "DELETE FROM course_groups WHERE id = ?", groupID); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if _, err := tx.ExecContext(ctx, "UPDATE course_groups SET primary_code = ? WHERE id = ?", next, groupID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteCourseGroup dissolves a group; its codes become independent courses.
func (s *Store) DeleteCourseGroup(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, "DELETE FROM course_groups WHERE id = ?", id)
	return err
}

// GroupCodesForCodes expands a page of codes to all of their group codes.
func (s *Store) GroupCodesForCodes(ctx context.Context, codes []string) (map[string][]string, error) {
	out := make(map[string][]string, len(codes))
	for _, code := range codes {
		group, err := s.CourseGroupCodes(ctx, code)
		if err != nil {
			return nil, err
		}
		out[code] = group
	}
	return out, nil
}

// CourseContextCandidate is one (course, uploader) pair used to backfill the
// contexts of courses uploaded before the app sent them. The uploader is found
// through the course-upload audit timestamp (courses are created with the same
// instant) or, failing that, through a textbook contributor.
type CourseContextCandidate struct {
	Code      string
	ActorID   string
	CreatedAt time.Time
}

// CourseContextCandidates returns the uploaders of courses that have no
// context yet. Running the backfill again is a no-op because answered courses
// are excluded.
func (s *Store) CourseContextCandidates(ctx context.Context) ([]CourseContextCandidate, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT c.code, a.actor_id, c.created_at
		FROM courses c
		JOIN audit_logs a ON a.action = 'course_upload' AND a.created_at = c.created_at
		WHERE a.actor_id <> ''
		  AND NOT EXISTS (SELECT 1 FROM course_contexts cc WHERE cc.course_code = c.code)
		UNION
		SELECT c.code, t.contributor_user_id, c.created_at
		FROM courses c
		JOIN textbook_courses tc ON tc.course_code = c.code
		JOIN textbooks t ON t.id = tc.textbook_id
		WHERE t.contributor_user_id <> ''
		  AND NOT EXISTS (SELECT 1 FROM course_contexts cc WHERE cc.course_code = c.code)
		ORDER BY c.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := make(map[string]bool)
	candidates := make([]CourseContextCandidate, 0, 128)
	for rows.Next() {
		var item CourseContextCandidate
		var created int64
		if err := rows.Scan(&item.Code, &item.ActorID, &created); err != nil {
			return nil, err
		}
		key := item.Code + "\x00" + item.ActorID
		if seen[key] {
			continue
		}
		seen[key] = true
		item.CreatedAt = time.UnixMilli(created).UTC()
		candidates = append(candidates, item)
	}
	return candidates, rows.Err()
}
