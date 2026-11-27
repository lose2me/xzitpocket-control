package app

import (
	"context"
	"testing"
	"time"

	"xzitpocket-control/internal/store/sqlite"
)

func seedStatsUser(t *testing.T, store *sqlite.Store, id string) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.CreateUser(context.Background(), sqlite.User{
		ID: id, Status: "active", CreatedAt: now, LastLoginAt: now,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveQuestionBankHidesItFromTheApp(t *testing.T) {
	a, store := newCatalogApp(t)
	ctx := context.Background()
	now := time.Now().UTC()
	seedStatsUser(t, store, "usr-archive-bank")
	created, err := store.CreateQuestionBankAuto(ctx, sqlite.QuestionBank{
		Name: "题库甲", Status: "active", CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := a.SetQuestionBankArchived(ctx, created.ID, true, "admin"); err != nil {
		t.Fatal(err)
	}
	if items, total, err := a.ListQuestionBanksForUser(ctx, 50, 0, "usr-archive-bank"); err != nil || total != 0 || len(items) != 0 {
		t.Fatalf("app banks = %#v, total = %d, err = %v", items, total, err)
	}
	if _, err := a.GetQuestionBankForUser(ctx, created.ID, "usr-archive-bank"); err == nil {
		t.Fatal("archived bank should not open in the app")
	}
	hidden, err := a.ListInactiveQuestionBanks(ctx)
	if err != nil || len(hidden) != 1 || hidden[0].ID != created.ID {
		t.Fatalf("hidden banks = %#v, err = %v", hidden, err)
	}
	if items, total, err := a.ListQuestionBanks(ctx, 50, 0, "", false, "", ""); err != nil || total != 0 || len(items) != 0 {
		t.Fatalf("active admin banks = %#v, total = %d, err = %v", items, total, err)
	}
	if items, total, err := a.ListQuestionBanks(ctx, 50, 0, "", true, "", ""); err != nil || total != 1 || len(items) != 1 || !items[0].Archived {
		t.Fatalf("archived admin banks = %#v, total = %d, err = %v", items, total, err)
	}

	if _, err := a.SetQuestionBankArchived(ctx, created.ID, false, "admin"); err != nil {
		t.Fatal(err)
	}
	if items, total, err := a.ListQuestionBanksForUser(ctx, 50, 0, "usr-archive-bank"); err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("restored app banks = %#v, total = %d, err = %v", items, total, err)
	}
	if _, err := a.GetQuestionBankForUser(ctx, created.ID, "usr-archive-bank"); err != nil {
		t.Fatalf("restored bank should open: %v", err)
	}
	if _, err := a.Store.GetQuestionBank(ctx, created.ID); err != nil {
		t.Fatalf("restored bank missing: %v", err)
	}
}
