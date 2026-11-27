package sqlite

import (
	"context"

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
