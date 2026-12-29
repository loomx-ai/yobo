//go:build unix

package platform

import (
	"os"
	"syscall"
)

func TryLock(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func Unlock(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
}

func DirectoryID(path string) (device, inode uint64, err error) {
	var stat syscall.Stat_t
	if err := syscall.Stat(path, &stat); err != nil {
		return 0, 0, err
	}
	return uint64(stat.Dev), uint64(stat.Ino), nil
}

func AvailableSpace(path string) (uint64, error) {
	var info syscall.Statfs_t
	if err := syscall.Statfs(path, &info); err != nil {
		return 0, err
	}
	return uint64(info.Bavail) * uint64(info.Bsize), nil
}

func Rename(source, destination string) error {
	return os.Rename(source, destination)
}

func SyncDirectory(dir *os.File) error {
	return dir.Sync()
}
