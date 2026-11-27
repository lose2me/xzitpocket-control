package app

import (
	"context"
	"testing"
	"time"

	controlcrypto "xzitpocket-control/internal/crypto"
	"xzitpocket-control/internal/store/sqlite"
)

func TestBackfillCourseContextsFromUploader(t *testing.T) {
	a, store := newCourseApp(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 15, 8, 0, 0, 0, time.UTC)

	user := sqlite.User{ID: "usr-bf", Status: "active", CollegeName: "机电工程学院", CreatedAt: now, LastLoginAt: now}
	ciphertext, err := controlcrypto.Encrypt(a.cfg().EncryptionKey, "26070100123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FindOrCreateIdentity(ctx, user, sqlite.Identity{
		ID: "idn-bf", UserID: user.ID, Provider: identityProvider, StudentIDHash: "hash-bf",
		StudentAlias: "alias-bf", StudentIDCiphertext: ciphertext, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateCourse(ctx, sqlite.CourseInput{Code: "C-BF", Name: "高等数学"}, now); err != nil {
		t.Fatal(err)
	}
	if err := store.AddAudit(ctx, user.ID, "course_upload", "course", "", "{}", now); err != nil {
		t.Fatal(err)
	}

	written, err := a.BackfillCourseContexts(ctx)
	if err != nil || written != 1 {
		t.Fatalf("backfill = %d err=%v", written, err)
	}
	contexts, err := store.ListCourseContexts(ctx, []string{"C-BF"})
	if err != nil || len(contexts["C-BF"]) != 1 {
		t.Fatalf("contexts = %#v err=%v", contexts, err)
	}
	got := contexts["C-BF"][0]
	if got.Term != "2026-2027-1" || got.Grade != "大一上" || got.College != "机电工程学院" {
		t.Fatalf("context = %#v", got)
	}
	if again, err := a.BackfillCourseContexts(ctx); err != nil || again != 0 {
		t.Fatalf("second backfill = %d err=%v", again, err)
	}
}

// TestUploadCourseContextDerivedFromAccount covers old app builds: when the
// payload has no term/grade/college the server derives them from the account.
func TestUploadCourseContextDerivedFromAccount(t *testing.T) {
	a, store := newCourseApp(t)
	ctx := context.Background()
	now := time.Now().UTC()
	user := sqlite.User{ID: "usr-derive", Status: "active", CollegeName: "数学与统计学院", CreatedAt: now, LastLoginAt: now}
	ciphertext, err := controlcrypto.Encrypt(a.cfg().EncryptionKey, "26070100456")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FindOrCreateIdentity(ctx, user, sqlite.Identity{
		ID: "idn-derive", UserID: user.ID, Provider: identityProvider, StudentIDHash: "hash-derive",
		StudentAlias: "alias-derive", StudentIDCiphertext: ciphertext, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.UploadCourses(ctx, SessionPrincipal{User: user}, CourseUploadInput{
		Items: []CourseUploadItem{{Code: "C-DERIVE", Name: "线性代数"}},
	}); err != nil {
		t.Fatal(err)
	}
	contexts, err := store.ListCourseContexts(ctx, []string{"C-DERIVE"})
	if err != nil || len(contexts["C-DERIVE"]) != 1 {
		t.Fatalf("contexts = %#v err=%v", contexts, err)
	}
	term, academicYear, index := termForTime(now)
	got := contexts["C-DERIVE"][0]
	if got.Term != term || got.Grade != gradeLabelFromStudentID("26070100456", academicYear, index) || got.College != "数学与统计学院" {
		t.Fatalf("derived context = %#v", got)
	}
}
