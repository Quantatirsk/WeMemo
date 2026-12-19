package platform

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCountOpenChatDBs(t *testing.T) {
	loggedInSample := `p21524
n/Applications/三峡行云.app/Contents/MacOS/UniWeCom
n/Users/u/Library/Containers/com.tencent.WxWorkMacEntCustomized/Data/Library/Application Support/com.tencent.wecom/Profiles/ABC123/Messages1/Info.db
n/Users/u/Library/Containers/com.tencent.WxWorkMacEntCustomized/Data/Library/Application Support/com.tencent.wecom/Profiles/ABC123/Messages1/Info.db-wal
n/Users/u/Library/Containers/com.tencent.WxWorkMacEntCustomized/Data/Library/Application Support/com.tencent.wecom/Profiles/ABC123/Messages1/Info.db-shm
n/Users/u/Library/Containers/com.tencent.WxWorkMacEntCustomized/Data/Library/Application Support/com.tencent.wecom/Profiles/ABC123/Messages1/Session.db
n/Users/u/Library/Containers/com.tencent.WxWorkMacEntCustomized/Data/Library/Application Support/com.tencent.wecom/Saas/DEF456/Messages1/Info.db-shm
`
	if got := countOpenChatDBs(loggedInSample); got != 3 {
		t.Fatalf("expected 3 unique open chat DBs (Profile Info, Profile Session, Saas Info), got %d", got)
	}

	loginScreenSample := `p21524
n/Applications/三峡行云.app/Contents/MacOS/UniWeCom
n/Users/u/Library/Containers/com.tencent.WxWorkMacEntCustomized/Data/Library/Application Support/com.tencent.wecom/setting.json
n/Users/u/Library/Containers/com.tencent.WxWorkMacEntCustomized/Data/Library/Application Support/com.tencent.wecom/Device/device.db
n/Users/u/Library/Containers/com.tencent.WxWorkMacEntCustomized/Data/Library/Application Support/com.tencent.wecom/local_storage_index.db
`
	if got := countOpenChatDBs(loginScreenSample); got != 0 {
		t.Fatalf("expected 0 open chat DBs on login screen, got %d", got)
	}

	if got := countOpenChatDBs(""); got != 0 {
		t.Fatalf("expected 0 for empty output, got %d", got)
	}
}

func TestPathsConstantsAndOrdering(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("SUDO_USER", "")

	if AppName != "企微拾光" || AppVersion != "0.0.2" || AppSlug != "wememo" {
		t.Fatalf("unexpected app constants: %q %q %q", AppName, AppVersion, AppSlug)
	}
	if PlatformLabel() == "" {
		t.Fatal("PlatformLabel should not be empty")
	}

	ksPaths := KeyStorePaths()
	if len(ksPaths) != 1 {
		t.Fatalf("expected 1 key store path, got %d: %v", len(ksPaths), ksPaths)
	}
	if PrimaryKeyStorePath() != ksPaths[0] {
		t.Fatalf("PrimaryKeyStorePath mismatch: %q vs %q", PrimaryKeyStorePath(), ksPaths[0])
	}
	if runtime.GOOS == "darwin" {
		wantMirror := filepath.Join(tmpHome, "Library", "Caches", "企微拾光", "mirror")
		if got := MirrorCacheDir(); got != wantMirror {
			t.Fatalf("MirrorCacheDir=%q want %q", got, wantMirror)
		}
		if !strings.HasSuffix(ksPaths[0], filepath.Join("Application Support", "企微拾光", "keys.json")) {
			t.Fatalf("unexpected darwin key store path: %v", ksPaths)
		}
	}
}
