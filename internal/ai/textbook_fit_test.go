package ai

import (
	"testing"
)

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
