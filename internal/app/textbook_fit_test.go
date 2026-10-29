package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"xzitpocket-control/internal/ai"
	"xzitpocket-control/internal/store/sqlite"
)

// TestTextbookFittingMergesSameBook runs the full path: scan groups same-name
// rows, the model picks the two records of the same book and the merge leaves a
// single textbook with both course associations.
func TestTextbookFittingMergesSameBook(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		var rows []ai.FitRow
		for _, message := range request.Messages {
			if message.Role == "user" {
				if err := json.Unmarshal([]byte(message.Content), &rows); err != nil {
					t.Errorf("user content is not the row list: %v", err)
				}
			}
		}
		group := make([]int, 0, 2)
		for _, row := range rows {
			if strings.Contains(row.Tags, "南京大学出版社") {
				group = append(group, row.Index)
			}
		}
		raw, _ := json.Marshal(map[string]any{"groups": [][]int{group}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatResponse(string(raw), "stop")))
	}
	server := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)
	model, err := ai.NewModel(ai.ModelOptions{APIKey: "test-key", BaseURL: server.URL + "/v1", Name: "deepseek-flash"})
	if err != nil {
		t.Fatal(err)
	}

	a, store := newCourseApp(t)
	ctx := context.Background()
	a.aiState.Store(&aiRuntime{model: model, windows: []ai.Window{{Start: 0, End: 1440}}, location: time.UTC})
	a.aiWake = make(chan struct{}, 1)
	cfg := a.cfg()
	cfg.AIFitEnabled = true
	cfg.AIFitSystem = "去重"
	cfg.AIFitInstruction = "%s"
	a.SetConfigForTesting(cfg)

	now := time.Now().UTC()
	create := func(name, tags, course string) sqlite.Textbook {
		t.Helper()
		book, err := store.CreateTextbook(ctx, sqlite.TextbookInput{Name: name, Tags: tags, CourseCodes: []string{course}}, now)
		if err != nil {
			t.Fatal(err)
		}
		return book
	}
	first := create("军事理论教程", "张政文 陆华/南京大学出版社/第9版", "C1")
	second := create("军事理论 教程", "张政文 陆华/南京大学出版社/第9版/9787305236051/39.80", "C2")
	otherBook := create("军事理论教程", "李四/其他出版社/第1版", "C3")
	create("数学分析", "李佳/高教/第3版", "C4")

	queued, err := a.scanTextbookFits(ctx, "test", false)
	if err != nil || queued != 1 {
		t.Fatalf("scan queued = %d err = %v", queued, err)
	}
	if again, err := a.scanTextbookFits(ctx, "test", false); err != nil || again != 0 {
		t.Fatalf("a second scan must not re-queue: %d err=%v", again, err)
	}
	task, ok, err := store.ClaimNextTextbookFitTask(ctx)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	a.runTextbookFitTask(ctx, task)

	final, err := store.GetTextbookFitTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != "succeeded" || final.MergedCount != 1 || final.PromptsJSON == "" || final.FinishedAt.IsZero() {
		t.Fatalf("task after run = %+v", final)
	}
	if view, err := a.GetTextbookFitTaskForAdmin(ctx, task.ID); err != nil || view.Name != "军事理论教程" {
		t.Fatalf("task view = %#v err=%v", view, err)
	}
	books, err := store.ListTextbooks(ctx, 50, 0, "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	titles := 0
	for _, book := range books {
		if strings.HasPrefix(book.Name, "军事理论") {
			titles++
		}
	}
	if titles != 2 || len(books) != 3 {
		t.Fatalf("rows after merge = %d military, %d total (%#v)", titles, len(books), books)
	}
	var merged sqlite.Textbook
	for _, book := range books {
		if strings.Contains(book.Tags, "南京大学出版社") {
			merged = book
		}
	}
	if merged.ID == "" || len(merged.CourseCodes) != 2 {
		t.Fatalf("merged row = %#v", merged)
	}
	codes := map[string]bool{}
	for _, code := range merged.CourseCodes {
		codes[code] = true
	}
	if !codes["C1"] || !codes["C2"] {
		t.Fatalf("merged courses = %#v", merged.CourseCodes)
	}
	if merged.ID != first.ID && merged.ID != second.ID {
		t.Fatalf("unexpected survivor %q", merged.ID)
	}
	if _, err := store.GetTextbook(ctx, otherBook.ID); err != nil {
		t.Fatalf("the different-author book must survive: %v", err)
	}
}

func TestFitTitleKeyNormalizesSpacingAndPunctuation(t *testing.T) {
	if fitTitleKey("军事理论 教程") != fitTitleKey("军事理论教程") {
		t.Fatal("spaces must be ignored")
	}
	if fitTitleKey("军事理论教程（第9版）") != fitTitleKey("军事理论教程(第9版)") {
		t.Fatal("full-width and half-width brackets must normalize to the same key")
	}
	if fitTitleKey("Military  Theory") != fitTitleKey("military theory") {
		t.Fatal("case and spacing must be ignored")
	}
}

// TestTextbookFittingRejectsConflictingAuthor covers the deterministic guard:
// even if the model groups two different books that share a title, a mismatch
// in author or publisher keeps them apart.
func TestTextbookFittingRejectsConflictingAuthor(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		var rows []ai.FitRow
		for _, message := range request.Messages {
			if message.Role == "user" {
				_ = json.Unmarshal([]byte(message.Content), &rows)
			}
		}
		all := make([]int, 0, len(rows))
		for _, row := range rows {
			all = append(all, row.Index)
		}
		raw, _ := json.Marshal(map[string]any{"groups": [][]int{all}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatResponse(string(raw), "stop")))
	}
	server := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)
	model, err := ai.NewModel(ai.ModelOptions{APIKey: "test-key", BaseURL: server.URL + "/v1", Name: "deepseek-flash"})
	if err != nil {
		t.Fatal(err)
	}

	a, store := newCourseApp(t)
	ctx := context.Background()
	a.aiState.Store(&aiRuntime{model: model, windows: []ai.Window{{Start: 0, End: 1440}}, location: time.UTC})
	cfg := a.cfg()
	cfg.AIFitEnabled = true
	cfg.AIFitInstruction = "%s"
	a.SetConfigForTesting(cfg)
	now := time.Now().UTC()
	for _, in := range []struct{ tags, code string }{
		{"张政文 陆华/南京大学出版社/第9版", "C1"},
		{"李四/其他出版社/第1版", "C2"},
		{"王五/第三出版社/第2版", "C3"},
	} {
		if _, err := store.CreateTextbook(ctx, sqlite.TextbookInput{Name: "工程伦理", Tags: in.tags, CourseCodes: []string{in.code}}, now); err != nil {
			t.Fatal(err)
		}
	}
	if queued, err := a.scanTextbookFits(ctx, "test", false); err != nil || queued != 1 {
		t.Fatalf("scan queued = %d err=%v", queued, err)
	}
	task, ok, err := store.ClaimNextTextbookFitTask(ctx)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	a.runTextbookFitTask(ctx, task)
	final, err := store.GetTextbookFitTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != "succeeded" || final.MergedCount != 0 {
		t.Fatalf("task = %+v", final)
	}
	books, err := store.ListTextbooks(ctx, 50, 0, "工程伦理", "", "", false)
	if err != nil || len(books) != 3 {
		t.Fatalf("books = %#v err=%v", books, err)
	}
}
