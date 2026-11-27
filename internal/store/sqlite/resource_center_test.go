package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func newResourceCenterStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.InitSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestResourceRevisionsTrackOlderEditsAndCourseMoves(t *testing.T) {
	store := newResourceCenterStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old, err := store.CreateResource(ctx, ResourceInput{Name: "older.pdf", CourseCode: "C1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateResource(ctx, ResourceInput{Name: "newer.pdf", CourseCode: "C1"}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	revision := func(code string) string {
		t.Helper()
		value, err := store.CourseContentRevision(ctx, code)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	before, global := revision("C1"), revision("")
	if err := store.SetResourcePdfKey(ctx, old.ID, "published/changed.pdf", now); err != nil {
		t.Fatal(err)
	}
	if revision("C1") == before || revision("") == global {
		t.Fatal("editing a row older than MAX(updated_at) must invalidate caches")
	}
	before, global = revision("C1"), revision("")
	if err := store.IncrementResourceDownloads(ctx, old.ID); err != nil {
		t.Fatal(err)
	}
	if revision("C1") != before || revision("") != global {
		t.Fatal("download counters must not invalidate public content caches")
	}
	targetBefore := revision("C2")
	if _, err := store.DB.ExecContext(ctx, "UPDATE resources SET course_code = ? WHERE id = ?", "C2", old.ID); err != nil {
		t.Fatal(err)
	}
	if revision("C1") == before || revision("C2") == targetBefore {
		t.Fatal("moving content must invalidate both courses")
	}
	before, global = revision("C2"), revision("")
	tx, err := store.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM resources WHERE id = ?", old.ID); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if revision("C2") != before || revision("") != global {
		t.Fatal("rolled-back content must not change revisions")
	}
}

func TestResourceRevisionOnlyTracksPublishedAIResults(t *testing.T) {
	store, resourceID := newAITestStore(t)
	ctx := context.Background()
	revision := func() string {
		t.Helper()
		value, err := store.CourseContentRevision(ctx, "C1")
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := revision()
	task, _, err := store.CreateAITask(ctx, resourceID, "admin")
	if err != nil {
		t.Fatal(err)
	}
	running, succeeded := "running", "succeeded"
	if err := store.UpdateAITask(ctx, task.ID, AITaskPatch{Status: &running}); err != nil {
		t.Fatal(err)
	}
	if revision() != before {
		t.Fatal("unpublished task progress must not invalidate app caches")
	}
	if err := store.UpdateAITask(ctx, task.ID, AITaskPatch{Status: &succeeded}); err != nil {
		t.Fatal(err)
	}
	if revision() == before {
		t.Fatal("publishing AI results must invalidate course content")
	}
	before = revision()
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM resource_ai_tasks WHERE id = ?", task.ID); err != nil {
		t.Fatal(err)
	}
	if revision() == before {
		t.Fatal("removing published AI results must invalidate course content")
	}
}
