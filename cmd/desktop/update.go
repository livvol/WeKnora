package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/logger"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/mod/semver"
)

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	HTMLURL string        `json:"html_url"`
	Assets  []githubAsset `json:"assets"`
}

// updateRepo is the "owner/repo" whose GitHub releases this build checks.
// Release builds inject the fork (-X main.updateRepo=owner/repo); the default
// keeps an unmodified upstream build pointed at upstream. A fork must override
// it, because upstream releases carry no installers.
var updateRepo = "Tencent/WeKnora"

func latestReleaseURL() string {
	return fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", updateRepo)
}

// normalizeReleaseTag maps a tag onto the vMAJOR.MINOR.PATCH form that the
// semver comparison below expects. Upstream tags are already "v0.9.1" and pass
// through unchanged; a fork that prefixes its tags to avoid colliding with
// upstream ("win-v0.9.1") would otherwise fail semver.IsValid and silently
// report "up to date" forever.
func normalizeReleaseTag(tag string) string {
	tag = strings.TrimSpace(tag)
	tag = strings.TrimPrefix(tag, "win-v")
	tag = strings.TrimPrefix(tag, "win-")
	if !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	return tag
}

func checkUpdate(ctx context.Context, currentVersion string, showUpToDate bool, autoDownload bool) {
	go func() {
		if currentVersion == "unknown" || currentVersion == "" {
			if showUpToDate {
				wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
					Type:          wailsruntime.InfoDialog,
					Title:         "Check for Updates",
					Message:       "Unable to determine the current version. Cannot check for updates.",
					Buttons:       []string{"OK"},
					DefaultButton: "OK",
				})
			}
			return
		}

		if !strings.HasPrefix(currentVersion, "v") {
			currentVersion = "v" + currentVersion
		}

		client := &http.Client{Timeout: 10 * time.Second}
		req, err := http.NewRequest("GET", latestReleaseURL(), nil)
		if err != nil {
			logger.Warnf(context.Background(), "Check update failed: %v", err)
			return
		}

		// Add User-Agent header which is required/recommended by GitHub API
		req.Header.Set("User-Agent", "WeKnora-Lite-Desktop-App")

		// Add Authorization header if GITHUB_TOKEN is present to increase rate limit
		if token := os.Getenv("GITHUB_TOKEN"); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}

		resp, err := client.Do(req)
		if err != nil {
			logger.Warnf(context.Background(), "Check update failed: %v", err)
			if showUpToDate {
				wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
					Type:          wailsruntime.ErrorDialog,
					Title:         "Check Update Failed",
					Message:       fmt.Sprintf("Failed to connect to GitHub to check for updates:\n%v", err),
					Buttons:       []string{"OK"},
					DefaultButton: "OK",
				})
			}
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			logger.Warnf(context.Background(), "GitHub API returned status code: %d", resp.StatusCode)
			if showUpToDate {
				msg := fmt.Sprintf("GitHub API returned an unexpected status code: %d", resp.StatusCode)
				if resp.StatusCode == 403 {
					msg = "GitHub API rate limit exceeded. Please try again later."
				}
				wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
					Type:          wailsruntime.ErrorDialog,
					Title:         "Check Update Failed",
					Message:       msg,
					Buttons:       []string{"OK"},
					DefaultButton: "OK",
				})
			}
			return
		}

		var release githubRelease
		if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
			logger.Warnf(context.Background(), "Failed to parse release info: %v", err)
			return
		}

		latestVersion := normalizeReleaseTag(release.TagName)

		if semver.IsValid(latestVersion) && semver.IsValid(currentVersion) {
			if semver.Compare(latestVersion, currentVersion) > 0 {
				assetURL, assetName := findBestAsset(release.Assets, runtime.GOOS, runtime.GOARCH)
				// A portable (unzipped) copy shares the per-user data directory
				// but not the install directory, so a silent install would add a
				// second copy instead of replacing this one. Those builds are
				// sent to the release page instead of updating in place.
				canSelfUpdate := selfUpdateSupported()

				// Windows releases publish a "<asset>.sha256" sidecar for every
				// asset. Verify the download against it before executing and
				// refuse to install if the sidecar is missing or unreadable, so
				// we never run an unverified binary. Non-Windows updates keep the
				// previous behaviour (their releases may not carry sidecars).
				var expectedSHA string
				if runtime.GOOS == "windows" && canSelfUpdate && assetURL != "" {
					sum, err := releaseChecksum(release.Assets, assetName)
					if err != nil {
						logger.Warnf(context.Background(), "Refusing to update: %v", err)
						if !autoDownload {
							wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
								Type:          wailsruntime.ErrorDialog,
								Title:         "Update Failed",
								Message:       fmt.Sprintf("Could not verify the update checksum:\n%v", err),
								Buttons:       []string{"OK"},
								DefaultButton: "OK",
							})
						}
						return
					}
					expectedSHA = sum
				}

				if autoDownload {
					if canSelfUpdate && assetURL != "" {
						// Silent download in background
						downloadAndInstall(ctx, assetURL, assetName, expectedSHA, currentVersion, latestVersion, true)
					}
					return
				}

				msg := fmt.Sprintf("A new version of WeKnora Lite is available!\n\nCurrent version: %s\nLatest version: %s\n\nWould you like to download it now?", currentVersion, latestVersion)
				choice, _ := wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
					Type:          wailsruntime.InfoDialog,
					Title:         "Update Available",
					Message:       msg,
					Buttons:       []string{"Download", "Cancel"},
					DefaultButton: "Download",
				})
				if choice == "Download" {
					if canSelfUpdate && assetURL != "" {
						downloadAndInstall(ctx, assetURL, assetName, expectedSHA, currentVersion, latestVersion, false)
					} else {
						// Portable copy, or a release without a suitable asset:
						// fall back to opening the release page.
						wailsruntime.BrowserOpenURL(ctx, release.HTMLURL)
					}
				}
				return
			}
		}

		if showUpToDate {
			wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
				Type:          wailsruntime.InfoDialog,
				Title:         "Up to Date",
				Message:       fmt.Sprintf("You are using the latest version of WeKnora Lite.\n\nCurrent version: %s", currentVersion),
				Buttons:       []string{"OK"},
				DefaultButton: "OK",
			})
		}
	}()
}

func findBestAsset(assets []githubAsset, goos, goarch string) (string, string) {
	// Checksum sidecars repeat the os/arch words of the artifact they describe,
	// so every substring pass below would happily hand back "...setup.exe.sha256"
	// as the binary to download and run. They are text, never runnable, and are
	// read by releaseChecksum instead.
	assets = withoutChecksumSidecars(assets)

	osKeyword := ""
	switch goos {
	case "darwin":
		osKeyword = "mac"
	case "windows":
		osKeyword = "win"
	case "linux":
		osKeyword = "linux"
	}

	archKeyword := ""
	switch goarch {
	case "amd64":
		archKeyword = "amd64"
	case "arm64":
		archKeyword = "arm64"
	}

	// 1a. Windows: prefer the installer over the portable .zip. Both carry
	// "win" and "amd64" in their names and applyUpdateAndRestart runs the
	// download with "/S" (a silent NSIS install), which a .zip cannot honour.
	// Without this pass the update would pick whichever asset the release lists
	// first.
	if goos == "windows" {
		for _, asset := range assets {
			name := strings.ToLower(asset.Name)
			if strings.HasSuffix(name, ".exe") && strings.Contains(name, osKeyword) &&
				(strings.Contains(name, archKeyword) || strings.Contains(name, "universal")) {
				return asset.BrowserDownloadURL, asset.Name
			}
		}
	}

	// 1. Try to match both OS and Arch
	for _, asset := range assets {
		name := strings.ToLower(asset.Name)
		if strings.Contains(name, osKeyword) && (strings.Contains(name, archKeyword) || strings.Contains(name, "universal") || strings.Contains(name, "aarch64")) {
			return asset.BrowserDownloadURL, asset.Name
		}
	}

	// 2. Try to match OS only (e.g. universal binaries without arch in name)
	for _, asset := range assets {
		name := strings.ToLower(asset.Name)
		if strings.Contains(name, osKeyword) {
			return asset.BrowserDownloadURL, asset.Name
		}
	}

	// 3. MacOS specific fallback (e.g. .dmg)
	if goos == "darwin" {
		for _, asset := range assets {
			if strings.HasSuffix(strings.ToLower(asset.Name), ".dmg") {
				return asset.BrowserDownloadURL, asset.Name
			}
		}
	}

	// 4. Windows specific fallback (e.g. .exe)
	if goos == "windows" {
		for _, asset := range assets {
			if strings.HasSuffix(strings.ToLower(asset.Name), ".exe") {
				return asset.BrowserDownloadURL, asset.Name
			}
		}
	}

	return "", ""
}

func withoutChecksumSidecars(assets []githubAsset) []githubAsset {
	kept := make([]githubAsset, 0, len(assets))
	for _, asset := range assets {
		if strings.HasSuffix(strings.ToLower(strings.TrimSpace(asset.Name)), ".sha256") {
			continue
		}
		kept = append(kept, asset)
	}
	return kept
}

// selfUpdateSupported reports whether this process is the copy the installer
// manages. On Windows the update is applied by running the download with "/S",
// which installs into the installer's own directory: for an installed copy that
// replaces the running program, while a portable copy would stay untouched and
// gain a second installation beside it.
func selfUpdateSupported() bool {
	if runtime.GOOS != "windows" {
		return true
	}
	execPath, err := os.Executable()
	if err != nil {
		return false
	}
	// The file alone is insufficient: an installed directory can itself be
	// copied and used as a portable build. Match both the HKCU install location
	// and uninstall command to this executable's actual directory.
	if _, err = os.Stat(filepath.Join(filepath.Dir(execPath), "uninstall.exe")); err != nil {
		return false
	}
	return installedCopyMatches(execPath)
}

// updateDownloadTimeout bounds the installer download. It is far larger than
// the 10s API timeout above because the installer is tens to hundreds of MB.
const updateDownloadTimeout = 15 * time.Minute

// maxUpdateDownloadSize caps the installer download so a streaming or bogus
// response cannot fill the temp disk. The real installers are far smaller.
const maxUpdateDownloadSize = 512 << 20

func downloadAndInstall(ctx context.Context, url, filename, expectedSHA, currentVersion, latestVersion string, silent bool) {
	tempDir := os.TempDir()
	// Use a unique name so a leftover file from an earlier run cannot be picked
	// up by accident and concurrent checks do not collide.
	savePath := filepath.Join(tempDir, fmt.Sprintf("weknora-update-%d-%s", time.Now().UnixNano(), filename))

	go func() {
		handedOff := false
		defer func() {
			if !handedOff {
				_ = os.Remove(savePath)
			}
		}()
		logger.Infof(context.Background(), "Starting download from %s to %s", url, savePath)
		client := &http.Client{Timeout: updateDownloadTimeout}
		resp, err := client.Get(url)
		if err != nil {
			downloadFailed(ctx, silent, "Download Failed", fmt.Sprintf("Failed to download the update:\n%v", err))
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			downloadFailed(ctx, silent, "Download Failed", fmt.Sprintf("Server returned status: %d", resp.StatusCode))
			return
		}

		out, err := os.Create(savePath)
		if err != nil {
			downloadFailed(ctx, silent, "Save Failed", fmt.Sprintf("Failed to save the update file:\n%v", err))
			return
		}

		// Cap the copy at max+1 so an oversized or streaming body cannot fill
		// the disk; the extra byte lets us distinguish "at the cap" from "over".
		written, err := io.Copy(out, io.LimitReader(resp.Body, maxUpdateDownloadSize+1))
		closeErr := out.Close()
		if err != nil {
			downloadFailed(ctx, silent, "Download Error", fmt.Sprintf("An error occurred while downloading:\n%v", err))
			return
		}
		if closeErr != nil {
			downloadFailed(ctx, silent, "Download Error", fmt.Sprintf("Failed to finalize the update file:\n%v", closeErr))
			return
		}
		if written > maxUpdateDownloadSize {
			downloadFailed(ctx, silent, "Download Failed", "The update file is larger than expected; aborting.")
			return
		}

		// Verify against the published .sha256 sidecar before executing. This
		// catches truncation and an inconsistent MITM; it does not stop a fully
		// compromised release account (which could publish a matching hash),
		// for which code-signing is the stronger defence.
		if expectedSHA != "" {
			actual, err := sha256Hex(savePath)
			if err != nil {
				downloadFailed(ctx, silent, "Verification Failed", fmt.Sprintf("Failed to read the downloaded file for verification:\n%v", err))
				return
			}
			if !strings.EqualFold(actual, expectedSHA) {
				logger.Warnf(context.Background(), "Update checksum mismatch: expected %s, got %s", expectedSHA, actual)
				downloadFailed(ctx, silent, "Verification Failed", "The downloaded update failed integrity verification. It will not be installed.")
				return
			}
		}

		logger.Infof(context.Background(), "Download completed successfully: %s", savePath)

		// Prompt user to restart
		choice, _ := wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
			Type:          wailsruntime.InfoDialog,
			Title:         "Update Ready",
			Message:       fmt.Sprintf("WeKnora Lite %s has been downloaded successfully.\n\nWould you like to restart and install the new version now?", latestVersion),
			Buttons:       []string{"Restart Now", "Later"},
			DefaultButton: "Restart Now",
		})

		if choice == "Restart Now" {
			// The platform handler owns the installer only after a successful
			// handoff. On "Later" and every earlier failure, cleanup removes it.
			handedOff = applyUpdateAndRestart(ctx, savePath)
		}
	}()
}

// downloadFailed logs an update failure and, outside silent mode, shows an
// error dialog. It keeps the many downloadAndInstall error branches consistent.
func downloadFailed(ctx context.Context, silent bool, title, message string) {
	logger.Warnf(context.Background(), "%s: %s", title, message)
	if !silent {
		wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
			Type:          wailsruntime.ErrorDialog,
			Title:         title,
			Message:       message,
			Buttons:       []string{"OK"},
			DefaultButton: "OK",
		})
	}
}

// sha256Hex returns the lower-case hex SHA-256 of the file at path.
func sha256Hex(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// releaseChecksum returns the hex SHA-256 published beside the given asset, or
// an error if the sidecar is missing or cannot be fetched/parsed. The Windows
// workflow publishes a "<asset>.sha256" sidecar for every asset, so an updater
// can verify the download before executing it.
func releaseChecksum(assets []githubAsset, filename string) (string, error) {
	sidecar := filename + ".sha256"
	var url string
	for _, asset := range assets {
		if strings.EqualFold(asset.Name, sidecar) {
			url = asset.BrowserDownloadURL
			break
		}
	}
	if url == "" {
		return "", fmt.Errorf("no checksum sidecar for %s", filename)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checksum sidecar returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(body))
	if len(fields) == 0 {
		return "", fmt.Errorf("empty checksum sidecar for %s", filename)
	}
	sum := strings.ToLower(fields[0])
	if len(sum) != 64 {
		return "", fmt.Errorf("unexpected checksum format in sidecar for %s", filename)
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return "", fmt.Errorf("unexpected checksum format in sidecar for %s: %w", filename, err)
	}
	return sum, nil
}

// desktopAboutVersion 优先使用构建脚本注入的 handler.Version，否则尝试读取仓库根目录 VERSION（本地 wails dev 等未带 ldflags 时）。
func desktopAboutVersion() string {
	if v := strings.TrimSpace(handler.Version); v != "" && v != "unknown" {
		return v
	}
	for _, p := range []string{
		"VERSION",
		filepath.Join("..", "..", "VERSION"),
		filepath.Join("..", "..", "..", "VERSION"),
	} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if v := strings.TrimSpace(string(b)); v != "" {
			return v
		}
	}
	return "unknown"
}

// applyUpdateAndRestart applies the downloaded update and restarts the application
func applyUpdateAndRestart(ctx context.Context, savePath string) bool {
	if runtime.GOOS == "windows" {
		scriptPath := filepath.Join(os.TempDir(), fmt.Sprintf("weknora_update_%d.bat", time.Now().UnixNano()))
		execPath, err := os.Executable()
		if err != nil {
			logger.Warnf(context.Background(), "Failed to get executable path: %v", err)
			return false
		}
		scriptContent := fmt.Sprintf(`@echo off
timeout /t 2 /nobreak
start /wait "" "%s" /S
if errorlevel 1 (
  echo Update installation failed. The verified installer was kept at "%s".
  start "" "%s"
  del "%%~f0"
  exit /b 1
)
del "%s"
start "" "%s"
del "%%~f0"
`, savePath, savePath, execPath, savePath, execPath)
		if err := os.WriteFile(scriptPath, []byte(scriptContent), 0755); err != nil {
			_ = os.Remove(scriptPath)
			logger.Warnf(context.Background(), "Failed to write update script: %v", err)
			return false
		}

		cmd := exec.Command("cmd.exe", "/C", "start", "/b", scriptPath)
		if err := cmd.Start(); err != nil {
			_ = os.Remove(scriptPath)
			logger.Warnf(context.Background(), "Failed to start update script: %v", err)
			return false
		}
		wailsruntime.Quit(ctx)

	} else if runtime.GOOS == "darwin" {
		if strings.HasSuffix(strings.ToLower(savePath), ".dmg") {
			go func() {
				execPath, err := os.Executable()
				if err != nil {
					logger.Warnf(context.Background(), "Failed to get executable path: %v", err)
					exec.Command("open", savePath).Start()
					wailsruntime.Quit(ctx)
					return
				}

				appBundlePath := filepath.Dir(filepath.Dir(filepath.Dir(execPath)))
				if !strings.HasSuffix(appBundlePath, ".app") {
					exec.Command("open", savePath).Start()
					wailsruntime.Quit(ctx)
					return
				}

				mountPoint := filepath.Join(os.TempDir(), "WeKnoraUpdateMount")
				os.MkdirAll(mountPoint, 0755)

				cmdMount := exec.Command("hdiutil", "attach", savePath, "-mountpoint", mountPoint, "-nobrowse", "-quiet")
				if err := cmdMount.Run(); err != nil {
					logger.Warnf(context.Background(), "Failed to mount dmg: %v", err)
					exec.Command("open", savePath).Start()
					wailsruntime.Quit(ctx)
					return
				}

				entries, err := os.ReadDir(mountPoint)
				if err != nil {
					exec.Command("hdiutil", "detach", mountPoint, "-force").Run()
					exec.Command("open", savePath).Start()
					wailsruntime.Quit(ctx)
					return
				}

				var newAppPath string
				for _, entry := range entries {
					if strings.HasSuffix(entry.Name(), ".app") {
						newAppPath = filepath.Join(mountPoint, entry.Name())
						break
					}
				}

				if newAppPath == "" {
					exec.Command("hdiutil", "detach", mountPoint, "-force").Run()
					exec.Command("open", savePath).Start()
					wailsruntime.Quit(ctx)
					return
				}

				appDir := filepath.Dir(appBundlePath)
				scriptPath := filepath.Join(os.TempDir(), "weknora_update.sh")
				scriptContent := fmt.Sprintf(`#!/bin/bash
sleep 2
if ! (rm -rf "%s" && cp -a "%s" "%s"); then
    osascript -e "do shell script \"rm -rf \\\"%s\\\" && cp -a \\\"%s\\\" \\\"%s\\\"\" with administrator privileges"
fi
hdiutil detach "%s" -force
open "%s"
rm "$0"
`, appBundlePath, newAppPath, appDir, appBundlePath, newAppPath, appDir, mountPoint, appBundlePath)

				os.WriteFile(scriptPath, []byte(scriptContent), 0755)

				exec.Command("bash", scriptPath).Start()
				wailsruntime.Quit(ctx)
			}()
		} else {
			exec.Command("open", savePath).Start()
			wailsruntime.Quit(ctx)
		}
	} else {
		exec.Command("xdg-open", savePath).Start()
		wailsruntime.Quit(ctx)
	}
	return true
}
