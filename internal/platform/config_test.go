package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAppConfigRoundTripAndDefaults(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nested", "config.json")

	// Missing file -> defaults to live mode.
	cfg := LoadAppConfigFrom(cfgPath)
	if cfg.DataSourceMode != DataSourceLive {
		t.Fatalf("missing config: expected %q, got %q", DataSourceLive, cfg.DataSourceMode)
	}

	// Corrupt file -> defaults to live mode.
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("{not-valid-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg = LoadAppConfigFrom(cfgPath)
	if cfg.DataSourceMode != DataSourceLive {
		t.Fatalf("corrupt config: expected %q, got %q", DataSourceLive, cfg.DataSourceMode)
	}

	// Save & reload offline config.
	want := AppConfig{
		DataSourceMode:   "OFFLINE",
		OfflineBundleDir: " /tmp/bundle-a ",
		LastExportDir:    " /tmp/export-b ",
	}
	if err := SaveAppConfigTo(cfgPath, want); err != nil {
		t.Fatalf("SaveAppConfigTo: %v", err)
	}

	// Verify permissions on Unix.
	if runtime.GOOS != "windows" {
		st, err := os.Stat(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := st.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected 0600 file perm, got %o", perm)
		}
		dirSt, err := os.Stat(filepath.Dir(cfgPath))
		if err != nil {
			t.Fatal(err)
		}
		if perm := dirSt.Mode().Perm(); perm != 0o700 {
			t.Fatalf("expected 0700 dir perm, got %o", perm)
		}
	}

	got := LoadAppConfigFrom(cfgPath)
	if got.DataSourceMode != DataSourceOffline {
		t.Fatalf("expected normalized mode %q, got %q", DataSourceOffline, got.DataSourceMode)
	}
	if got.OfflineBundleDir != "/tmp/bundle-a" || got.LastExportDir != "/tmp/export-b" {
		t.Fatalf("unexpected trimmed dirs: %+v", got)
	}

	// Unknown mode normalizes back to "live".
	if err := SaveAppConfigTo(cfgPath, AppConfig{
		DataSourceMode: "bogus",
	}); err != nil {
		t.Fatalf("SaveAppConfigTo overwrite: %v", err)
	}
	got = LoadAppConfigFrom(cfgPath)
	if got.DataSourceMode != DataSourceLive {
		t.Fatalf("expected bogus mode normalized to %q, got %q", DataSourceLive, got.DataSourceMode)
	}
}

func TestDefaultOfflineBundleDirAndAppConfigPath(t *testing.T) {
	home := filepath.Join(t.TempDir(), "userhome")

	// macOS & Windows
	for _, goos := range []string{"darwin", "windows"} {
		got := defaultOfflineBundleDirFor(goos, home, "/ignored/xdg")
		want := filepath.Join(home, "Documents", "企微拾光离线副本")
		if got != want {
			t.Fatalf("%s: got %q want %q", goos, got, want)
		}
	}

	// Linux with absolute XDG_DOCUMENTS_DIR
	absXDG := filepath.Join(home, "DocsCustom")
	if got := defaultOfflineBundleDirFor("linux", home, absXDG); got != filepath.Join(absXDG, "企微拾光离线副本") {
		t.Fatalf("linux abs xdg: got %q", got)
	}

	// Linux with relative or empty XDG_DOCUMENTS_DIR falls back to Documents
	for _, rel := range []string{"", "relative/docs"} {
		want := filepath.Join(home, "Documents", "企微拾光离线副本")
		if got := defaultOfflineBundleDirFor("linux", home, rel); got != want {
			t.Fatalf("linux rel/empty xdg=%q: got %q want %q", rel, got, want)
		}
	}

	// AppConfigPath & DefaultOfflineBundleDir live smoke
	t.Setenv("HOME", home)
	t.Setenv("SUDO_USER", "")
	if got := DefaultOfflineBundleDir(); filepath.Base(got) != "企微拾光离线副本" {
		t.Fatalf("unexpected DefaultOfflineBundleDir: %q", got)
	}
	if got := AppConfigPath(); filepath.Base(got) != "config.json" {
		t.Fatalf("unexpected AppConfigPath: %q", got)
	}
}

func TestOpenAndRevealEmptyPathRejected(t *testing.T) {
	if err := OpenPath("   "); err == nil {
		t.Fatal("expected error for empty OpenPath")
	}
	if err := RevealPath(""); err == nil {
		t.Fatal("expected error for empty RevealPath")
	}
}
