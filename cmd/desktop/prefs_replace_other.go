//go:build !windows

package main

import "os"

func replaceDesktopPrefsFile(from, to string) error {
	return os.Rename(from, to)
}
