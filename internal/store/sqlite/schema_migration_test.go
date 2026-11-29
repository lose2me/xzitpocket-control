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

func TestInitSchemaRemovesFittingAndCourseLinksButKeepsQuestionBankArchive(t *testing.T) {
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
		ALTER TABLE question_banks ADD COLUMN course_code TEXT NOT NULL DEFAULT '';
		CREATE TABLE question_bank_courses (question_bank_id TEXT REFERENCES question_banks(id), course_code TEXT);
		CREATE TABLE course_fit_tasks (id TEXT PRIMARY KEY);
		CREATE TABLE textbook_fit_tasks (id TEXT PRIMARY KEY);
		INSERT INTO app_settings (key, value, updated_at) VALUES ('CONTROL_AI_FIT_ENABLED', 'true', 1);
		INSERT INTO question_banks (id, name, created_at, updated_at, archived_at, course_code)
			VALUES ('QB-archive', 'Legacy', 1, 2, 3, 'C1');
		INSERT INTO question_bank_courses VALUES ('QB-archive', 'C1');
		INSERT INTO questions (id, bank_id, question_number, type, title, question_text, correct_answer)
			VALUES ('q1', 'QB-archive', 1, '填空题', '', 'Question', '1');
		INSERT INTO library_cdks (id, code_hash, question_bank_id, created_at)
			VALUES ('cdk1', 'hash', 'QB-archive', 1);
	`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.InitSchema(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var leftovers int
	if err := store.DB.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM pragma_table_info('question_banks') WHERE name = 'course_code') +
		(SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN ('question_bank_courses', 'course_fit_tasks', 'textbook_fit_tasks')) +
		(SELECT count(*) FROM app_settings WHERE key = 'CONTROL_AI_FIT_ENABLED')`).Scan(&leftovers); err != nil || leftovers != 0 {
		t.Fatalf("legacy data left = %d, err = %v", leftovers, err)
	}
	bank, err := store.GetQuestionBank(ctx, "QB-archive")
	if err != nil || bank.ArchivedAt.UnixMilli() != 3 || bank.Status != "active" || len(bank.Questions) != 1 {
		t.Fatalf("archived bank = %#v, err = %v", bank, err)
	}
	var target string
	if err := store.DB.QueryRowContext(ctx, "SELECT question_bank_id FROM library_cdks WHERE id = 'cdk1'").Scan(&target); err != nil || target != bank.ID {
		t.Fatalf("retained CDK target = %q, err = %v", target, err)
	}
}
