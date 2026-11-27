package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

type chatReply struct {
	content string
	finish  string
	status  int
}

func newChatServer(t *testing.T, replies ...chatReply) (*httptest.Server, *[]string) {
	t.Helper()
	requests := &[]string{}
	index := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		*requests = append(*requests, string(raw))
		reply := chatReply{content: "ok", finish: "stop"}
		if index < len(replies) {
			reply = replies[index]
		}
		index++
		if reply.status != 0 && reply.status >= 300 {
			w.WriteHeader(reply.status)
			_, _ = w.Write([]byte(`{"error":{"message":"denied","type":"invalid_request_error"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chat", "object": "chat.completion", "created": 1, "model": "m",
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": reply.content},
				"finish_reason": reply.finish,
			}},
		})
	}))
	t.Cleanup(server.Close)
	return server, requests
}

func newModelForTest(t *testing.T, baseURL string) *Model {
	t.Helper()
	model, err := NewModel(ModelOptions{APIKey: "test-key", BaseURL: baseURL})
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func TestPrecheckParsesVerdictAndRecordsPromptCalls(t *testing.T) {
	server, requests := newChatServer(t, chatReply{content: "```json\n{\"solvable\":true,\"reason\":\"ok\",\"subject\":\"数学\",\"question_count\":20}\n```"})
	model := newModelForTest(t, server.URL+"/v1")
	parts := []openai.ChatMessagePart{{Type: openai.ChatMessagePartTypeText, Text: "第一页"}, {Type: openai.ChatMessagePartTypeImageURL}}
	verdict, content, calls, err := model.Precheck(context.Background(), parts)
	if err != nil {
		t.Fatal(err)
	}
	if !verdict.Solvable || verdict.Subject != "数学" || verdict.QuestionCount != 20 || !strings.Contains(content, "solvable") {
		t.Fatalf("verdict = %+v content=%q", verdict, content)
	}
	if len(calls) != 1 || calls[0].Kind != "precheck" || calls[0].Messages[0].Content != DefaultPrecheckSystem {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].Messages[1].Content != "第一页[图片]" {
		t.Fatalf("image marker = %q", calls[0].Messages[1].Content)
	}
	if len(calls[0].Messages) != 3 || calls[0].Messages[2].Role != "assistant" {
		t.Fatalf("prompt call should record the answer: %+v", calls[0].Messages)
	}
	if len(*requests) != 1 {
		t.Fatalf("requests = %v", *requests)
	}
}

func TestAnalyzeContinuesTruncatedAnswers(t *testing.T) {
	server, requests := newChatServer(t,
		chatReply{content: "第一部分", finish: "length"},
		chatReply{content: "第二部分", finish: "stop"},
	)
	model := newModelForTest(t, server.URL+"/v1")
	history := []Message{{Role: "assistant", Text: "历史回答"}, {Role: "user", Text: "历史提问"}}
	output, calls, err := model.Analyze(context.Background(), history, []openai.ChatMessagePart{{Type: openai.ChatMessagePartTypeText, Text: "试卷"}})
	if err != nil {
		t.Fatal(err)
	}
	if output != "第一部分第二部分" {
		t.Fatalf("output = %q", output)
	}
	if len(calls) != 2 || calls[0].Kind != "analyze" || calls[1].Kind != "continue" {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].Messages[1].Role != "assistant" || calls[0].Messages[2].Role != "user" {
		t.Fatalf("history roles = %+v", calls[0].Messages)
	}
	if len(*requests) != 2 {
		t.Fatalf("requests = %v", *requests)
	}
}

func TestAnalyzeGivesUpAfterMaxContinues(t *testing.T) {
	replies := make([]chatReply, maxAnalysisContinues)
	for i := range replies {
		replies[i] = chatReply{content: "片段", finish: "length"}
	}
	server, _ := newChatServer(t, replies...)
	_, calls, err := newModelForTest(t, server.URL+"/v1").Analyze(context.Background(), nil, nil)
	if err != ErrResponseTruncated {
		t.Fatalf("error = %v", err)
	}
	if len(calls) != maxAnalysisContinues {
		t.Fatalf("calls = %d", len(calls))
	}
}
