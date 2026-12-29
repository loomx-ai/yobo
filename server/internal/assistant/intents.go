package assistant

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

//go:embed intents.json
var intentData []byte

type chatIntents struct {
	Disable, Done, Ignore, MuteRelease, DeadlineDay []string
	FollowUp, Forwarded, Clock                      string
}

var intents = func() chatIntents {
	var result chatIntents
	if err := json.Unmarshal(intentData, &result); err != nil {
		panic(err)
	}
	return result
}()

var (
	directFollowUp = regexp.MustCompile(`(?i)(\b(remind me|follow up|follow-up|check back|let me know|notify me)\b|(?:please|could you|can you).{0,40}\bcheck\b|` + intents.FollowUp + `)`)
	forwarded      = regexp.MustCompile(`(?i)^(?:forwarded|quoting|colleague said|my teammate said)\b|` + intents.Forwarded)
	clockEvidence  = regexp.MustCompile(`(?i)(?:\b(?:[01]?[0-9]|2[0-3]):[0-5][0-9]\b|\b(?:1[0-2]|[1-9])(?::[0-5][0-9])?\s*[ap]\.?m\.?\b|\bnoon\b|\bmidnight\b|` + intents.Clock + `)`)
)

func IsForwarded(text string) bool {
	return forwarded.MatchString(strings.TrimSpace(text)) || strings.HasPrefix(strings.TrimSpace(text), ">")
}

func HasClockEvidence(text string) bool { return clockEvidence.MatchString(text) }

func IsFollowUpRequest(text string) bool {
	return directFollowUp.MatchString(text) && !IsForwarded(text) && !strings.Contains(text, "```")
}

func IsDisableRequest(text string) bool {
	text = feedbackText(text)
	return text == "turn off proactive reminders" || slices.Contains(intents.Disable, text)
}

func IsDoneRequest(text string) bool {
	text = feedbackText(text)
	return text == "done" || text == "already handled" || text == "already done" || text == "it's done" || slices.Contains(intents.Done, text)
}

func IsIgnoreRequest(text string) bool {
	text = feedbackText(text)
	return text == "ignore this reminder" || text == "don't remind me this time" || slices.Contains(intents.Ignore, text)
}

func MutesReleaseReminders(text string) bool {
	return slices.Contains(intents.MuteRelease, feedbackText(text))
}

func RequestsDeadlineDay(text string) bool {
	return slices.Contains(intents.DeadlineDay, feedbackText(text))
}

func feedbackText(text string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(text), ".!\u3002\uff01"))
}
