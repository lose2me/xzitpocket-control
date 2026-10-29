package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openCourseGroupStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.InitSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestCourseContextsAccumulate(t *testing.T) {
	store := openCourseGroupStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for i := 0; i < 2; i++ {
		if err := store.UpsertCourseContexts(ctx, []string{"C1"}, "2025-2026-1", "大一上", "机电学院", now); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.UpsertCourseContexts(ctx, []string{"C1"}, "2025-2026-1", "大一上", "食品学院", now); err != nil {
		t.Fatal(err)
	}
	contexts, err := store.ListCourseContexts(ctx, []string{"C1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(contexts["C1"]) != 2 {
		t.Fatalf("contexts = %#v", contexts["C1"])
	}
	for _, item := range contexts["C1"] {
		if item.College == "机电学院" && item.SeenCount != 2 {
			t.Fatalf("seen count = %d", item.SeenCount)
		}
	}
}

func TestCourseGroupsMergeExtendAndRemove(t *testing.T) {
	store := openCourseGroupStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, code := range []string{"C1", "C2", "C3", "C4"} {
		if _, err := store.CreateCourse(ctx, CourseInput{Code: code, Name: "高等数学"}, now); err != nil {
			t.Fatal(err)
		}
	}
	if codes, err := store.CourseGroupCodes(ctx, "C1"); err != nil || len(codes) != 1 || codes[0] != "C1" {
		t.Fatalf("ungrouped codes = %#v err=%v", codes, err)
	}
	groupID, err := store.GroupCourses(ctx, []string{"C2", "C1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	primaries, err := store.CourseGroupPrimaries(ctx)
	if err != nil || primaries["C1"] != "C2" || primaries["C2"] != "C2" {
		t.Fatalf("primaries = %#v err=%v", primaries, err)
	}
	if _, err := store.GroupCourses(ctx, []string{"C3", "C1"}, now); err != nil {
		t.Fatal(err)
	}
	codes, err := store.CourseGroupCodes(ctx, "C3")
	if err != nil || len(codes) != 3 {
		t.Fatalf("extended codes = %#v err=%v", codes, err)
	}
	// Removing the primary promotes the smallest remaining code.
	if err := store.RemoveCourseFromGroup(ctx, "C2"); err != nil {
		t.Fatal(err)
	}
	groups, err := store.ListCourseGroups(ctx)
	if err != nil || len(groups) != 1 || groups[0].PrimaryCode != "C1" || len(groups[0].Codes) != 2 {
		t.Fatalf("groups after remove = %#v err=%v", groups, err)
	}
	for _, code := range []string{"C1", "C3"} {
		if err := store.RemoveCourseFromGroup(ctx, code); err != nil {
			t.Fatal(err)
		}
	}
	if groups, err := store.ListCourseGroups(ctx); err != nil || len(groups) != 0 {
		t.Fatalf("empty group must be deleted: %#v err=%v", groups, err)
	}
	if err := store.DeleteCourseGroup(ctx, groupID); err != nil {
		t.Fatal(err)
	}
	// Two separate groups are folded into the largest one.
	if _, err := store.GroupCourses(ctx, []string{"C1", "C2"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GroupCourses(ctx, []string{"C3", "C4"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GroupCourses(ctx, []string{"C2", "C3"}, now); err != nil {
		t.Fatal(err)
	}
	if groups, err := store.ListCourseGroups(ctx); err != nil || len(groups) != 1 || len(groups[0].Codes) != 4 {
		t.Fatalf("folded groups = %#v err=%v", groups, err)
	}
}
