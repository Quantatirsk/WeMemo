package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxDataRootsDiscovery(t *testing.T) {
	home := t.TempDir()

	// 1. Live root discovered from /proc/*/fd (passed via extraRoots).
	liveRoot := filepath.Join(home, "custom_live", "com.tencent.wecom")
	if err := os.MkdirAll(filepath.Join(liveRoot, "Profiles", "p1", "Messages1"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 2. Chinese UOS 文档 directory.
	cnDocsRoot := filepath.Join(home, "文档", "WXWorkLocal_data")
	if err := os.MkdirAll(filepath.Join(cnDocsRoot, "Profiles", "p2", "Messages1"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 3. Deepin-Wine container path.
	wineRoot := filepath.Join(home, ".deepinwine", "Deepin-WXWork", "drive_c", "users", "uos", "Documents", "WXWorkLocal")
	if err := os.MkdirAll(filepath.Join(wineRoot, "Profiles", "p3", "Messages1"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 4. Native XDG ~/.local/share path.
	xdgRoot := filepath.Join(home, ".local", "share", "ctgxingyun", "Data")
	if err := os.MkdirAll(filepath.Join(xdgRoot, "Profiles", "p4", "Messages1"), 0o755); err != nil {
		t.Fatal(err)
	}

	roots := linuxDataRootsFor(home, "", "", "", liveRoot)
	if len(roots) < 4 {
		t.Fatalf("expected at least 4 Linux data roots, got %d: %v", len(roots), roots)
	}
	if roots[0] != liveRoot {
		t.Fatalf("expected live /proc-inferred root first, got %q (all=%v)", roots[0], roots)
	}

	want := map[string]bool{
		liveRoot:   true,
		cnDocsRoot: true,
		wineRoot:   true,
		xdgRoot:    true,
	}
	for _, r := range roots {
		delete(want, r)
	}
	if len(want) > 0 {
		t.Fatalf("missing expected Linux roots: %v (got=%v)", want, roots)
	}
}
