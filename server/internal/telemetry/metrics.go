package telemetry

import (
	"maps"
	"slices"
	"strings"
	"time"
)

func Count(domain, dim, key string) { Observe(domain, dim, key, 1) }
func Observe(domain, dim, key string, value int64) {
	current.Load().record(func(book *ledger) { book.add(domain, dim, key, value) })
}
func Milestone(name, origin string) {
	current.Load().record(func(book *ledger) { book.first(name, origin) })
}
func (book *ledger) first(name, origin string) {
	if book.Marks[name] != 0 || !in(choices["milestone"], name) || !in(choices["origin"], origin) {
		return
	}
	book.Marks[name] = 1
	age := book.now.Sub(book.Start)
	labels := strings.Fields(choices["age_bucket"])
	index := 0
	for _, limit := range []time.Duration{time.Minute, 10 * time.Minute, time.Hour, dayLength, 7 * dayLength, 30 * dayLength} {
		if age >= limit {
			index++
		}
	}
	book.put("", "milestone", fields{"milestone": name, "origin": origin, "age_bucket": labels[index]}, true)
}
func (book *ledger) add(domain, dim, key string, value int64) {
	names, values := strings.Fields(dimensions[domain]), strings.Fields(dim)
	list := counters[domain]
	if domain == "outcome" && len(values) == 2 {
		names = []string{"metric", "dimension"}
		list = outcomes[values[0]]
	}
	if len(names) != len(values) || value < 0 || !in(list, key) && !(domain == "activity" && key == "opened") {
		return
	}
	row := book.day() + "/" + domain + "/" + dim
	props := maps.Clone(book.Rows[row].Props)
	if props == nil {
		props = fields{}
		for index, name := range names {
			props[name] = values[index]
		}
		for _, field := range strings.Fields(list) {
			if strings.HasSuffix(field, "_hist") {
				bins := make([]any, len(bounds(field))+1)
				for index := range bins {
					bins[index] = 0
				}
				props[field] = bins
			} else {
				props[field] = 0
			}
		}
		if domain == "activity" {
			props["opened"] = false
		}
	}
	priority := domain == "activity" && (key == "opened" || number(props["requests"])+number(props["followups"]) == 0)
	switch {
	case domain == "activity" && key == "opened":
		if props[key] == true {
			return
		}
		props[key] = true
	case strings.HasSuffix(key, "_hist"):
		bins, ok := props[key].([]any)
		if !ok || len(bins) != len(bounds(key))+1 {
			return
		}
		bins = append([]any(nil), bins...)
		index := bucket(key, value)
		bins[index] = min(1000000, number(bins[index])+1)
		props[key] = bins
	default:
		count := number(props[key])
		if count >= 1e6 || value == 0 {
			return
		}
		if value > 1e6-count {
			props["saturated"] = true
			value = 1e6 - count
		}
		props[key] = count + value
	}
	book.put(row, domain+"_day", props, priority)
}
func (book *ledger) flag(value string) {
	props := maps.Clone(book.Rows["activation"].Props)
	if props["submitted"] != true || props["first_result"] != "none" || book.now.Sub(book.Start) >= dayLength {
		return
	}
	list, ok := props["before_result"].([]any)
	if !ok || slices.Contains(list, any(value)) {
		return
	}
	props["before_result"] = append(slices.Clone(list), value)
	book.put("activation", "activation", props, true)
}

func (book *ledger) activate(key, value string) {
	if book.now.Before(book.Start) || !book.now.Before(book.Start.Add(dayLength)) {
		return
	}
	props := maps.Clone(book.Rows["activation"].Props)
	if props == nil {
		return
	}
	switch key {
	case "ready", "submitted":
		if props[key] == true {
			return
		}
		props[key] = true
		if key == "submitted" {
			book.Submitted = book.now
		}
	case "first_probe":
		if props[key] != "pending" {
			return
		}
		props[key] = value
	case "first_result":
		if props["submitted"] != true || props[key] != "none" {
			return
		}
		props[key] = value
		delay := book.now.Sub(book.Submitted)
		label := "unknown"
		if delay >= 0 {
			label = "ge_10m"
			for index, limit := range []int{10, 30, 120, 600} {
				if delay < time.Duration(limit)*time.Second {
					label = []string{"lt_10s", "10s_30s", "30s_2m", "2m_10m"}[index]
					break
				}
			}
		}
		props["wait_bucket"] = label
	default:
		return
	}
	book.put("activation", "activation", props, true)
}
func (book *ledger) ui(cmd command) {
	switch cmd.Kind {
	case "launch":
		if book.Rows["activation"].Props["cohort"] == "fresh" && book.now.Sub(book.Start) < time.Minute {
			cmd.Value = "new"
		}
		book.put("", "launch", fields{"host": cmd.Host, "locale": cmd.Locale, "result": "ready", "launch_kind": cmd.Value}, true)
		book.add("performance", "", "launches", 1)
		book.add("activity", "", "opened", 1)
	case "surface":
		book.add("surface", cmd.Value, "views", 1)
		if cmd.Value == "connectors" {
			book.add("connector", "other", "viewed", 1)
		}
	case "visible":
		book.add("surface", cmd.Value, "visible_hist", cmd.Amount)
		book.add("surface", cmd.Value, "visible_seconds", cmd.Amount/1000)
	case "feature":
		book.add("feature", cmd.Value, "invoked", 1)
	case "host":
		book.add("host", cmd.Host, cmd.Value, 1)
	case "login_started", "login_ok", "login_failed":
		book.add("runtime", Engine(cmd.Value), cmd.Kind, 1)
		if cmd.Kind == "login_started" {
			book.add("setup", "", "auth_started", 1)
		}
		if cmd.Kind == "login_ok" {
			book.add("setup", "", "auth_completed", 1)
		}
	case "notification":
		book.add("notification", cmd.Value, "requested", 1)
	case "notification_shown", "notification_failed", "notification_clicked":
		book.add("notification", cmd.Value, strings.TrimPrefix(cmd.Kind, "notification_"), 1)
	case "session", "performance", "setup", "account", "settings", "update", "conversation":
		book.add(cmd.Kind, "", cmd.Value, cmd.Amount)
		if cmd.Kind == "account" && cmd.Value == "sign_in_ok" {
			book.first("account_linked", "desktop")
		}
	case "preview":
		book.add("file", cmd.Value, "previewed", 1)
	case "file":
		book.add("file", "other", cmd.Value, 1)
	}
}
