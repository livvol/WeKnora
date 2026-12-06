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

	require.ElementsMatch(t, []string{filepath.Dir(from.DBPath), from.FilesDir}, migrated.LegacyDirs)
	require.Equal(t, int64(len("sqlite-bytes")+len("pdf")+len("pdff")), migrated.LegacyBytes)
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
	// Only the uploads were copied, so only their old directory is offered for
	// deletion: the database the user switched away from is not touched.
	require.Equal(t, []string{from.FilesDir}, migrated.LegacyDirs)
}

func TestMigrateDesktopDataRollsBackOnFailure(t *testing.T) {
	isolateDesktopEnv(t)
	from := configuredDataLayout(filepath.Join(t.TempDir(), "old"))
	writeFile(t, from.DBPath, "db")
	writeFile(t, filepath.Join(from.FilesDir, "1", "a.pdf"), "pdf")

	writeFile(t, from.DBPath+"-wal", "wal")

	to := configuredDataLayout(filepath.Join(t.TempDir(), "new"))
	// The WAL copy fails at its final rename (a directory is in the way), after
	// the database itself was already copied.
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
	require.True(t, loadDesktopDataDirState().PendingRestart)

	layout, err = applyDesktopDataDir()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(target, desktopDataDBName), layout.DBPath)
	require.FileExists(t, layout.DBPath)
	require.FileExists(t, filepath.Join(target, desktopDataFilesName, "1", "k1", "a.pdf"))

	pref := loadDesktopPrefs()
	require.Equal(t, target, pref.ActiveDBDir)
	require.Equal(t, filepath.Join(target, desktopDataFilesName), pref.ActiveFilesDir)
	require.NotEmpty(t, pref.LegacyDataDirs)
	require.Empty(t, pref.DataDirError)
	require.False(t, loadDesktopDataDirState().PendingRestart)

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
	writeFile(t, filepath.Join(legacy, desktopDataDBName), "old-db")

	pref := loadDesktopPrefs()
	pref.ActiveDBDir = active.Root
	pref.ActiveFilesDir = active.FilesDir
	pref.LegacyDataDirs = []string{legacy}
	pref.LegacyDataBytes = 6
	require.NoError(t, saveDesktopPrefs(pref))
	require.True(t, loadDesktopDataDirState().CanClean)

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
	pref.ActiveDBDir = active.Root
	pref.ActiveFilesDir = active.FilesDir
	// A hand-edited prefs file can name the root that is in use.
	pref.LegacyDataDirs = []string{root, active.FilesDir}
	require.NoError(t, saveDesktopPrefs(pref))

	require.Error(t, cleanDesktopLegacyData())
	require.DirExists(t, root)
	require.FileExists(t, active.DBPath)
	require.Equal(t, pref.LegacyDataDirs, loadDesktopPrefs().LegacyDataDirs, "refused entries stay listed")
}

func TestSameOrAncestor(t *testing.T) {
	base := filepath.Join(string(filepath.Separator)+"data", "a")
	require.True(t, sameOrAncestor(base, base))
	require.True(t, sameOrAncestor(base, filepath.Join(base, "b")))
	require.False(t, sameOrAncestor(filepath.Join(base, "b"), base))
	require.False(t, sameOrAncestor(filepath.Join(string(filepath.Separator)+"data", "ab"), base))
}
