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

	// Missing file -> defaults cleanly.
	cfg := LoadAppConfigFrom(cfgPath)
	if cfg.LastExportDir != "" || cfg.EffectiveKG().AutoSyncMinutes != DefaultKGAutoSyncMinutes {
		t.Fatalf("unexpected missing config defaults: %+v", cfg)
	}

	// Corrupt file -> falls back cleanly.
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("{not-valid-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg = LoadAppConfigFrom(cfgPath)
	if cfg.LastExportDir != "" {
		t.Fatalf("corrupt config: expected empty LastExportDir, got %q", cfg.LastExportDir)
	}

	// Save & reload trimmed config.
	want := AppConfig{
		LastExportDir: " /tmp/export-b ",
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
	if got.LastExportDir != "/tmp/export-b" {
		t.Fatalf("unexpected trimmed dirs: %+v", got)
	}
}

func TestDefaultExportRootDirAndAppConfigPath(t *testing.T) {
	home := filepath.Join(t.TempDir(), "userhome")

	// macOS & Windows
	for _, goos := range []string{"darwin", "windows"} {
		got := defaultExportRootDirFor(goos, home, "/ignored/xdg")
		want := filepath.Join(home, "Documents", "企微拾光开放导出")
		if got != want {
			t.Fatalf("%s: got %q want %q", goos, got, want)
		}
	}

	// Linux with absolute XDG_DOCUMENTS_DIR
	absXDG := filepath.Join(home, "DocsCustom")
	if got := defaultExportRootDirFor("linux", home, absXDG); got != filepath.Join(absXDG, "企微拾光开放导出") {
		t.Fatalf("linux abs xdg: got %q", got)
	}

	// Linux with relative or empty XDG_DOCUMENTS_DIR falls back to Documents
	for _, rel := range []string{"", "relative/docs"} {
		want := filepath.Join(home, "Documents", "企微拾光开放导出")
		if got := defaultExportRootDirFor("linux", home, rel); got != want {
			t.Fatalf("linux xdg=%q: got %q want %q", rel, got, want)
		}
	}
}

func TestNormalizeOpenTargetPreservesHTTPURLs(t *testing.T) {
	url := "http://127.0.0.1:54321/?token=abc123"
	got, err := normalizeOpenTarget(" " + url + " ")
	if err != nil || got != url {
		t.Fatalf("normalizeOpenTarget(%q) = %q, %v; want %q", url, got, err, url)
	}
	httpsURL := "https://example.com/a//b?x=1"
	got, err = normalizeOpenTarget(httpsURL)
	if err != nil || got != httpsURL {
		t.Fatalf("normalizeOpenTarget(%q) = %q, %v; want %q", httpsURL, got, err, httpsURL)
	}
	if _, err := normalizeOpenTarget("   "); err == nil {
		t.Fatal("expected error for blank target")
	}
}
