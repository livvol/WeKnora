package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/Tencent/WeKnora/internal/logger"
)

const (
	desktopDataDBName    = "weknora.db"
	desktopDataFilesName = "files"
	// desktopDataCopySuffix marks a copy in progress. The real path only
	// appears after verification, so a crash never leaves a half-copied
	// database where the app would open it.
	desktopDataCopySuffix = ".wk-copy"
)

// desktopDataDirSupported reports whether this build exposes the data
// directory setting. Windows only: the installer puts the program under
// %LOCALAPPDATA%\Programs and the library somewhere on the system drive, which
// is the drive users run out of room on. macOS keeps its Application Support
// layout.
func desktopDataDirSupported() bool {
	return goruntime.GOOS == "windows"
}

// desktopDataLayout is one data root and the paths derived from it.
type desktopDataLayout struct {
	Root     string
	DBPath   string
	FilesDir string
}

// desktopDataDirState is what the settings page renders. It stays a struct here
// and is flattened into single-value bindings in app.go: the Wails bridge only
// carries primitives, and one JSON blob would just move the decoding to the
// frontend.
type desktopDataDirState struct {
	Supported      bool
	Preference     string
	ActiveDir      string
	ActiveFilesDir string
	DefaultDir     string
	PendingRestart bool
	LegacyDirs     []string
	LegacyBytes    int64
	CanClean       bool
	Error          string
}

// desktopDataMigration is the bookkeeping of one successful copy.
type desktopDataMigration struct {
	LegacyDirs  []string
	LegacyBytes int64
	// created lists the paths this attempt wrote, so a later failure can undo
	// them. A half-migrated target would otherwise be adopted by the next
	// start as an existing library and silently lose whatever was written
	// after the failed attempt.
	created []string
}

// configuredDataLayout holds the database and the uploads under one root, so
// picking D:\WeKnoraData moves the whole library there.
func configuredDataLayout(root string) desktopDataLayout {
	root = filepath.Clean(strings.TrimSpace(root))
	return desktopDataLayout{
		Root:     root,
		DBPath:   filepath.Join(root, desktopDataDBName),
		FilesDir: filepath.Join(root, desktopDataFilesName),
	}
}

// defaultDataLayout is where builds without the setting keep their data: the
// database under %LOCALAPPDATA%\WeKnora Lite\data, uploads under
// ~/.weknora/data/files. Both stay where they are on purpose — an upgrade must
// not relocate gigabytes of uploads for users who never asked.
func defaultDataLayout() (desktopDataLayout, error) {
	root, err := windowsDesktopDataRoot()
	if err != nil {
		return desktopDataLayout{}, err
	}
	return desktopDataLayout{
		Root:     root,
		DBPath:   resolveDesktopDataPath(os.Getenv("DB_PATH"), filepath.Join("data", desktopDataDBName), root),
		FilesDir: defaultDataFilesDir(),
	}, nil
}

// defaultDataFilesDir mirrors configureDesktopFileStorage: an absolute
// LOCAL_STORAGE_BASE_DIR is honoured, everything else becomes
// ~/.weknora/data/files.
func defaultDataFilesDir() string {
	if raw := strings.TrimSpace(os.Getenv("LOCAL_STORAGE_BASE_DIR")); filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return desktopLocalFilesDir(home)
}

// layoutFromPrefs rebuilds the layout a previous run used, so a migration
// copies from the directory the data is really in.
func layoutFromPrefs(pref desktopPrefs) desktopDataLayout {
	layout := desktopDataLayout{Root: pref.ActiveDBDir, FilesDir: pref.ActiveFilesDir}
	if dir := strings.TrimSpace(pref.ActiveDBDir); dir != "" {
		layout.DBPath = filepath.Join(dir, desktopDataDBName)
	}
	return layout
}

func desiredDataLayout(pref desktopPrefs) (desktopDataLayout, error) {
	if dir := strings.TrimSpace(pref.DataDir); dir != "" {
		return configuredDataLayout(dir), nil
	}
	return defaultDataLayout()
}

func sameDesktopDataLayout(a, b desktopDataLayout) bool {
	return filepath.Clean(a.DBPath) == filepath.Clean(b.DBPath) &&
		filepath.Clean(a.FilesDir) == filepath.Clean(b.FilesDir)
}

// applyDesktopDataDir resolves the data root for this run and, when the user
// changed it since the last run, copies the library to the new place first.
// It must run before anything opens the database: SQLite cannot be moved under
// a live connection, and the copy is what makes "change directory" safe.
func applyDesktopDataDir() (desktopDataLayout, error) {
	pref := loadDesktopPrefs()
	desired, err := desiredDataLayout(pref)
	if err != nil {
		return desktopDataLayout{}, err
	}
	active := layoutFromPrefs(pref)

	var applyErr error
	if active.DBPath != "" && !sameDesktopDataLayout(active, desired) {
		migrated, migrateErr := migrateDesktopData(active, desired)
		if migrateErr != nil {
			// Keep reading the library that is actually here: a half-migrated
			// state must never present an empty library to the user.
			applyErr = migrateErr
			desired = active
		} else {
			pref.LegacyDataDirs = appendUniqueDirs(pref.LegacyDataDirs, migrated.LegacyDirs...)
			pref.LegacyDataBytes += migrated.LegacyBytes
		}
	}

	if applyErr == nil {
		if err := os.MkdirAll(filepath.Dir(desired.DBPath), 0o755); err != nil {
			applyErr = fmt.Errorf("create data directory: %w", err)
		}
		if applyErr == nil && desired.FilesDir != "" {
			if err := os.MkdirAll(desired.FilesDir, 0o755); err != nil {
				applyErr = fmt.Errorf("create files directory: %w", err)
			}
		}
	}
	if applyErr != nil && active.DBPath != "" && !sameDesktopDataLayout(active, desired) {
		// Unplugged or read-only target: run from the old root, keep the
		// preference so the next start retries.
		desired = active
	}

	pref.ActiveDBDir = filepath.Dir(desired.DBPath)
	pref.ActiveFilesDir = desired.FilesDir
	pref.DataDirError = ""
	if applyErr != nil {
		pref.DataDirError = applyErr.Error()
		logger.Warnf(context.Background(), "Desktop data directory: %v", applyErr)
	}
	if err := saveDesktopPrefs(pref); err != nil {
		logger.Warnf(context.Background(), "Failed to persist desktop data directory state: %v", err)
	}
	return desired, applyErr
}

// migrateDesktopData copies the library to a new root. The source is kept: a
// failed verification must not destroy the only copy, so the leftover
// directory is offered for deletion in settings instead of being removed here.
// A database that already exists in the target is adopted as-is; nothing is
// overwritten, which is how a user points the app at a library they already
// have on another drive.
func migrateDesktopData(from, to desktopDataLayout) (desktopDataMigration, error) {
	migrated, err := copyDesktopData(from, to)
	if err != nil {
		for _, path := range migrated.created {
			if rmErr := os.RemoveAll(path); rmErr != nil {
				logger.Warnf(context.Background(), "Failed to roll back %s after a failed migration: %v", path, rmErr)
			}
		}
		return desktopDataMigration{}, err
	}
	return migrated, nil
}

func copyDesktopData(from, to desktopDataLayout) (desktopDataMigration, error) {
	var result desktopDataMigration

	if from.DBPath != "" && to.DBPath != "" && fileExists(from.DBPath) && !fileExists(to.DBPath) {
		if err := copyVerifiedFile(from.DBPath, to.DBPath, 0o600); err != nil {
			return result, fmt.Errorf("migrate database: %w", err)
		}
		result.created = append(result.created, to.DBPath)
		// A crashed session leaves WAL/SHM behind; they are part of the
		// database state, so they travel with it.
		for _, suffix := range []string{"-wal", "-shm"} {
			src := from.DBPath + suffix
			if !fileExists(src) {
				continue
			}
			if err := copyVerifiedFile(src, to.DBPath+suffix, 0o600); err != nil {
				return result, fmt.Errorf("migrate database%s: %w", suffix, err)
			}
			result.created = append(result.created, to.DBPath+suffix)
		}
		result.LegacyDirs = appendUniqueDirs(result.LegacyDirs, filepath.Dir(from.DBPath))
		result.LegacyBytes = fileSize(from.DBPath)
	}

	if from.FilesDir != "" && to.FilesDir != "" && dirExists(from.FilesDir) && !dirExists(to.FilesDir) {
		wantFiles, wantBytes, err := treeStats(from.FilesDir)
		if err != nil {
			return result, fmt.Errorf("inspect files directory: %w", err)
		}
		partial := to.FilesDir + desktopDataCopySuffix
		_ = os.RemoveAll(partial)
		if err := copyTree(from.FilesDir, partial); err != nil {
			_ = os.RemoveAll(partial)
			return result, fmt.Errorf("migrate files: %w", err)
		}
		gotFiles, gotBytes, err := treeStats(partial)
		if err != nil {
			_ = os.RemoveAll(partial)
			return result, fmt.Errorf("verify files directory: %w", err)
		}
		// Uploads are opaque blobs; a file count and byte total catch the
		// failures that matter here (truncation, skipped entries, disk full)
		// without hashing a multi-gigabyte library.
		if gotFiles != wantFiles || gotBytes != wantBytes {
			_ = os.RemoveAll(partial)
			return result, fmt.Errorf(
				"verify files directory: copied %d files/%d bytes, expected %d/%d",
				gotFiles, gotBytes, wantFiles, wantBytes)
		}
		if err := os.Rename(partial, to.FilesDir); err != nil {
			_ = os.RemoveAll(partial)
			return result, fmt.Errorf("finish files migration: %w", err)
		}
		result.created = append(result.created, to.FilesDir)
		result.LegacyDirs = appendUniqueDirs(result.LegacyDirs, from.FilesDir)
		result.LegacyBytes += gotBytes
		logger.Infof(context.Background(), "Migrated desktop files to %s", to.FilesDir)
	}

	return result, nil
}

// copyVerifiedFile copies src to dst through a temporary file and only then
// renames it into place, so dst is either absent or complete.
func copyVerifiedFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	partial := dst + desktopDataCopySuffix
	_ = os.Remove(partial)
	srcHash, err := copyFileHashing(src, partial, mode)
	if err != nil {
		_ = os.Remove(partial)
		return err
	}
	dstHash, err := hashFile(partial)
	if err != nil {
		_ = os.Remove(partial)
		return err
	}
	if srcHash != dstHash {
		_ = os.Remove(partial)
		return fmt.Errorf("verify %s: checksum mismatch", filepath.Base(src))
	}
	if err := os.Rename(partial, dst); err != nil {
		_ = os.Remove(partial)
		return err
	}
	return nil
}

func copyFileHashing(src, dst string, mode os.FileMode) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, hasher), in); err != nil {
		_ = out.Close()
		return "", err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func treeStats(root string) (files int, bytes int64, err error) {
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type().IsRegular() {
			info, infoErr := entry.Info()
			if infoErr != nil {
				return infoErr
			}
			files++
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes, err
}

// copyTree copies src (a directory tree of regular files) to dst. It is the
// cross-volume fallback for migrateLegacyDesktopData and the data-directory
// migration. Symlinks are skipped: the data directory holds only regular files
// and subdirectories.
func copyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, info.Mode().Perm())
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if err := copyTree(filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// loadDesktopDataDirState reads the persisted state for the settings page.
func loadDesktopDataDirState() desktopDataDirState {
	pref := loadDesktopPrefs()
	state := desktopDataDirState{
		Supported:   desktopDataDirSupported(),
		Preference:  pref.DataDir,
		LegacyDirs:  pref.LegacyDataDirs,
		LegacyBytes: pref.LegacyDataBytes,
		Error:       pref.DataDirError,
	}

	active := layoutFromPrefs(pref)
	if desired, err := desiredDataLayout(pref); err == nil {
		if active.DBPath == "" {
			active = desired
		} else {
			state.PendingRestart = !sameDesktopDataLayout(desired, active)
		}
	}
	if active.DBPath != "" {
		state.ActiveDir = filepath.Dir(active.DBPath)
	}
	state.ActiveFilesDir = active.FilesDir
	if def, err := defaultDataLayout(); err == nil && def.DBPath != "" {
		state.DefaultDir = filepath.Dir(def.DBPath)
	}
	// Deleting the old copy is the last step of a migration, and it is only
	// offered when the new location is a fixed disk: a library on a USB stick
	// can disappear, and then the leftovers are the only copy.
	state.CanClean = len(state.LegacyDirs) > 0 &&
		state.ActiveDir != "" && !desktopDriveIsRemovable(state.ActiveDir)
	return state
}

// validateDesktopDataDir accepts a directory the app can own: absolute, local
// disk, not the program directory (the uninstaller deletes that), writable.
func validateDesktopDataDir(dir string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return "", errors.New("data directory is required")
	}
	if !filepath.IsAbs(clean) {
		return "", errors.New("data directory must be an absolute path")
	}
	if strings.HasPrefix(clean, `\\`) {
		return "", errors.New("network shares are not supported: SQLite needs a local disk")
	}
	if clean == filepath.VolumeName(clean)+string(filepath.Separator) {
		return "", errors.New("pick a folder, not a whole drive")
	}
	if program := desktopProgramDir(); program != "" {
		if sameOrAncestor(clean, program) || sameOrAncestor(program, clean) {
			return "", errors.New("the program directory and its parents cannot hold the data: the uninstaller deletes them")
		}
	}
	if def, err := defaultDataLayout(); err == nil {
		for _, existing := range []string{def.Root, filepath.Dir(def.DBPath), def.FilesDir} {
			if existing != "" && filepath.Clean(existing) == clean {
				return "", errors.New("this is already the default data directory")
			}
		}
	}
	if err := os.MkdirAll(clean, 0o755); err != nil {
		return "", fmt.Errorf("cannot create %s: %w", clean, err)
	}
	probe, err := os.CreateTemp(clean, ".weknora-write-*")
	if err != nil {
		return "", fmt.Errorf("cannot write to %s: %w", clean, err)
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)
	return clean, nil
}

func saveDesktopDataDirPreference(dir string) error {
	clean, err := validateDesktopDataDir(dir)
	if err != nil {
		return err
	}
	pref := loadDesktopPrefs()
	pref.DataDir = clean
	pref.DataDirError = ""
	return saveDesktopPrefs(pref)
}

// cleanDesktopLegacyData removes the directories a migration left behind, after
// the user confirms in settings. Every entry is re-checked against the active
// data and the program directory: the list comes from disk, and a hand-edited
// prefs file must not turn this into "delete anything".
func cleanDesktopLegacyData() error {
	pref := loadDesktopPrefs()
	if len(pref.LegacyDataDirs) == 0 {
		return nil
	}
	active := layoutFromPrefs(pref)
	if desktopDriveIsRemovable(active.Root) {
		return errors.New("data lives on a removable drive: keeping the old copy")
	}

	kept := make([]string, 0, len(pref.LegacyDataDirs))
	var firstErr error
	for _, dir := range pref.LegacyDataDirs {
		if err := guardLegacyDataDir(dir, active); err != nil {
			kept = append(kept, dir)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			kept = append(kept, dir)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	pref.LegacyDataDirs = kept
	if len(kept) == 0 {
		pref.LegacyDataBytes = 0
	}
	if err := saveDesktopPrefs(pref); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func guardLegacyDataDir(dir string, active desktopDataLayout) error {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" || !filepath.IsAbs(dir) {
		return fmt.Errorf("refusing to delete %q: not an absolute path", dir)
	}
	if dir == filepath.VolumeName(dir)+string(filepath.Separator) {
		return fmt.Errorf("refusing to delete drive root %s", dir)
	}
	for _, keep := range []string{active.Root, active.FilesDir, filepath.Dir(active.DBPath)} {
		if keep == "" {
			continue
		}
		if sameOrAncestor(dir, keep) {
			return fmt.Errorf("refusing to delete %s: it holds active data", dir)
		}
	}
	if program := desktopProgramDir(); program != "" &&
		(sameOrAncestor(dir, program) || sameOrAncestor(program, dir)) {
		return fmt.Errorf("refusing to delete %s: it holds the program", dir)
	}
	return nil
}

// sameOrAncestor reports whether ancestor is path or one of its parents.
func sameOrAncestor(ancestor, path string) bool {
	ancestor = filepath.Clean(ancestor)
	path = filepath.Clean(path)
	if ancestor == path {
		return true
	}
	rel, err := filepath.Rel(ancestor, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func desktopProgramDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

func appendUniqueDirs(existing []string, add ...string) []string {
	for _, dir := range add {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		dir = filepath.Clean(dir)
		seen := false
		for _, item := range existing {
			if item == dir {
				seen = true
				break
			}
		}
		if !seen {
			existing = append(existing, dir)
		}
	}
	return existing
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}
