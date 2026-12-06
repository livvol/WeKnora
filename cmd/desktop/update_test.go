//go:build !bindings

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeReleaseTag(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"win-v0.9.1", "v0.9.1"},
		{"win-0.9.1", "v0.9.1"},
		{"v0.9.1", "v0.9.1"},
		{"0.9.1", "v0.9.1"},
		{"win-v0.9.1-rc1", "v0.9.1-rc1"},
		{"  win-v0.9.1  ", "v0.9.1"},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, normalizeReleaseTag(tc.in), "input %q", tc.in)
	}
}

func TestFindBestAssetWindowsPrefersInstaller(t *testing.T) {
	assets := []githubAsset{
		{Name: "WeKnora-Lite-Desktop_0.9.1_windows_amd64.zip", BrowserDownloadURL: "https://example.com/zip"},
		{Name: "WeKnora-Lite-Desktop_0.9.1_windows_amd64.zip.sha256", BrowserDownloadURL: "https://example.com/zip.sha256"},
		{Name: "WeKnora-Lite-Desktop_0.9.1_windows_amd64_setup.exe", BrowserDownloadURL: "https://example.com/setup.exe"},
		{Name: "WeKnora-Lite-Desktop_0.9.1_windows_amd64_setup.exe.sha256", BrowserDownloadURL: "https://example.com/setup.exe.sha256"},
	}
	url, name := findBestAsset(assets, "windows", "amd64")
	require.Equal(t, "https://example.com/setup.exe", url)
	require.Equal(t, "WeKnora-Lite-Desktop_0.9.1_windows_amd64_setup.exe", name)
}

func TestFindBestAssetWindowsNeverPicksChecksumSidecar(t *testing.T) {
	// A .sha256 sidecar must not be selected as the update binary: the Windows
	// pass requires a .exe suffix, so a sidecar-only asset list yields nothing.
	assets := []githubAsset{
		{Name: "WeKnora-Lite-Desktop_0.9.1_windows_amd64_setup.exe.sha256", BrowserDownloadURL: "https://example.com/setup.exe.sha256"},
	}
	url, name := findBestAsset(assets, "windows", "amd64")
	require.Equal(t, "", url)
	require.Equal(t, "", name)
}

func TestWindowsDesktopDataRoot(t *testing.T) {
	t.Run("LOCALAPPDATA set", func(t *testing.T) {
		t.Setenv("LOCALAPPDATA", "C:\\Users\\u\\AppData\\Local")
		root, err := windowsDesktopDataRoot()
		require.NoError(t, err)
		require.Equal(t, filepath.Join("C:\\Users\\u\\AppData\\Local", "WeKnora Lite"), root)
	})
	t.Run("fallback to user config dir", func(t *testing.T) {
		t.Setenv("LOCALAPPDATA", "")
		root, err := windowsDesktopDataRoot()
		require.NoError(t, err)
		require.Equal(t, "WeKnora Lite", filepath.Base(root))
	})
}

func TestSHA256Hex(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	require.NoError(t, os.WriteFile(p, []byte("hello\n"), 0o600))
	sum, err := sha256Hex(p)
	require.NoError(t, err)
	require.Equal(t, "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03", sum)
}

func TestReleaseChecksum(t *testing.T) {
	const digest = "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(digest + "  installer.exe\n"))
	}))
	defer srv.Close()

	assets := []githubAsset{
		{Name: "installer.exe", BrowserDownloadURL: "https://example.com/installer.exe"},
		{Name: "installer.exe.sha256", BrowserDownloadURL: srv.URL + "/installer.exe.sha256"},
	}
	sum, err := releaseChecksum(assets, "installer.exe")
	require.NoError(t, err)
	require.Equal(t, digest, sum)
}

func TestReleaseChecksumRejectsNonHexDigest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz  installer.exe\n"))
	}))
	defer srv.Close()
	assets := []githubAsset{
		{Name: "installer.exe", BrowserDownloadURL: "https://example.com/installer.exe"},
		{Name: "installer.exe.sha256", BrowserDownloadURL: srv.URL},
	}
	_, err := releaseChecksum(assets, "installer.exe")
	require.Error(t, err)
}

func TestReleaseChecksumMissingSidecar(t *testing.T) {
	assets := []githubAsset{
		{Name: "installer.exe", BrowserDownloadURL: "https://example.com/installer.exe"},
	}
	_, err := releaseChecksum(assets, "installer.exe")
	require.Error(t, err)
}
