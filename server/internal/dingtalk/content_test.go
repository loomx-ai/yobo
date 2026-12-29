package dingtalk

import (
	"encoding/json"
	"testing"
)

func TestDingTalkInboundMessageVariants(t *testing.T) {
	for _, tc := range []struct {
		name, payload, text string
		media               int
	}{
		{"legacy audio", `{"msgtype":"audio","audio":{"recognition":"Voice transcript","downloadCode":"audio"}}`, "Voice transcript", 1},
		{"legacy file", `{"msgtype":"file","file":{"fileName":"notes.txt","downloadCode":"file"}}`, "", 1},
		{"legacy rich text", `{"msgtype":"richText","richText":{"richTextList":[{"text":"A "},{"type":"emoji","content":"🙂 "},{"type":"at","atName":"Bo"},{"type":"picture","pictureUrl":"https://media.dingtalk.com/photo"},{"type":"picture","downloadCode":"image"}]}}`, "A 🙂 @Bo", 2},
		{"image with caption", `{"msgtype":"richText","content":{"richText":[{"type":"picture","downloadCode":"image"},{"text":"\nWhat is in this image?"}]}}`, "What is in this image?", 1},
		{"image only", `{"msgtype":"richText","content":{"richText":[{"type":"picture","downloadCode":"image"}]}}`, "", 1},
		{"literal image label", `{"msgtype":"richText","content":{"richText":[{"text":"[Image]"},{"type":"picture","downloadCode":"image"}]}}`, "[Image]", 1},
		{"markdown", `{"msgtype":"markdown","content":{"text":"**Markdown**"}}`, "**Markdown**", 0},
		{"action card", `{"msgtype":"actionCard","content":{"title":"Approve","text":"The proposal","actionUrlItemList":[{"actionUrl":"https://example.com/1"},{"actionUrl":"javascript:alert(1)"}]}}`, "Approve\n\nThe proposal\n\nhttps://example.com/1", 0},
		{"interactive card", `{"msgtype":"interactiveCard","content":{"cardContent":[{"elementType":"TEXT","value":"Card body"}]}}`, "Card body", 0},
		{"video", `{"msgtype":"video","content":{"downloadCode":"video"}}`, "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m Message
			if err := json.Unmarshal([]byte(tc.payload), &m); err != nil {
				t.Fatal(err)
			}
			text, parts, _ := m.ParseContent()
			if text != tc.text || len(parts) != tc.media {
				t.Fatalf("got %q and %d attachments", text, len(parts))
			}
		})
	}
}
