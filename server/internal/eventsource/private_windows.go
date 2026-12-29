package eventsource

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func privateWorkerFile(file *os.File, _ os.FileInfo) bool {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	security, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	trusted := func(sid *windows.SID) bool {
		return sid != nil && (sid.Equals(user.User.Sid) || sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid))
	}
	owner, _, err := security.Owner()
	if err != nil || !trusted(owner) {
		return false
	}
	acl, _, err := security.DACL()
	if err != nil || acl == nil {
		return false
	}
	for index := range uint32(acl.AceCount) {
		var entry *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, index, &entry) != nil {
			return false
		}
		if entry.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || entry.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !trusted((*windows.SID)(unsafe.Pointer(&entry.SidStart))) {
			return false
		}
	}
	return true
}
