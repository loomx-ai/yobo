package devicesync

import (
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

const downloadVersionTTL = 30 * time.Second

var errDownloadVersionChanged = errors.New("file_version_changed")

type downloadVersionKey struct {
	epoch, id, checksum, snapshot, path string
}

type downloadVersion struct {
	content []byte
	info    os.FileInfo
	changed time.Time
	expires time.Time
	timer   *time.Timer
}

type downloadVersionCache struct {
	mu       sync.Mutex
	versions map[downloadVersionKey]*downloadVersion
}

func (c *downloadVersionCache) find(key downloadVersionKey) (*downloadVersion, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	version := c.versions[key]
	return version, version != nil && time.Now().Before(version.expires)
}

func (c *downloadVersionCache) remember(key downloadVersionKey, version *downloadVersion) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.versions == nil {
		c.versions = make(map[downloadVersionKey]*downloadVersion)
	}
	if existing := c.versions[key]; existing != nil {
		existing.timer.Stop()
	} else if len(c.versions) == maxActiveFileTransfers {
		var oldest downloadVersionKey
		var expires time.Time
		for candidate, entry := range c.versions {
			if expires.IsZero() || entry.expires.Before(expires) {
				oldest, expires = candidate, entry.expires
			}
		}
		c.versions[oldest].timer.Stop()
		delete(c.versions, oldest)
	}
	version.expires = time.Now().Add(downloadVersionTTL)
	c.versions[key] = version
	version.timer = time.AfterFunc(downloadVersionTTL, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.versions[key] == version {
			delete(c.versions, key)
		}
	})
}

func sameDownloadSource(before os.FileInfo, changed time.Time, after os.FileInfo, afterChanged time.Time) bool {
	return !changed.IsZero() && afterChanged == changed && os.SameFile(before, after) &&
		before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func (c *downloadVersionCache) live(key downloadVersionKey, file state.StoredFile) ([]byte, error) {
	input, err := os.Open(file.LocalPath)
	if err != nil {
		return nil, state.ErrSyncFileMissing
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != file.Size || file.Size > workspace.MaxAttachmentBytes {
		return nil, errDownloadVersionChanged
	}
	changed := downloadFileChangeTime(input, info)
	if previous, ok := c.find(key); ok && sameDownloadSource(previous.info, previous.changed, info, changed) {
		return previous.content, nil
	}
	content := make([]byte, file.Size)
	if _, err := io.ReadFull(input, content); err != nil {
		return nil, errDownloadVersionChanged
	}
	var extra [1]byte
	if _, err := input.Read(extra[:]); err != io.EOF || digest(content) != file.Checksum {
		return nil, errDownloadVersionChanged
	}
	// A concurrent writer can change the source without changing the verified response bytes.
	// Only reuse the copy when the source identity and change time span the entire read.
	if after, err := input.Stat(); err == nil && sameDownloadSource(info, changed, after, downloadFileChangeTime(input, after)) {
		c.remember(key, &downloadVersion{content: content, info: info, changed: changed})
	}
	return content, nil
}
