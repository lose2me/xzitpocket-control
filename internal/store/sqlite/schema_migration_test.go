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
