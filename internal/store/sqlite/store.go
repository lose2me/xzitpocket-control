package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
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

// InitSchema creates the current schema. App and control are deployed together
// with a fresh database; historical schema conversion is intentionally absent.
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
	if err := initResourceRevisionTriggers(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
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
