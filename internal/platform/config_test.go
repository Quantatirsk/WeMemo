package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestConfigStoreRoundTripAndSectionIsolation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nested", "config.json")
	store := NewConfigStore(cfgPath)

	// Missing file -> empty sections cleanly.
	var probe struct {
		Enabled bool `json:"enabled"`
	}
	ok, err := store.LoadSection("kg", &probe)
	if err != nil || ok || store.GetString("lastExportDir") != "" {
		t.Fatalf("unexpected missing config state: ok=%v err=%v export=%q", ok, err, store.GetString("lastExportDir"))
	}

	// Corrupt file -> falls back cleanly without panicking.
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("{not-valid-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := store.GetString("lastExportDir"); got != "" {
		t.Fatalf("corrupt config: expected empty lastExportDir, got %q", got)
	}

	// Save two independent sections and verify neither clobbers the other.
	if err := store.SetString("lastExportDir", " /tmp/export-b "); err != nil {
		t.Fatalf("SetString: %v", err)
	}
	if err := store.SaveSection("kg", map[string]any{"enabled": true, "dimensions": 512}); err != nil {
		t.Fatalf("SaveSection kg: %v", err)
	}
	if err := store.SaveSection("assistant", map[string]any{"mode": "cloud"}); err != nil {
		t.Fatalf("SaveSection assistant: %v", err)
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

	reloaded := NewConfigStore(cfgPath)
	if got := reloaded.GetString("lastExportDir"); got != "/tmp/export-b" {
		t.Fatalf("unexpected trimmed lastExportDir: %q", got)
	}
	var kgOut struct {
		Enabled    bool `json:"enabled"`
		Dimensions int  `json:"dimensions"`
	}
	ok, err = reloaded.LoadSection("kg", &kgOut)
	if err != nil || !ok || !kgOut.Enabled || kgOut.Dimensions != 512 {
		t.Fatalf("unexpected kg section: ok=%v err=%v val=%+v", ok, err, kgOut)
	}
	var asstOut struct {
		Mode string `json:"mode"`
	}
	ok, err = reloaded.LoadSection("assistant", &asstOut)
	if err != nil || !ok || asstOut.Mode != "cloud" {
		t.Fatalf("unexpected assistant section: ok=%v err=%v val=%+v", ok, err, asstOut)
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
