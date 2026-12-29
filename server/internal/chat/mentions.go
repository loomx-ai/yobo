package chat

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"yobo/server/internal/bots"
)

// An explicit selection is authoritative: names are display labels, not IDs.
// Text-only clients may still mention a unique name at a word boundary.
func ResolveMentions(text string, selected []string, self string, candidates []bots.Bot) ([]string, error) {
	var targets []string
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] {
			targets = append(targets, id)
			seen[id] = true
		}
	}
	// A non-nil list, including [], is authoritative for the rich-text composer.
	// This prevents a removed mention (or pasted plain text) granting permission.
	if selected != nil {
		if len(selected) > 30 {
			return nil, errors.New("Too many Bots were selected.")
		}
		for _, id := range selected {
			found := false
			for _, b := range candidates {
				if b.ID == id && b.ID != self {
					found = true
					break
				}
			}
			if !found {
				return nil, errors.New("The delegation target does not exist.")
			}
			add(id)
		}
		return targets, nil
	}
	for offset := 0; offset < len(text); {
		at := strings.IndexByte(text[offset:], '@')
		if at < 0 {
			break
		}
		at += offset
		offset = at + 1
		if at > 0 {
			previous, _ := utf8.DecodeLastRuneInString(text[:at])
			if !unicode.IsSpace(previous) && !strings.ContainsRune("([（【，,：:；;", previous) {
				continue
			}
		}
		var matches []bots.Bot
		longest := 0
		for _, b := range candidates {
			if b.Name == "" || !strings.HasPrefix(text[offset:], b.Name) {
				continue
			}
			end := offset + len(b.Name)
			if end < len(text) {
				next, _ := utf8.DecodeRuneInString(text[end:])
				if !unicode.IsSpace(next) && !strings.ContainsRune(",，.。!！?？:：;；)）]】、", next) {
					continue
				}
			}
			if len(b.Name) > longest {
				matches = nil
				longest = len(b.Name)
			}
			if len(b.Name) == longest {
				matches = append(matches, b)
			}
		}
		if len(matches) > 1 {
			return nil, errors.New("Multiple Bots have the same name. Type @ and choose from the list.")
		}
		if len(matches) == 1 {
			offset += longest
			if matches[0].ID == self {
				continue
			}
			add(matches[0].ID)
		}
	}
	return targets, nil
}

func ValidateMentionSpans(text string, mentions []BotMention, targets []string, candidates []bots.Bot) error {
	units := utf16.Encode([]rune(text))
	end := 0
	allowed := map[string]bool{}
	for _, id := range targets {
		allowed[id] = true
	}
	for _, m := range mentions {
		name := ""
		for _, b := range candidates {
			if b.ID == m.BotID {
				name = b.Name
				break
			}
		}
		if !allowed[m.BotID] || name == "" || m.Start < end || m.End <= m.Start || m.End > len(units) || string(utf16.Decode(units[m.Start:m.End])) != "@"+name {
			return errors.New("The Bot mention is invalid. Select the Bot again before sending.")
		}
		end = m.End
	}
	return nil
}
