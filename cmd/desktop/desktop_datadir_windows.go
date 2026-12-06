//go:build windows

package main

import (
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	driveRemovable = 2
	driveFixed     = 3
	driveRemote    = 4
)

// desktopDriveType is replaceable by focused Windows tests. Unknown, invalid,
// and unavailable roots must never be treated as fixed disks.
var desktopDriveType = func(dir string) (uintptr, bool) {
	volume := filepath.VolumeName(dir)
	if volume == "" {
		return 0, false
	}
	ptr, err := syscall.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return 0, false
	}
	getDriveType := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")
	kind, _, _ := getDriveType.Call(uintptr(unsafe.Pointer(ptr)))
	return kind, true
}

// Data may be placed on a fixed disk or deliberately on a removable disk.
// Remote, unknown, and unavailable volumes are not valid SQLite destinations.
func desktopDriveAllowsData(dir string) bool {
	kind, ok := desktopDriveType(dir)
	return ok && (kind == driveFixed || kind == driveRemovable)
}

// Cleanup is fail-closed: the active library must be positively identified as
// accessible on a fixed disk before the old copy can be deleted.
func desktopDriveIsFixed(dir string) bool {
	kind, ok := desktopDriveType(dir)
	return ok && kind == driveFixed
}
