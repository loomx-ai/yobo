package dingtalk

import (
	"encoding/json"
	"os"
	"testing"
)

func TestDingTalkHistoryPreservesOriginalMentionPosition(t *testing.T) {
	raw, err := os.ReadFile("testdata/mentions.json")
	if err != nil {
		t.Fatal(err)
	}
	var text struct{ Original, Removed, GroupMember string }
	if err := json.Unmarshal(raw, &text); err != nil {
		t.Fatal(err)
	}
	p := Receipt{OriginalMentionText: text.Original}
	if got := MentionText(text.Removed, &p, nil, text.GroupMember); got != text.Original {
		t.Fatalf("history lost the original mention name or position: %q", got)
	}
}
