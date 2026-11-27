package app

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"xzitpocket-control/internal/store/sqlite"
)

func TestStartAIAnalysisProcessesQueuedTask(t *testing.T) {
	handler := modelHandler(true, "完整试卷", 200, chatResponse("<!-- BASIC -->\n### 第 1 题\n\n**答案：** B\n\n<!-- MORE -->\n### 第 1 题\n\n**考点：** 导数", "stop"))
	p := newAIPipeline(t, handler)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		p.app.StartAIAnalysis(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	deadline := time.Now().Add(40 * time.Second)
	for {
		final, err := p.store.GetAITask(context.Background(), p.task.ID)
		if err == nil && final.Status == "succeeded" {
			if final.OutputKey == "" || final.Markdown == "" {
				t.Fatalf("worker output = %+v", final)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker did not finish the task: %+v %v", final, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("StartAIAnalysis did not stop")
	}

	// The auto-scan queues papers that have no task yet.
	now := time.Now().UTC()
	extra, err := p.store.CreateResource(context.Background(), sqlite.ResourceInput{Name: "自动.pdf", CourseCode: "C1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.store.SetResourcePdfKey(context.Background(), extra.ID, "published/papers/auto.pdf", now); err != nil {
		t.Fatal(err)
	}
	tasks, _, err := p.app.ListAITasksForAdmin(context.Background(), "", "", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) == 0 {
		t.Fatal("expected the completed task to be listed")
	}
}

func TestPrecheckRetryStopsWhenCancelled(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(readBody(r), "试卷识别助手") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"provider down","type":"server_error"}}`))
			return
		}
		_, _ = w.Write([]byte(chatResponse("x", "stop")))
	}
	p := newAIPipeline(t, handler)
	p.app.Cfg.AIMaxAttempts = 3
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	p.app.runAITask(ctx, p.claimed)
	final := p.final(t)
	if final.Status != "paused" || !strings.Contains(final.Error, "等待下一个解析时间窗") {
		t.Fatalf("cancelled retry = %s %q", final.Status, final.Error)
	}
	if final.PromptsJSON == "" {
		t.Fatal("failed precheck prompts should be stored")
	}
}

func readBody(r *http.Request) string {
	raw := make([]byte, 4096)
	n, _ := r.Body.Read(raw)
	return string(raw[:n])
}
