package ai

import (
	"strings"
	"testing"
)

func TestBuildFitPromptReplacesPlaceholder(t *testing.T) {
	rows := []FitRow{{Index: 0, Name: "军事理论教程", Tags: "张政文 陆华/南京大学出版社/第9版"}}
	prompt, err := BuildFitPrompt("请判断：%s", rows)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, `"name":"军事理论教程"`) || strings.Contains(prompt, "%s") {
		t.Fatalf("prompt = %q", prompt)
	}
	appended, err := BuildFitPrompt("", rows)
	if err != nil || !strings.Contains(appended, `"tags":"张政文`) {
		t.Fatalf("appended prompt = %q err=%v", appended, err)
	}
}

func TestParseFitGroups(t *testing.T) {
	content := "```json\n{\"groups\":[[0,2],[1]]}\n```"
	groups, err := ParseFitGroups(content, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || len(groups[0]) != 2 || groups[0][0] != 0 || groups[0][1] != 2 {
		t.Fatalf("groups = %#v", groups)
	}

	if _, err := ParseFitGroups(`{"groups":[[0,9]]}`, 3); err == nil {
		t.Fatal("out-of-range index must fail")
	}
	if _, err := ParseFitGroups(`{"groups":[[0,0]]}`, 3); err == nil {
		t.Fatal("duplicate index must fail")
	}
	if _, err := ParseFitGroups(`{"groups":[[0,1],[1,2]]}`, 3); err == nil {
		t.Fatal("an index in two groups must fail")
	}
	if _, err := ParseFitGroups("no json here", 2); err == nil {
		t.Fatal("non-JSON answer must fail")
	}
	if groups, err := ParseFitGroups(`{"groups":[[0],[1]]}`, 2); err != nil || len(groups) != 0 {
		t.Fatalf("single-row groups must be dropped: %#v %v", groups, err)
	}
}
