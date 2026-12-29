package client

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

func OpenCache(directory string, create bool) (*sql.DB, error) {
	path := filepath.Join(directory, "cache.sqlite")
	if !create {
		if _, err := os.Stat(path); err != nil {
			return nil, err
		}
	} else {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if create {
		_, err = db.Exec(`PRAGMA auto_vacuum = FULL;
			CREATE TABLE IF NOT EXISTS entries (
				name TEXT PRIMARY KEY, kind INTEGER NOT NULL, size INTEGER NOT NULL,
				touched INTEGER NOT NULL, ciphertext BLOB NOT NULL
			);
			CREATE INDEX IF NOT EXISTS cache_eviction ON entries(kind, touched, name);`)
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

func desktopCacheKind(name string) int {
	switch strings.SplitN(name, "/", 2)[0] {
	case "detail":
		return 1
	case "history", "file", "history-download", "incoming-copy":
		return 2
	default:
		return 0
	}
}

func ReadCache(directory, name string) ([]byte, error) {
	db, err := OpenCache(directory, false)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var data []byte
	if err := db.QueryRow(`SELECT ciphertext FROM entries WHERE name = ?`, name).Scan(&data); err != nil {
		return nil, err
	}
	if desktopCacheKind(name) == 1 {
		if _, err := db.Exec(`UPDATE entries SET touched = ? WHERE name = ?`, time.Now().UnixNano(), name); err != nil {
			return nil, err
		}
	}
	return data, nil
}

type DraftReplacement struct {
	Name       string
	Ciphertext []byte
}

func StoreCache(db *sql.DB, name string, ciphertext []byte, recentBudget, savedBudget int, draft *DraftReplacement) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	kind := desktopCacheKind(name)
	if kind != 0 {
		var used int
		if err := tx.QueryRow(`SELECT coalesce(sum(size), 0) FROM entries WHERE kind = ? AND name != ?`, kind, name).Scan(&used); err != nil {
			return err
		}
		if kind == 2 && used+len(ciphertext) > savedBudget || kind == 1 && len(ciphertext) > recentBudget {
			return errors.New("cache budget exceeded")
		}
		for kind == 1 && used+len(ciphertext) > recentBudget {
			var removed int
			if err := tx.QueryRow(`DELETE FROM entries WHERE name = (
				SELECT name FROM entries WHERE kind = 1 AND name != ? ORDER BY touched, name LIMIT 1
			) RETURNING size`, name).Scan(&removed); err != nil {
				return err
			}
			used -= removed
		}
	}
	if err := putDesktopCacheValue(tx, name, kind, ciphertext); err != nil {
		return err
	}
	if draft != nil {
		if err := putDesktopCacheValue(tx, draft.Name, 0, draft.Ciphertext); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func putDesktopCacheValue(tx *sql.Tx, name string, kind int, ciphertext []byte) error {
	_, err := tx.Exec(`INSERT INTO entries(name, kind, size, touched, ciphertext) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET size = excluded.size, ciphertext = excluded.ciphertext`,
		name, kind, len(ciphertext), time.Now().UnixNano(), ciphertext)
	return err
}

func ResetEpoch(directory string) error {
	db, err := OpenCache(directory, false)
	if err == nil {
		defer db.Close()
		_, err = db.Exec(`DELETE FROM entries WHERE name <> 'outbox-index' AND name NOT GLOB 'draft/*'
			AND name NOT GLOB 'outbox/*' AND name NOT GLOB 'outbox-files/*'`)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	files, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, file := range files {
		switch file.Name() {
		case "cache.sqlite", "cache.sqlite-wal", "cache.sqlite-shm", "cache.sqlite-journal", "outbox-index.cache", "draft", "outbox", "outbox-files":
			continue
		}
		if err := os.RemoveAll(filepath.Join(directory, file.Name())); err != nil {
			return err
		}
	}
	return nil
}

func DeleteCache(directory, legacy, name string) error {
	if name == "" {
		return os.RemoveAll(directory)
	}
	db, err := OpenCache(directory, false)
	if err == nil {
		defer db.Close()
		if strings.HasSuffix(name, "/") {
			_, err = db.Exec(`DELETE FROM entries WHERE name >= ? AND name < ?`, name, strings.TrimSuffix(name, "/")+"0")
		} else {
			_, err = db.Exec(`DELETE FROM entries WHERE name = ?`, name)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	if strings.HasSuffix(name, "/") {
		return os.RemoveAll(legacy)
	}
	err = os.Remove(legacy + ".cache")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
