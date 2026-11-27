package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"xzitpocket-control/internal/app"
	"xzitpocket-control/internal/config"
	controlcrypto "xzitpocket-control/internal/crypto"
	"xzitpocket-control/internal/store/sqlite"
)

type adminFixture struct {
	server  *httptest.Server
	handler *Server
	app     *app.App
	store   *sqlite.Store
	headers map[string]string
	token   string
}

func newAdminServer(t *testing.T) (*httptest.Server, map[string]string, string) {
	t.Helper()
	fixture := newAdminFixture(t, http.NotFoundHandler())
	return fixture.server, fixture.headers, fixture.token
}

func newAdminFixture(t *testing.T, static http.Handler) *adminFixture {
	t.Helper()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	if err := store.InitSchema(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.CreateUser(ctx, sqlite.User{ID: "user", Status: "active", CreatedAt: now, LastLoginAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateDevice(ctx, sqlite.Device{ID: "device", DeviceSerial: "serial", Installation: "installation", TokenHash: "device-hash", CreatedAt: now, LastSeenAt: now}); err != nil {
		t.Fatal(err)
	}
	pepper := []byte("test-token-pepper")
	if err := store.CreateSession(ctx, sqlite.Session{ID: "session", UserID: "user", DeviceID: "device", AccessHash: controlcrypto.HashToken(pepper, "access"), RefreshHash: "refresh-hash", ExpiresAt: now.Add(time.Hour), RefreshExpires: now.Add(24 * time.Hour), CreatedAt: now, LastUsedAt: now}); err != nil {
		t.Fatal(err)
	}
	ciphertext, err := controlcrypto.Encrypt([]byte("01234567890123456789012345678901"), "20260001")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO identities(id, user_id, provider, student_id_hash, student_alias, student_id_ciphertext, created_at, updated_at) VALUES ('identity', 'user', 'xzit-oa', ?, '', ?, ?, ?)`, controlcrypto.HMACHex([]byte("test-id-pepper"), "20260001"), ciphertext, now.UnixMilli(), now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, err := app.New(config.Config{TokenPepper: pepper, IDPepper: []byte("test-id-pepper"), EncryptionKey: []byte("01234567890123456789012345678901"), AdminKey: "test-password"}, store, logger)
	if err != nil {
		t.Fatal(err)
	}
	handler := New(a, static, logger)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	admin := requestWithHeaders(t, ts.URL+"/api/v1/admin/session", http.MethodPost, map[string]string{"key": "test-password"}, nil)
	return &adminFixture{
		server: ts, handler: handler, app: a, store: store,
		headers: map[string]string{"Authorization": "Bearer access", "X-Student-ID": "20260001"},
		token:   "Bearer " + admin["access_token"].(string),
	}
}
