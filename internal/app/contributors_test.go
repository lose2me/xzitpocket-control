package app

import (
	"context"
	"testing"

	"xzitpocket-control/internal/store/sqlite"
)

func assertUserStats(t *testing.T, store *sqlite.Store, userID string, contribution, downloads int64) {
	t.Helper()
	gotContribution, gotDownloads, err := store.GetUserStats(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if gotContribution != contribution || gotDownloads != downloads {
		t.Fatalf("%s stats = %d/%d, want %d/%d", userID, gotContribution, gotDownloads, contribution, downloads)
	}
}
