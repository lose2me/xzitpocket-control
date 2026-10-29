package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	controlcrypto "xzitpocket-control/internal/crypto"
	"xzitpocket-control/internal/store/sqlite"
)

// CourseBookInput is one textbook row submitted with a course.
type CourseBookInput struct {
	Name string `json:"name"`
	Tags string `json:"tags"`
}

// CourseUploadItem is one course row submitted by a client. The course number,
// its display name and the books it uses travel here; everything else stays on
// the client.
type CourseUploadItem struct {
	Code  string            `json:"code"`
	Name  string            `json:"name"`
	Books []CourseBookInput `json:"books"`
}

// CourseUploadInput is the batch payload sent when a client logs in. The
// top-level Term/Grade/College describe the student's current semester and
// college; control records them per course so the AI can reason about which
// course numbers are the same course.
type CourseUploadInput struct {
	Term    string             `json:"term"`
	Grade   string             `json:"grade"`
	College string             `json:"college"`
	Items   []CourseUploadItem `json:"items"`
}

// CourseContextView is one term/grade/college that uploaded a course.
type CourseContextView struct {
	Term      string `json:"term,omitempty"`
	Grade     string `json:"grade,omitempty"`
	College   string `json:"college,omitempty"`
	SeenCount int64  `json:"seen_count,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// CourseBookView is the administrator-facing book row.
type CourseBookView struct {
	Name string `json:"name"`
	Tags string `json:"tags"`
}

// CourseView is the administrator-facing course row. Books are read-only here;
// they are managed from the textbook (book list) page. Resources are counted so
// the resource page can list one row per course.
type CourseView struct {
	ID              string              `json:"id"`
	Code            string              `json:"code"`
	Codes           []string            `json:"codes,omitempty"`
	Name            string              `json:"name"`
	Contexts        []CourseContextView `json:"contexts,omitempty"`
	Books           []CourseBookView    `json:"books"`
	ResourceCount   int                 `json:"resource_count"`
	AnalyzableCount int64               `json:"analyzable_count"`
	AnalyzedCount   int64               `json:"analyzed_count"`
	AllAnalyzed     bool                `json:"all_analyzed"`
	CreatedAt       string              `json:"created_at"`
	UpdatedAt       string              `json:"updated_at"`
}

// CourseWriteInput is the administrator create/update payload.
type CourseWriteInput struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

const (
	maxCourseBatch = 200
	maxCourseBooks = 50
)

// UploadCourses validates and stores a client course upload and the textbooks
// each course uses. Course numbers are unique; existing courses and existing
// textbook associations are never overwritten.
func (a *App) UploadCourses(ctx context.Context, p SessionPrincipal, in CourseUploadInput) (map[string]any, error) {
	now := time.Now().UTC()
	if len(in.Items) == 0 || len(in.Items) > maxCourseBatch {
		return nil, Err("invalid_courses", "课程数量必须为 1-200", 400)
	}
	in.Term = strings.TrimSpace(in.Term)
	in.Grade = strings.TrimSpace(in.Grade)
	in.College = strings.TrimSpace(in.College)
	// Older app builds send no context. Derive it from the authenticated
	// account: the term from now, the grade from the student number's
	// enrollment year and the college from the user row.
	if in.Term == "" {
		in.Term, _, _ = termForTime(now)
	}
	if in.Grade == "" || in.College == "" {
		info := a.courseContextActor(ctx, p.User.ID)
		if in.Grade == "" {
			_, academicYear, term := termForTime(now)
			in.Grade = gradeLabelFromStudentID(info.studentID, academicYear, term)
		}
		if in.College == "" {
			in.College = strings.TrimSpace(p.User.CollegeName)
			if in.College == "" {
				in.College = info.college
			}
		}
	}
	for _, field := range []struct {
		value string
		name  string
		max   int
	}{{in.Term, "学期", 64}, {in.Grade, "年级", 32}, {in.College, "学院", 128}} {
		if len(field.value) > field.max || strings.ContainsAny(field.value, "\r\n\x00") {
			return nil, Err("invalid_courses", field.name+"信息无效", 400)
		}
	}
	courses := make([]sqlite.CourseInput, 0, len(in.Items))
	textbooks := make([]sqlite.TextbookInput, 0, len(in.Items))
	seen := make(map[string]bool, len(in.Items))
	for _, item := range in.Items {
		item.Code = strings.TrimSpace(item.Code)
		item.Name = strings.TrimSpace(item.Name)
		if item.Code == "" || len(item.Code) > 64 || strings.ContainsAny(item.Code, "\r\n\x00") {
			return nil, Err("invalid_courses", "课程编号无效", 400)
		}
		if item.Name == "" || len(item.Name) > 256 || strings.ContainsAny(item.Name, "\r\n\x00") {
			return nil, Err("invalid_courses", "课程名称无效", 400)
		}
		if len(item.Books) > maxCourseBooks {
			return nil, Err("invalid_courses", "教材数量过多", 400)
		}
		if seen[item.Code] {
			continue
		}
		seen[item.Code] = true
		courses = append(courses, sqlite.CourseInput{Code: item.Code, Name: item.Name})
		for _, book := range item.Books {
			book.Name = strings.TrimSpace(book.Name)
			book.Tags = strings.TrimSpace(book.Tags)
			if book.Name == "" || len(book.Name) > 256 || strings.ContainsAny(book.Name, "\r\n\x00") {
				return nil, Err("invalid_courses", "教材名称无效", 400)
			}
			if len(book.Tags) > 1024 || strings.ContainsAny(book.Tags, "\r\n\x00") {
				return nil, Err("invalid_courses", "教材标签无效", 400)
			}
			textbooks = append(textbooks, sqlite.TextbookInput{Name: book.Name, Tags: book.Tags, CourseCodes: []string{item.Code}})
		}
	}
	if len(courses) == 0 {
		return nil, Err("invalid_courses", "课程数量必须为 1-200", 400)
	}
	var err error
	accepted, acceptedBooks := 0, 0
	if a.cfg().IngestCourses.Enabled() {
		accepted, err = a.Store.UploadCourses(ctx, courses, now)
		if err != nil {
			a.Logger.Warn("upload courses failed", "error", err)
			return nil, err
		}
		codes := make([]string, 0, len(courses))
		for _, course := range courses {
			codes = append(codes, course.Code)
		}
		if err := a.Store.UpsertCourseContexts(ctx, codes, in.Term, in.Grade, in.College, now); err != nil {
			a.Logger.Warn("record course contexts failed", "error", err)
		}
	}
	if a.cfg().IngestTextbooks.Enabled() {
		acceptedBooks, err = a.Store.UploadTextbooks(ctx, textbooks, now)
		if err != nil {
			a.Logger.Warn("upload textbooks failed", "error", err)
			return nil, err
		}
	}
	_ = a.Store.AddAudit(ctx, p.User.ID, "course_upload", "course", "",
		controlcrypto.JSON(map[string]any{
			"accepted": accepted, "submitted": len(courses), "books": acceptedBooks,
			"courses_disabled": !a.cfg().IngestCourses.Enabled(), "textbooks_disabled": !a.cfg().IngestTextbooks.Enabled(),
		}), now)
	return map[string]any{"accepted": accepted, "accepted_books": acceptedBooks}, nil
}

func courseView(item sqlite.Course, books []sqlite.Textbook, resourceCount int, stats sqlite.CourseAnalysisStats) CourseView {
	views := make([]CourseBookView, 0, len(books))
	for _, book := range books {
		views = append(views, CourseBookView{Name: book.Name, Tags: book.Tags})
	}
	return CourseView{
		ID: item.ID, Code: item.Code, Codes: []string{item.Code}, Name: item.Name, Books: views, ResourceCount: resourceCount,
		AnalyzableCount: stats.Analyzable, AnalyzedCount: stats.Analyzed,
		AllAnalyzed: stats.Analyzable > 0 && stats.Analyzed == stats.Analyzable,
		CreatedAt:   item.CreatedAt.Format(time.RFC3339), UpdatedAt: configVersion(item.UpdatedAt),
	}
}

func (a *App) ListCoursesForAdmin(ctx context.Context, limit, offset int, search, sort, order string) ([]CourseView, int, error) {
	items, err := a.Store.ListCourses(ctx, clampLimit(limit), max0(offset), search, sort, order, a.cfg().HidePECourses)
	if err != nil {
		return nil, 0, err
	}
	total, err := a.Store.CountCourses(ctx, search, a.cfg().HidePECourses)
	if err != nil {
		return nil, 0, err
	}
	codes := make([]string, 0, len(items))
	for _, item := range items {
		codes = append(codes, item.Code)
	}
	booksByCode, err := a.Store.ListTextbooksForCourses(ctx, codes)
	if err != nil {
		return nil, 0, err
	}
	resourcesByCode, err := a.Store.CountResourcesByCourse(ctx, codes)
	if err != nil {
		return nil, 0, err
	}
	analysisByCode, err := a.Store.AnalysisStatsByCourse(ctx, codes)
	if err != nil {
		return nil, 0, err
	}
	views := make([]CourseView, 0, len(items))
	for _, item := range items {
		views = append(views, courseView(item, booksByCode[item.Code], resourcesByCode[item.Code], analysisByCode[item.Code]))
	}
	if err := a.attachCourseGroups(ctx, views); err != nil {
		return nil, 0, err
	}
	return views, total, nil
}

// attachCourseGroups fills Codes and Contexts for a page of course rows. The
// context list is the union of every code in the group.
func (a *App) attachCourseGroups(ctx context.Context, views []CourseView) error {
	if len(views) == 0 {
		return nil
	}
	primaries := make([]string, 0, len(views))
	for _, view := range views {
		primaries = append(primaries, view.Code)
	}
	groupCodes, err := a.Store.GroupCodesForCodes(ctx, primaries)
	if err != nil {
		return err
	}
	allCodes := make([]string, 0, len(primaries)*2)
	for _, view := range views {
		allCodes = append(allCodes, groupCodes[view.Code]...)
	}
	contexts, err := a.Store.ListCourseContexts(ctx, allCodes)
	if err != nil {
		return err
	}
	for i := range views {
		codes := groupCodes[views[i].Code]
		if len(codes) == 0 {
			codes = []string{views[i].Code}
		}
		views[i].Codes = codes
		views[i].Contexts = mergeCourseContexts(contexts, codes)
	}
	return nil
}

// mergeCourseContexts deduplicates the contexts of the grouped codes.
func mergeCourseContexts(byCode map[string][]sqlite.CourseContext, codes []string) []CourseContextView {
	type key struct{ term, grade, college string }
	merged := make(map[key]CourseContextView)
	order := make([]key, 0)
	for _, code := range codes {
		for _, item := range byCode[code] {
			k := key{item.Term, item.Grade, item.College}
			existing, ok := merged[k]
			if !ok {
				order = append(order, k)
				existing = CourseContextView{Term: item.Term, Grade: item.Grade, College: item.College, UpdatedAt: item.UpdatedAt.Format(time.RFC3339)}
			}
			existing.SeenCount += item.SeenCount
			merged[k] = existing
		}
	}
	views := make([]CourseContextView, 0, len(order))
	for _, k := range order {
		views = append(views, merged[k])
	}
	return views
}

func validateCourseWriteInput(in CourseWriteInput) (sqlite.CourseInput, error) {
	in.Code = strings.TrimSpace(in.Code)
	in.Name = strings.TrimSpace(in.Name)
	if in.Code == "" || len(in.Code) > 64 || strings.ContainsAny(in.Code, "\r\n\x00") {
		return sqlite.CourseInput{}, Err("invalid_courses", "课程编号无效", 400)
	}
	if in.Name == "" || len(in.Name) > 256 || strings.ContainsAny(in.Name, "\r\n\x00") {
		return sqlite.CourseInput{}, Err("invalid_courses", "课程名称无效", 400)
	}
	return sqlite.CourseInput{Code: in.Code, Name: in.Name}, nil
}

func (a *App) CreateCourseForAdmin(ctx context.Context, in CourseWriteInput, actor string) (CourseView, error) {
	input, err := validateCourseWriteInput(in)
	if err != nil {
		return CourseView{}, err
	}
	now := time.Now().UTC()
	item, err := a.Store.CreateCourse(ctx, input, now)
	if err != nil {
		if err == sqlite.ErrCourseExists {
			return CourseView{}, Err("course_exists", "该课程编号已存在", 409)
		}
		return CourseView{}, err
	}
	_ = a.Store.AddAudit(ctx, actor, "course_create", "course", item.ID, "{}", now)
	return courseView(item, nil, 0, sqlite.CourseAnalysisStats{}), nil
}

func (a *App) UpdateCourseForAdmin(ctx context.Context, id string, in CourseWriteInput, actor string) (CourseView, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return CourseView{}, Err("invalid_course_id", "课程标识无效", 400)
	}
	input, err := validateCourseWriteInput(in)
	if err != nil {
		return CourseView{}, err
	}
	now := time.Now().UTC()
	previous, err := a.Store.GetCourse(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return CourseView{}, ErrNotFound
	}
	if err != nil {
		return CourseView{}, err
	}
	if err := a.Store.UpdateCourse(ctx, id, input, now); err != nil {
		if err == sqlite.ErrCourseExists {
			return CourseView{}, Err("course_exists", "该课程编号已存在", 409)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return CourseView{}, ErrNotFound
		}
		return CourseView{}, err
	}
	// The course number is the join key everywhere else, so a rename has to
	// move the content with it instead of leaving it detached.
	if previous.Code != input.Code {
		if err := a.Store.RenameCourseCode(ctx, previous.Code, input.Code, now); err != nil {
			a.Logger.Error("move course content failed", "error", err, "from", previous.Code, "to", input.Code)
			return CourseView{}, Err("course_rename_failed", "课程编号已修改，但内容迁移失败，请检查日志", 500)
		}
	}
	_ = a.Store.AddAudit(ctx, actor, "course_update", "course", id,
		controlcrypto.JSON(map[string]string{"code": input.Code, "previous_code": previous.Code}), now)
	item, err := a.Store.GetCourse(ctx, id)
	if err != nil {
		return CourseView{}, err
	}
	booksByCode, err := a.Store.ListTextbooksForCourses(ctx, []string{item.Code})
	if err != nil {
		return CourseView{}, err
	}
	resourcesByCode, err := a.Store.CountResourcesByCourse(ctx, []string{item.Code})
	if err != nil {
		return CourseView{}, err
	}
	analysisByCode, err := a.Store.AnalysisStatsByCourse(ctx, []string{item.Code})
	if err != nil {
		return CourseView{}, err
	}
	return courseView(item, booksByCode[item.Code], resourcesByCode[item.Code], analysisByCode[item.Code]), nil
}

func (a *App) DeleteCourseForAdmin(ctx context.Context, id, actor string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return Err("invalid_course_id", "课程标识无效", 400)
	}
	item, err := a.Store.GetCourse(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	// Content is joined by course number, so deleting the course would leave it
	// unreachable. Ask for the content to be moved or deleted first.
	textbooks, resources, banks, submissions, err := a.Store.CourseContentCounts(ctx, item.Code)
	if err != nil {
		return err
	}
	if textbooks+resources+banks+submissions > 0 {
		return Err("course_in_use", fmt.Sprintf(
			"该课程下还有教材 %d / 试卷 %d / 题库 %d / 待审核提交 %d，请先删除或改归其他课程",
			textbooks, resources, banks, submissions), 409)
	}
	if err := a.Store.DeleteCourse(ctx, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if err := a.Store.RemoveCourseFromGroup(ctx, item.Code); err != nil {
		a.Logger.Warn("remove course from group failed", "error", err, "code", item.Code)
	}
	return a.Store.AddAudit(ctx, actor, "course_delete", "course", id, "{}", time.Now().UTC())
}
