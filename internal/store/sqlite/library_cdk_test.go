package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestLibraryCDKConcurrentRedemptionBindsOnce(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if err := store.InitSchema(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.CreateQuestionBank(ctx, QuestionBank{ID: "QB-001", Name: "题库", Status: "active", RequiresCDK: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateLibraryCDK(ctx, LibraryCDK{ID: "cdk-concurrent", CodeHash: "hash-concurrent", Status: "active", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, student := range []string{"student-a", "student-b"} {
		go func(student string) {
			_, err := store.RedeemLibraryCDK(ctx, "hash-concurrent", "QB-001", student, "", "", now)
			results <- err
		}(student)
	}
	var success, bound int
	for range 2 {
		switch err := <-results; {
		case err == nil:
			success++
		case errors.Is(err, ErrLibraryCDKBound):
			bound++
		default:
			t.Fatalf("unexpected redemption error: %v", err)
		}
	}
	if success != 1 || bound != 1 {
		t.Fatalf("success=%d bound=%d", success, bound)
	}
}
