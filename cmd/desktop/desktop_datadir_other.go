//go:build !windows

package main

// The data directory setting is Windows-only. These defaults keep shared code
// and non-Windows tests straightforward without weakening Windows checks.
func desktopDriveAllowsData(string) bool { return true }
func desktopDriveIsFixed(string) bool    { return true }
