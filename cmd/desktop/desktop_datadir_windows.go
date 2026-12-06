//go:build windows

package main

import (
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	driveRemovable = 2
	driveRemote    = 4
)

// desktopDriveIsRemovable reports whether dir lives on a removable or network
// volume, via GetDriveTypeW(DRIVE_REMOVABLE | DRIVE_REMOTE). Network shares are
// already rejected when a root is picked; a USB stick is allowed, but the
// migration leftovers are then the only copy that survives unplugging it.
func desktopDriveIsRemovable(dir string) bool {
	volume := filepath.VolumeName(dir)
	if volume == "" {
		return false
	}
	ptr, err := syscall.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return false
	}
	getDriveType := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")
	kind, _, _ := getDriveType.Call(uintptr(unsafe.Pointer(ptr)))
	return kind == driveRemovable || kind == driveRemote
}
