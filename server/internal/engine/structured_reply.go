package engine

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	finalReplyPrefix = regexp.MustCompile(`^\s*\{\s*"reply"\s*:\s*"`)
	highSurrogateEnd = regexp.MustCompile(`(?i)\\ud[89ab][0-9a-f]{2}$`)
)

// Only the first reply string is public. Leave other field orders to the
// final decoder so a streamed work goal can never appear in the chat.
func streamFinalReply(emit func(string)) func(string) {
	var pending string
	var started, ended bool
	return func(delta string) {
		if ended || emit == nil {
			return
		}
		pending += delta
		if !started {
			match := finalReplyPrefix.FindStringIndex(pending)
			if match == nil {
				if len(pending) > 64 {
					ended, pending = true, ""
				}
				return
			}
			started, pending = true, pending[match[1]:]
		}
		// Close the current fragment provisionally. An incomplete escape
		// stays buffered until the next delta, including UTF-16 pairs.
		if highSurrogateEnd.MatchString(pending) {
			return
		}
		decoder := json.NewDecoder(strings.NewReader(`"` + pending + `"`))
		var text string
		if err := decoder.Decode(&text); err != nil {
			if len(pending) > 64<<10 {
				ended, pending = true, ""
			}
			return
		}
		ended = decoder.InputOffset() <= int64(1+len(pending))
		pending = ""
		if text != "" {
			emit(text)
		}
	}
}
