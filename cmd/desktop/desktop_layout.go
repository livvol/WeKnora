package main

import (
	"os"
	"path/filepath"
	"strings"
)

// Windows on-disk layout shared by the installer and the portable package.
// Keep desktopInstallDirName in sync with the data root used by
// windowsDesktopDataRoot:
//
//	%LOCALAPPDATA%\WeKnora Lite\data   SQLite database, shared by both forms
//
// The database deliberately lives beside (not under) the program directory: the
// installer runs without elevation and the uninstaller removes $INSTDIR, so a
// database inside the program folder would either fail to be created or
// disappear on uninstall. The program directory itself is user-selectable at
// install time (the default is %LOCALAPPDATA%\Programs\WeKnora Lite); the
// updater recognises an installed copy by the uninstall.exe marker the installer
// writes, not by this path.
const desktopInstallDirName = "WeKnora Lite"

// windowsDesktopDataRoot is %LOCALAPPDATA%\WeKnora Lite — a sibling of the
// Programs\WeKnora Lite install directory, not a child of it. Roaming %AppData%
// (os.UserConfigDir) is only a fallback: a SQLite database and its WAL files
// should not roam between machines.
func windowsDesktopDataRoot() (string, error) {
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		return filepath.Join(local, desktopInstallDirName), nil
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, desktopInstallDirName), nil
}

func desktopLocalFilesDir(home string) string {
	return filepath.Join(home, ".weknora", "data", "files")
}

func resolveDesktopDataPath(rawPath, defaultRelativePath, appSupportDir string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		trimmed = defaultRelativePath
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed)
	}
	trimmed = strings.TrimPrefix(trimmed, "."+string(filepath.Separator))
	return filepath.Join(appSupportDir, filepath.Clean(trimmed))
}
