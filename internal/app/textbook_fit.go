package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"xzitpocket-control/internal/ai"
	"xzitpocket-control/internal/store/sqlite"
)

// Textbook fitting: the app uploads one row per (course, book), so the same
// book used by several courses appears as several rows with an equal name and
// almost equal tags. Once per AI window the model groups those rows and they
// are merged into a single textbook with several course associations.

const (
	textbookFitScanBatch = 20
	textbookFitMaxTokens = 8192
)

// TextbookFitTaskView is one administrator-facing fitting run.
type TextbookFitTaskView struct {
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

// fitTitleKey normalizes a textbook title for candidate grouping. Spacing and
// full-width punctuation differ between uploads of the same book.
func fitTitleKey(name string) string {
	replacer := strings.NewReplacer(
		" ", "", "\t", "", "\u3000", "",
		"（", "(", "）", ")", "，", ",", "、", ",", "：", ":", "；", ";",
	)
	return strings.ToLower(replacer.Replace(strings.TrimSpace(name)))
}

// fitFingerprint identifies the content of one candidate group. A group whose
// fingerprint was already processed is not sent to the model again.
func fitFingerprint(items []sqlite.TextbookFitItem) string {
	lines := make([]string, 0, len(items))
	for _, item := range items {
		lines = append(lines, item.ID+"\x00"+item.Name+"\x00"+item.Tags)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func fitItemPayload(items []sqlite.TextbookFitItem) string {
	raw, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

// scanTextbookFits groups active textbooks by normalized name and queues the
// same-name groups whose content changed since their last run.
func (a *App) scanTextbookFits(ctx context.Context, actor string, force bool) (int, error) {
	if a.ai().model == nil || !force && !a.cfg().AIFitEnabled {
		return 0, nil
	}
	books, err := a.Store.ListAllTextbooks(ctx)
	if err != nil {
		return 0, err
	}
	groups := make(map[string][]sqlite.Textbook)
	for _, book := range books {
		key := fitTitleKey(book.Name)
		if key == "" {
			continue
		}
		groups[key] = append(groups[key], book)
	}
	keys := make([]string, 0, len(groups))
	for key, group := range groups {
		if len(group) >= 2 {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	now := time.Now().UTC()
	created := 0
	for _, key := range keys {
		group := groups[key]
		sort.Slice(group, func(i, j int) bool { return group[i].ID < group[j].ID })
		items := make([]sqlite.TextbookFitItem, 0, len(group))
		for _, book := range group {
			items = append(items, sqlite.TextbookFitItem{ID: book.ID, Name: book.Name, Tags: book.Tags, CourseCodes: book.CourseCodes})
		}
		_, isNew, err := a.Store.CreateTextbookFitTask(ctx, key, fitFingerprint(items), fitItemPayload(items), len(items), actor, now)
		if err != nil {
			a.Logger.Warn("queue textbook fit task", "error", err, "scope", key)
			continue
		}
		if !isNew {
			continue
		}
		created++
		if created >= textbookFitScanBatch {
			break
		}
	}
	if created > 0 {
		a.wakeAIWorker()
	}
	return created, nil
}

// EnqueueTextbookFits runs a scan on demand (the console's 立即扫描 button).
// Runs still execute inside the AI window.
func (a *App) EnqueueTextbookFits(ctx context.Context, actor string) (int, error) {
	if a.ai().model == nil {
		return 0, Err("ai_disabled", "AI 未启用", http.StatusServiceUnavailable)
	}
	created, err := a.scanTextbookFits(ctx, actor, true)
	if err != nil {
		return 0, err
	}
	if created > 0 {
		_ = a.Store.AddAudit(ctx, actor, "textbook_fit_scan", "textbook_fit_task", "",
			fmt.Sprintf(`{"queued":%d}`, created), time.Now().UTC())
	}
	return created, nil
}

func textbookFitTaskView(task sqlite.TextbookFitTask) TextbookFitTaskView {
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
	return TextbookFitTaskView{
		ID: task.ID, Name: fitTaskName(task.ItemsJSON), Scope: task.Scope, Status: task.Status,
		ItemCount: task.ItemCount, MergedCount: task.MergedCount,
		Error: task.Error, Model: task.Model, Prompts: task.PromptsJSON, Result: task.ResultJSON,
		CreatedAt: task.CreatedAt.Format(time.RFC3339), UpdatedAt: task.UpdatedAt.Format(time.RFC3339),
		Elapsed: elapsed,
	}
}

// ListTextbookFitTasksForAdmin pages through fitting history.
func (a *App) ListTextbookFitTasksForAdmin(ctx context.Context, search string, limit, offset int) ([]TextbookFitTaskView, int, error) {
	items, total, err := a.Store.ListTextbookFitTasks(ctx, limit, offset, search)
	if err != nil {
		return nil, 0, err
	}
	views := make([]TextbookFitTaskView, 0, len(items))
	for _, item := range items {
		views = append(views, textbookFitTaskView(item))
	}
	return views, total, nil
}

// GetTextbookFitTaskForAdmin returns one run including its prompt log.
func (a *App) GetTextbookFitTaskForAdmin(ctx context.Context, id string) (TextbookFitTaskView, error) {
	task, err := a.Store.GetTextbookFitTask(ctx, strings.TrimSpace(id))
	if err != nil {
		return TextbookFitTaskView{}, ErrNotFound
	}
	return textbookFitTaskView(task), nil
}

// RetryTextbookFitTask puts a finished run back in the queue.
func (a *App) RetryTextbookFitTask(ctx context.Context, id, actor string) (TextbookFitTaskView, error) {
	task, err := a.Store.GetTextbookFitTask(ctx, strings.TrimSpace(id))
	if err != nil {
		return TextbookFitTaskView{}, ErrNotFound
	}
	if task.Status == "queued" || task.Status == "running" {
		return TextbookFitTaskView{}, Err("textbook_fit_active", "任务正在进行中", http.StatusConflict)
	}
	status := "queued"
	if err := a.Store.UpdateTextbookFitTask(ctx, task.ID, sqlite.TextbookFitPatch{
		Status: &status, Error: ptrString(""), MergedCount: ptrInt(0), ResultJSON: ptrString("[]"),
		StartedAt: ptrTime(time.Time{}), FinishedAt: ptrTime(time.Time{}),
	}); err != nil {
		return TextbookFitTaskView{}, err
	}
	a.wakeAIWorker()
	_ = a.Store.AddAudit(ctx, actor, "textbook_fit_retry", "textbook_fit_task", task.ID, "{}", time.Now().UTC())
	task.Status = status
	return textbookFitTaskView(task), nil
}

// CancelTextbookFitTask stops a queued or running run.
func (a *App) CancelTextbookFitTask(ctx context.Context, id, actor string) error {
	id = strings.TrimSpace(id)
	ok, err := a.Store.CancelTextbookFitTask(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return Err("textbook_fit_inactive", "任务不在进行中", http.StatusConflict)
	}
	return a.Store.AddAudit(ctx, actor, "textbook_fit_cancel", "textbook_fit_task", id, "{}", time.Now().UTC())
}

// runTextbookFitTask asks the model which snapshot rows are the same book and
// merges each agreed group.
func (a *App) runTextbookFitTask(ctx context.Context, task sqlite.TextbookFitTask) {
	finish := func(status string, merged int, result string, errText string, prompts string) {
		finished := time.Now().UTC()
		patch := sqlite.TextbookFitPatch{
			Status: &status, MergedCount: &merged, ResultJSON: &result,
			Error: &errText, FinishedAt: &finished,
		}
		if prompts != "" {
			patch.PromptsJSON = &prompts
		}
		if err := a.Store.UpdateTextbookFitTask(ctx, task.ID, patch); err != nil {
			a.Logger.Error("finish textbook fit task", "error", err, "task", task.ID)
		}
		if status == "succeeded" && merged > 0 {
			_ = a.Store.AddAudit(ctx, "auto", "textbook_fit_merge", "textbook_fit_task", task.ID,
				fmt.Sprintf(`{"scope":%q,"merged":%d}`, task.Scope, merged), finished)
			a.Logger.Info("merged duplicate textbooks", "scope", task.Scope, "merged", merged)
		}
	}

	var snapshot []sqlite.TextbookFitItem
	if err := json.Unmarshal([]byte(task.ItemsJSON), &snapshot); err != nil {
		finish("failed", 0, "[]", "教材快照无法解析", "")
		return
	}
	books := make([]sqlite.Textbook, 0, len(snapshot))
	for _, item := range snapshot {
		book, err := a.Store.GetTextbook(ctx, item.ID)
		if err != nil || !book.ArchivedAt.IsZero() || fitTitleKey(book.Name) != task.Scope {
			continue
		}
		books = append(books, book)
	}
	if len(books) < 2 {
		finish("succeeded", 0, "[]", "", "")
		return
	}
	sort.Slice(books, func(i, j int) bool { return books[i].ID < books[j].ID })

	rows := make([]ai.FitRow, 0, len(books))
	for index, book := range books {
		rows = append(rows, ai.FitRow{Index: index, Name: book.Name, Tags: book.Tags, Courses: book.CourseCodes})
	}
	instruction, err := ai.BuildFitPrompt(a.cfg().AIFitInstruction, rows)
	if err != nil {
		finish("failed", 0, "[]", err.Error(), "")
		return
	}
	content, prompts, err := a.completeFit(ctx, a.cfg().AIFitSystem, instruction, textbookFitMaxTokens)
	if err != nil {
		finish("failed", 0, "[]", fitErrorText(err), prompts)
		return
	}
	groups, err := ai.ParseFitGroups(content, len(books))
	if err != nil {
		finish("failed", 0, "[]", err.Error(), prompts)
		return
	}

	// A cancel during the model call wins over the answer.
	current, err := a.Store.GetTextbookFitTask(ctx, task.ID)
	if err != nil || current.Status != "running" {
		return
	}

	type mergeResult struct {
		Keep    string   `json:"keep"`
		Name    string   `json:"name"`
		Merged  []string `json:"merged"`
		Skipped []string `json:"skipped,omitempty"`
	}
	results := make([]mergeResult, 0, len(groups))
	mergedTotal := 0
	for _, group := range groups {
		if !fitTagsCompatible(books, group) {
			a.Logger.Warn("ignoring textbook fit group with conflicting author/publisher", "scope", task.Scope)
			continue
		}
		keep := pickFitCanonical(books, group)
		sources := make([]string, 0, len(group)-1)
		for _, index := range group {
			if books[index].ID != books[keep].ID {
				sources = append(sources, books[index].ID)
			}
		}
		skipped, err := a.Store.MergeTextbooks(ctx, books[keep].ID, sources, time.Now().UTC())
		if err != nil {
			a.Logger.Error("merge textbooks", "error", err, "task", task.ID)
			continue
		}
		merged := len(sources) - len(skipped)
		if merged <= 0 {
			continue
		}
		mergedTotal += merged
		results = append(results, mergeResult{Keep: books[keep].ID, Name: books[keep].Name, Merged: sources, Skipped: skipped})
	}
	raw, _ := json.Marshal(results)
	finish("succeeded", mergedTotal, string(raw), "", prompts)
}

// pickFitCanonical prefers the row that already holds a PDF, then a cover, then
// the richest tags, then the oldest row. The survivor keeps its name/tags.
func pickFitCanonical(books []sqlite.Textbook, group []int) int {
	best := group[0]
	for _, index := range group[1:] {
		if fitRowBetter(books[index], books[best]) {
			best = index
		}
	}
	return best
}

func fitRowBetter(candidate, current sqlite.Textbook) bool {
	if (candidate.PdfKey != "") != (current.PdfKey != "") {
		return candidate.PdfKey != ""
	}
	if (candidate.CoverKey != "") != (current.CoverKey != "") {
		return candidate.CoverKey != ""
	}
	if len(candidate.Tags) != len(current.Tags) {
		return len(candidate.Tags) > len(current.Tags)
	}
	if !candidate.CreatedAt.Equal(current.CreatedAt) {
		return candidate.CreatedAt.Before(current.CreatedAt)
	}
	return candidate.ID < current.ID
}

func fitErrorText(err error) string {
	if err == nil {
		return ""
	}
	text := strings.TrimSpace(err.Error())
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}

func ptrString(value string) *string { return &value }
func ptrInt(value int) *int          { return &value }
func ptrTime(value time.Time) *time.Time {
	return &value
}

// fitTagsCompatible is the deterministic safety net around the model: a merge
// is refused when the records carry different authors or publishers. Empty
// tags stay compatible because the information is simply missing.
func fitTagsCompatible(books []sqlite.Textbook, group []int) bool {
	normalize := func(value string) string {
		return strings.ToLower(strings.NewReplacer(" ", "", "\t", "", "\u3000", "", "、", "", ",", "", "，", "", "；", "", ";", "").Replace(value))
	}
	tagsOf := func(book sqlite.Textbook) (string, string) {
		parts := strings.Split(book.Tags, "/")
		author, publisher := "", ""
		if len(parts) > 0 {
			author = normalize(parts[0])
		}
		if len(parts) > 1 {
			publisher = normalize(parts[1])
		}
		return author, publisher
	}
	firstAuthor, firstPublisher := tagsOf(books[group[0]])
	for _, index := range group[1:] {
		author, publisher := tagsOf(books[index])
		if firstAuthor != "" && author != "" && firstAuthor != author {
			return false
		}
		if firstPublisher != "" && publisher != "" && firstPublisher != publisher {
			return false
		}
	}
	return true
}

// fitTaskName returns the first record's display name, so the console can show
// the original spelling instead of the normalized scope key.
func fitTaskName(itemsJSON string) string {
	var items []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(itemsJSON), &items); err != nil {
		return ""
	}
	for _, item := range items {
		if name := strings.TrimSpace(item.Name); name != "" {
			return name
		}
	}
	return ""
}
