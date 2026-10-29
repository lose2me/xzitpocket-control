package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"xzitpocket-control/internal/ai"
	"xzitpocket-control/internal/store/sqlite"
)

// Course fitting: the same course can appear under several course numbers
// (different colleges/grades, duplicated 教务 records). Once per AI window the
// model groups the numbers that describe the same course, using the uploaded
// grade/college contexts plus the textbooks. Content stays attached to its own
// number; a course group makes lookups transparently see all of them.

const (
	courseFitScanBatch = 20
	courseFitMaxTokens = 8192
)

// CourseFitTaskView is one administrator-facing course fitting run.
type CourseFitTaskView struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Scope       string `json:"scope"`
	Status      string `json:"status"`
	ItemCount   int    `json:"item_count"`
	MergedCount int    `json:"merged_count"`
	Error       string `json:"error,omitempty"`
	Model       string `json:"model,omitempty"`
	Prompts     string `json:"prompts,omitempty"`
	Result      string `json:"result,omitempty"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	Elapsed     int64  `json:"elapsed_seconds"`
}

// fitCourseKey normalizes a course name for candidate grouping.
func fitCourseKey(name string) string {
	return fitTitleKey(name)
}

// fitCourseFingerprint identifies the content of one candidate group. Context
// counters and timestamps change on every upload, so only the stable set of
// term/grade/college strings is hashed.
func fitCourseFingerprint(items []sqlite.CourseFitItem) string {
	lines := make([]string, 0, len(items))
	for _, item := range items {
		contexts := append([]string(nil), item.Contexts...)
		sort.Strings(contexts)
		books := append([]string(nil), item.Books...)
		sort.Strings(books)
		lines = append(lines, item.Code+"\x00"+item.Name+"\x00"+strings.Join(contexts, "\x01")+"\x00"+strings.Join(books, "\x01"))
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func courseFitPayload(items []sqlite.CourseFitItem) (string, error) {
	raw, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// courseFitItem builds the snapshot of one course code: its contexts (term,
// grade, college) and the names of its textbooks.
func (a *App) courseFitItem(ctx context.Context, course sqlite.Course, contexts map[string][]sqlite.CourseContext, books map[string][]sqlite.Textbook) sqlite.CourseFitItem {
	item := sqlite.CourseFitItem{ID: course.ID, Code: course.Code, Name: course.Name}
	for _, entry := range contexts[course.Code] {
		label := strings.TrimSpace(strings.Join(nonEmpty([]string{entry.Term, entry.Grade, entry.College}), " "))
		if label != "" {
			item.Contexts = append(item.Contexts, label)
		}
	}
	for _, book := range books[course.Code] {
		if name := strings.TrimSpace(book.Name); name != "" {
			item.Books = append(item.Books, name)
		}
	}
	return item
}

func nonEmpty(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// scanCourseFits groups courses by normalized name and queues the groups that
// still have ungrouped codes or changed content.
func (a *App) scanCourseFits(ctx context.Context, actor string, force bool) (int, error) {
	if a.ai().model == nil || !force && !a.cfg().AICourseFitEnabled {
		return 0, nil
	}
	courses, err := a.Store.ListAllCourses(ctx)
	if err != nil {
		return 0, err
	}
	codes := make([]string, 0, len(courses))
	groups := make(map[string][]sqlite.Course)
	for _, course := range courses {
		codes = append(codes, course.Code)
		key := fitCourseKey(course.Name)
		if key == "" {
			continue
		}
		groups[key] = append(groups[key], course)
	}
	contexts := make(map[string][]sqlite.CourseContext, len(codes))
	booksByCode := make(map[string][]sqlite.Textbook, len(codes))
	// SQLite caps the number of bound parameters, so the catalogue is read in
	// chunks as it grows.
	for _, chunk := range codeChunks(codes, 400) {
		pageContexts, err := a.Store.ListCourseContexts(ctx, chunk)
		if err != nil {
			return 0, err
		}
		for code, items := range pageContexts {
			contexts[code] = items
		}
		pageBooks, err := a.Store.ListTextbooksForCourses(ctx, chunk)
		if err != nil {
			return 0, err
		}
		for code, items := range pageBooks {
			booksByCode[code] = items
		}
	}
	primaries, err := a.Store.CourseGroupPrimaries(ctx)
	if err != nil {
		return 0, err
	}
	keys := make([]string, 0, len(groups))
	for key, group := range groups {
		if len(group) < 2 {
			continue
		}
		// A group whose codes already share one course group has nothing to do.
		alreadyGrouped := true
		first := primaries[group[0].Code]
		if first == "" {
			alreadyGrouped = false
		}
		for _, course := range group[1:] {
			if primaries[course.Code] == "" || primaries[course.Code] != first {
				alreadyGrouped = false
				break
			}
		}
		// Without the uploaded term/grade/college there is nothing to reason
		// about: wait until the app has reported them.
		hasContext := false
		for _, course := range group {
			if len(contexts[course.Code]) > 0 {
				hasContext = true
				break
			}
		}
		if !alreadyGrouped && hasContext {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	now := time.Now().UTC()
	created := 0
	for _, key := range keys {
		group := groups[key]
		sort.Slice(group, func(i, j int) bool { return group[i].Code < group[j].Code })
		items := make([]sqlite.CourseFitItem, 0, len(group))
		for _, course := range group {
			items = append(items, a.courseFitItem(ctx, course, contexts, booksByCode))
		}
		payload, err := courseFitPayload(items)
		if err != nil {
			a.Logger.Warn("encode course fit items", "error", err, "scope", key)
			continue
		}
		_, isNew, err := a.Store.CreateCourseFitTask(ctx, key, fitCourseFingerprint(items), payload, len(items), actor, now)
		if err != nil {
			a.Logger.Warn("queue course fit task", "error", err, "scope", key)
			continue
		}
		if !isNew {
			continue
		}
		created++
		if created >= courseFitScanBatch {
			break
		}
	}
	if created > 0 {
		a.wakeAIWorker()
	}
	return created, nil
}

// EnqueueCourseFits runs a scan on demand (the console's 立即扫描 button).
func (a *App) EnqueueCourseFits(ctx context.Context, actor string) (int, error) {
	if a.ai().model == nil {
		return 0, Err("ai_disabled", "AI 未启用", http.StatusServiceUnavailable)
	}
	created, err := a.scanCourseFits(ctx, actor, true)
	if err != nil {
		return 0, err
	}
	if created > 0 {
		_ = a.Store.AddAudit(ctx, actor, "course_fit_scan", "course_fit_task", "",
			fmt.Sprintf(`{"queued":%d}`, created), time.Now().UTC())
	}
	return created, nil
}

func courseFitTaskView(task sqlite.CourseFitTask) CourseFitTaskView {
	end := time.Now().UTC()
	if !task.FinishedAt.IsZero() {
		end = task.FinishedAt
	} else if !task.StartedAt.IsZero() {
		end = task.UpdatedAt
	}
	elapsed := int64(0)
	if !task.StartedAt.IsZero() && end.After(task.StartedAt) {
		elapsed = int64(end.Sub(task.StartedAt).Seconds())
	}
	return CourseFitTaskView{
		ID: task.ID, Name: fitTaskName(task.ItemsJSON), Scope: task.Scope, Status: task.Status,
		ItemCount: task.ItemCount, MergedCount: task.MergedCount,
		Error: task.Error, Model: task.Model, Prompts: task.PromptsJSON, Result: task.ResultJSON,
		CreatedAt: task.CreatedAt.Format(time.RFC3339), UpdatedAt: task.UpdatedAt.Format(time.RFC3339),
		Elapsed: elapsed,
	}
}

// ListCourseFitTasksForAdmin pages through course fitting history.
func (a *App) ListCourseFitTasksForAdmin(ctx context.Context, search string, limit, offset int) ([]CourseFitTaskView, int, error) {
	items, total, err := a.Store.ListCourseFitTasks(ctx, limit, offset, search)
	if err != nil {
		return nil, 0, err
	}
	views := make([]CourseFitTaskView, 0, len(items))
	for _, item := range items {
		views = append(views, courseFitTaskView(item))
	}
	return views, total, nil
}

// GetCourseFitTaskForAdmin returns one run including its prompt log.
func (a *App) GetCourseFitTaskForAdmin(ctx context.Context, id string) (CourseFitTaskView, error) {
	task, err := a.Store.GetCourseFitTask(ctx, strings.TrimSpace(id))
	if err != nil {
		return CourseFitTaskView{}, ErrNotFound
	}
	return courseFitTaskView(task), nil
}

// RetryCourseFitTask puts a finished run back in the queue.
func (a *App) RetryCourseFitTask(ctx context.Context, id, actor string) (CourseFitTaskView, error) {
	task, err := a.Store.GetCourseFitTask(ctx, strings.TrimSpace(id))
	if err != nil {
		return CourseFitTaskView{}, ErrNotFound
	}
	if task.Status == "queued" || task.Status == "running" {
		return CourseFitTaskView{}, Err("course_fit_active", "任务正在进行中", http.StatusConflict)
	}
	status := "queued"
	if err := a.Store.UpdateCourseFitTask(ctx, task.ID, sqlite.TextbookFitPatch{
		Status: &status, Error: ptrString(""), MergedCount: ptrInt(0), ResultJSON: ptrString("[]"),
		StartedAt: ptrTime(time.Time{}), FinishedAt: ptrTime(time.Time{}),
	}); err != nil {
		return CourseFitTaskView{}, err
	}
	a.wakeAIWorker()
	_ = a.Store.AddAudit(ctx, actor, "course_fit_retry", "course_fit_task", task.ID, "{}", time.Now().UTC())
	task.Status = status
	return courseFitTaskView(task), nil
}

// CancelCourseFitTask stops a queued or running run.
func (a *App) CancelCourseFitTask(ctx context.Context, id, actor string) error {
	id = strings.TrimSpace(id)
	ok, err := a.Store.CancelCourseFitTask(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return Err("course_fit_inactive", "任务不在进行中", http.StatusConflict)
	}
	return a.Store.AddAudit(ctx, actor, "course_fit_cancel", "course_fit_task", id, "{}", time.Now().UTC())
}

// runCourseFitTask asks the model which snapshot codes are the same course and
// folds each agreed set into one course group.
func (a *App) runCourseFitTask(ctx context.Context, task sqlite.CourseFitTask) {
	finish := func(status string, merged int, result string, errText string, prompts string) {
		finished := time.Now().UTC()
		patch := sqlite.TextbookFitPatch{
			Status: &status, MergedCount: &merged, ResultJSON: &result,
			Error: &errText, FinishedAt: &finished,
		}
		if prompts != "" {
			patch.PromptsJSON = &prompts
		}
		if err := a.Store.UpdateCourseFitTask(ctx, task.ID, patch); err != nil {
			a.Logger.Error("finish course fit task", "error", err, "task", task.ID)
		}
		if status == "succeeded" && merged > 0 {
			_ = a.Store.AddAudit(ctx, "auto", "course_fit_merge", "course_fit_task", task.ID,
				fmt.Sprintf(`{"scope":%q,"merged":%d}`, task.Scope, merged), finished)
			a.Logger.Info("grouped duplicate courses", "scope", task.Scope, "merged", merged)
		}
	}

	var snapshot []sqlite.CourseFitItem
	if err := json.Unmarshal([]byte(task.ItemsJSON), &snapshot); err != nil {
		finish("failed", 0, "[]", "课程快照无法解析", "")
		return
	}
	courses := make([]sqlite.Course, 0, len(snapshot))
	for _, item := range snapshot {
		course, err := a.Store.GetCourse(ctx, item.ID)
		if err != nil || fitCourseKey(course.Name) != task.Scope {
			continue
		}
		courses = append(courses, course)
	}
	if len(courses) < 2 {
		finish("succeeded", 0, "[]", "", "")
		return
	}
	sort.Slice(courses, func(i, j int) bool { return courses[i].Code < courses[j].Code })

	// Refresh contexts and books right before the call: uploads may have
	// arrived since the task was queued.
	codes := make([]string, 0, len(courses))
	for _, course := range courses {
		codes = append(codes, course.Code)
	}
	contexts, err := a.Store.ListCourseContexts(ctx, codes)
	if err != nil {
		finish("failed", 0, "[]", err.Error(), "")
		return
	}
	books, err := a.Store.ListTextbooksForCourses(ctx, codes)
	if err != nil {
		finish("failed", 0, "[]", err.Error(), "")
		return
	}
	rows := make([]ai.CourseFitRow, 0, len(courses))
	for index, course := range courses {
		item := a.courseFitItem(ctx, course, contexts, books)
		rows = append(rows, ai.CourseFitRow{
			Index: index, Code: course.Code, Name: course.Name,
			Contexts: item.Contexts, Books: item.Books,
		})
	}
	instruction, err := ai.BuildCourseFitPrompt(a.cfg().AICourseFitInstruction, rows)
	if err != nil {
		finish("failed", 0, "[]", err.Error(), "")
		return
	}
	content, prompts, err := a.completeFit(ctx, a.cfg().AICourseFitSystem, instruction, courseFitMaxTokens)
	if err != nil {
		finish("failed", 0, "[]", fitErrorText(err), prompts)
		return
	}
	groupIndexes, err := ai.ParseFitGroups(content, len(courses))
	if err != nil {
		finish("failed", 0, "[]", err.Error(), prompts)
		return
	}

	// A cancel during the model call wins over the answer.
	current, err := a.Store.GetCourseFitTask(ctx, task.ID)
	if err != nil || current.Status != "running" {
		return
	}

	type groupResult struct {
		Group   string   `json:"group"`
		Primary string   `json:"primary"`
		Codes   []string `json:"codes"`
	}
	results := make([]groupResult, 0, len(groupIndexes))
	grouped := 0
	for _, indexes := range groupIndexes {
		candidates := make([]sqlite.Course, 0, len(indexes))
		for _, index := range indexes {
			candidates = append(candidates, courses[index])
		}
		ordered, err := a.orderCourseFitCodes(ctx, candidates)
		if err != nil {
			a.Logger.Error("order course fit codes", "error", err, "task", task.ID)
			continue
		}
		if len(ordered) < 2 {
			continue
		}
		groupID, err := a.Store.GroupCourses(ctx, ordered, time.Now().UTC())
		if err != nil {
			a.Logger.Error("group courses", "error", err, "task", task.ID)
			continue
		}
		grouped += len(ordered) - 1
		results = append(results, groupResult{Group: groupID, Primary: ordered[0], Codes: ordered})
	}
	raw, _ := json.Marshal(results)
	finish("succeeded", grouped, string(raw), "", prompts)
}

// orderCourseFitCodes picks the primary code first: existing group primary,
// then the code with the most content, then a shorter/official-looking code.
func (a *App) orderCourseFitCodes(ctx context.Context, courses []sqlite.Course) ([]string, error) {
	type scored struct {
		code  string
		score int
	}
	primaries, err := a.Store.CourseGroupPrimaries(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]scored, 0, len(courses))
	for _, course := range courses {
		score := 0
		if primaries[course.Code] == course.Code {
			score += 1_000_000
		}
		textbooks, resources, banks, _, err := a.Store.CourseContentCounts(ctx, course.Code)
		if err != nil {
			return nil, err
		}
		score += (textbooks + resources + banks) * 1000
		if strings.HasPrefix(course.Code, "300") || strings.HasPrefix(course.Code, "101") {
			score += 100
		}
		score -= len(course.Code)
		items = append(items, scored{code: course.Code, score: score})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].code < items[j].code
	})
	codes := make([]string, 0, len(items))
	for _, item := range items {
		codes = append(codes, item.code)
	}
	return codes, nil
}

// codeChunks splits codes into bounded batches for IN (...) queries.
func codeChunks(codes []string, size int) [][]string {
	if size <= 0 {
		size = 400
	}
	chunks := make([][]string, 0, (len(codes)+size-1)/size)
	for start := 0; start < len(codes); start += size {
		end := start + size
		if end > len(codes) {
			end = len(codes)
		}
		chunks = append(chunks, codes[start:end])
	}
	return chunks
}

// RunCourseFitsNow processes the queued course fitting runs once, outside the
// AI window. It returns the number of queued runs and works in the background
// so the console request is not held open for the whole batch.
func (a *App) RunCourseFitsNow(ctx context.Context, actor string) (int, error) {
	if a.ai().model == nil {
		return 0, Err("ai_disabled", "AI 未启用", http.StatusServiceUnavailable)
	}
	if !a.courseFitRunning.CompareAndSwap(false, true) {
		return 0, Err("course_fit_running", "课程拟合正在执行", http.StatusConflict)
	}
	queued, err := a.Store.CountQueuedCourseFitTasks(ctx)
	if err != nil {
		a.courseFitRunning.Store(false)
		return 0, err
	}
	if queued == 0 {
		a.courseFitRunning.Store(false)
		return 0, nil
	}
	go func() {
		defer a.courseFitRunning.Store(false)
		runCtx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		processed := a.runCourseFitQueue(runCtx)
		a.Logger.Info("course fit exception run finished", "processed", processed)
		_ = a.Store.AddAudit(runCtx, actor, "course_fit_run", "course_fit_task", "",
			fmt.Sprintf(`{"processed":%d}`, processed), time.Now().UTC())
	}()
	return queued, nil
}

// runCourseFitQueue drains the queued runs and returns how many were handled.
func (a *App) runCourseFitQueue(ctx context.Context) int {
	processed := 0
	for {
		if ctx.Err() != nil {
			return processed
		}
		task, ok, err := a.Store.ClaimNextCourseFitTask(ctx)
		if err != nil {
			a.Logger.Error("claim course fit task", "error", err)
			return processed
		}
		if !ok {
			return processed
		}
		a.runCourseFitTask(ctx, task)
		processed++
	}
}

// completeFit calls the model for a fitting pass. Reasoning models can spend
// the whole token budget on hidden reasoning and return an empty answer, so an
// empty reply is retried once. Permanent API errors are not retried.
func (a *App) completeFit(ctx context.Context, system, instruction string, maxTokens int) (string, string, error) {
	state := a.ai()
	if state.model == nil {
		return "", "", errors.New("AI 未启用")
	}
	prompts := ""
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		content, calls, err := state.model.Complete(ctx, system, instruction, maxTokens)
		prompts = ai.AppendPromptCalls(prompts, calls)
		if err != nil {
			lastErr = err
			if ai.IsPermanentError(err) || ctx.Err() != nil {
				break
			}
			continue
		}
		if strings.TrimSpace(content) == "" {
			lastErr = errors.New("AI 返回为空")
			continue
		}
		return content, prompts, nil
	}
	if lastErr == nil {
		lastErr = errors.New("AI 未返回内容")
	}
	return "", prompts, lastErr
}
