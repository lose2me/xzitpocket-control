package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openTextbookFitStore(t *testing.T) *Store {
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

func TestMergeTextbooksUnionsCoursesAndAssets(t *testing.T) {
	store := openTextbookFitStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	keep, err := store.CreateTextbook(ctx, TextbookInput{Name: "军事理论教程", Tags: "张政文 陆华/南京大学出版社/第9版/9787305236051/39.80", CourseCodes: []string{"1012G0001"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	dup, err := store.CreateTextbook(ctx, TextbookInput{Name: "军事理论教程", Tags: "张政文 陆华/南京大学出版社/第9版", CourseCodes: []string{"1012G0002"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateTextbook(ctx, TextbookInput{Name: "军事理论教程", Tags: "李四/其他出版社/第1版", CourseCodes: []string{"1012G0003"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetTextbookPdfKey(ctx, dup.ID, "published/textbooks/a.pdf", now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTextbookContributor(ctx, other.ID, "usr-contributor"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`UPDATE textbooks SET download_count = 3 WHERE id = ?`, dup.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`UPDATE textbooks SET download_count = 2 WHERE id = ?`, other.ID); err != nil {
		t.Fatal(err)
	}

	skipped, err := store.MergeTextbooks(ctx, keep.ID, []string{dup.ID, other.ID}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 0 {
		t.Fatalf("skipped = %#v", skipped)
	}
	merged, err := store.GetTextbook(ctx, keep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if merged.PdfKey != "published/textbooks/a.pdf" {
		t.Fatalf("pdf was not taken from the duplicate: %#v", merged)
	}
	if merged.DownloadCount != 5 || merged.ContributorUserID != "usr-contributor" {
		t.Fatalf("merged totals = %#v", merged)
	}
	want := map[string]bool{"1012G0001": true, "1012G0002": true, "1012G0003": true}
	if len(merged.CourseCodes) != len(want) {
		t.Fatalf("course codes = %#v", merged.CourseCodes)
	}
	for _, code := range merged.CourseCodes {
		if !want[code] {
			t.Fatalf("unexpected course code %q in %#v", code, merged.CourseCodes)
		}
	}
	if _, err := store.GetTextbook(ctx, dup.ID); err == nil {
		t.Fatal("the duplicate row must be gone")
	}
}

func TestMergeTextbooksKeepsRowsWhosePdfWouldBeLost(t *testing.T) {
	store := openTextbookFitStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	keep, err := store.CreateTextbook(ctx, TextbookInput{Name: "高等数学", Tags: "同济/高教/第8版", CourseCodes: []string{"C1"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	dup, err := store.CreateTextbook(ctx, TextbookInput{Name: "高等数学", Tags: "同济/高教/第8版/ISBN", CourseCodes: []string{"C2"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetTextbookPdfKey(ctx, keep.ID, "published/textbooks/keep.pdf", now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTextbookPdfKey(ctx, dup.ID, "published/textbooks/dup.pdf", now); err != nil {
		t.Fatal(err)
	}
	skipped, err := store.MergeTextbooks(ctx, keep.ID, []string{dup.ID}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 1 || skipped[0] != dup.ID {
		t.Fatalf("skipped = %#v", skipped)
	}
	if _, err := store.GetTextbook(ctx, dup.ID); err != nil {
		t.Fatalf("the conflicting row must survive: %v", err)
	}
}
