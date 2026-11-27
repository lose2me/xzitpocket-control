package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A database created before share-code expiry was removed keeps a NOT NULL
// expires_at column, which made every insert fail with a constraint error.
func TestInitSchemaDropsLegacyShareCodeExpiry(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if _, err := store.DB.ExecContext(ctx, `
		CREATE TABLE share_codes (
			id TEXT PRIMARY KEY,
			code_hash TEXT NOT NULL UNIQUE,
			payload_ciphertext TEXT NOT NULL,
			created_by_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
			created_at INTEGER NOT NULL,
			code_ciphertext TEXT NOT NULL DEFAULT '',
			payload_hash TEXT NOT NULL DEFAULT '',
			expires_at INTEGER NOT NULL
		);
		CREATE INDEX idx_share_codes_expires ON share_codes(expires_at)`); err != nil {
		t.Fatal(err)
	}
	if err := store.InitSchema(ctx); err != nil {
		t.Fatalf("InitSchema: %v", err)
	}
	err = store.CreateShareCode(ctx, ShareCode{
		ID: "sc1", CodeHash: "hash", CodeCiphertext: "cipher",
		PayloadCiphertext: "payload", PayloadHash: "ph", CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("CreateShareCode after upgrade: %v", err)
	}
}

func TestInitSchemaRemovesLegacyErrorReports(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if err := store.InitSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `
		CREATE TABLE error_reports (id INTEGER PRIMARY KEY, message TEXT NOT NULL);
		INSERT INTO error_reports VALUES (1, 'legacy report');
		CREATE TABLE error_report_ignored_students (student_id_hash TEXT PRIMARY KEY);
		INSERT INTO error_report_ignored_students VALUES ('legacy-hash');
		INSERT INTO app_settings (key, value, updated_at) VALUES ('existing-setting', 'retained', 1);
	`); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := store.InitSchema(ctx); err != nil {
			t.Fatalf("InitSchema: %v", err)
		}
	}
	var tables int
	if err := store.DB.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master
		WHERE type = 'table' AND name IN ('error_reports', 'error_report_ignored_students')`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatalf("%d legacy error reporting tables remain", tables)
	}
	var setting string
	if err := store.DB.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = 'existing-setting'`).Scan(&setting); err != nil {
		t.Fatal(err)
	}
	if setting != "retained" {
		t.Fatalf("existing setting = %q, want retained", setting)
	}
}
