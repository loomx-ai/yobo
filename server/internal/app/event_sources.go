package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/engine"
	"yobo/server/internal/eventactions"
	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/eventsource"
	"yobo/server/internal/routines"
)

// Assemble machine-specific sources once. The scheduler needs no access to
// the host PATH, environment, registration files or native engine process.
func eventSources(dir string, runtimes *engine.RuntimeManager, engines *engine.Host) eventtasks.Sources {
	var sources eventtasks.Sources
	var path string
	if runtimes != nil {
		path = runtimes.Path()
	}
	find := func(name string) string {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		for _, dir := range filepath.SplitList(path) {
			if !filepath.IsAbs(dir) {
				continue
			}
			candidate := filepath.Join(dir, name)
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0111 != 0) {
				return candidate
			}
		}
		return ""
	}
	sources.Adapters = make(map[string]eventsource.Adapter)
	sources.DingTalk = &dingevents.App{Dir: filepath.Join(dir, "runtimes", dingevents.AppID)}
	if runtimes != nil {
		sources.DingTalk.Path = runtimes.Path
	}
	sources.Adapters[routines.EventDingTalkKind] = sources.DingTalk
	sources.Workers = make(map[string]eventsource.Worker)
	workers, _ := eventsource.LoadWorkers(filepath.Join(dir, "event-workers.json"))
	for _, worker := range workers {
		sources.Workers[worker.ID] = worker
	}
	var argv []string
	if json.Unmarshal([]byte(os.Getenv("YOBO_EVENT_QUERY_ARGV")), &argv) == nil && len(argv) > 0 && filepath.IsAbs(argv[0]) {
		sources.Adapters["query"] = eventsource.Query{Command: argv, Interval: 15 * time.Second}
	}
	sources.Actions = eventactions.CLI{GH: find("gh")}
	if engines != nil {
		sources.Review = engines.ObserveCodeReview
	}
	return sources
}
