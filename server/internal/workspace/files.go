package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"yobo/server/internal/platform"
)

func Directory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("Choose an absolute path for the working directory.")
	}
	real, e := filepath.EvalSymlinks(path)
	if e != nil {
		return "", fmt.Errorf("The working directory cannot be accessed: %w", e)
	}
	info, e := os.Stat(real)
	if e != nil || !info.IsDir() {
		return "", errors.New("The working directory does not exist or is not a directory.")
	}
	return real, nil
}
func LocalPath(path string) (string, error) {
	if path == "" {
		path = "."
	}
	if !filepath.IsLocal(path) {
		return "", errors.New("The path must be within the authorized working directory.")
	}
	return filepath.Clean(path), nil
}
func ReadLimited(f *os.File, limit int64) ([]byte, error) {
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("Only regular files can be read.")
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("The file exceeds the %d-byte limit.", limit)
	}
	return io.ReadAll(io.LimitReader(f, limit+1))
}
func FileVersion(root *os.Root, path string) (string, string, error) {
	f, e := root.Open(path)
	if errors.Is(e, os.ErrNotExist) {
		return "missing", "", nil
	}
	if e != nil {
		return "", "", e
	}
	b, e := ReadLimited(f, 20<<20)
	if e != nil {
		return "", "", e
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), string(b), nil
}

func VerifyChecksum(path, checksum string) error {
	data, err := os.ReadFile(path)
	sum := sha256.Sum256(data)
	if err != nil || hex.EncodeToString(sum[:]) != checksum {
		return errors.New("An explicit input file is missing or changed.")
	}
	return nil
}

const MaxAttachmentBytes = 20 << 20

func WriteAttachment(dir, id, filename string, source io.Reader) (File, string, error) {
	data, err := io.ReadAll(io.LimitReader(source, MaxAttachmentBytes+1))
	if err != nil {
		return File{}, "", errors.New("The attachment could not be read or is too large.")
	}
	return WriteAttachmentBytes(dir, id, filename, data)
}

// WriteAttachmentBytes persists the file and directory entry before any
// transaction publishes its metadata. Callers may already have bounded data.
func WriteAttachmentBytes(dir, id, filename string, data []byte) (File, string, error) {
	if len(data) > MaxAttachmentBytes {
		return File{}, "", errors.New("The attachment could not be read or is too large.")
	}
	name := filepath.Base(filename)
	dest := filepath.Join(dir, id+filepath.Ext(name))
	parent, err := os.Open(dir)
	if err != nil {
		return File{}, "", err
	}
	defer parent.Close()
	temp, err := os.CreateTemp(dir, ".attachment-*")
	if err != nil {
		return File{}, "", err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		return File{}, "", err
	}
	if err := platform.Rename(temp.Name(), dest); err != nil {
		return File{}, "", err
	}
	if err := platform.SyncDirectory(parent); err != nil {
		_ = os.Remove(dest)
		return File{}, "", err
	}
	sum := sha256.Sum256(data)
	return File{
		ID: id, Name: name, Size: int64(len(data)), Kind: "attachment", Checksum: hex.EncodeToString(sum[:]),
	}, dest, nil
}
