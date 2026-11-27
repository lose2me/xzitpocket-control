package sqlite

import (
	"context"

	"path/filepath"
	"testing"
	"time"
)

func TestUploadCoursesInsertThenFillEmpty(t *testing.T) {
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

	accepted, err := store.UploadCourses(ctx, []CourseInput{
		{Code: "3007B2106", Name: "数学分析（Ⅲ）"},
		{Code: "3015G0003", Name: "中国近现代史纲要"},
	}, now)
	if err != nil || accepted != 2 {
		t.Fatalf("first upload accepted = %d, err = %v", accepted, err)
	}

	// A duplicate course number does not create a row and never overwrites a
	// stored name.
	accepted, err = store.UploadCourses(ctx, []CourseInput{
		{Code: "3007B2106", Name: "改后的名字"},
	}, now.Add(time.Minute))
	if err != nil || accepted != 0 {
		t.Fatalf("duplicate upload accepted = %d, err = %v", accepted, err)
	}
	items, err := store.ListCourses(ctx, 50, 0, "3007B2106", "", "", false)
	if err != nil || len(items) != 1 {
		t.Fatalf("list = %#v, err = %v", items, err)
	}
	if items[0].Name != "数学分析（Ⅲ）" {
		t.Fatalf("existing name was overwritten: %#v", items[0])
	}
	total, err := store.CountCourses(ctx, "", false)
	if err != nil || total != 2 {
		t.Fatalf("count = %d, err = %v", total, err)
	}
}
