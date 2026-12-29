package dingtalk

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

func (a *Account) ConversationKey(bot string, t Target) string {
	parts := []string{a.ID, bot, t.Kind, t.Conversation, t.Sender, a.Workspace}
	if group := a.Group(t.Conversation); t.Kind == "group" && group != nil {
		if group.Shared {
			parts[4] = ""
		}
		parts = append(parts, group.Epoch)
	}
	key, _ := json.Marshal(parts)
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:])
}

func (a *Account) Group(id string) *Group {
	if a == nil {
		return nil
	}
	for i := range a.Groups {
		if a.Groups[i].ID == id {
			return &a.Groups[i]
		}
	}
	return nil
}

func (a *Account) AllowsSender(t Target) bool {
	if a == nil || a.Disabled || a.Owner == "" || t.Sender == "" || t.Org != a.Org {
		return false
	}
	owner := t.Sender == a.Owner
	access, members := a.Access, a.Members
	if t.Kind == "group" {
		g := a.Group(t.Conversation)
		if g == nil {
			return owner
		}
		access, members = g.Access, g.Members
		owner = owner && (access != "members" || g.IncludeOwner)
	}
	return owner || (t.Staff != "" && a.Org != "" &&
		(access == "organization" || access == "members" && slices.Contains(members, t.Staff)))
}

func MigrateGroupAccess(accounts []Account) {
	for i := range accounts {
		a := &accounts[i]
		for j := range a.Groups {
			g := &a.Groups[j]
			if g.Access == "" {
				g.Access = a.Access
				if a.Access == "members" {
					g.Members, g.IncludeOwner = slices.Clone(a.Members), true
				}
			}
		}
	}
}

func (a *Account) AllowsDestination(t Target) bool {
	if !a.AllowsSender(t) {
		return false
	}
	if t.Kind != "group" {
		return t.Kind == "direct"
	}
	g := a.Group(t.Conversation)
	return g != nil && g.Enabled
}

func (a *Account) Match(t Target, botExists func(string) bool) Match {
	if !a.AllowsSender(t) {
		if t.Kind == "group" {
			return Match{Reason: "group_sender_not_allowed"}
		}
		return Match{Reason: "sender_not_allowed"}
	}
	if !a.AllowsDestination(t) {
		return Match{Reason: "group_not_enabled"}
	}
	if !a.Awake(t) {
		return Match{Reason: "mention_required"}
	}
	m := Match{Bot: a.DefaultBot, Reason: "default"}
	for i, r := range a.Rules {
		if !r.Disabled && (r.Kind == "" || r.Kind == t.Kind) && (r.Conversation == "" || r.Conversation == t.Conversation) && (r.Sender == "" || r.Sender == t.Staff || r.Sender == t.Sender) {
			m = Match{Bot: r.Bot, Rule: i + 1, Reason: "rule"}
			break
		}
	}
	if m.Bot == "" {
		m.Reason = "ignored"
	} else if !botExists(m.Bot) {
		m.Reason = "bot_unavailable"
	}
	return m
}

func (a *Account) Awake(t Target) bool {
	if t.Kind != "group" || t.Mention {
		return true
	}
	g := a.Group(t.Conversation)
	if g == nil || !g.Ordinary {
		return false
	}
	if g.Wake == "any" {
		return true
	}
	if g.Wake != "word" || g.Keyword == "" {
		return false
	}
	if g.Regex {
		re, e := regexp.Compile(g.Keyword)
		return e == nil && re.MatchString(t.Text)
	}
	return strings.Contains(strings.ToLower(t.Text), strings.ToLower(g.Keyword))
}

func RuleWarnings(rules []Rule) []string {
	warnings := []string{}
	for i, r := range rules {
		if r.Disabled {
			continue
		}
		for j, p := range rules[:i] {
			if p.Disabled || (p.Kind != "" && p.Kind != r.Kind) || (p.Conversation != "" && p.Conversation != r.Conversation) || (p.Sender != "" && p.Sender != r.Sender) {
				continue
			}
			kind := "shadowed"
			if p.Kind == r.Kind && p.Conversation == r.Conversation && p.Sender == r.Sender && p.Bot != r.Bot {
				kind = "conflict"
			}
			warnings = append(warnings, fmt.Sprintf("%d:%d:%s", i+1, j+1, kind))
			break
		}
	}
	return warnings
}

var staffPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
var openIDPattern = regexp.MustCompile(`^[$A-Za-z0-9_:.=+/\-]{6,512}$`)

func ValidStaffID(id string) bool {
	return staffPattern.MatchString(id) && !strings.EqualFold(id, "all")
}

func (at Mention) Valid() bool {
	if at.StaffID != "" {
		return at.OpenID == "" && ValidStaffID(at.StaffID)
	}
	return openIDPattern.MatchString(at.OpenID)
}
