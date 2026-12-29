package devicesync

import (
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func downloadFileChangeTime(_ *os.File, info os.FileInfo) time.Time {
	stat := info.Sys().(*syscall.Stat_t)
	changed := time.Unix(stat.Ctim.Unix())
	var currentTick unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_REALTIME_COARSE, &currentTick); err != nil || !changed.Before(time.Unix(currentTick.Unix())) {
		return time.Time{}
	}
	return changed
}
