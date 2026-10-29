package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// Textbook fit: the app uploads one row per (course, book). The same book used
// by several courses therefore shows up as several rows whose name is equal and
// whose tags (author/publisher/edition[/ISBN/price]) may differ. Once per AI
// window a small text-only call groups those rows so they can be merged into a
// single textbook with several course associations.

// DefaultFitSystem is the built-in system prompt for textbook de-duplication.
// It is the default for the console setting CONTROL_AI_PROMPT_FIT_SYSTEM.
const DefaultFitSystem = `你是教材去重助手。用户会给你一组教材记录，它们的名称相同，tags 里是用 / 分隔的作者、出版社、版次，可能还有 ISBN 和价格。请判断哪些记录描述的是同一本实体书。

判定规则：
1. 作者、出版社、版次一致才算同一本书。
2. ISBN、价格有无或不同不算差异；缺失的字段不算冲突。
3. 版次不同（第8版 vs 第9版）、上下册、不同卷次、同名但作者或出版社不同，都不是同一本书。
4. 名称和 tags 里的空格、全角半角标点差异不算差异。
5. 每条记录最多出现在一组里；不能确定的记录不要合并。

只输出一个 JSON 对象，不要输出 markdown 代码块或任何解释，格式：
{"groups":[[0,2],[1,3]]}

数组里只列出可以合并的组（每组至少两个序号），序号是记录里的 index；不同书的记录不必输出。`

// DefaultFitInstruction is the user message prefix. %s is replaced by the JSON
// record list; without a placeholder the list is appended.
const DefaultFitInstruction = `以下是同一名称下的教材记录（JSON），请判断哪些是同一本书，并按系统要求只输出 JSON：

%s`

// FitRow is one textbook record sent to the model.
type FitRow struct {
	Index   int      `json:"index"`
	Name    string   `json:"name"`
	Tags    string   `json:"tags"`
	Courses []string `json:"courses,omitempty"`
}

// BuildFitPrompt renders the user message for one candidate group.
func BuildFitPrompt(instruction string, rows []FitRow) (string, error) {
	payload, err := json.Marshal(rows)
	if err != nil {
		return "", err
	}
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		instruction = DefaultFitInstruction
	}
	if strings.Contains(instruction, "%s") {
		return strings.Replace(instruction, "%s", string(payload), 1), nil
	}
	return instruction + "\n\n" + string(payload), nil
}

// ParseFitGroups reads the model's JSON answer. Indices must be valid, unique
// and groups of one are dropped.
func ParseFitGroups(content string, rowCount int) ([][]int, error) {
	content = strings.TrimSpace(content)
	if strings.HasPrefix(content, "```") {
		if index := strings.Index(content, "\n"); index >= 0 {
			content = content[index+1:]
		}
		content = strings.TrimSuffix(strings.TrimSpace(content), "```")
	}
	start := strings.Index(content, "{")
	end := strings.LastIndex(content, "}")
	if start < 0 || end <= start {
		return nil, fmt.Errorf("拟合结果不是 JSON")
	}
	var parsed struct {
		Groups [][]int `json:"groups"`
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &parsed); err != nil {
		return nil, fmt.Errorf("解析拟合 JSON 失败: %w", err)
	}
	seen := make(map[int]bool, rowCount)
	groups := make([][]int, 0, len(parsed.Groups))
	for _, group := range parsed.Groups {
		inGroup := make(map[int]bool, len(group))
		unique := make([]int, 0, len(group))
		for _, index := range group {
			if index < 0 || index >= rowCount {
				return nil, fmt.Errorf("拟合结果里的序号 %d 超出范围", index)
			}
			if inGroup[index] {
				return nil, fmt.Errorf("拟合结果里的序号 %d 重复", index)
			}
			inGroup[index] = true
			unique = append(unique, index)
		}
		// A group of one decides nothing; ignore it before checking whether the
		// remaining groups overlap.
		if len(unique) < 2 {
			continue
		}
		for _, index := range unique {
			if seen[index] {
				return nil, fmt.Errorf("拟合结果里的序号 %d 出现在多个分组", index)
			}
			seen[index] = true
		}
		groups = append(groups, unique)
	}
	return groups, nil
}

// Complete runs one plain text exchange. Side tasks such as textbook fitting
// need a single short JSON answer, so there is no continuation loop.
func (m *Model) Complete(ctx context.Context, system, user string, maxTokens int) (string, []PromptCall, error) {
	if maxTokens <= 0 {
		maxTokens = 2048
	}
	messages := make([]openai.ChatCompletionMessage, 0, 2)
	if strings.TrimSpace(system) != "" {
		messages = append(messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleSystem, Content: system})
	}
	messages = append(messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: user})
	call := promptCall("fit", m.name, maxTokens, messages)
	calls := []PromptCall{call}
	resp, err := m.client.CreateChatCompletion(ctx, openai.ChatCompletionRequest{
		Model:     m.name,
		Messages:  messages,
		MaxTokens: maxTokens,
	})
	if err != nil {
		return "", calls, err
	}
	if len(resp.Choices) == 0 {
		return "", calls, fmt.Errorf("AI 未返回内容")
	}
	content := strings.TrimSpace(resp.Choices[0].Message.Content)
	calls[0].Messages = append(calls[0].Messages, PromptMessage{Role: "assistant", Content: content})
	return content, calls, nil
}

// Course fitting: the same course can appear under several course numbers,
// usually because different colleges/grades or duplicated 教务 records created
// their own entry. The model sees the uploaded grade/college contexts and the
// textbooks before deciding that two numbers are the same course.

// DefaultCourseFitSystem is the built-in system prompt for course fitting.
const DefaultCourseFitSystem = `你是高校课程去重助手。用户会给出课程名称相同的一组课程记录，每条包含课程号、使用该课程号的（学期 年级 学院）上下文，以及该课程号下的教材。

请判断哪些课程号描述的是同一门课：
1. 名称相同只是候选，先看学期/年级/学院上下文。
2. 同一学院、同一年级（同一学期的同一门课）出现多个课程号，基本就是同一门课（教务重复建号），即使没有教材也应合并。
3. 不同学院或不同年级的同名课程，要教材相同或高度相近、课程层次一致才合并；没有教材时不要跨学院/跨年级合并。
4. 同名但层次不同（A/B 班、专业班、上下册、课程内容不同）不要合并。
5. 有上下文且年级、学院一致时，缺少教材不构成拒绝理由。
6. 教材明显不同、且没有共同上下文的，不要合并。
7. 每条记录最多出现在一组里。

只输出一个 JSON 对象，不要输出 markdown 代码块或任何解释，格式：
{"groups":[[0,2],[1,3]]}

数组里只列出可以合并的组（每组至少两个序号），序号是记录里的 index；不能合并的记录不必输出。`

// DefaultCourseFitInstruction is the user message prefix. %s is replaced by
// the JSON course list; without a placeholder the list is appended.
const DefaultCourseFitInstruction = `以下是课程名称相同的一组课程记录（JSON），请按系统要求判断哪些课程号是同一门课，并只输出 JSON：

%s`

// CourseFitRow is one course record sent to the model.
type CourseFitRow struct {
	Index    int      `json:"index"`
	Code     string   `json:"code"`
	Name     string   `json:"name"`
	Contexts []string `json:"contexts,omitempty"`
	Books    []string `json:"books,omitempty"`
}

// BuildCourseFitPrompt renders the user message for one candidate group.
func BuildCourseFitPrompt(instruction string, rows []CourseFitRow) (string, error) {
	payload, err := json.Marshal(rows)
	if err != nil {
		return "", err
	}
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		instruction = DefaultCourseFitInstruction
	}
	if strings.Contains(instruction, "%s") {
		return strings.Replace(instruction, "%s", string(payload), 1), nil
	}
	return instruction + "\n\n" + string(payload), nil
}
