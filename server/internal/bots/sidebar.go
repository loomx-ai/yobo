package bots

import (
	"errors"
	"slices"
	"strings"
)

func GroupIndex(groups []BotGroup, id string) int {
	return slices.IndexFunc(groups, func(g BotGroup) bool { return g.ID == id })
}

// Ungrouped is a fixed section whose position shares the custom group order.
func OrderedGroups(groups []BotGroup, ungroupedIndex *int) []BotGroup {
	i := len(groups)
	if ungroupedIndex != nil {
		i = max(0, min(*ungroupedIndex, len(groups)))
	}
	return slices.Insert(slices.Clone(groups), i, BotGroup{ID: "ungrouped"})
}

func GroupName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 30 {
		return "", errors.New("The group name is empty or too long.")
	}
	return name, nil
}

func UpdateSidebar(b *Bot, groups []BotGroup, input BotSidebarInput) error {
	if b == nil {
		return errors.New("Bot not found.")
	}
	if input.GroupID != nil {
		if *input.GroupID != "" && GroupIndex(groups, *input.GroupID) < 0 {
			return errors.New("Group not found.")
		}
		b.GroupID = *input.GroupID
	}
	if input.Pinned != nil {
		b.Pinned = *input.Pinned
	}
	return nil
}

func CreateGroup(groups []BotGroup, ungroupedIndex *int, b *Bot, input CreateBotGroupInput, group BotGroup) ([]BotGroup, error) {
	if len(groups) >= 100 {
		return groups, errors.New("You can create up to 100 groups.")
	}
	if input.BotID != "" {
		if b == nil {
			return groups, errors.New("Bot not found.")
		}
		b.GroupID = group.ID
		b.Pinned = false
	}
	if ungroupedIndex != nil {
		*ungroupedIndex++
	}
	return slices.Insert(groups, 0, group), nil
}

func UpdateGroup(groups []BotGroup, ungroupedIndex *int, id string, input UpdateBotGroupInput) ([]BotGroup, *int, error) {
	ordered := OrderedGroups(groups, ungroupedIndex)
	i := GroupIndex(ordered, id)
	if i < 0 {
		return groups, ungroupedIndex, errors.New("Group not found.")
	}
	if input.Name != nil {
		if id == "ungrouped" {
			return groups, ungroupedIndex, errors.New("Ungrouped cannot be renamed or deleted.")
		}
		name, err := GroupName(*input.Name)
		if err != nil {
			return groups, ungroupedIndex, err
		}
		ordered[i].Name = name
	}
	j := i
	switch input.Direction {
	case "up":
		j--
	case "down":
		j++
	case "":
	default:
		return groups, ungroupedIndex, errors.New("Invalid group move direction.")
	}
	if j == i || j < 0 || j >= len(ordered) {
		if input.Name != nil {
			groups[GroupIndex(groups, id)].Name = ordered[i].Name
		}
		return groups, ungroupedIndex, nil
	}
	ordered[i], ordered[j] = ordered[j], ordered[i]
	index := GroupIndex(ordered, "ungrouped")
	return slices.Delete(ordered, index, index+1), &index, nil
}

func DeleteGroup(groups []BotGroup, ungroupedIndex *int, members []Bot, id string) ([]BotGroup, error) {
	if id == "ungrouped" {
		return groups, errors.New("Ungrouped cannot be renamed or deleted.")
	}
	i := GroupIndex(groups, id)
	if i < 0 {
		return groups, errors.New("Group not found.")
	}
	for i := range members {
		if members[i].GroupID == id {
			members[i].GroupID = ""
		}
	}
	if ungroupedIndex != nil && i < *ungroupedIndex {
		*ungroupedIndex--
	}
	return slices.Delete(groups, i, i+1), nil
}
