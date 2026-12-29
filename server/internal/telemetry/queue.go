package telemetry

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

const endpoint = "https://us.i.posthog.com/i/v1/analytics/events"
const dayLength = 24 * time.Hour

var client = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type pending struct {
	Event          event
	At, Due        time.Time
	Batch, Created string
	Attempt        int
}
type ledger struct {
	draw                                 func(int) int
	attempts                             map[string]*Attempt
	chats, automatic                     map[string]time.Time
	links                                map[string]*request
	sources                              map[string]string
	ID                                   string
	Start, Submitted                     time.Time
	Rows                                 map[string]event
	Queue                                map[string]pending
	Marks                                map[string]int
	Versions                             map[string]string
	Pause                                time.Time
	BlockedVersion                       string
	Limit                                int
	Rejected, Expired, Retries, Warnings int
	now                                  time.Time
	version                              string
}

func random(maximum int) int {
	value, err := rand.Int(rand.Reader, big.NewInt(int64(maximum)))
	if err != nil {
		return maximum
	}
	return int(value.Int64())
}
func newLedger(now time.Time, version, source string) *ledger {
	book := &ledger{ID: uuid.NewString(), Start: now, Queue: map[string]pending{}, Rows: map[string]event{}, Marks: map[string]int{}, Versions: map[string]string{}, Limit: 50, now: now, version: version}
	cohort := "existing"
	if source == "default_new" {
		cohort = "fresh"
	}
	book.put("activation", "activation", fields{"cohort": cohort, "enable_source": source, "first_probe": "pending", "ready": false, "submitted": false, "first_result": "none", "wait_bucket": "none", "before_result": []any{}}, true)
	return book
}
func open(path string, now time.Time, version, source string) (*sql.DB, *ledger, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, err
	}
	file.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS snapshot(id INTEGER PRIMARY KEY,data BLOB NOT NULL)"); err != nil {
		db.Close()
		return nil, nil, err
	}
	var raw []byte
	book := &ledger{}
	err = db.QueryRow("SELECT data FROM snapshot WHERE id=1").Scan(&raw)
	if err == sql.ErrNoRows {
		book = newLedger(now, version, source)
		err = book.save(db)
	} else if err == nil {
		err = json.Unmarshal(raw, book)
		if err == nil && (!validID(book.ID, 4) || book.Rows == nil || book.Queue == nil || book.Marks == nil || book.Versions == nil || book.Limit < 1 || book.Limit > 50) {
			err = sql.ErrNoRows
		}
	}
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	book.now = now
	book.version = version
	if book.BlockedVersion != "" && book.BlockedVersion != version {
		book.Pause = time.Time{}
		book.BlockedVersion = ""
	}
	return db, book, nil
}
func (book *ledger) save(db *sql.DB) error {
	raw, err := json.Marshal(book)
	if err != nil {
		return err
	}
	_, err = db.Exec("INSERT OR REPLACE INTO snapshot VALUES(1,?)", raw)
	return err
}
func (book *ledger) day() string { return book.now.UTC().Format(time.DateOnly) }
func (book *ledger) put(key, name string, props fields, priority bool) {
	now := book.now.UTC()
	id, err := uuid.NewV7()
	if err != nil {
		return
	}
	ev := event{Name: "yobo_" + name, UUID: id.String(), ID: book.ID, Timestamp: now.Format(stamp), Props: props}
	day := book.day()
	if key != "" {
		if name == "activation" {
			day = book.Start.UTC().Format(time.DateOnly)
		}
		if book.Versions[day] == "" {
			book.Versions[day] = book.version
		}
		props["revision"] = max(0, number(book.Rows[key].Props["revision"])) + 1
		props["app_version"] = book.Versions[day]
	} else {
		key = ev.UUID
		props["app_version"] = book.version
	}
	props["stat_day"] = day
	props["platform"] = platform
	props["arch"] = arch
	props["schema_version"] = 1
	if !valid(ev) {
		book.Rejected++
		return
	}
	due := now
	if strings.HasSuffix(name, "_day") && !priority {
		due = now.Truncate(dayLength).Add(dayLength)
		if name == "activity_day" || name == "outcome_day" {
			due = now.Truncate(6 * time.Hour).Add(6 * time.Hour)
		} else if book.Rows[key].UUID == "" {
			due = minTime(due, now.Add(15*time.Minute))
		}
	}
	if prior, ok := book.Queue[key]; ok {
		if prior.Attempt > 0 {
			due = prior.Due
		} else {
			due = minTime(due, prior.Due)
		}
	}
	if key != ev.UUID {
		book.Rows[key] = ev
	}
	if !now.Before(book.Pause) {
		book.Queue[key] = pending{Event: ev, At: now, Due: due}
	}
}
func minTime(first, second time.Time) time.Time {
	if first.Before(second) {
		return first
	}
	return second
}
func rank(name string) int {
	switch name {
	case "yobo_activation", "yobo_activity_day":
		return 0
	case "yobo_outcome_day", "yobo_milestone":
		return 1
	}
	if strings.HasSuffix(name, "_sample") {
		return 3
	}
	return 2
}
func (book *ledger) clean() []string {
	keys := []string{}
	for key, item := range book.Queue {
		if book.now.Before(item.At) || !book.now.Before(item.At.Add(dayLength)) {
			delete(book.Queue, key)
			book.Expired++
			continue
		}
		created, err := time.Parse(stamp, item.Created)
		badBatch := item.Batch != "" && (!validID(item.Batch, 4) || err != nil || created.Format(stamp) != item.Created)
		if !valid(item.Event) || item.Event.ID != book.ID || badBatch || item.Event.Timestamp != item.At.UTC().Format(stamp) {
			delete(book.Queue, key)
			book.Rejected++
			continue
		}
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(left, right string) int {
		first, second := book.Queue[left], book.Queue[right]
		if diff := rank(first.Event.Name) - rank(second.Event.Name); diff != 0 {
			return diff
		}
		return first.Due.Compare(second.Due)
	})
	size := 0
	kept := keys[:0]
	for _, key := range keys {
		raw, _ := json.Marshal(book.Queue[key])
		if size+len(raw) > 1<<20 {
			delete(book.Queue, key)
			book.Rejected++
			continue
		}
		size += len(raw)
		kept = append(kept, key)
	}
	for key, row := range book.Rows {
		if key != "activation" && row.Props["stat_day"] != book.day() {
			delete(book.Rows, key)
		}
	}
	for day := range book.Versions {
		if day != book.day() && day != book.Start.UTC().Format(time.DateOnly) {
			delete(book.Versions, day)
		}
	}
	for key := range book.Marks {
		if strings.HasPrefix(key, "day/") && !strings.HasPrefix(key, "day/"+book.day()+"/") {
			delete(book.Marks, key)
		}
	}
	return kept
}

type batch struct {
	Created  string  `json:"created_at"`
	Events   []event `json:"batch"`
	id       string
	attempt  int
	keys     []string
	deadline time.Time
}

func (book *ledger) prepare() batch {
	var out batch
	size := 128
	for _, key := range book.clean() {
		item := book.Queue[key]
		if item.Due.After(book.now) || book.now.Before(book.Pause) {
			continue
		}
		if len(out.keys) == 0 {
			out.id = item.Batch
			out.Created = item.Created
			out.attempt = item.Attempt + 1
			out.deadline = item.At.Add(dayLength)
		} else if item.Batch != out.id {
			continue
		}
		raw, _ := json.Marshal(item.Event)
		size += len(raw) + 1
		if size > 65536 {
			break
		}
		out.keys = append(out.keys, key)
		out.Events = append(out.Events, item.Event)
		out.deadline = minTime(out.deadline, item.At.Add(dayLength))
		if len(out.keys) >= book.Limit {
			break
		}
	}
	if out.id == "" {
		out.id = uuid.NewString()
		out.Created = book.now.UTC().Format(stamp)
	}
	for _, key := range out.keys {
		item := book.Queue[key]
		item.Batch = out.id
		item.Created = out.Created
		item.Attempt = out.attempt
		item.Due = book.now.Add(backoff(out.attempt))
		book.Queue[key] = item
	}
	return out
}
func backoff(attempt int) time.Duration {
	return min(6*time.Hour, time.Minute<<min(9, max(0, attempt-1))+time.Duration(random(30))*time.Second)
}

type receipt struct {
	Results map[string]struct {
		Result     string `json:"result"`
		Duplicates int    `json:"duplicates_dropped"`
	} `json:"results"`
	status int
	after  time.Time
}

func send(ctx context.Context, url, token, version string, out batch) receipt {
	ctx, cancel := context.WithDeadline(ctx, out.deadline)
	defer cancel()
	raw, _ := json.Marshal(out)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(raw))
	if err != nil {
		return receipt{}
	}
	for key, value := range map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + token, "User-Agent": "yobo-desktop/" + version, "PostHog-Sdk-Info": "yobo-go/" + version, "PostHog-Request-Id": out.id, "PostHog-Attempt": strconv.Itoa(out.attempt), "PostHog-Request-Timestamp": time.Now().UTC().Format(stamp)} {
		req.Header.Set(key, value)
	}
	response, err := client.Do(req)
	if err != nil {
		return receipt{}
	}
	defer response.Body.Close()
	answer := receipt{status: response.StatusCode}
	retry := response.Header.Get("Retry-After")
	if seconds, err := strconv.ParseUint(retry, 10, 32); err == nil {
		answer.after = time.Now().Add(time.Duration(seconds) * time.Second)
	} else {
		answer.after, _ = http.ParseTime(retry)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 65537))
	if err != nil {
		return receipt{}
	}
	if len(body) > 65536 || json.Unmarshal(body, &answer) != nil {
		answer.Results = nil
	}
	return answer
}
func (book *ledger) ack(out batch, answer receipt) {
	status := answer.status
	if status == 402 || status == 401 || status == 403 {
		book.Pause = time.Date(book.now.Year(), book.now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		if status != 402 {
			book.BlockedVersion = book.version
			book.Pause = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		clear(book.Queue)
		return
	}
	for index, key := range out.keys {
		item, ok := book.Queue[key]
		if !ok || item.Event.UUID != out.Events[index].UUID || item.Batch != out.id {
			continue
		}
		result := answer.Results[item.Event.UUID]
		switch {
		case status == 413 && len(out.keys) > 1:
			book.Limit = len(out.keys) / 2
			item.Batch = ""
			item.Created = ""
			item.Attempt = 0
			item.Due = book.now
		case status == 0 || status == 404 || status == 408 || status == 429 || status >= 500 || status == 200 && result.Result == "retry":
			item.Due = book.now.Add(backoff(item.Attempt))
			if answer.after.After(item.Due) {
				item.Due = answer.after
			}
			if !item.Due.Before(item.At.Add(dayLength)) {
				delete(book.Queue, key)
				book.Expired++
				continue
			}
			book.Retries++
		default:
			if status == 200 && result.Result == "warning" {
				book.Warnings++
			}
			if status != 200 || !in("ok warning", result.Result) || result.Duplicates != 0 {
				book.Rejected++
			}
			delete(book.Queue, key)
			continue
		}
		book.Queue[key] = item
	}
}
