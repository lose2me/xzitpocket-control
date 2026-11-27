package app

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"xzitpocket-control/internal/config"

	"xzitpocket-control/internal/store/sqlite"
)

func TestShareCodeRoundTrip(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if err := store.InitSchema(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := New(config.Config{
		TokenPepper:   []byte("token-pepper"),
		IDPepper:      []byte("id-pepper"),
		EncryptionKey: []byte("01234567890123456789012345678901"),
		AdminKey:      "test",
	}, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	created, err := a.CreateShareCode(ctx, ShareCodeCreateInput{Suffix: "2", Data: map[string]any{"version": 1, "value": "配置"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(created.Code) != 6 || created.Code[5] != '2' {
		t.Fatalf("unexpected share code metadata: %#v", created)
	}
	data, meta, err := a.ReadShareCode(ctx, "  "+created.Code+"  ")
	if err != nil {
		t.Fatal(err)
	}
	if data["value"] != "配置" || meta.ID == "" {
		t.Fatalf("unexpected share code payload: %#v %#v", data, meta)
	}
	if _, _, err := a.ReadShareCode(ctx, "123456"); err == nil {
		t.Fatal("unknown share code should fail")
	}
}
