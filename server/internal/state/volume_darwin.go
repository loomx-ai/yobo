package state

import (
	"encoding/hex"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func volumeUUID(path string) (string, error) {
	name, err := unix.BytePtrFromString(path)
	if err != nil {
		return "", err
	}
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Volattr: unix.ATTR_VOL_INFO | unix.ATTR_VOL_UUID}
	// getattrlist returns a uint32 length followed by the requested attributes.
	var result struct {
		Length uint32
		UUID   [16]byte
	}
	_, _, errno := syscall.Syscall6(unix.SYS_GETATTRLIST, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&result)), unsafe.Sizeof(result), 0, 0)
	if errno == unix.ENOTSUP || errno == unix.EINVAL {
		return "", nil // Filesystems without volume UUIDs retain the device check.
	}
	if errno != 0 {
		return "", errno
	}
	if result.Length != uint32(unsafe.Sizeof(result)) || result.UUID == [16]byte{} {
		return "", nil
	}
	return hex.EncodeToString(result.UUID[:]), nil
}
