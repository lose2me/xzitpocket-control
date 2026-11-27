package app

import (
	"context"

	"net/http"
	"strings"
	"testing"
	"time"

	"xzitpocket-control/internal/cloud"
	controlcrypto "xzitpocket-control/internal/crypto"
	"xzitpocket-control/internal/store/sqlite"
)

func putFailingCOS() *cloud.COSClient {
	client := cloud.NewCOSClient("AKIDtest", "secretkey", "bucket-1250000000", "ap-shanghai")
	client.HTTP = &http.Client{Transport: cosRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return cosStubResponse(http.StatusForbidden, "denied", 0), nil
	})}
	return client
}

func newStorageApp(t *testing.T) (*App, *sqlite.Store, context.Context) {
	t.Helper()
	a, store := newCourseApp(t)
	cfg := a.cfg()
	cfg.COSRegion = "ap-shanghai"
	cfg.COSBucket = "xzitpocket-assets-1330114136"
	cfg.COSSecretID = "id"
	cfg.COSSecretKey = "key"
	cfg.CDNDomain = ""
	cfg.CDNAuthKey = ""
	a.SetConfigForTesting(cfg)
	if _, err := a.CreateCourseForAdmin(context.Background(), CourseWriteInput{Code: "C1", Name: "课程一"}, "admin"); err != nil {
		t.Fatal(err)
	}
	return a, store, context.Background()
}

func TestCompleteSubmissionRejectsInvalidUploads(t *testing.T) {
	a, store, ctx := newStorageApp(t)
	p := SessionPrincipal{User: sqlite.User{ID: "usr-upload"}}
	other := SessionPrincipal{User: sqlite.User{ID: "someone-else"}}
	pdf := []byte("%PDF-1.4 ticket")

	newTicket := func(name string) ResourceUploadTicketView {
		a.cosClientOverride = cosStubMissing()
		ticket, err := a.CreateSubmissionTicket(ctx, p, ResourceSubmissionTicketInput{
			Kind: "resource", CourseCode: "C1", Name: name, Files: []ResourceSubmissionFileInput{pdfFile(name+".pdf", pdf)},
		})
		if err != nil {
			t.Fatal(err)
		}
		return ticket
	}

	if _, err := a.CompleteSubmission(ctx, p, "missing"); err == nil {
		t.Fatal("missing ticket should fail")
	}
	foreign := newTicket("别人的")
	if _, err := a.CompleteSubmission(ctx, other, foreign.ID); err == nil {
		t.Fatal("另一用户的票据不能完成")
	}
	if err := a.AbortSubmission(ctx, other, foreign.ID); err == nil {
		t.Fatal("另一用户的票据不能取消")
	}
	a.cosClientOverride = cosStubMissing()
	if _, err := a.CompleteSubmission(ctx, p, foreign.ID); err == nil {
		t.Fatal("missing object should fail")
	}
	if _, err := store.GetSubmission(ctx, foreign.ID); err == nil {
		t.Fatal("failed completion should discard the ticket")
	}

	// A head size that does not match the reserved object hash discards it.
	bad := newTicket("坏哈希")
	a.cosClientOverride = newStubCOSClientWithETag(map[string]string{http.MethodGet: string(pdf)}, map[string]int64{http.MethodHead: int64(len(pdf))}, "deadbeef")
	if _, err := a.CompleteSubmission(ctx, p, bad.ID); err == nil {
		t.Fatal("hash mismatch should fail")
	}

	// A zero-sized object is rejected.
	empty := newTicket("空对象")
	a.cosClientOverride = newStubCOSClientWithETag(map[string]string{http.MethodGet: string(pdf)}, map[string]int64{http.MethodHead: 0}, "")
	if _, err := a.CompleteSubmission(ctx, p, empty.ID); err == nil {
		t.Fatal("empty object should fail")
	}

	// A non-PDF prefix is rejected.
	wrongPrefix := newTicket("坏内容")
	wf, err := store.GetSubmissionFile(ctx, wrongPrefix.Files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	a.cosClientOverride = cosStubObjects(map[string][]byte{wf.ObjectKey: []byte("NOPE")})
	if _, err := a.CompleteSubmission(ctx, p, wrongPrefix.ID); err == nil {
		t.Fatal("non-pdf content should fail")
	}

	// A ticket without files is discarded instead of completed.
	noFiles := newTicket("没有文件")
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM submission_files WHERE submission_id = ?", noFiles.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CompleteSubmission(ctx, p, noFiles.ID); err == nil {
		t.Fatal("ticket without files should fail")
	}
	if _, err := store.GetSubmission(ctx, noFiles.ID); err == nil {
		t.Fatal("ticket without files should be discarded")
	}
}

func TestSubmissionReviewAdminFlows(t *testing.T) {
	a, store, ctx := newStorageApp(t)
	cfg := a.cfg()
	cfg.CDNDomain = "https://dl.xuda.live"
	cfg.CDNAuthKey = "cdn-key"
	cfg.CDNURLTTL = 30 * time.Minute
	a.SetConfigForTesting(cfg)
	p := SessionPrincipal{User: sqlite.User{ID: "usr-upload"}}
	pdf := []byte("%PDF-1.4 review")
	a.cosClientOverride = cosStubMissing()
	ticket, err := a.CreateSubmissionTicket(ctx, p, ResourceSubmissionTicketInput{
		Kind: "resource", CourseCode: "C1", Name: "审核试卷", Files: []ResourceSubmissionFileInput{pdfFile("审核.pdf", pdf), pdfFile("副本.pdf", pdf)},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.GetSubmissionFile(ctx, ticket.Files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	a.cosClientOverride = cosStubObjects(map[string][]byte{first.ObjectKey: pdf})
	if _, err := a.CompleteSubmission(ctx, p, ticket.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := a.SubmissionResourceURL(ctx, "missing", "bogus", 0); err == nil {
		t.Fatal("invalid kind should fail")
	}
	if _, err := a.SubmissionResourceURL(ctx, "missing", "resource", 0); err == nil {
		t.Fatal("missing submission should fail")
	}
	if _, err := a.SubmissionResourceURL(ctx, "missing", "resource", 0); err == nil {
		t.Fatal("url for a missing submission should fail")
	}
	reviewURL, err := a.SubmissionResourceURL(ctx, ticket.ID, "resource", 0)
	if err != nil || !strings.Contains(reviewURL.URL, "sign=") || reviewURL.ExpiresAt == "" {
		t.Fatalf("review url = %+v %v", reviewURL, err)
	}
	if err := a.DeleteSubmissionFileForAdmin(ctx, ticket.ID, "bogus", first.ID, "admin"); err == nil {
		t.Fatal("invalid kind should fail")
	}
	if err := a.DeleteSubmissionFileForAdmin(ctx, ticket.ID, "resource", "missing-file", "admin"); err == nil {
		t.Fatal("missing file should fail")
	}
	if err := a.DeleteSubmissionFileForAdmin(ctx, ticket.ID, "resource", first.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	remaining, err := store.GetSubmission(ctx, ticket.ID)
	if err != nil || len(remaining.Files) != 1 {
		t.Fatalf("remaining files = %#v %v", remaining, err)
	}
	last := remaining.Files[0]
	if err := a.DeleteSubmissionFileForAdmin(ctx, ticket.ID, "resource", last.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetSubmission(ctx, ticket.ID); err == nil {
		t.Fatal("removing the last file should delete the record")
	}

	// Rejecting a whole record removes it.
	rejectTicket, err := a.CreateSubmissionTicket(ctx, p, ResourceSubmissionTicketInput{
		Kind: "resource", CourseCode: "C1", Name: "拒绝试卷", Files: []ResourceSubmissionFileInput{pdfFile("拒绝.pdf", pdf)},
	})
	if err != nil {
		t.Fatal(err)
	}
	rf, err := store.GetSubmissionFile(ctx, rejectTicket.Files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	a.cosClientOverride = cosStubObjects(map[string][]byte{rf.ObjectKey: pdf})
	if _, err := a.CompleteSubmission(ctx, p, rejectTicket.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.RejectSubmissionForAdmin(ctx, rejectTicket.ID, "bogus", "admin"); err == nil {
		t.Fatal("invalid kind should fail")
	}
	if err := a.RejectSubmissionForAdmin(ctx, "missing", "resource", "admin"); err == nil {
		t.Fatal("missing submission should fail")
	}
	if err := a.RejectSubmissionForAdmin(ctx, rejectTicket.ID, "resource", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetSubmission(ctx, rejectTicket.ID); err == nil {
		t.Fatal("rejected submission should be gone")
	}
}

func TestSubmissionDuplicatesAndStaleCleanup(t *testing.T) {
	a, store, ctx := newStorageApp(t)
	p := SessionPrincipal{User: sqlite.User{ID: "usr-upload"}}
	pdf := []byte("%PDF-1.4 duplicate")
	a.cosClientOverride = cosStubMissing()

	first, err := a.CreateSubmissionTicket(ctx, p, ResourceSubmissionTicketInput{
		Kind: "resource", CourseCode: "C1", Name: "第一份", Files: []ResourceSubmissionFileInput{pdfFile("一.pdf", pdf)},
	})
	if err != nil {
		t.Fatal(err)
	}
	firstFile, err := store.GetSubmissionFile(ctx, first.Files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	a.cosClientOverride = cosStubObjects(map[string][]byte{firstFile.ObjectKey: pdf})
	if _, err := a.CompleteSubmission(ctx, p, first.ID); err != nil {
		t.Fatal(err)
	}

	// The same content in a new ticket is flagged as a duplicate: HEAD answers
	// for both the published key and the submission object.
	a.cosClientOverride = newStubCOSClientWithETag(map[string]string{http.MethodGet: string(pdf)}, map[string]int64{http.MethodHead: int64(len(pdf))}, md5Hex(pdf))
	second, err := a.CreateSubmissionTicket(ctx, p, ResourceSubmissionTicketInput{
		Kind: "resource", CourseCode: "C1", Name: "第二份", Files: []ResourceSubmissionFileInput{pdfFile("二.pdf", pdf)},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A stub that answers HEAD for every key marks the published copy.
	a.cosClientOverride = newStubCOSClientWithETag(map[string]string{http.MethodGet: string(pdf)}, map[string]int64{http.MethodHead: int64(len(pdf))}, md5Hex(pdf))
	view, err := a.CompleteSubmission(ctx, p, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Files) != 1 || !view.Files[0].Duplicate {
		t.Fatalf("duplicate flag = %+v", view.Files)
	}
	// Rejecting the duplicate keeps the shared object used by the first review.
	if err := a.RejectSubmissionForAdmin(ctx, second.ID, "resource", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.OpenSubmissionDownload(ctx, first.ID, "resource", ""); err != nil {
		t.Fatalf("shared object should stay available: %v", err)
	}
	// Completing an already uploaded ticket is a 404.
	if _, err := a.CompleteSubmission(ctx, p, second.ID); err == nil {
		t.Fatal("completed ticket should not complete twice")
	}

	// A stale pending upload is removed by the cleanup pass.
	a.cosClientOverride = cosStubMissing()
	stale, err := a.CreateSubmissionTicket(ctx, p, ResourceSubmissionTicketInput{
		Kind: "resource", CourseCode: "C1", Name: "过期", Files: []ResourceSubmissionFileInput{pdfFile("过期.pdf", []byte("%PDF-1.4 stale"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE resource_submissions SET created_at = ? WHERE id = ?", time.Now().Add(-48*time.Hour).UnixMilli(), stale.ID); err != nil {
		t.Fatal(err)
	}
	a.cleanupStaleUploads(ctx)
	if _, err := store.GetSubmission(ctx, stale.ID); err == nil {
		t.Fatal("stale upload should be cleaned up")
	}

	// Admin listing filters by kind and pages.
	items, total, err := a.ListSubmissionsForAdmin(ctx, "resource", 10, 0)
	if err != nil || total < 1 || len(items) == 0 {
		t.Fatalf("submission list = %d %v %v", total, items, err)
	}
	if _, total, err := a.ListSubmissionsForAdmin(ctx, "textbook", 10, 0); err != nil || total != 0 {
		t.Fatalf("textbook submissions = %d %v", total, err)
	}
	if _, _, err := a.ListSubmissionsForAdmin(ctx, "bogus", 10, 0); err == nil {
		t.Fatal("invalid kind should fail")
	}
}

func TestObserveLoginAttemptCreatesRiskEvent(t *testing.T) {
	a, store, ctx := newStorageApp(t)
	cfg := a.cfg()
	cfg.RiskLoginWindow = time.Minute
	cfg.RiskLoginCount = 2
	cfg.RiskDeviceCount = 1
	a.SetConfigForTesting(cfg)
	device := sqlite.Device{ID: "dev-risk", DeviceSerial: "s", Installation: "i", TokenHash: "h", PublicKey: "k", Platform: "android", AppVersion: "1", CreatedAt: time.Now().UTC(), LastSeenAt: time.Now().UTC()}
	if err := store.CreateDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	a.ObserveLoginAttempt(ctx, device.ID, "source-hash", "malformed_request")
	a.ObserveLoginAttempt(ctx, device.ID, "", "malformed_request")
	events, err := store.ListRiskEvents(ctx, 10, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Type != "login_attempt_burst" || events[0].ObservedCount < 2 {
		t.Fatalf("risk events = %+v", events)
	}
	// A closed store only logs.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	a.ObserveLoginAttempt(ctx, device.ID, "source-hash", "malformed_request")
}

func TestAssetCleanupSharedAndFailingObjects(t *testing.T) {
	a, store, ctx := newStorageApp(t)
	now := time.Now().UTC()
	first, err := store.CreateTextbook(ctx, sqlite.TextbookInput{Name: "教材甲", CourseCodes: []string{"C1"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateTextbook(ctx, sqlite.TextbookInput{Name: "教材乙", CourseCodes: []string{"C1"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	sharedCover := "published/textbooks/shared.webp"
	if err := store.SetTextbookCoverKey(ctx, first.ID, sharedCover, now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTextbookCoverKey(ctx, second.ID, sharedCover, now); err != nil {
		t.Fatal(err)
	}
	a.cosClientOverride = newStubCOSClient(nil, nil)
	// The cover is still referenced by the second textbook.
	a.removeCoverIfUnused(ctx, sharedCover)
	// An unreferenced cover with storage failures only logs.
	a.cosClientOverride = putFailingCOS()
	a.removeCoverIfUnused(ctx, "published/textbooks/failing.webp")
	a.removeStoredFileIfUnused(ctx, "published/resources/failing.pdf")

	// RecordResourceDownload increments the contributor counter.
	resource, err := store.CreateResource(ctx, sqlite.ResourceInput{Name: "贡献试卷.pdf", CourseCode: "C1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetResourcePdfKey(ctx, resource.ID, "published/resources/contrib.pdf", now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetResourceContributor(ctx, resource.ID, "usr-upload"); err != nil {
		t.Fatal(err)
	}
	a.cosClientOverride = newStubCOSClient(nil, nil)
	a.RecordResourceDownload(ctx, resource.ID, "usr-upload")
	stats, err := a.GetUploadStats(ctx, SessionPrincipal{User: sqlite.User{ID: "usr-upload"}})
	if err != nil || stats.DownloadCount != 1 {
		t.Fatalf("contributor downloads = %#v %v", stats, err)
	}

	// Aborting an already aborted ticket is a 404.
	p := SessionPrincipal{User: sqlite.User{ID: "usr-upload"}}
	a.cosClientOverride = cosStubMissing()
	ticket, err := a.CreateSubmissionTicket(ctx, p, ResourceSubmissionTicketInput{
		Kind: "resource", CourseCode: "C1", Name: "取消两次", Files: []ResourceSubmissionFileInput{pdfFile("取消.pdf", []byte("%PDF-1.4 twice"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AbortSubmission(ctx, p, ticket.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.AbortSubmission(ctx, p, ticket.ID); err == nil {
		t.Fatal("second abort should be a 404")
	}
}

func TestDownloadContributorAndStudentIdentity(t *testing.T) {
	a, store, ctx := newStorageApp(t)
	now := time.Now().UTC()
	if err := store.CreateUser(ctx, sqlite.User{ID: "usr-contributor", Status: "active", CreatedAt: now, LastLoginAt: now}); err != nil {
		t.Fatal(err)
	}
	ciphertext, err := controlcrypto.Encrypt(a.cfg().EncryptionKey, "20260001")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO identities(id, user_id, provider, student_id_hash, student_alias, student_id_ciphertext, created_at, updated_at)
		 VALUES ('idn-upload', 'usr-upload', 'xzit-oa', 'hash', '', ?, ?, ?)`, ciphertext, now.UnixMilli(), now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	stats, err := a.GetUploadStats(ctx, SessionPrincipal{User: sqlite.User{ID: "usr-upload"}})
	if err != nil || stats.StudentID != "20260001" {
		t.Fatalf("upload stats = %#v %v", stats, err)
	}
	textbook, err := store.CreateTextbook(ctx, sqlite.TextbookInput{Name: "教材", CourseCodes: []string{"C1"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetTextbookPdfKey(ctx, textbook.ID, "published/textbooks/contrib.pdf", now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTextbookContributor(ctx, textbook.ID, "usr-contributor"); err != nil {
		t.Fatal(err)
	}
	a.cosClientOverride = newStubCOSClient(nil, nil)
	a.RecordTextbookDownload(ctx, textbook.ID, "usr-upload")
	if _, downloads, err := store.GetUserStats(ctx, "usr-contributor"); err != nil || downloads != 1 {
		t.Fatalf("contributor downloads = %d %v", downloads, err)
	}
}
