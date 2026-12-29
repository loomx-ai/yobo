package work

import "strings"

// NewDelivery captures the result before a continuation can change it.
func (w WorkItem) NewDelivery(id, created string, report *WorkReport, files []string, previous *Delivery) Delivery {
	d := Delivery{
		ID: id, WorkItemID: w.ID, ResultVersion: w.ResultVersion, Destination: w.ConversationID,
		State: "pending", Created: created, RunID: w.ActiveRunID, Files: files,
	}
	d.WorkStatus, d.RoutineName, d.WorkError, d.Text = w.Status, w.RoutineName, w.Error, w.Result
	if w.Status == "completed" && w.DeliveryPolicy == "on_change" {
		d.Quiet = report != nil && report.Outcome == "no_change" || d.repeatsText(previous)
	}
	return d
}

// Compare the actual delivered body, including quiet results. A worker can
// report identical text as no_change, result, or an ordinary final answer.
func (d Delivery) repeatsText(previous *Delivery) bool {
	if previous == nil || previous.WorkStatus != "completed" || len(previous.Files) != 0 || len(d.Files) != 0 {
		return false
	}
	body := func(s string) string { return strings.ReplaceAll(strings.TrimSpace(s), "\r\n", "\n") }
	text := body(d.Text)
	return text != "" && text == body(previous.Text)
}

// MessageText preserves readable messages for clients that do not render delivery metadata.
func (d Delivery) MessageText() string {
	if d.WorkStatus == "" {
		return d.Text
	}
	text := d.Text
	if d.WorkError != "" {
		text += "\n" + d.WorkError
	}
	if strings.TrimSpace(text) == "" && len(d.Files) == 0 {
		text = "Execution ended without a usable result."
	}
	if d.RoutineName != "" {
		text = d.RoutineName + " · " + d.WorkStatus + "\n\n" + text
	}
	return strings.TrimSpace(text)
}
