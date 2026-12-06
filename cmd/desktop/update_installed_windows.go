//go:build windows

package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

func installedCopyMatches(execPath string) bool {
	installDir := filepath.Dir(execPath)
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\`+desktopInstallDirName, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	location, _, err := key.GetStringValue("InstallLocation")
	_ = key.Close()
	if err != nil {
		return false
	}
	locationInfo, err := os.Stat(location)
	if err != nil || !locationInfo.IsDir() {
		return false
	}
	execDirInfo, err := os.Stat(installDir)
	if err != nil || !os.SameFile(locationInfo, execDirInfo) {
		return false
	}

	uninstall, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Uninstall\Tencent`+desktopInstallDirName,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return false
	}
	command, _, err := uninstall.GetStringValue("UninstallString")
	_ = uninstall.Close()
	return err == nil && command == `"`+filepath.Join(installDir, "uninstall.exe")+`"`
}
