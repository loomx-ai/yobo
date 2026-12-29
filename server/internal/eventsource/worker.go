package eventsource

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

const WorkerLease = 15 * time.Second

var workerKey = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
var workerReceiptFile = regexp.MustCompile(`^[a-f0-9]{64}\.json$`)

type Worker struct {
	ID        string            `json:"id"`
	Directory string            `json:"directory"`
	Routes    map[string]string `json:"routes"`
}

type WorkerBinding struct {
	TaskID     string `json:"taskId"`
	Generation int    `json:"generation"`
	EnabledAt  string `json:"enabledAt"`
}

type WorkerControl struct {
	Version   int                      `json:"version"`
	ExpiresAt time.Time                `json:"expiresAt"`
	Routes    map[string]WorkerBinding `json:"routes"`
}

type WorkerReport struct {
	Version    int                          `json:"version"`
	ObservedAt time.Time                    `json:"observedAt"`
	Phase      string                       `json:"phase"`
	Routes     map[string]WorkerRouteReport `json:"routes"`
}

type WorkerRouteReport struct {
	WorkerBinding
	ActionBlocked bool `json:"actionBlocked,omitempty"`
}

// WorkerReceipt describes one event already handled by the registered worker.
// The owning host commits its conversation result before deleting the file.
type WorkerReceipt struct {
	WorkerBinding
	Version   int       `json:"version"`
	Route     string    `json:"route"`
	SourceID  string    `json:"sourceId"`
	MessageID string    `json:"messageId"`
	CreatedAt time.Time `json:"createdAt"`
	Summary   string    `json:"summary"`
	Question  string    `json:"question"`
}

// ConsumeReceipts returns the last filename in a full batch. Start the next
// scan after it so temporarily blocked or unreadable files cannot starve peers.
// An empty cursor starts a new pass. Only a nil acknowledgement deletes a file.
func (w Worker) ConsumeReceipts(after string, accept func(WorkerReceipt) error) string {
	dir := filepath.Join(w.Directory, "receipts")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return ""
	}
	directory, err := os.Open(dir)
	if err != nil {
		return ""
	}
	defer directory.Close()
	if current, err := directory.Stat(); err != nil || !os.SameFile(info, current) || !privateWorkerFile(directory, current) {
		return ""
	}
	files, err := directory.ReadDir(-1)
	if err != nil {
		return ""
	}
	slices.SortFunc(files, func(left, right os.DirEntry) int { return strings.Compare(left.Name(), right.Name()) })
	processed := 0
	for _, file := range files {
		if file.Name() <= after || !file.Type().IsRegular() || !workerReceiptFile.MatchString(file.Name()) {
			continue
		}
		processed++
		path := filepath.Join(dir, file.Name())
		var receipt WorkerReceipt
		if err := readWorkerFile(path, &receipt); err == nil && accept(receipt) == nil {
			_ = os.Remove(path)
		}
		if processed == 32 {
			return file.Name()
		}
	}
	return ""
}

func LoadWorkers(path string) ([]Worker, error) {
	var workers []Worker
	if err := readWorkerFile(path, &workers); err != nil {
		return nil, err
	}
	ids, directories := map[string]bool{}, map[string]bool{}
	for _, worker := range workers {
		if !workerKey.MatchString(worker.ID) || !filepath.IsAbs(worker.Directory) || filepath.Clean(worker.Directory) != worker.Directory ||
			ids[worker.ID] || directories[worker.Directory] || len(worker.Routes) == 0 {
			return nil, errors.New("invalid event worker registration")
		}
		for route, description := range worker.Routes {
			if !workerKey.MatchString(route) || description == "" || len(description) > 1000 {
				return nil, errors.New("invalid event worker route")
			}
		}
		ids[worker.ID], directories[worker.Directory] = true, true
	}
	return workers, nil
}

func readWorkerFile(path string, value any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 || !privateWorkerFile(f, info) {
		return errors.New("event worker file must be private and bounded")
	}
	return json.NewDecoder(f).Decode(value)
}

func (w Worker) ReadReport(now time.Time) WorkerReport {
	var report WorkerReport
	if readWorkerFile(filepath.Join(w.Directory, "yobo-status.json"), &report) != nil ||
		report.Version != 1 || report.ObservedAt.Before(now.Add(-6*time.Second)) || report.ObservedAt.After(now.Add(time.Second)) {
		return WorkerReport{}
	}
	return report
}

func (w Worker) Publish(routes map[string]WorkerBinding, now time.Time) error {
	path := filepath.Join(w.Directory, "yobo-control.json")
	var last WorkerControl
	if readWorkerFile(path, &last) == nil && last.Version == 1 && last.ExpiresAt.After(now.Add(WorkerLease-3*time.Second)) &&
		reflect.DeepEqual(last.Routes, routes) {
		return nil
	}
	control := WorkerControl{Version: 1, ExpiresAt: now.Add(WorkerLease), Routes: routes}
	f, err := os.CreateTemp(w.Directory, ".yobo-control-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := errors.Join(json.NewEncoder(f).Encode(control), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
