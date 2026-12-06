package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// isolateDesktopEnv points every location the data-directory code reads at
// temp dirs: prefs (XDG_CONFIG_HOME), %LOCALAPPDATA% and the home directory.
func isolateDesktopEnv(t *testing.T) (localAppData, home string) {
	t.Helper()
	home = t.TempDir()
	localAppData = t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DB_PATH", "")
	t.Setenv("LOCAL_STORAGE_BASE_DIR", "")
	return localAppData, home
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func TestConfiguredDataLayoutKeepsLibraryUnderOneRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "WeKnoraData")
	layout := configuredDataLayout(root)
	require.Equal(t, root, layout.Root)
	require.Equal(t, filepath.Join(root, "weknora.db"), layout.DBPath)
	require.Equal(t, filepath.Join(root, "files"), layout.FilesDir)
}

func TestDefaultDataLayoutKeepsLegacySplit(t *testing.T) {
	localAppData, home := isolateDesktopEnv(t)
	layout, err := defaultDataLayout()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(localAppData, desktopInstallDirName, "data", desktopDataDBName), layout.DBPath)
	require.Equal(t, filepath.Join(home, ".weknora", "data", "files"), layout.FilesDir)
}

func TestValidateDesktopDataDirRejectsUnusablePaths(t *testing.T) {
	isolateDesktopEnv(t)
	def, err := defaultDataLayout()
	require.NoError(t, err)

	cases := map[string]string{
		"relative path":     "data",
		"whole drive":       filepath.VolumeName(t.TempDir()) + string(filepath.Separator),
		"network share":     `\\server\share\weknora`,
		"default data dir":  def.Root,
		"default database":  filepath.Dir(def.DBPath),
		"program directory": desktopProgramDir(),
		"parent of program": filepath.Dir(desktopProgramDir()),
	}
	for name, dir := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := validateDesktopDataDir(dir)
			require.Error(t, err)
		})
	}
}

func TestValidateDesktopDataDirReturnsTranslatableCodes(t *testing.T) {
	isolateDesktopEnv(t)
	def, err := defaultDataLayout()
	require.NoError(t, err)

	cases := []struct {
		name string
		dir  string
	}{
		{"notAbsolute", "data"},
		{"wholeDrive", filepath.VolumeName(t.TempDir()) + string(filepath.Separator)},
		{"networkShare", `\\server\share\weknora`},
		{"alreadyDefault", def.Root},
		{"programDir", desktopProgramDir()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validateDesktopDataDir(tc.dir)
			require.Error(t, err)
			// The settings page looks this string up as a translation key, so the
			// code must stay stable.
			require.Equal(t, tc.name, err.Error())
		})
	}
}

func TestValidateDesktopDataDirCreatesTheFolder(t *testing.T) {
	isolateDesktopEnv(t)
	target := filepath.Join(t.TempDir(), "library")
	clean, err := validateDesktopDataDir(target)
	require.NoError(t, err)
	require.Equal(t, target, clean)
	require.DirExists(t, target)
}

func TestMigrateDesktopDataCopiesLibraryAndKeepsSource(t *testing.T) {
	isolateDesktopEnv(t)
	from := configuredDataLayout(filepath.Join(t.TempDir(), "old"))
	writeFile(t, from.DBPath, "sqlite-bytes")
	writeFile(t, from.DBPath+"-wal", "wal")
	writeFile(t, filepath.Join(from.FilesDir, "1", "k1", "a.pdf"), "pdf")
	writeFile(t, filepath.Join(from.FilesDir, "1", "k1", "b.pdf"), "pdff")

	to := configuredDataLayout(filepath.Join(t.TempDir(), "new"))
	migrated, err := migrateDesktopData(from, to)
	require.NoError(t, err)

	copied, err := os.ReadFile(to.DBPath)
	require.NoError(t, err)
	require.Equal(t, "sqlite-bytes", string(copied))
	require.FileExists(t, to.DBPath+"-wal")
	require.FileExists(t, filepath.Join(to.FilesDir, "1", "k1", "b.pdf"))

	// The source survives until the user confirms the cleanup in settings.
	require.FileExists(t, from.DBPath)
	require.DirExists(t, from.FilesDir)

	require.ElementsMatch(t, []string{filepath.Dir(from.DBPath)}, migrated.LegacyDirs)
	require.Equal(t, int64(len("sqlite-bytes")+len("wal")), migrated.LegacyBytes)
	require.ElementsMatch(t, []string{from.DBPath, from.DBPath + "-wal"}, migrated.LegacyFiles)
	require.FileExists(t, filepath.Join(from.FilesDir, "1", "k1", "a.pdf"), "custom upload roots require manual cleanup")
}

func TestMigrateDesktopDataAdoptsExistingDatabase(t *testing.T) {
	isolateDesktopEnv(t)
	from := configuredDataLayout(filepath.Join(t.TempDir(), "old"))
	writeFile(t, from.DBPath, "old-db")
	writeFile(t, filepath.Join(from.FilesDir, "1", "a.pdf"), "pdf")

	to := configuredDataLayout(filepath.Join(t.TempDir(), "new"))
	writeFile(t, to.DBPath, "user-db")

	migrated, err := migrateDesktopData(from, to)
	require.NoError(t, err)

	content, err := os.ReadFile(to.DBPath)
	require.NoError(t, err)
	require.Equal(t, "user-db", string(content), "an existing database is adopted, never overwritten")
	// The existing database and custom upload root are both preserved. Only a
	// dedicated platform upload directory is eligible for automatic cleanup.
	require.Empty(t, migrated.LegacyDirs)
}

func TestMigrateDesktopDataRollsBackOnFailure(t *testing.T) {
	isolateDesktopEnv(t)
	from := configuredDataLayout(filepath.Join(t.TempDir(), "old"))
	writeFile(t, from.DBPath, "db")
	writeFile(t, filepath.Join(from.FilesDir, "1", "a.pdf"), "pdf")

	writeFile(t, from.DBPath+"-wal", "wal")

	to := configuredDataLayout(filepath.Join(t.TempDir(), "new"))
	// The WAL copy fails before the main database commit marker is published.
	require.NoError(t, os.MkdirAll(to.DBPath+"-wal", 0o755))

	_, err := migrateDesktopData(from, to)
	require.Error(t, err)
	require.NoFileExists(t, to.DBPath, "a failed migration must not leave a database behind to adopt")
	require.FileExists(t, from.DBPath)
}

func TestApplyDesktopDataDirMigratesOnNextStart(t *testing.T) {
	isolateDesktopEnv(t)
	def, err := defaultDataLayout()
	require.NoError(t, err)
	writeFile(t, def.DBPath, "default-db")
	writeFile(t, filepath.Join(def.FilesDir, "1", "k1", "a.pdf"), "pdf")

	// First start after the upgrade: only records where the data is.
	layout, err := applyDesktopDataDir()
	require.NoError(t, err)
	require.Equal(t, filepath.Dir(def.DBPath), filepath.Dir(layout.DBPath))

	target := filepath.Join(t.TempDir(), "library")
	require.NoError(t, saveDesktopDataDirPreference(target))

	// The saved preference is pending until the next start copies it.
	state, err := loadDesktopDataDirState()
	require.NoError(t, err)
	require.True(t, state.PendingRestart)

	layout, err = applyDesktopDataDir()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(target, desktopDataDBName), layout.DBPath)
	require.FileExists(t, layout.DBPath)
	require.FileExists(t, filepath.Join(target, desktopDataFilesName, "1", "k1", "a.pdf"))

	pref := loadDesktopPrefs()
	require.Equal(t, target, pref.ActiveDBDir)
	require.Equal(t, filepath.Join(target, desktopDataDBName), pref.ActiveDBPath)
	require.Equal(t, filepath.Join(target, desktopDataFilesName), pref.ActiveFilesDir)
	require.NotEmpty(t, pref.LegacyDataDirs)
	require.Empty(t, pref.DataDirError)
	state, err = loadDesktopDataDirState()
	require.NoError(t, err)
	require.False(t, state.PendingRestart)

	// A second start does not copy again.
	legacy := pref.LegacyDataDirs
	_, err = applyDesktopDataDir()
	require.NoError(t, err)
	require.Equal(t, legacy, loadDesktopPrefs().LegacyDataDirs)
}

func TestApplyDesktopDataDirFallsBackWhenTargetIsUnusable(t *testing.T) {
	isolateDesktopEnv(t)
	def, err := defaultDataLayout()
	require.NoError(t, err)
	writeFile(t, def.DBPath, "default-db")
	_, err = applyDesktopDataDir()
	require.NoError(t, err)

	// A regular file cannot be a parent, so the configured root is unreachable.
	blocker := filepath.Join(t.TempDir(), "blocker")
	writeFile(t, blocker, "x")
	pref := loadDesktopPrefs()
	pref.DataDir = filepath.Join(blocker, "library")
	require.NoError(t, saveDesktopPrefs(pref))

	layout, err := applyDesktopDataDir()
	require.Error(t, err)
	require.Equal(t, filepath.Dir(def.DBPath), filepath.Dir(layout.DBPath), "keeps running from the library that is here")
	require.NotEmpty(t, loadDesktopPrefs().DataDirError)
	require.Equal(t, pref.DataDir, loadDesktopPrefs().DataDir, "the preference is retried on the next start")
}

func TestCleanDesktopLegacyDataRemovesOnlyTheRecordedDirectories(t *testing.T) {
	isolateDesktopEnv(t)
	active := configuredDataLayout(filepath.Join(t.TempDir(), "active"))
	legacy := filepath.Join(t.TempDir(), "legacy")
	writeFile(t, active.DBPath, "active-db")
	legacyDB := filepath.Join(legacy, desktopDataDBName)
	writeFile(t, legacyDB, "old-db")

	pref := loadDesktopPrefs()
	pref.ActiveDBPath = active.DBPath
	pref.ActiveDBDir = active.Root
	pref.ActiveFilesDir = active.FilesDir
	pref.LegacyDataDirs = []string{legacy}
	pref.LegacyDataFiles = []string{legacyDB}
	pref.LegacyDataBytes = 6
	require.NoError(t, saveDesktopPrefs(pref))
	state, err := loadDesktopDataDirState()
	require.NoError(t, err)
	require.True(t, state.CanClean)

	require.NoError(t, cleanDesktopLegacyData())
	require.NoDirExists(t, legacy)

	after := loadDesktopPrefs()
	require.Empty(t, after.LegacyDataDirs)
	require.Zero(t, after.LegacyDataBytes)
}

func TestCleanDesktopLegacyDataRefusesToDeleteActiveData(t *testing.T) {
	isolateDesktopEnv(t)
	root := filepath.Join(t.TempDir(), "library")
	active := configuredDataLayout(root)
	writeFile(t, active.DBPath, "live-db")

	pref := loadDesktopPrefs()
	pref.ActiveDBPath = active.DBPath
	pref.ActiveDBDir = active.Root
	pref.ActiveFilesDir = active.FilesDir
	// A hand-edited prefs file can name the root that is in use.
	pref.LegacyDataDirs = []string{root, active.FilesDir}
	pref.LegacyDataFiles = []string{active.DBPath}
	require.NoError(t, saveDesktopPrefs(pref))

	require.Error(t, cleanDesktopLegacyData())
	require.DirExists(t, root)
	require.FileExists(t, active.DBPath)
	require.Equal(t, pref.LegacyDataDirs, loadDesktopPrefs().LegacyDataDirs, "refused entries stay listed")
}

func TestMigrateDesktopDataAllowsUnchangedAbsentUploadsDirectory(t *testing.T) {
	isolateDesktopEnv(t)
	from := configuredDataLayout(filepath.Join(t.TempDir(), "old"))
	to := configuredDataLayout(filepath.Join(t.TempDir(), "new"))
	to.FilesDir = from.FilesDir
	writeFile(t, from.DBPath, "db")

	_, err := migrateDesktopData(from, to)
	require.NoError(t, err)
	require.FileExists(t, to.DBPath)
	require.NoDirExists(t, from.FilesDir)
}

func TestMigrateDesktopDataRecordsDefaultUploadsForCleanup(t *testing.T) {
	isolateDesktopEnv(t)
	from, err := defaultDataLayout()
	require.NoError(t, err)
	writeFile(t, from.DBPath, "db")
	upload := filepath.Join(from.FilesDir, "kb", "upload.pdf")
	writeFile(t, upload, "pdf")
	to := configuredDataLayout(filepath.Join(t.TempDir(), "new"))

	migrated, err := migrateDesktopData(from, to)
	require.NoError(t, err)
	require.Contains(t, migrated.LegacyFiles, upload)
	require.Contains(t, migrated.LegacyDirs, from.FilesDir)
}

func TestCleanDesktopLegacyDataPreservesUnrelatedFiles(t *testing.T) {
	isolateDesktopEnv(t)
	sourceRoot := filepath.Join(t.TempDir(), "Documents")
	from := desktopDataLayout{
		Root:     sourceRoot,
		DBPath:   filepath.Join(sourceRoot, "custom.db"),
		FilesDir: filepath.Join(sourceRoot, "files"),
	}
	to := configuredDataLayout(filepath.Join(t.TempDir(), "new"))
	writeFile(t, from.DBPath, "db")
	writeFile(t, filepath.Join(from.FilesDir, "kb", "upload.pdf"), "pdf")
	sentinel := filepath.Join(sourceRoot, "unrelated-notes.txt")
	writeFile(t, sentinel, "keep me")

	migrated, err := migrateDesktopData(from, to)
	require.NoError(t, err)
	pref := loadDesktopPrefs()
	pref.ActiveDBPath = to.DBPath
	pref.ActiveDBDir = to.Root
	pref.ActiveFilesDir = to.FilesDir
	pref.LegacyDataDirs = migrated.LegacyDirs
	pref.LegacyDataFiles = migrated.LegacyFiles
	pref.LegacyDataBytes = migrated.LegacyBytes
	require.NoError(t, saveDesktopPrefs(pref))

	require.NoError(t, cleanDesktopLegacyData())
	require.FileExists(t, sentinel)
	require.FileExists(t, to.DBPath)
	require.NoFileExists(t, from.DBPath)
	require.FileExists(t, filepath.Join(from.FilesDir, "kb", "upload.pdf"), "mixed-use custom upload roots are never cleaned automatically")
	require.Empty(t, loadDesktopPrefs().LegacyDataDirs)
}

func TestApplyDesktopDataDirPreservesCustomDatabaseFilename(t *testing.T) {
	isolateDesktopEnv(t)
	source := filepath.Join(t.TempDir(), "source")
	customDB := filepath.Join(source, "custom-name.db")
	writeFile(t, customDB, "custom-db")
	t.Setenv("DB_PATH", customDB)

	layout, err := applyDesktopDataDir()
	require.NoError(t, err)
	require.Equal(t, customDB, layout.DBPath)
	require.Equal(t, customDB, loadDesktopPrefs().ActiveDBPath)

	target := filepath.Join(t.TempDir(), "target")
	require.NoError(t, saveDesktopDataDirPreference(target))
	layout, err = applyDesktopDataDir()
	require.NoError(t, err)
	content, err := os.ReadFile(layout.DBPath)
	require.NoError(t, err)
	require.Equal(t, "custom-db", string(content))
}

func TestApplyDesktopDataDirRejectsMissingSourceDatabase(t *testing.T) {
	isolateDesktopEnv(t)
	def, err := defaultDataLayout()
	require.NoError(t, err)
	writeFile(t, def.DBPath, "source-db")
	_, err = applyDesktopDataDir()
	require.NoError(t, err)
	require.NoError(t, os.Remove(def.DBPath))

	target := filepath.Join(t.TempDir(), "target")
	require.NoError(t, saveDesktopDataDirPreference(target))
	layout, err := applyDesktopDataDir()
	require.Error(t, err)
	require.Equal(t, def.DBPath, layout.DBPath)
	require.NoFileExists(t, filepath.Join(target, desktopDataDBName))
}

func TestMigrateDesktopDataResumesSidecarCopyBeforeMainDatabase(t *testing.T) {
	isolateDesktopEnv(t)
	from := configuredDataLayout(filepath.Join(t.TempDir(), "old"))
	to := configuredDataLayout(filepath.Join(t.TempDir(), "new"))
	writeFile(t, from.DBPath, "db")
	writeFile(t, from.DBPath+"-wal", "fresh-wal")
	writeFile(t, filepath.Join(from.FilesDir, "upload.pdf"), "pdf")
	writeFile(t, to.DBPath+"-wal", "partial-wal")

	_, err := migrateDesktopData(from, to)
	require.NoError(t, err)
	content, err := os.ReadFile(to.DBPath + "-wal")
	require.NoError(t, err)
	require.Equal(t, "fresh-wal", string(content))
	require.FileExists(t, to.DBPath)
}

func TestMigrateDesktopDataRejectsNestedDestination(t *testing.T) {
	isolateDesktopEnv(t)
	from := configuredDataLayout(filepath.Join(t.TempDir(), "old"))
	writeFile(t, from.DBPath, "db")
	writeFile(t, filepath.Join(from.FilesDir, "upload.pdf"), "pdf")
	to := configuredDataLayout(filepath.Join(from.FilesDir, "nested"))

	_, err := migrateDesktopData(from, to)
	require.Error(t, err)
	require.NoFileExists(t, to.DBPath)
}

func TestCleanDesktopLegacyDataFailsClosedWhenDriveUnavailable(t *testing.T) {
	isolateDesktopEnv(t)
	active := configuredDataLayout(filepath.Join(t.TempDir(), "active"))
	legacy := configuredDataLayout(filepath.Join(t.TempDir(), "legacy"))
	writeFile(t, active.DBPath, "active")
	writeFile(t, legacy.DBPath, "legacy")
	pref := loadDesktopPrefs()
	pref.ActiveDBPath = active.DBPath
	pref.ActiveDBDir = active.Root
	pref.ActiveFilesDir = active.FilesDir
	pref.LegacyDataDirs = []string{legacy.Root}
	pref.LegacyDataFiles = []string{legacy.DBPath}
	require.NoError(t, saveDesktopPrefs(pref))

	original := desktopDriveType
	defer func() { desktopDriveType = original }()
	desktopDriveType = func(string) (uintptr, bool) { return 1, true } // DRIVE_NO_ROOT_DIR
	state, err := loadDesktopDataDirState()
	require.NoError(t, err)
	require.False(t, state.CanClean)
	require.Error(t, cleanDesktopLegacyData())
	require.FileExists(t, legacy.DBPath)
}

func TestValidateDesktopDataDirRejectsMappedNetworkDrive(t *testing.T) {
	isolateDesktopEnv(t)
	original := desktopDriveType
	defer func() { desktopDriveType = original }()
	desktopDriveType = func(string) (uintptr, bool) { return driveRemote, true }
	target := filepath.Join(t.TempDir(), "network-library")
	_, err := validateDesktopDataDir(target)
	require.Error(t, err)
	require.Equal(t, "driveType", err.Error())
	require.NoDirExists(t, target)
}

func TestDefaultDataDirLabelIgnoresActiveEnvironmentOverride(t *testing.T) {
	isolateDesktopEnv(t)
	def, err := platformDefaultDataLayout()
	require.NoError(t, err)
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "custom", "library.db"))
	state, err := loadDesktopDataDirState()
	require.NoError(t, err)
	require.Equal(t, filepath.Dir(def.DBPath), state.DefaultDir)
}

func TestLoadDesktopDataDirStateReportsDesiredLayoutError(t *testing.T) {
	isolateDesktopEnv(t)
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("APPDATA", "")

	_, err := loadDesktopDataDirState()
	require.Error(t, err)
}

func TestLoadDesktopDataDirStateReportsDefaultLayoutError(t *testing.T) {
	isolateDesktopEnv(t)
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")

	_, err := loadDesktopDataDirState()
	require.Error(t, err)
}

func TestCopyLegacyDesktopDataRejectsNestedDestination(t *testing.T) {
	isolateDesktopEnv(t)
	source := filepath.Join(t.TempDir(), "resources", "data")
	writeFile(t, filepath.Join(source, desktopDataDBName), "db")
	target := filepath.Join(source, "nested", "target")

	err := copyLegacyDesktopData(source, target)
	require.Error(t, err)
	require.NoDirExists(t, target)
	require.NoDirExists(t, target+desktopDataCopySuffix)
	require.FileExists(t, filepath.Join(source, desktopDataDBName))
}

func TestCopyLegacyDesktopDataPublishesVerifiedTree(t *testing.T) {
	isolateDesktopEnv(t)
	source := filepath.Join(t.TempDir(), "resources", "data")
	writeFile(t, filepath.Join(source, desktopDataDBName), "db")
	writeFile(t, filepath.Join(source, "nested", "upload.pdf"), "pdf")
	target := filepath.Join(t.TempDir(), "target")

	require.NoError(t, copyLegacyDesktopData(source, target))
	require.NoDirExists(t, source)
	require.FileExists(t, filepath.Join(target, desktopDataDBName))
	require.FileExists(t, filepath.Join(target, "nested", "upload.pdf"))
}

func TestCopyLegacyDesktopDataRejectsLinksWithoutPublishingPartialTarget(t *testing.T) {
	isolateDesktopEnv(t)
	resources := t.TempDir()
	source := filepath.Join(resources, "data")
	writeFile(t, filepath.Join(source, desktopDataDBName), "db")
	if err := os.Symlink(filepath.Join(source, desktopDataDBName), filepath.Join(source, "link")); err != nil {
		t.Skipf("symlinks require privileges on this Windows host: %v", err)
	}
	target := filepath.Join(t.TempDir(), "target")

	err := copyLegacyDesktopData(source, target)
	require.Error(t, err)
	require.NoDirExists(t, target)
	require.NoDirExists(t, target+desktopDataCopySuffix)
	require.FileExists(t, filepath.Join(source, desktopDataDBName))
}

func TestSameOrAncestor(t *testing.T) {
	base := filepath.Join(string(filepath.Separator)+"data", "a")
	require.True(t, sameOrAncestor(base, base))
	require.True(t, sameOrAncestor(base, filepath.Join(base, "b")))
	require.False(t, sameOrAncestor(filepath.Join(base, "b"), base))
	require.False(t, sameOrAncestor(filepath.Join(string(filepath.Separator)+"data", "ab"), base))
}
