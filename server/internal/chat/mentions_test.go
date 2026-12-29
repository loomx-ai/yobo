package chat

import (
	_ "embed"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"yobo/server/internal/bots"
)

func TestResolveMention(t *testing.T) {
	candidates := []bots.Bot{{ID: "self", Name: "Yobo"}, {ID: "one", Name: "test"}, {ID: "two", Name: "tester"}, {ID: "three", Name: testChinese["code partner"]}, {ID: "four", Name: "test helper"}}
	for _, tt := range []struct {
		text, selected, want, errorText string
	}{
		{testChinese["ask test what it does"], "", "one", ""},
		{"@tester help", "", "two", ""},
		{"@test helper help", "", "four", ""},
		{testChinese["mention with fullwidth punctuation"], "", "three", ""},
		{testChinese["repeated mention with fullwidth punctuation"], "", "one", ""},
		{"mail@test.com https://example/@test @testing", "", "", ""},
		{"@Yobo hello", "", "", ""},
		{"@test @tester", "", "one,two", ""},
		{"mention @test as input", "two", "two", ""},
		{"hello", "missing", "", "The delegation target does not exist."},
		{"hello", "self", "", "The delegation target does not exist."},
	} {
		t.Run(tt.text+tt.selected, func(t *testing.T) {
			var selected []string
			if tt.selected != "" {
				selected = []string{tt.selected}
			}
			ids, err := ResolveMentions(tt.text, selected, "self", candidates)
			got := strings.Join(ids, ",")
			if tt.errorText != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errorText) {
					t.Fatalf("got %q, %v; want error %q", got, err, tt.errorText)
				}
			} else if err != nil || got != tt.want {
				t.Fatalf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
	candidates = append(candidates, bots.Bot{ID: "duplicate", Name: "test"})
	if _, err := ResolveMentions("@test hello", nil, "self", candidates); err == nil || !strings.Contains(err.Error(), "same name") {
		t.Fatal("duplicate name must ask for an explicit selection", err)
	}
	if got, err := ResolveMentions("@test hello", []string{"duplicate"}, "self", candidates); err != nil || !reflect.DeepEqual(got, []string{"duplicate"}) {
		t.Fatal("explicit selection must disambiguate duplicate names", got, err)
	}
	if _, err := ResolveMentions("@test hello", nil, "one", candidates); err == nil {
		t.Fatal("a duplicate of the current Bot must not silently select the other Bot")
	}
}

//go:embed testdata/chinese.json
var chineseFixture []byte

var testChinese = func() map[string]string {
	var values map[string]string
	if err := json.Unmarshal(chineseFixture, &values); err != nil {
		panic(err)
	}
	return values
}()
