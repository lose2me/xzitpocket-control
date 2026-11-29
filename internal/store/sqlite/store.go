package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

//go:embed schema.sql
var embeddedSchema string

type Store struct {
	DB *sql.DB
}

func Open(path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, pragma := range []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA journal_mode = WAL",
		"PRAGMA busy_timeout = 5000",
	} {
		if _, err := db.ExecContext(ctx, pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("%s: %w", pragma, err)
		}
	}
	return &Store{DB: db}, nil
}

func (s *Store) Close() error {
	if s == nil || s.DB == nil {
		return nil
	}
	return s.DB.Close()
}

// InitSchema creates the current schema and removes retired schema elements.
func (s *Store) InitSchema(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, embeddedSchema); err != nil {
		return fmt.Errorf("initialize schema: %w", err)
	}
	if err := dropLegacyColumns(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DROP TABLE IF EXISTS error_reports;
		DROP TABLE IF EXISTS error_report_ignored_students;
		DROP TABLE IF EXISTS course_fit_tasks;
		DROP TABLE IF EXISTS textbook_fit_tasks;
		DELETE FROM app_settings WHERE key IN (
			'CONTROL_AI_COURSE_FIT_ENABLED', 'CONTROL_AI_FIT_ENABLED',
			'CONTROL_AI_PROMPT_COURSE_FIT_INSTRUCTION', 'CONTROL_AI_PROMPT_COURSE_FIT_SYSTEM',
			'CONTROL_AI_PROMPT_FIT_INSTRUCTION', 'CONTROL_AI_PROMPT_FIT_SYSTEM'
		);
	`); err != nil {
		return fmt.Errorf("remove retired error reporting and fitting data: %w", err)
	}
	if err := dropResourceRevisionTriggers(ctx, tx); err != nil {
		return err
	}
	if err := removeQuestionBankCourses(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func removeQuestionBankCourses(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS question_bank_courses"); err != nil {
		return fmt.Errorf("remove question bank course links: %w", err)
	}
	var hasCourse int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_table_info('question_banks') WHERE name = 'course_code'").Scan(&hasCourse); err != nil {
		return fmt.Errorf("inspect legacy question bank columns: %w", err)
	}
	if hasCourse != 0 {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE question_banks DROP COLUMN course_code"); err != nil {
			return fmt.Errorf("remove question bank's primary course: %w", err)
		}
	}
	return nil
}

// dropLegacyColumns removes columns that older schemas created but the current
// statements no longer write. CREATE TABLE IF NOT EXISTS leaves them behind,
// and a leftover NOT NULL column without a default makes every insert fail.
func dropLegacyColumns(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info('share_codes') WHERE name = 'expires_at'`)
	if err != nil {
		return err
	}
	legacy := rows.Next()
	if err := rows.Close(); err != nil {
		return err
	}
	if !legacy {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DROP INDEX IF EXISTS idx_share_codes_expires`); err != nil {
		return fmt.Errorf("drop legacy share code index: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE share_codes DROP COLUMN expires_at`); err != nil {
		return fmt.Errorf("drop legacy share code expiry: %w", err)
	}
	return nil
}

func dropResourceRevisionTriggers(ctx context.Context, tx *sql.Tx) error {
	for _, table := range []string{"courses", "resources", "textbooks", "textbook_courses", "question_banks", "question_bank_courses", "resource_ai_tasks"} {
		for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
			if _, err := tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS revision_"+table+"_"+event); err != nil {
				return fmt.Errorf("remove resource revision trigger: %w", err)
			}
		}
	}
	return nil
}
