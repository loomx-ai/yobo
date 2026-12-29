//go:build !darwin && !linux && !windows

package devicesync

import (
	"os"
	"time"
)

func downloadFileChangeTime(*os.File, os.FileInfo) time.Time { return time.Time{} }
