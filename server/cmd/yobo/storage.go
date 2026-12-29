package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func announceService(destination string, value any) error {
	tmp, err := os.CreateTemp(filepath.Dir(destination), ".yobo-session-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(value)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), destination)
}

// Adopt existing stores in place: SQLite sidecars, absolute attachment paths
// and the service lock must continue to refer to the same files after upgrade.
func defaultDataDir(current, legacy string) (string, error) {
	hasData := func(dir string) (bool, error) {
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			switch entry.Name() {
			case "yobo.sqlite", "yobo.sqlite-wal", "yobo.sqlite-shm", "yobo.sqlite-journal", "service.lock", "files", "workspace", "runtimes":
				return true, nil
			}
			if strings.HasPrefix(entry.Name(), "yobo.pre-routines-") {
				return true, nil
			}
		}
		return false, nil
	}
	old, err := hasData(legacy)
	if err != nil || !old {
		return current, err
	}
	active, err := hasData(current)
	if err != nil {
		return "", err
	}
	if active {
		return "", fmt.Errorf("both %s and %s contain Yobo data; select one with YOBO_DATA_DIR", current, legacy)
	}
	return legacy, nil
}
