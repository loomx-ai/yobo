package devicesync

import (
	"os"
	"syscall"
	"time"
)

func downloadFileChangeTime(_ *os.File, info os.FileInfo) time.Time {
	stat := info.Sys().(*syscall.Stat_t)
	return time.Unix(stat.Ctimespec.Unix())
}
