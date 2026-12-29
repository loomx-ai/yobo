package dingtalk

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"yobo/server/internal/workspace"
)

type Settings struct {
	Reply      ReplySettings `json:"reply"`
	Name       string        `json:"name"`
	Access     string        `json:"access"`
	Members    []string      `json:"members"`
	DefaultBot string        `json:"defaultBot"`
	Rules      []Rule        `json:"rules"`
	Groups     []Group       `json:"groups"`
	Workspace  string        `json:"workspace"`
}

func (p Settings) Normalize() (Settings, error) {
	if !slices.Contains([]string{"owner", "members", "organization"}, p.Access) || len(p.Members) > 200 || len(p.Rules) > 200 || len(p.Groups) > 200 {
		return p, errors.New("Invalid DingTalk channel settings.")
	}
	if !slices.Contains([]string{"", "auto", "markdown", "card"}, p.Reply.Mode) || !slices.Contains([]string{"", "off", "switch", "all"}, p.Reply.Progress) || len(p.Reply.Template) > 160 {
		return p, errors.New("Invalid DingTalk reply settings.")
	}
	if p.Workspace != "" {
		path, e := workspace.Directory(p.Workspace)
		if e != nil {
			return p, e
		}
		p.Workspace = path
	}
	return p, nil
}

func (p Settings) Apply(account *Account, botExists func(string) bool, newEpoch func() string) error {
	next := *account
	next.Groups = slices.Clone(account.Groups)
	a := &next
	if p.Access != "owner" && a.Org == "" {
		return errors.New("Verify an organization member before granting access to others.")
	}
	if p.DefaultBot != "" && !botExists(p.DefaultBot) {
		return errors.New("The default Bot does not exist.")
	}
	for _, rule := range p.Rules {
		if (!rule.Disabled && !botExists(rule.Bot)) || !slices.Contains([]string{"", "direct", "group"}, rule.Kind) {
			return errors.New("A routing rule has an invalid conversation type or Bot.")
		}
	}
	for _, change := range p.Groups {
		group := a.Group(change.ID)
		if group == nil {
			return errors.New("Enable this group in DingTalk first.")
		}
		if change.Access != "" {
			if !slices.Contains([]string{"owner", "members", "organization"}, change.Access) || len(change.Members) > 200 {
				return errors.New("Invalid DingTalk channel settings.")
			}
			if change.Access != "owner" && a.Org == "" {
				return errors.New("Verify an organization member before granting access to others.")
			}
			group.Access, group.Members, group.IncludeOwner = change.Access, nil, false
			if change.Access == "members" {
				group.Members = strings.Fields(strings.Join(change.Members, " "))
				group.IncludeOwner = change.IncludeOwner
				if len(group.Members) > 200 {
					return errors.New("Invalid DingTalk channel settings.")
				}
				if len(group.Members) == 0 && !group.IncludeOwner {
					return errors.New("Choose at least one group sender.")
				}
			}
		}
		if group.Shared != change.Shared || group.Enabled != change.Enabled {
			group.Epoch = newEpoch()
		}
		group.Shared, group.Enabled = change.Shared, change.Enabled
		if !slices.Contains([]string{"", "mention", "any", "word"}, change.Wake) || len(change.Keyword) > 200 ||
			(change.Wake == "any" || change.Wake == "word") && !group.Ordinary || change.Wake == "word" && strings.TrimSpace(change.Keyword) == "" {
			return errors.New("Use a real mention until this group receives ordinary messages.")
		}
		if change.Wake == "word" && change.Regex {
			if _, err := regexp.Compile(change.Keyword); err != nil {
				return errors.New("The wake pattern is invalid.")
			}
		}
		group.Wake, group.Keyword, group.Regex = change.Wake, change.Keyword, change.Regex
	}
	a.Access, a.Members, a.DefaultBot, a.Rules, a.Workspace = p.Access, p.Members, p.DefaultBot, p.Rules, p.Workspace
	a.Reply = p.Reply
	if strings.TrimSpace(p.Name) != "" {
		a.Name = truncateRunes(strings.TrimSpace(p.Name), 100)
	}
	*account = next
	return nil
}
