package dingtalk

import (
	"slices"
	"strings"
	"unicode"

	"yobo/server/internal/eventsource"
)

// Filter uses the identifiers from the bound DWS profile. An empty list
// explicitly leaves that dimension unrestricted. Missing lists are invalid.
type Filter struct {
	Types           []string `json:"types"`
	SenderIDs       []string `json:"senderOpenDingTalkIds"`
	ConversationIDs []string `json:"conversationIds"`
	ContainsAny     []string `json:"containsAny"`
}

func validTypes(types []string) bool {
	if len(types) == 0 || len(types) > 3 {
		return false
	}
	for i, kind := range types {
		if slices.Contains(types[:i], kind) {
			return false
		}
		switch kind {
		case Direct, Mention, ApprovalCreated:
		default:
			return false
		}
	}
	return true
}

func (f *Filter) Valid() bool {
	if f == nil || !validTypes(f.Types) || f.SenderIDs == nil || f.ConversationIDs == nil || f.ContainsAny == nil {
		return false
	}
	if slices.Contains(f.Types, ApprovalCreated) && (len(f.SenderIDs) != 0 || len(f.ConversationIDs) != 0) {
		return false
	}
	for _, ids := range [][]string{f.SenderIDs, f.ConversationIDs} {
		if len(ids) > 100 {
			return false
		}
		for _, id := range ids {
			if !eventsource.ValidID(id) {
				return false
			}
		}
	}
	if len(f.ContainsAny) > 32 {
		return false
	}
	for _, term := range f.ContainsAny {
		if len(term) > 256 || strings.TrimSpace(term) == "" || strings.ContainsFunc(term, unicode.IsControl) {
			return false
		}
	}
	return true
}

func (f *Filter) Matches(e eventsource.Event) bool {
	if !f.Valid() || !slices.Contains(f.Types, e.Type) ||
		len(f.SenderIDs) != 0 && !slices.Contains(f.SenderIDs, e.SenderID) ||
		len(f.ConversationIDs) != 0 && !slices.Contains(f.ConversationIDs, e.ConversationID) {
		return false
	}
	return len(f.ContainsAny) == 0 || slices.ContainsFunc(f.ContainsAny, func(term string) bool {
		return strings.Contains(e.Text, term)
	})
}
