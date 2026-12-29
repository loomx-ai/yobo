package dingtalk

import (
	"encoding/json"
	"strings"
)

func recordContent(raw json.RawMessage) (string, []Media) {
	var content struct {
		Title, Summary string
		ChatRecord     json.RawMessage
		Records        json.RawMessage
		Messages       json.RawMessage
	}
	if decodeContent(raw, &content) != nil {
		return "", nil
	}
	var lines []string
	var media []Media
	missing := false
	for _, source := range []json.RawMessage{content.ChatRecord, content.Records, content.Messages} {
		var entries []json.RawMessage
		_ = decodeContent(source, &entries)
		for _, entry := range entries {
			record := decode(entry)
			nested := obj(record, "content")
			body := firstText(str(record, "text"), str(record, "content"), str(nested, "text"), str(nested, "content"), str(record, "message"), str(record, "body"))
			kind := firstText(str(record, "msgType"), str(record, "type"))
			if kind == "richText" || kind == "picture" || kind == "audio" || kind == "video" || kind == "file" || kind == "interactiveCard" {
				var fields contentFields
				encoded, _ := json.Marshal(record["content"])
				_ = decodeContent(encoded, &fields)
				extracted, parts := contentText(kind, encoded, fields, true)
				body = firstText(extracted, body, mediaLabel(kind, fields.Name))
				part := fields.attachment(kind, 0)
				if part.Code != "" || part.URL != "" || part.Space != "" && part.File != "" {
					parts = append(parts, part)
				}
				media = append(media, parts[:min(len(parts), 10-len(media))]...)
			}
			if body == "" {
				missing = true
				continue
			}
			sender := firstText(str(record, "senderName"), str(record, "senderNick"), str(record, "sender"), "Unknown sender")
			lines = append(lines, truncateRunes(sender, 80)+": "+truncateRunes(body, 4000))
			if len(lines) == 30 {
				missing = missing || len(entries) > 30
				break
			}
		}
		if len(lines) > 0 {
			break
		}
	}
	title := "Forwarded chat record"
	if t := strings.TrimSpace(content.Title); t != "" {
		title += ": " + truncateRunes(t, 200)
	}
	if len(lines) > 0 {
		text := title + "\n" + strings.Join(lines, "\n")
		if missing {
			text += "\n[Some forwarded entries were unavailable or omitted]"
		}
		return text, media
	}
	if summary := strings.TrimSpace(content.Summary); summary != "" && summary != "[]" {
		return title + "\nPreview only (DingTalk did not provide the original messages):\n" + summary, nil
	}
	return "", nil
}

func firstText(values ...string) string {
	for _, value := range values {
		if text := strings.TrimSpace(value); text != "" {
			return text
		}
	}
	return ""
}

func decode(raw json.RawMessage) map[string]any {
	var value map[string]any
	_ = json.Unmarshal(raw, &value)
	return value
}

func str(record map[string]any, key string) string {
	value, _ := record[key].(string)
	return value
}

func obj(record map[string]any, key string) map[string]any {
	value, _ := record[key].(map[string]any)
	return value
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "... (truncated)"
	}
	return text
}
