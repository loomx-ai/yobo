package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"yobo/server/internal/devicesync"
	"yobo/server/internal/engine"
	"yobo/server/internal/workspace"
)

func checkBackgroundHost(dir, source, destination string) error {
	raw, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	var plan devicesync.BackgroundPlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		return err
	}
	if plan.EnvironmentID == "" || destination == "" {
		return errors.New("background host check requires an environment and a result file")
	}
	runtimes := engine.NewRuntimes(filepath.Join(dir, "runtimes"))
	defer runtimes.Close()
	report := devicesync.BackgroundReport{EnvironmentID: plan.EnvironmentID, Harnesses: map[string]string{}, Directories: []string{}}
	for _, harness := range plan.Harnesses {
		info := runtimes.Probe(context.Background(), harness.Name, harness.Program)
		switch info.Status {
		case "ready":
		case "authentication_required":
			if harness.ForegroundAuthenticated {
				report.Harnesses[harness.Name] = "needs_unlock"
			} else {
				report.Harnesses[harness.Name] = "sign_in_required"
			}
		default:
			report.Harnesses[harness.Name] = "runtime_unavailable"
		}
	}
	for _, directory := range plan.Directories {
		if !backgroundDirectoryAvailable(directory) {
			report.Directories = append(report.Directories, directory)
		}
	}
	return announceService(destination, report)
}

func backgroundDirectoryAvailable(directory string) bool {
	resolved, err := workspace.Directory(directory)
	if err != nil {
		return false
	}
	file, err := os.Open(resolved)
	if err != nil {
		return false
	}
	defer file.Close()
	_, err = file.Readdirnames(1)
	return err == nil || errors.Is(err, io.EOF)
}
