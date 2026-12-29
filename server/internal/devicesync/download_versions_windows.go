package devicesync

import (
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func downloadFileChangeTime(file *os.File, _ os.FileInfo) time.Time {
	var basic struct {
		created, accessed, written, changed windows.Filetime
		attributes, _                       uint32
	}
	if err := windows.GetFileInformationByHandleEx(windows.Handle(file.Fd()), windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil || basic.changed == (windows.Filetime{}) {
		return time.Time{}
	}
	return time.Unix(0, basic.changed.Nanoseconds())
}
