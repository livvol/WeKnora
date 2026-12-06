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

// desktopDataDirState is the settings page's data-directory snapshot.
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
	LegacyFiles []string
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
	layout.DBPath = strings.TrimSpace(pref.ActiveDBPath)
	if layout.DBPath == "" {
		if dir := strings.TrimSpace(pref.ActiveDBDir); dir != "" {
			layout.DBPath = filepath.Join(dir, desktopDataDBName)
		}
	}
	if layout.DBPath != "" {
		layout.Root = filepath.Dir(layout.DBPath)
	}
	return layout
}

// platformDefaultDataLayout is independent of DB_PATH and
// LOCAL_STORAGE_BASE_DIR. Startup replaces those variables with the active
// custom layout, so using them for the settings-page "Default" label would
// merely echo the custom path back to the user.
func platformDefaultDataLayout() (desktopDataLayout, error) {
	root, err := windowsDesktopDataRoot()
	if err != nil {
		return desktopDataLayout{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return desktopDataLayout{}, err
	}
	return desktopDataLayout{
		Root:     root,
		DBPath:   filepath.Join(root, "data", desktopDataDBName),
		FilesDir: desktopLocalFilesDir(home),
	}, nil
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
	var migrated desktopDataMigration
	didMigrate := false
	if active.DBPath != "" && !sameDesktopDataLayout(active, desired) {
		didMigrate = true
		var migrateErr error
		migrated, migrateErr = migrateDesktopData(active, desired)
		if migrateErr != nil {
			// Keep reading the library that is actually here: a half-migrated
			// state must never present an empty library to the user.
			applyErr = migrateErr
			desired = active
		} else {
			pref.LegacyDataDirs = appendUniquePaths(pref.LegacyDataDirs, migrated.LegacyDirs...)
			pref.LegacyDataFiles = appendUniquePaths(pref.LegacyDataFiles, migrated.LegacyFiles...)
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

	pref.ActiveDBPath = desired.DBPath
	pref.ActiveDBDir = filepath.Dir(desired.DBPath)
	pref.ActiveFilesDir = desired.FilesDir
	pref.DataDirError = ""
	if applyErr != nil {
		pref.DataDirError = applyErr.Error()
		logger.Warnf(context.Background(), "Desktop data directory: %v", applyErr)
	}
	if err := saveDesktopPrefs(pref); err != nil {
		if didMigrate && applyErr == nil {
			// Do not run from a layout that could not be committed. Otherwise the
			// next start would migrate again from a stale source.
			for _, path := range migrated.created {
				if rmErr := os.RemoveAll(path); rmErr != nil {
					logger.Warnf(context.Background(), "Failed to roll back %s after preference failure: %v", path, rmErr)
				}
			}
			desired = active
			applyErr = fmt.Errorf("persist migrated data directory: %w", err)
		} else {
			logger.Warnf(context.Background(), "Failed to persist desktop data directory state: %v", err)
		}
	}
	return desired, applyErr
}

// migrateDesktopData copies the library to a new root. The source is kept: a
// failed verification must not destroy the only copy, so the exact copied
// source files are offered for deletion in settings instead of being removed here.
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
	if err := validateDesktopDataMigrationPaths(from, to); err != nil {
		return result, err
	}
	if from.DBPath != "" && to.DBPath != "" &&
		filepath.Clean(from.DBPath) != filepath.Clean(to.DBPath) &&
		!fileExists(from.DBPath) && !fileExists(to.DBPath) {
		return result, fmt.Errorf("source database is unavailable: %s", from.DBPath)
	}
	if from.FilesDir != "" && to.FilesDir != "" &&
		filepath.Clean(from.FilesDir) != filepath.Clean(to.FilesDir) &&
		!dirExists(from.FilesDir) && !dirExists(to.FilesDir) {
		return result, fmt.Errorf("source files directory is unavailable: %s", from.FilesDir)
	}

	if from.DBPath != "" && to.DBPath != "" && fileExists(from.DBPath) && !fileExists(to.DBPath) {
		// Publish sidecars first and the main database last. The main file is
		// the commit marker: after a crash, its absence means "retry the whole
		// set"; its presence means all sidecars were already copied.
		for _, suffix := range []string{"-wal", "-shm"} {
			src := from.DBPath + suffix
			if !fileExists(src) {
				continue
			}
			dst := to.DBPath + suffix
			if info, err := os.Lstat(dst); err == nil {
				if info.IsDir() {
					return result, fmt.Errorf("migrate database%s: destination is a directory", suffix)
				}
				if err := os.Remove(dst); err != nil {
					return result, fmt.Errorf("replace partial database%s: %w", suffix, err)
				}
			} else if !os.IsNotExist(err) {
				return result, fmt.Errorf("inspect database%s destination: %w", suffix, err)
			}
			if err := copyVerifiedFile(src, dst, 0o600); err != nil {
				return result, fmt.Errorf("migrate database%s: %w", suffix, err)
			}
			result.created = append(result.created, dst)
			result.LegacyFiles = appendUniquePaths(result.LegacyFiles, src)
			result.LegacyBytes += fileSize(src)
		}
		if err := copyVerifiedFile(from.DBPath, to.DBPath, 0o600); err != nil {
			return result, fmt.Errorf("migrate database: %w", err)
		}
		result.created = append(result.created, to.DBPath)
		result.LegacyFiles = appendUniquePaths(result.LegacyFiles, from.DBPath)
		result.LegacyDirs = appendUniquePaths(result.LegacyDirs, filepath.Dir(from.DBPath))
		result.LegacyBytes += fileSize(from.DBPath)
	}

	if from.FilesDir != "" && to.FilesDir != "" && dirExists(from.FilesDir) && !dirExists(to.FilesDir) {
		wantFiles, wantBytes, err := treeStats(from.FilesDir)
		if err != nil {
			return result, fmt.Errorf("inspect files directory: %w", err)
		}
		partial := to.FilesDir + desktopDataCopySuffix
		_ = os.RemoveAll(partial)
		defer os.RemoveAll(partial)
		if err := copyTree(from.FilesDir, partial); err != nil {
			return result, fmt.Errorf("migrate files: %w", err)
		}
		gotFiles, gotBytes, err := treeStats(partial)
		if err != nil {
			return result, fmt.Errorf("verify files directory: %w", err)
		}
		// Uploads are opaque blobs; a file count and byte total catch the
		// failures that matter here (truncation, skipped entries, disk full)
		// without hashing a multi-gigabyte library.
		if len(gotFiles) != len(wantFiles) || gotBytes != wantBytes {
			return result, fmt.Errorf(
				"verify files directory: copied %d files/%d bytes, expected %d/%d",
				len(gotFiles), gotBytes, len(wantFiles), wantBytes)
		}
		if err := os.Rename(partial, to.FilesDir); err != nil {
			return result, fmt.Errorf("finish files migration: %w", err)
		}
		result.created = append(result.created, to.FilesDir)
		// Only the platform's dedicated upload directory is known to contain
		// exclusively app-owned files. A custom LOCAL_STORAGE_BASE_DIR may be
		// Documents or another mixed-use folder, so leave it for manual cleanup.
		if def, defErr := platformDefaultDataLayout(); defErr == nil &&
			filepath.Clean(from.FilesDir) == filepath.Clean(def.FilesDir) {
			result.LegacyFiles = appendUniquePaths(result.LegacyFiles, wantFiles...)
			result.LegacyDirs = appendUniquePaths(result.LegacyDirs, from.FilesDir)
			result.LegacyBytes += gotBytes
		}
		logger.Infof(context.Background(), "Migrated desktop files to %s", to.FilesDir)
	}

	return result, nil
}

func validateDesktopDataMigrationPaths(from, to desktopDataLayout) error {
	// Compare every changed source against every changed destination, not just
	// pairwise: a new uploads directory can sit inside the old database tree.
	var fromDirs, toDirs []string
	if filepath.Clean(from.DBPath) != filepath.Clean(to.DBPath) {
		fromDirs = append(fromDirs, filepath.Dir(from.DBPath))
		toDirs = append(toDirs, filepath.Dir(to.DBPath))
	}
	if filepath.Clean(from.FilesDir) != filepath.Clean(to.FilesDir) {
		fromDirs = append(fromDirs, from.FilesDir)
		toDirs = append(toDirs, to.FilesDir)
	}
	for _, source := range fromDirs {
		if source == "" || source == "." {
			continue
		}
		for _, target := range toDirs {
			if target == "" || target == "." {
				continue
			}
			if sameOrAncestor(source, target) || sameOrAncestor(target, source) {
				return fmt.Errorf("source and destination data directories must not overlap: %s and %s", source, target)
			}
		}
	}
	return nil
}

// copyVerifiedFile copies src to dst through a temporary file and only then
// renames it into place, so dst is either absent or complete.
func copyVerifiedFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	partial := dst + desktopDataCopySuffix
	_ = os.Remove(partial)
	defer os.Remove(partial)
	srcHash, err := copyFileHashing(src, partial, mode)
	if err != nil {
		return err
	}
	dstHash, err := hashFile(partial)
	if err != nil {
		return err
	}
	if srcHash != dstHash {
		return fmt.Errorf("verify %s: checksum mismatch", filepath.Base(src))
	}
	if err := os.Rename(partial, dst); err != nil {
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

func treeStats(root string) (files []string, bytes int64, err error) {
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic links are not supported in migrated data: %s", path)
		}
		if entry.Type().IsRegular() {
			info, infoErr := entry.Info()
			if infoErr != nil {
				return infoErr
			}
			files = append(files, path)
			bytes += info.Size()
		} else if !entry.IsDir() {
			return fmt.Errorf("unsupported non-regular file in migrated data: %s", path)
		}
		return nil
	})
	return files, bytes, err
}

// copyTree streams a tree of regular files to dst. Links and special files
// are rejected instead of being silently omitted before a source is deleted.
func copyTree(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
		return fmt.Errorf("unsupported link or special file: %s", src)
	}
	if !info.IsDir() {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		if err := out.Sync(); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := copyTree(filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyLegacyDesktopData(source, target string) error {
	if sameOrAncestor(source, target) || sameOrAncestor(target, source) {
		return fmt.Errorf("legacy source and destination must not overlap: %s and %s", source, target)
	}
	wantFiles, wantBytes, err := treeStats(source)
	if err != nil {
		return err
	}
	partial := target + desktopDataCopySuffix
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	defer os.RemoveAll(partial)
	if err := copyTree(source, partial); err != nil {
		return err
	}
	gotFiles, gotBytes, err := treeStats(partial)
	if err != nil {
		return err
	}
	if len(gotFiles) != len(wantFiles) || gotBytes != wantBytes {
		return fmt.Errorf("verify legacy data: copied %d files/%d bytes, expected %d/%d", len(gotFiles), gotBytes, len(wantFiles), wantBytes)
	}
	if err := os.Rename(partial, target); err != nil {
		return err
	}
	return os.RemoveAll(source)
}

// loadDesktopDataDirState reads the persisted state for the settings page.
func loadDesktopDataDirState() (desktopDataDirState, error) {
	state := desktopDataDirState{Supported: desktopDataDirSupported()}
	if !state.Supported {
		return state, nil
	}

	pref := loadDesktopPrefs()
	state.Preference = pref.DataDir
	state.LegacyDirs = pref.LegacyDataDirs
	state.LegacyBytes = pref.LegacyDataBytes
	state.Error = pref.DataDirError

	active := layoutFromPrefs(pref)
	desired, err := desiredDataLayout(pref)
	if err != nil {
		return state, err
	}
	if active.DBPath == "" {
		active = desired
	} else {
		state.PendingRestart = !sameDesktopDataLayout(desired, active)
	}
	if active.DBPath != "" {
		state.ActiveDir = filepath.Dir(active.DBPath)
	}
	state.ActiveFilesDir = active.FilesDir
	def, err := platformDefaultDataLayout()
	if err != nil {
		return state, err
	}
	if def.DBPath != "" {
		state.DefaultDir = filepath.Dir(def.DBPath)
	}
	// Deleting the old copy is the last step of a migration, and it is only
	// offered when the new location is a fixed disk: a library on a USB stick
	// can disappear, and then the leftovers are the only copy.
	state.CanClean = len(pref.LegacyDataFiles) > 0 &&
		state.ActiveDir != "" && desktopDriveIsFixed(state.ActiveDir) && fileExists(active.DBPath)
	return state, nil
}

// dataDirError is a rejection the settings page can translate. Its text is the
// code, not a sentence: the UI maps the code to the current language and falls
// back to the code only when it does not know it, so a new check stays visible
// instead of silently showing the wrong reason.
type dataDirError string

func (e dataDirError) Error() string { return string(e) }

const (
	errDataDirRequired       dataDirError = "required"
	errDataDirNotAbsolute    dataDirError = "notAbsolute"
	errDataDirNetworkShare   dataDirError = "networkShare"
	errDataDirWholeDrive     dataDirError = "wholeDrive"
	errDataDirProgramDir     dataDirError = "programDir"
	errDataDirAlreadyDefault dataDirError = "alreadyDefault"
	errDataDirDriveType      dataDirError = "driveType"
)

// validateDesktopDataDir accepts a directory the app can use: absolute, local
// disk, not the program directory (the uninstaller deletes that), writable.
// Path rejections return a dataDirError code; failures that depend on the
// filesystem keep their wrapped error so the detail survives.
func validateDesktopDataDir(dir string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return "", errDataDirRequired
	}
	if !filepath.IsAbs(clean) {
		return "", errDataDirNotAbsolute
	}
	if strings.HasPrefix(clean, `\\`) {
		return "", errDataDirNetworkShare
	}
	if clean == filepath.VolumeName(clean)+string(filepath.Separator) {
		return "", errDataDirWholeDrive
	}
	if program := desktopProgramDir(); program != "" {
		if sameOrAncestor(clean, program) || sameOrAncestor(program, clean) {
			return "", errDataDirProgramDir
		}
	}
	if def, err := platformDefaultDataLayout(); err == nil {
		for _, existing := range []string{def.Root, filepath.Dir(def.DBPath), def.FilesDir} {
			if existing != "" && filepath.Clean(existing) == clean {
				return "", errDataDirAlreadyDefault
			}
		}
	}
	if goruntime.GOOS == "windows" && !desktopDriveAllowsData(clean) {
		return "", errDataDirDriveType
	}
	pref := loadDesktopPrefs()
	if active := layoutFromPrefs(pref); active.DBPath != "" && !sameDesktopDataLayout(active, configuredDataLayout(clean)) {
		if err := validateDesktopDataMigrationPaths(active, configuredDataLayout(clean)); err != nil {
			return "", err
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

// cleanDesktopLegacyData removes only the exact source files recorded by a
// successful migration. It never recursively removes a user-selected directory:
// DB_PATH and LOCAL_STORAGE_BASE_DIR may legally point beside unrelated files.
func cleanDesktopLegacyData() error {
	pref := loadDesktopPrefs()
	if len(pref.LegacyDataDirs) == 0 {
		return nil
	}
	if len(pref.LegacyDataFiles) == 0 {
		return errors.New("old data has no safe cleanup manifest; keeping it")
	}
	active := layoutFromPrefs(pref)
	if !desktopDriveIsFixed(active.Root) || !fileExists(active.DBPath) {
		return errors.New("active data is not on an accessible fixed drive: keeping the old copy")
	}

	keptFiles := make([]string, 0, len(pref.LegacyDataFiles))
	var firstErr error
	keepFile := func(path string, err error) {
		keptFiles = append(keptFiles, path)
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, path := range pref.LegacyDataFiles {
		path = filepath.Clean(path)
		root := ""
		for _, dir := range pref.LegacyDataDirs {
			if sameOrAncestor(dir, path) {
				root = dir
				break
			}
		}
		if root == "" {
			keepFile(path, fmt.Errorf("refusing to delete %s: outside recorded legacy roots", path))
			continue
		}
		if err := guardLegacyDataDir(root, active); err != nil {
			keepFile(path, err)
			continue
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			keepFile(path, err)
			continue
		}
		if !info.Mode().IsRegular() {
			keepFile(path, fmt.Errorf("refusing to delete non-regular file %s", path))
			continue
		}
		if err := os.Remove(path); err != nil {
			keepFile(path, err)
		}
	}

	// Remove only directories that became empty. Unrelated sentinel files keep
	// their parents in place, but do not make us retain a stale cleanup entry.
	for _, root := range pref.LegacyDataDirs {
		failed := false
		for _, path := range keptFiles {
			if sameOrAncestor(root, path) {
				failed = true
				break
			}
		}
		if !failed && guardLegacyDataDir(root, active) == nil {
			removeEmptyLegacyDirs(root)
		}
	}
	pref.LegacyDataFiles = keptFiles
	pref.LegacyDataBytes = 0
	for _, path := range keptFiles {
		pref.LegacyDataBytes += fileSize(path)
	}
	if len(keptFiles) == 0 {
		pref.LegacyDataDirs = nil
	}
	if err := saveDesktopPrefs(pref); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func removeEmptyLegacyDirs(root string) {
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			dirs = append(dirs, path)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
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
		if sameOrAncestor(dir, keep) || sameOrAncestor(keep, dir) {
			return fmt.Errorf("refusing to delete %s: it overlaps active data", dir)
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

func appendUniquePaths(existing []string, add ...string) []string {
	for _, path := range add {
		if strings.TrimSpace(path) == "" {
			continue
		}
		path = filepath.Clean(path)
		seen := false
		for _, item := range existing {
			if item == path {
				seen = true
				break
			}
		}
		if !seen {
			existing = append(existing, path)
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
