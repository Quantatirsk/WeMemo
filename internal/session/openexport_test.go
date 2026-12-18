package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"wememo/internal/mirror"
	"wememo/internal/openexport"
)

func TestOpenExportedPathSecurityGuards(t *testing.T) {
	tmp := t.TempDir()
	var opened []string
	ctrl := New(Options{
		MirrorOpts:   mirror.Options{CacheDir: filepath.Join(tmp, "mirror")},
		ConfigPath:   filepath.Join(tmp, "config.json"),
		DisableWatch: true,
		OpenPath: func(p string) error {
			opened = append(opened, p)
			return nil
		},
	})
	defer ctrl.Shutdown()

	// 1. Arbitrary directory without valid open-export manifest must be rejected.
	randomDir := filepath.Join(tmp, "random")
	if err := os.MkdirAll(randomDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.OpenExportedPath(randomDir, false); err == nil {
		t.Fatalf("expected rejection for unvalidated directory")
	}

	// 2. .app bundle path and symlink pointing to a .app bundle must be rejected.
	appDir := filepath.Join(tmp, "Fake.app")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(`{"schema":"wememo.open_export.v1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.OpenExportedPath(appDir, false); err == nil {
		t.Fatalf("expected rejection for .app directory")
	}
	symToApp := filepath.Join(tmp, "sneaky_dir")
	if err := os.Symlink(appDir, symToApp); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.OpenExportedPath(symToApp, false); err == nil {
		t.Fatalf("expected rejection for symlink resolving to .app bundle")
	}

	// 3. Valid open-export dir opens cleanly; symlinked viewer.html is rejected while regular viewer.html is allowed.
	validDir := filepath.Join(tmp, "valid_export")
	if err := os.MkdirAll(validDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(validDir, "manifest.json"), []byte(`{"schema":"wememo.open_export.v1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.OpenExportedPath(validDir, false); err != nil {
		t.Fatalf("expected valid export dir to open, got: %v", err)
	}

	outsideFile := filepath.Join(tmp, "outside.html")
	if err := os.WriteFile(outsideFile, []byte("<html></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	viewerPath := filepath.Join(validDir, "viewer.html")
	if err := os.Symlink(outsideFile, viewerPath); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.OpenExportedPath(validDir, true); err == nil {
		t.Fatalf("expected symlinked viewer.html to be rejected")
	}
	_ = os.Remove(viewerPath)
	if err := os.WriteFile(viewerPath, []byte("<html>ok</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.OpenExportedPath(validDir, true); err != nil {
		t.Fatalf("expected regular viewer.html to open, got: %v", err)
	}
	if len(opened) != 2 {
		t.Fatalf("expected 2 allowed openPath calls, got %d (%v)", len(opened), opened)
	}
}

func TestOpenExportRunnerFailedExportDoesNotTrustDir(t *testing.T) {
	tmp := t.TempDir()
	runner := NewOpenExportRunner()
	if err := runner.Start(
		openexport.OpenExportProgress{Running: true, Stage: "prepare", OutputDir: tmp},
		nil,
		func(_ context.Context, _ func(openexport.OpenExportProgress)) (*openexport.OpenExportManifest, string, error) {
			return nil, tmp, errors.New("simulated failure")
		},
	); err != nil {
		t.Fatalf("Start: %v", err)
	}
	runner.CancelAndWait()
	if got := runner.LastDir(); got != "" {
		t.Fatalf("failed export must not set LastDir, got %q", got)
	}
	if st := runner.State(); st.Stage != "error" || st.Running {
		t.Fatalf("unexpected failed runner state: %+v", st)
	}
}
