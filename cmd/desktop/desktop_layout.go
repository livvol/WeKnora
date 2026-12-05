package main

import (
	"path/filepath"
)

// Windows on-disk layout shared by the installer, the portable package and the
// updater. Keep desktopInstallDirName in sync with InstallDir in
// cmd/desktop/build/windows/installer/project.nsi:
//
//	%LOCALAPPDATA%\Programs\WeKnora Lite   program files, written by the installer
//	%LOCALAPPDATA%\WeKnora Lite\data       SQLite database, shared by both forms
//
// Data deliberately sits beside the install directory rather than under it: the
// installer runs without elevation and the uninstaller removes $INSTDIR, so a
// database inside the program folder would either fail to be created under
// Program Files or disappear on uninstall.
const (
	desktopInstallDirName = "WeKnora Lite"
	desktopProgramsSubdir = "Programs"
)

// desktopInstalledDir is where the per-user installer places the program files.
func desktopInstalledDir(localAppData string) string {
	return filepath.Join(localAppData, desktopProgramsSubdir, desktopInstallDirName)
}
