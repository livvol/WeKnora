//go:build !windows

package main

// desktopDriveIsRemovable is Windows-only: the data directory setting itself is
// not exposed on other platforms.
func desktopDriveIsRemovable(string) bool { return false }
