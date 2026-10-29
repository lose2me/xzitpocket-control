package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"xzitpocket-control/internal/ai"
	"xzitpocket-control/internal/store/sqlite"
)

// TestCourseFittingGroupsSameCourse covers upload contexts, the model grouping
// and the aggregations: one course row, content visible from either code.
func TestCourseFittingGroupsSameCourse(t *testing.T) {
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
		var rows []ai.CourseFitRow
		for _, message := range request.Messages {
			if message.Role == "user" {
				if err := json.Unmarshal([]byte(message.Content), &rows); err != nil {
					t.Errorf("user content is not the row list: %v", err)
				}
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
	a.aiWake = make(chan struct{}, 1)
	cfg := a.cfg()
	cfg.AICourseFitEnabled = true
	cfg.AICourseFitInstruction = "%s"
	a.SetConfigForTesting(cfg)

	p := SessionPrincipal{User: sqlite.User{ID: "usr-upload"}}
	if _, err := a.UploadCourses(ctx, p, CourseUploadInput{
		Term: "2025-2026-1", Grade: "大一上", College: "机电工程学院",
		Items: []CourseUploadItem{
			{Code: "3007B0003", Name: "高等数学", Books: []CourseBookInput{{Name: "高等数学（上）", Tags: "同济/高教/第8版"}}},
			{Code: "4DFD4702ED9CB4CEE0630100007FCB27", Name: "高等数学", Books: []CourseBookInput{{Name: "高等数学（上）", Tags: "同济/高教/第8版/ISBN"}}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	contexts, err := store.ListCourseContexts(ctx, []string{"3007B0003", "4DFD4702ED9CB4CEE0630100007FCB27"})
	if err != nil || len(contexts["3007B0003"]) != 1 || contexts["3007B0003"][0].Grade != "大一上" || contexts["3007B0003"][0].College != "机电工程学院" {
		t.Fatalf("contexts = %#v err=%v", contexts, err)
	}

	now := time.Now().UTC()
	resource, err := store.CreateResource(ctx, sqlite.ResourceInput{Name: "期末试卷.pdf", CourseCode: "4DFD4702ED9CB4CEE0630100007FCB27"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetResourcePdfKey(ctx, resource.ID, "resources/res-1/original.pdf", now); err != nil {
		t.Fatal(err)
	}
	textbook, err := store.CreateTextbook(ctx, sqlite.TextbookInput{Name: "高等数学（下）", Tags: "同济/高教/第8版", CourseCodes: []string{"3007B0003"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetTextbookPdfKey(ctx, textbook.ID, "textbooks/tbx-1/original.pdf", now); err != nil {
		t.Fatal(err)
	}

	queued, err := a.scanCourseFits(ctx, "test", false)
	if err != nil || queued != 1 {
		t.Fatalf("scan queued = %d err = %v", queued, err)
	}
	if again, err := a.scanCourseFits(ctx, "test", false); err != nil || again != 0 {
		t.Fatalf("a second scan must not re-queue: %d err=%v", again, err)
	}
	if processed := a.runCourseFitQueue(ctx); processed != 1 {
		t.Fatalf("queue drain processed %d tasks", processed)
	}
	tasks, total, err := store.ListCourseFitTasks(ctx, 10, 0, "")
	if err != nil || total != 1 {
		t.Fatalf("tasks = %#v total=%d err=%v", tasks, total, err)
	}
	task := tasks[0]
	final, err := store.GetCourseFitTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != "succeeded" || final.MergedCount != 1 || final.PromptsJSON == "" {
		t.Fatalf("task after run = %+v", final)
	}
	view, err := a.GetCourseFitTaskForAdmin(ctx, task.ID)
	if err != nil || view.Name != "高等数学" || view.Scope == "" {
		t.Fatalf("task view = %#v err=%v", view, err)
	}
	groups, err := store.ListCourseGroups(ctx)
	if err != nil || len(groups) != 1 || len(groups[0].Codes) != 2 {
		t.Fatalf("groups = %#v err=%v", groups, err)
	}

	views, total, err := a.ListCoursesForAdmin(ctx, 50, 0, "", "", "")
	if err != nil || total != 1 || len(views) != 1 {
		t.Fatalf("admin courses = %#v total=%d err=%v", views, total, err)
	}
	if len(views[0].Codes) != 2 || len(views[0].Contexts) != 1 {
		t.Fatalf("admin course view = %#v", views[0])
	}

	// Content of either code is visible from the other one.
	secondary := "4DFD4702ED9CB4CEE0630100007FCB27"
	resources, total, _, err := a.ListCourseResourcesForUser(ctx, secondary)
	if err != nil || total != 1 || len(resources) != 1 {
		t.Fatalf("resources = %#v total=%d err=%v", resources, total, err)
	}
	textbooks, total, _, err := a.ListCourseTextbooksForUser(ctx, "3007B0003")
	if err != nil || total != 3 || len(textbooks) != 3 {
		t.Fatalf("textbooks = %#v total=%d err=%v", textbooks, total, err)
	}
	ids := map[string]bool{}
	for _, book := range textbooks {
		ids[book.ID] = true
	}
	if len(ids) != 3 {
		t.Fatalf("textbooks were duplicated across group codes: %#v", textbooks)
	}

	appCourses, err := a.ListResourceCourses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got ResourceCourseView
	for _, course := range appCourses {
		if course.Code != "" {
			got = course
		}
	}
	if got.TextbookCount != 1 || got.ResourceCount != 1 {
		t.Fatalf("app course aggregation = %#v", appCourses)
	}
}
