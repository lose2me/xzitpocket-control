package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestUploadTextbooksInsertAndKeepAssociation(t *testing.T) {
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

	accepted, err := store.UploadTextbooks(ctx, []TextbookInput{
		{Name: "数学分析", Tags: "高教社", CourseCodes: []string{"3007B2106"}},
		{Name: "数学分析", Tags: "高教社", CourseCodes: []string{"3007B2106"}},
		{Name: "离散数学", Tags: "清华社", CourseCodes: []string{"3007P0102"}},
	}, now)
	if err != nil || accepted != 2 {
		t.Fatalf("accepted = %d, err = %v", accepted, err)
	}

	// Re-uploading the same key is a no-op and keeps the stored association.
	accepted, err = store.UploadTextbooks(ctx, []TextbookInput{
		{Name: "数学分析", Tags: "高教社", CourseCodes: []string{"3007B2106"}},
	}, now.Add(time.Minute))
	if err != nil || accepted != 0 {
		t.Fatalf("duplicate accepted = %d, err = %v", accepted, err)
	}
	grouped, err := store.ListTextbooksForCourses(ctx, []string{"3007B2106", "3007P0102"})
	if err != nil {
		t.Fatal(err)
	}
	if len(grouped["3007B2106"]) != 1 || grouped["3007B2106"][0].Name != "数学分析" {
		t.Fatalf("grouped textbooks = %#v", grouped)
	}
	if len(grouped["3007P0102"]) != 1 || grouped["3007P0102"][0].Tags != "清华社" {
		t.Fatalf("grouped textbooks = %#v", grouped)
	}
	total, err := store.CountTextbooks(ctx, "", false)
	if err != nil || total != 2 {
		t.Fatalf("count = %d, err = %v", total, err)
	}
}

func TestTextbookAdminCRUDAndReassign(t *testing.T) {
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

	created, err := store.CreateTextbook(ctx, TextbookInput{Name: "高等数学", Tags: "同济版", CourseCodes: []string{"C1"}}, now)
	if err != nil || created.ID == "" {
		t.Fatalf("create = %#v, err = %v", created, err)
	}
	if _, err := store.CreateTextbook(ctx, TextbookInput{Name: "高等数学", Tags: "同济版", CourseCodes: []string{"C1"}}, now); !errors.Is(err, ErrTextbookExists) {
		t.Fatalf("duplicate create error = %v, want ErrTextbookExists", err)
	}
	// Editing the book and moving it to another course keeps a single row.
	if err := store.UpdateTextbook(ctx, created.ID, TextbookInput{Name: "高等数学（上）", Tags: "同济版/第7版", CourseCodes: []string{"C2"}}, now); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetTextbook(ctx, created.ID)
	if err != nil || got.Name != "高等数学（上）" || got.CourseCode != "C2" {
		t.Fatalf("updated = %#v, err = %v", got, err)
	}
	if err := store.UpdateTextbook(ctx, "missing", TextbookInput{Name: "x"}, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("updating a missing textbook error = %v, want sql.ErrNoRows", err)
	}
	if err := store.DeleteTextbook(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteTextbook(ctx, created.ID); err == nil {
		t.Fatal("deleting a missing textbook should fail")
	}
}

func TestTextbookMultipleCourses(t *testing.T) {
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

	created, err := store.CreateTextbook(ctx, TextbookInput{Name: "多课程教材", Tags: "版次", CourseCodes: []string{"C1", "C2"}}, now)
	if err != nil || created.CourseCode != "C1" || len(created.CourseCodes) != 2 {
		t.Fatalf("create = %#v, err = %v", created, err)
	}
	grouped, err := store.ListTextbooksForCourses(ctx, []string{"C1", "C2"})
	if err != nil || len(grouped["C1"]) != 1 || len(grouped["C2"]) != 1 {
		t.Fatalf("grouped = %#v, err = %v", grouped, err)
	}

	if err := store.UpdateTextbook(ctx, created.ID, TextbookInput{Name: "多课程教材", Tags: "版次", CourseCodes: []string{"C2", "C3"}}, now); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetTextbook(ctx, created.ID)
	if err != nil || got.CourseCode != "C2" || len(got.CourseCodes) != 2 {
		t.Fatalf("updated = %#v, err = %v", got, err)
	}
	grouped, err = store.ListTextbooksForCourses(ctx, []string{"C1", "C2", "C3"})
	if err != nil || len(grouped["C1"]) != 0 || len(grouped["C2"]) != 1 || len(grouped["C3"]) != 1 {
		t.Fatalf("regrouped = %#v, err = %v", grouped, err)
	}

	if err := store.DeleteTextbook(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	var associations int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM textbook_courses").Scan(&associations); err != nil || associations != 0 {
		t.Fatalf("associations after delete = %d, err = %v", associations, err)
	}
}

func TestListTextbooksSortsByUploadState(t *testing.T) {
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
	if _, err := store.UploadTextbooks(ctx, []TextbookInput{
		{Name: "甲", CourseCodes: []string{"C1"}},
		{Name: "乙", CourseCodes: []string{"C1"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	list, err := store.ListTextbooks(ctx, 10, 0, "", "name", "asc", false)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %#v, err = %v", list, err)
	}
	var uploadedID string
	for _, item := range list {
		if item.Name == "甲" {
			uploadedID = item.ID
		}
	}
	if uploadedID == "" {
		t.Fatalf("uploaded textbook missing from %#v", list)
	}
	if err := store.SetTextbookPdfKey(ctx, uploadedID, "published/books/a.pdf", now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		order string
		want  string
	}{{"desc", "甲"}, {"asc", "乙"}} {
		sorted, err := store.ListTextbooks(ctx, 10, 0, "", "has_pdf", tc.order, false)
		if err != nil || len(sorted) != 2 {
			t.Fatalf("order %s: %#v, err = %v", tc.order, sorted, err)
		}
		if sorted[0].Name != tc.want {
			t.Fatalf("order %s: first = %q, want %q", tc.order, sorted[0].Name, tc.want)
		}
	}
}
