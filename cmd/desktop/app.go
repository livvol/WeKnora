package main

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// App holds Wails-bound state for the desktop shell.
type App struct {
	ctx           context.Context
	setupToken    string
	backendURL    string
	apiLanBaseURL string
	listenPublic  bool
	shutdownCh    chan struct{}
	shutdownDone  chan struct{}
	pickingDir    atomic.Bool
}

// NewApp creates a new App application struct.
func NewApp() *App {
	return &App{
		shutdownCh:   make(chan struct{}, 1),
		shutdownDone: make(chan struct{}),
	}
}

// startup is called when the application starts.
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

func (a *App) shutdown(ctx context.Context) {
	select {
	case a.shutdownCh <- struct{}{}:
	default:
	}
	<-a.shutdownDone
}

// GetAPIBaseURL returns the local HTTP base URL for REST API calls (e.g. http://127.0.0.1:PORT/api/v1).
// The desktop shell proxies the webview to this address; window.location.origin is not the API host.
func (a *App) GetAPIBaseURL() string {
	if a.backendURL == "" {
		return ""
	}
	return strings.TrimRight(a.backendURL, "/") + "/api/v1"
}

// GetDesktopHTTPPortSetting returns the saved local API port (0 = random port each launch).
func (a *App) GetDesktopHTTPPortSetting() int {
	return LoadDesktopPrefsHTTPPort()
}

// SetDesktopHTTPPortSetting saves the preferred local API port to application support. Restart the app for it to take effect unless it matches the current listener.
func (a *App) SetDesktopHTTPPortSetting(port int) error {
	return SaveDesktopHTTPPortPreference(port)
}

// GetDesktopHTTPBindPublicSetting returns whether API listens on all interfaces (0.0.0.0).
func (a *App) GetDesktopHTTPBindPublicSetting() bool {
	return LoadDesktopHTTPBindPublic()
}

// SetDesktopHTTPBindPublicSetting saves LAN/public listen preference. Restart the app for it to take effect.
func (a *App) SetDesktopHTTPBindPublicSetting(v bool) error {
	return SaveDesktopHTTPBindPublicPreference(v)
}

// GetAPILanBaseURL returns a suggested base URL for other devices on the LAN (…/api/v1), or empty if not in bind-public mode or IP detection failed.
func (a *App) GetAPILanBaseURL() string {
	return a.apiLanBaseURL
}

// GetDesktopListenPublicActive is true when this session’s API server is listening on all interfaces (runtime), not the saved preference.
func (a *App) GetDesktopListenPublicActive() bool {
	return a.listenPublic
}

// CheckForUpdates manually triggers the update check from the frontend.
func (a *App) CheckForUpdates() {
	if a.ctx != nil {
		checkUpdate(a.ctx, desktopAboutVersion(), true, false)
	}
}

// AutoCheckForUpdates silently checks for updates and downloads them.
func (a *App) AutoCheckForUpdates() {
	if a.ctx != nil {
		checkUpdate(a.ctx, desktopAboutVersion(), false, true)
	}
}

// GetAutoSetupToken exposes the per-process capability only through the native bridge.
func (a *App) GetAutoSetupToken() string { return a.setupToken }

// GetApprovalMode returns the machine-local sandbox approval mode.
func (a *App) GetApprovalMode() string {
	return LoadApprovalMode()
}

// SetApprovalMode persists the default approval mode ("ask" or "auto").
func (a *App) SetApprovalMode(mode string) error {
	return SaveApprovalMode(mode)
}

// GetProjectDirs returns the user-approved project directories.
func (a *App) GetProjectDirs() []string {
	return LoadProjectDirs()
}

// RemoveProjectDir drops one approved directory. The only way to add a
// directory is PickProjectDir; typed replacement of the whole list is not
// an authorization path.
func (a *App) RemoveProjectDir(dir string) error {
	return removeApprovedProjectDir(dir)
}

// PickProjectDir opens the system directory picker and appends the result to
// the approved list. Users must pick a folder this way; typed paths are not
// an authorization path.
func (a *App) PickProjectDir() (string, error) {
	dir, err := a.pickDirectory("Select Project Directory")
	if err != nil {
		return "", err
	}
	return appendApprovedProjectDir(dir)
}

// GetDesktopDataDirSupported reports whether this platform has the data
// directory setting (Windows only).
func (a *App) GetDesktopDataDirSupported() bool { return desktopDataDirSupported() }

// GetDesktopDataDir returns the data root the user picked, or "" for the
// platform default. The value only takes effect after a restart, because the
// library is copied over before the database is opened.
func (a *App) GetDesktopDataDir() string { return loadDesktopDataDirState().Preference }

// GetDesktopDataDirActive is the directory holding the database in use now.
func (a *App) GetDesktopDataDirActive() string { return loadDesktopDataDirState().ActiveDir }

// GetDesktopDataDirActiveFiles is where uploads are stored in use now.
func (a *App) GetDesktopDataDirActiveFiles() string { return loadDesktopDataDirState().ActiveFilesDir }

// GetDesktopDataDirDefault is the platform default data directory.
func (a *App) GetDesktopDataDirDefault() string { return loadDesktopDataDirState().DefaultDir }

// GetDesktopDataDirPendingRestart is true when the saved directory differs
// from the one this process is using, i.e. a migration is waiting for restart.
func (a *App) GetDesktopDataDirPendingRestart() bool { return loadDesktopDataDirState().PendingRestart }

// GetDesktopDataDirError explains why the saved directory is not in use (copy
// failed, drive missing, ...). Empty when everything applied.
func (a *App) GetDesktopDataDirError() string { return loadDesktopDataDirState().Error }

// GetDesktopLegacyDataDirs lists directories a migration copied from. They are
// only removed when the user asks for it.
func (a *App) GetDesktopLegacyDataDirs() []string { return loadDesktopDataDirState().LegacyDirs }

// GetDesktopLegacyDataBytes is the size of those leftovers, captured when the
// copy was made.
func (a *App) GetDesktopLegacyDataBytes() int64 { return loadDesktopDataDirState().LegacyBytes }

// CanCleanDesktopLegacyData is false when the library now lives on removable
// media: the leftovers are then the only copy that survives unplugging it.
func (a *App) CanCleanDesktopLegacyData() bool { return loadDesktopDataDirState().CanClean }

// HasDesktopDataDirExistingLibrary lets the confirmation dialog distinguish a
// copy into an empty folder from adopting an existing target database.
func (a *App) HasDesktopDataDirExistingLibrary(dir string) bool {
	return fileExists(configuredDataLayout(dir).DBPath)
}

// SetDesktopDataDir validates and saves the new root. Validation creates the
// folder and proves it is writable; the copy itself runs on the next start.
func (a *App) SetDesktopDataDir(dir string) error { return saveDesktopDataDirPreference(dir) }

// PickDesktopDataDir opens the system folder picker. Nothing is saved until the
// user confirms and the frontend calls SetDesktopDataDir.
func (a *App) PickDesktopDataDir() (string, error) {
	return a.pickDirectory("Select Data Directory")
}

// CleanDesktopLegacyData deletes only files recorded by a migration manifest.
// Every path is re-checked against the active data and the program directory.
func (a *App) CleanDesktopLegacyData() error { return cleanDesktopLegacyData() }

func (a *App) pickDirectory(title string) (string, error) {
	if !a.pickingDir.CompareAndSwap(false, true) {
		return "", fmt.Errorf("a folder picker is already open")
	}
	defer a.pickingDir.Store(false)

	return wailsruntime.OpenDirectoryDialog(a.ctx, wailsruntime.OpenDialogOptions{
		Title:                title,
		CanCreateDirectories: true,
	})
}
