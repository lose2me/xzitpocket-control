package app

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"xzitpocket-control/internal/store/sqlite"
)

// ResourceCourseView is one course entry in the app resource centre.
type ResourceCourseView struct {
	Code              string `json:"code"`
	Name              string `json:"name"`
	QuestionBankCount int    `json:"question_bank_count"`
	ResourceCount     int    `json:"resource_count"`
	TextbookCount     int    `json:"textbook_count"`
	CoverURL          string `json:"cover_url,omitempty"`
	CoverVersion      string `json:"cover_version,omitempty"`
	Version           string `json:"version"`
}

func (a *App) ListResourceCourses(ctx context.Context) ([]ResourceCourseView, error) {
	items, err := a.Store.ListResourceCourses(ctx, a.cfg().HidePECourses)
	if err != nil {
		return nil, err
	}
	// Course groups are shown as one course: counts are summed and the cover
	// comes from the group's primary code when it has one.
	primaries, err := a.Store.CourseGroupPrimaries(ctx)
	if err != nil {
		return nil, err
	}
	type aggregate struct {
		view       ResourceCourseView
		coverID    string
		hasPrimary bool
	}
	byPrimary := make(map[string]*aggregate, len(items))
	order := make([]string, 0, len(items))
	for _, item := range items {
		primary := primaries[item.Code]
		if primary == "" {
			primary = item.Code
		}
		isPrimary := primary == item.Code
		agg, ok := byPrimary[primary]
		if !ok {
			agg = &aggregate{view: ResourceCourseView{Code: primary, Name: item.Name}}
			byPrimary[primary] = agg
			order = append(order, primary)
		}
		if isPrimary || !agg.hasPrimary {
			if isPrimary {
				agg.view.Name = item.Name
				agg.hasPrimary = true
			}
			if agg.coverID == "" && item.CoverTextbookID != "" {
				agg.coverID = item.CoverTextbookID
				agg.view.CoverVersion = item.CoverVersion
			}
		}
		agg.view.QuestionBankCount += item.QuestionBankCount
		agg.view.ResourceCount += item.ResourceCount
		agg.view.TextbookCount += item.TextbookCount
		if revisionGreater(item.Version, agg.view.Version) {
			agg.view.Version = item.Version
		}
	}
	views := make([]ResourceCourseView, 0, len(order))
	for _, primary := range order {
		agg := byPrimary[primary]
		if agg.coverID != "" {
			if cover, err := a.TextbookResourceURL(ctx, agg.coverID, "cover", 0); err == nil {
				agg.view.CoverURL = cover.URL
			}
		}
		views = append(views, agg.view)
	}
	return views, nil
}

// courseGroupCodes expands a code to every code of its course group.
func (a *App) courseGroupCodes(ctx context.Context, code string) ([]string, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, nil
	}
	return a.Store.CourseGroupCodes(ctx, code)
}

// maxCourseRevision is the newest content revision across a course group, so a
// change under any alias invalidates the app's cache.
func (a *App) maxCourseRevision(ctx context.Context, codes []string) (string, error) {
	best := ""
	for _, code := range codes {
		version, err := a.Store.CourseContentRevision(ctx, code)
		if err != nil {
			return "", err
		}
		if revisionGreater(version, best) {
			best = version
		}
	}
	return best, nil
}

func revisionGreater(left, right string) bool {
	l, lerr := strconv.ParseInt(left, 10, 64)
	r, rerr := strconv.ParseInt(right, 10, 64)
	if lerr == nil && rerr == nil {
		return l > r
	}
	return left > right
}

// ResourceCenterVersion returns the revision shared by every resource-centre
// response, so clients can skip a full refresh when nothing changed.
func (a *App) ResourceCenterVersion(ctx context.Context) (string, error) {
	return a.Store.ResourceCenterRevision(ctx)
}

func normalizeCourseCode(code string) (string, error) {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 64 || strings.ContainsAny(code, "\r\n\x00") {
		return "", Err("invalid_course_code", "课程编号无效", http.StatusBadRequest)
	}
	return code, nil
}

// ListCourseResourcesForUser returns the resources of one course for a signed-in
// app user. The rows carry metadata only; a signed URL is issued on demand.
func (a *App) ListCourseResourcesForUser(ctx context.Context, courseCode string) ([]ResourceView, int, string, error) {
	code, err := normalizeCourseCode(courseCode)
	if err != nil {
		return nil, 0, "", err
	}
	codes, err := a.courseGroupCodes(ctx, code)
	if err != nil {
		return nil, 0, "", err
	}
	// Read the version before the rows: a concurrent write then leaves the
	// version older than the payload, so the client refreshes next time instead
	// of caching stale rows under a newer version.
	version, err := a.maxCourseRevision(ctx, codes)
	if err != nil {
		return nil, 0, "", err
	}
	items := make([]sqlite.Resource, 0, 64)
	const pageSize = 200
	for offset := 0; ; offset += pageSize {
		page, err := a.Store.ListResources(ctx, pageSize, offset, "", codes, "", "", false)
		if err != nil {
			return nil, 0, "", err
		}
		items = append(items, page...)
		if len(page) < pageSize {
			break
		}
	}
	total, err := a.Store.CountResources(ctx, "", codes, false)
	if err != nil {
		return nil, 0, "", err
	}
	views := make([]ResourceView, 0, len(items))
	for _, item := range items {
		view := resourceView(item)
		view.SizeBytes = a.objectSize(ctx, item.PdfKey)
		views = append(views, view)
	}
	if err := a.enrichAIStatus(ctx, views); err != nil {
		return nil, 0, "", err
	}
	return views, total, version, nil
}

// ListCourseTextbooksForUser returns the textbooks of one course for a signed-in
// app user. A textbook associated with several courses appears in each.
func (a *App) ListCourseTextbooksForUser(ctx context.Context, courseCode string) ([]TextbookView, int, string, error) {
	code, err := normalizeCourseCode(courseCode)
	if err != nil {
		return nil, 0, "", err
	}
	codes, err := a.courseGroupCodes(ctx, code)
	if err != nil {
		return nil, 0, "", err
	}
	version, err := a.maxCourseRevision(ctx, codes)
	if err != nil {
		return nil, 0, "", err
	}
	grouped, err := a.Store.ListTextbooksForCourses(ctx, codes)
	if err != nil {
		return nil, 0, "", err
	}
	// A book associated with several codes of the same course appears once.
	items := make([]sqlite.Textbook, 0, len(grouped))
	seen := make(map[string]bool)
	for _, group := range grouped {
		for _, item := range group {
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			items = append(items, item)
		}
	}
	views := make([]TextbookView, 0, len(items))
	for _, item := range items {
		view := textbookView(item)
		view.SizeBytes = a.objectSize(ctx, item.PdfKey)
		views = append(views, view)
	}
	return views, len(views), version, nil
}

// objectSize returns the stored PDF's byte size for the app file rows. A
// missing storage configuration or a failed HEAD request only hides the size.
func (a *App) objectSize(ctx context.Context, key string) int64 {
	if key == "" {
		return 0
	}
	a.objectSizeMu.Lock()
	if size, ok := a.objectSizeCache[key]; ok {
		a.objectSizeMu.Unlock()
		return size
	}
	a.objectSizeMu.Unlock()
	client := a.cosClient()
	if !client.Configured() {
		return 0
	}
	size, err := client.HeadObject(ctx, key)
	if err != nil {
		a.Logger.Warn("read object size failed", "error", err, "key", key)
		return 0
	}
	a.objectSizeMu.Lock()
	if a.objectSizeCache == nil {
		a.objectSizeCache = make(map[string]int64)
	}
	a.objectSizeCache[key] = size
	a.objectSizeMu.Unlock()
	return size
}
