package platform

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeDummyFile(t *testing.T, p string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func TestDiscoverWeComLayoutCustomRoot(t *testing.T) {
	containerData := filepath.Join(t.TempDir(), "com.tencent.WxWorkMacEntCustomized", "Data")
	wecomRoot := filepath.Join(containerData, "Library", "Application Support", "com.tencent.wecom")

	// Empty stub profile + smaller profile + active larger profile
	_ = os.MkdirAll(filepath.Join(wecomRoot, "Profiles", "STUB0000"), 0o755)
	writeDummyFile(t, filepath.Join(wecomRoot, "Profiles", "SMALL111", "Messages1", "Info.db"), 4096)

	activeDir := filepath.Join(wecomRoot, "Profiles", "ACTIVE999")
	writeDummyFile(t, filepath.Join(activeDir, "Messages1", "Info.db"), 65536)
	writeDummyFile(t, filepath.Join(activeDir, "Messages1", "Session.db"), 32768)
	writeDummyFile(t, filepath.Join(activeDir, "Messages1", "SessionFTS.db"), 16384)
	writeDummyFile(t, filepath.Join(activeDir, "collection", "Collection.db"), 8192)
	writeDummyFile(t, filepath.Join(activeDir, "CorpAppService", "CorpAppService.db"), 8192)
	writeDummyFile(t, filepath.Join(activeDir, "QyDisk", "qydiskv3.db"), 8192)
	writeDummyFile(t, filepath.Join(activeDir, "FileMapping", "file_mapping.db"), 8192)
	writeDummyFile(t, filepath.Join(activeDir, "Calendar", "Calendar_tmp19.db"), 4096)
	_ = os.MkdirAll(filepath.Join(activeDir, "Cache"), 0o755)

	// SaaS profile
	saasDir := filepath.Join(wecomRoot, "Saas", "SAAS777")
	writeDummyFile(t, filepath.Join(saasDir, "Calendar", "Calendar_tmp19.db"), 16384)

	// Root & sibling plaintext stores
	writeDummyFile(t, filepath.Join(wecomRoot, "local_storage_index.db"), 12288)
	wxDriveDir := filepath.Join(containerData, "Library", "Application Support", "Tencent", "WXWorkLocal", "WXDriveLocal", "sqlite3")
	writeDummyFile(t, filepath.Join(wxDriveDir, "public.sqlite"), 4096)
	writeDummyFile(t, filepath.Join(wxDriveDir, "uin.sqlite"), 8192)
	bigUin := filepath.Join(wxDriveDir, "uin1688849882401041.sqlite")
	writeDummyFile(t, bigUin, 131072)

	// Test discovering from ContainerRoot, bundle root, WeComRoot, and direct profile dir
	for _, root := range []string{containerData, filepath.Dir(containerData), wecomRoot, activeDir} {
		layout, err := DiscoverWeComLayout(root)
		if err != nil {
			t.Fatalf("DiscoverWeComLayout(%q): %v", root, err)
		}
		if layout.ProfileHash != "ACTIVE999" {
			t.Fatalf("root=%q: expected ProfileHash ACTIVE999, got %q", root, layout.ProfileHash)
		}
		if layout.SaasHash != "SAAS777" {
			t.Fatalf("root=%q: expected SaasHash SAAS777, got %q", root, layout.SaasHash)
		}
		if layout.InfoDB != filepath.Join(activeDir, "Messages1", "Info.db") {
			t.Fatalf("unexpected InfoDB: %q", layout.InfoDB)
		}
		if layout.SessionDB != filepath.Join(activeDir, "Messages1", "Session.db") {
			t.Fatalf("unexpected SessionDB: %q", layout.SessionDB)
		}
		if layout.CollectionDB != filepath.Join(activeDir, "collection", "Collection.db") {
			t.Fatalf("unexpected CollectionDB: %q", layout.CollectionDB)
		}
		if layout.CorpAppDB != filepath.Join(activeDir, "CorpAppService", "CorpAppService.db") {
			t.Fatalf("unexpected CorpAppDB: %q", layout.CorpAppDB)
		}
		if layout.QyDiskDB != filepath.Join(activeDir, "QyDisk", "qydiskv3.db") {
			t.Fatalf("unexpected QyDiskDB: %q", layout.QyDiskDB)
		}
		if layout.FileMappingDB != filepath.Join(activeDir, "FileMapping", "file_mapping.db") {
			t.Fatalf("unexpected FileMappingDB: %q", layout.FileMappingDB)
		}
		if layout.SessionFTSDB != filepath.Join(activeDir, "Messages1", "SessionFTS.db") {
			t.Fatalf("unexpected SessionFTSDB: %q", layout.SessionFTSDB)
		}
		if layout.CalendarDB != filepath.Join(activeDir, "Calendar", "Calendar_tmp19.db") {
			t.Fatalf("unexpected CalendarDB: %q", layout.CalendarDB)
		}
		if layout.SaasCalendarDB != filepath.Join(saasDir, "Calendar", "Calendar_tmp19.db") {
			t.Fatalf("unexpected SaasCalendarDB: %q", layout.SaasCalendarDB)
		}
		if layout.LocalStorageIndexDB != filepath.Join(wecomRoot, "local_storage_index.db") {
			t.Fatalf("unexpected LocalStorageIndexDB: %q", layout.LocalStorageIndexDB)
		}
		if layout.WeDriveLocalDB != bigUin {
			t.Fatalf("expected largest WeDriveLocalDB %q, got %q", bigUin, layout.WeDriveLocalDB)
		}
		if layout.CacheDir != filepath.Join(activeDir, "Cache") {
			t.Fatalf("unexpected CacheDir: %q", layout.CacheDir)
		}
	}
}

func TestDiscoverWeComLayoutGlobMetacharactersInDirName(t *testing.T) {
	// User directories containing glob metacharacters like "[test]" must not break DB discovery.
	containerData := filepath.Join(t.TempDir(), "backup [test] dir", "Data")
	wecomRoot := filepath.Join(containerData, "Library", "Application Support", "com.tencent.wecom")
	profDir := filepath.Join(wecomRoot, "Profiles", "PROF_BRACKET")

	// Use non-default Messages2 and Calendar_v20.db to exercise ReadDir fallback paths.
	wantInfo := filepath.Join(profDir, "Messages2", "Info.db")
	wantCal := filepath.Join(profDir, "Calendar", "Calendar_v20.db")
	wantSmallCal := filepath.Join(profDir, "Calendar", "Calendar_v18.db")
	wxDriveDir := filepath.Join(containerData, "Library", "Application Support", "Tencent", "WXWorkLocal", "WXDriveLocal", "sqlite3")
	wantUin := filepath.Join(wxDriveDir, "uin998877.sqlite")

	writeDummyFile(t, wantInfo, 16384)
	writeDummyFile(t, wantSmallCal, 2048)
	writeDummyFile(t, wantCal, 8192)
	writeDummyFile(t, wantUin, 32768)

	layout, err := DiscoverWeComLayout(containerData)
	if err != nil {
		t.Fatalf("DiscoverWeComLayout with [test] in path: %v", err)
	}
	if layout.InfoDB != wantInfo {
		t.Fatalf("InfoDB = %q, want %q", layout.InfoDB, wantInfo)
	}
	if layout.CalendarDB != wantCal {
		t.Fatalf("CalendarDB = %q, want %q", layout.CalendarDB, wantCal)
	}
	if layout.WeDriveLocalDB != wantUin {
		t.Fatalf("WeDriveLocalDB = %q, want %q", layout.WeDriveLocalDB, wantUin)
	}
}

func TestAvatarCacheDir(t *testing.T) {
	dir := AvatarCacheDir()
	if dir == "" || filepath.Base(dir) != "avatars" {
		t.Fatalf("unexpected AvatarCacheDir: %q", dir)
	}
	if filepath.Dir(dir) != filepath.Dir(MirrorCacheDir()) {
		t.Fatalf("AvatarCacheDir (%q) should share parent with MirrorCacheDir (%q)", dir, MirrorCacheDir())
	}
}

func TestWindowsDataRootsForPriorityAndDedup(t *testing.T) {
	tmp := t.TempDir()
	docs := filepath.Join(tmp, "MyDocs")
	home := filepath.Join(tmp, "Home")
	appData := filepath.Join(tmp, "AppDataRoaming")
	localAppData := filepath.Join(tmp, "AppDataLocal")
	customRelocated := filepath.Join(tmp, "D_Drive", "WXWorkLocal_data")

	// Create valid WeCom roots across redirected Documents, AppData, and custom relocated path.
	_ = os.MkdirAll(filepath.Join(customRelocated, "Profiles", "REL001"), 0o755)
	_ = os.MkdirAll(filepath.Join(docs, "WXWorkLocal_data", "Profiles", "DOC001"), 0o755)
	_ = os.MkdirAll(filepath.Join(appData, "Tencent", "WXWorkLocal", "Data", "Profiles", "APP001"), 0o755)
	_ = os.MkdirAll(filepath.Join(localAppData, "Tencent", "WXWork", "Saas", "LOC001"), 0o755)
	// Empty dir without Profiles/Saas should be ignored.
	_ = os.MkdirAll(filepath.Join(docs, "WXWorkLocal"), 0o755)

	got := windowsDataRootsFor(docs, home, appData, localAppData, customRelocated, customRelocated)
	want := []string{
		customRelocated,
		filepath.Join(docs, "WXWorkLocal_data"),
		filepath.Join(appData, "Tencent", "WXWorkLocal", "Data"),
		filepath.Join(appData, "Tencent", "WXWorkLocal"),
		filepath.Join(localAppData, "Tencent", "WXWork"),
	}
	if len(got) != len(want) {
		t.Fatalf("windowsDataRootsFor len=%d got=%v want=%v", len(got), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("windowsDataRootsFor[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestDiscoverWeComLayoutWindowsLayouts(t *testing.T) {
	tmp := t.TempDir()

	// 1. Standard Windows Documents\WXWorkLocal_data layout (plus Cache / Messages1 / 本地副本 / Info.db normalization)
	wxData := filepath.Join(tmp, "Documents", "WXWorkLocal_data")
	profDir := filepath.Join(wxData, "Profiles", "WIN_PROF_A")
	infoPath := filepath.Join(profDir, "Messages1", "Info.db")
	sessPath := filepath.Join(profDir, "Messages1", "Session.db")
	writeDummyFile(t, infoPath, 65536)
	writeDummyFile(t, sessPath, 32768)
	_ = os.MkdirAll(filepath.Join(profDir, "Cache"), 0o755)
	wxDriveUin := filepath.Join(tmp, "Documents", "WXDriveLocal", "sqlite3", "uin123456.sqlite")
	writeDummyFile(t, wxDriveUin, 16384)

	for _, input := range []string{
		filepath.Join(tmp, "Documents"),
		wxData,
		filepath.Join(wxData, "Profiles"),
		profDir,
		filepath.Join(profDir, "Messages1"),
		filepath.Join(profDir, "Cache"),
		infoPath,
	} {
		layout, err := DiscoverWeComLayout(input)
		if err != nil {
			t.Fatalf("DiscoverWeComLayout(%q): %v", input, err)
		}
		if layout.ProfileHash != "WIN_PROF_A" {
			t.Fatalf("input=%q: ProfileHash=%q want WIN_PROF_A", input, layout.ProfileHash)
		}
		if layout.InfoDB != infoPath || layout.SessionDB != sessPath {
			t.Fatalf("input=%q: unexpected DBs info=%q sess=%q", input, layout.InfoDB, layout.SessionDB)
		}
		if layout.WeDriveLocalDB != wxDriveUin {
			t.Fatalf("input=%q: WeDriveLocalDB=%q want %q", input, layout.WeDriveLocalDB, wxDriveUin)
		}
	}

	// 2. Saas-only fallback when Profiles/ is absent or empty
	saasOnly := filepath.Join(tmp, "SaasOnly", "WXWorkLocal_data")
	saasInfo := filepath.Join(saasOnly, "Saas", "SAAS_ONLY_1", "Messages1", "Info.db")
	writeDummyFile(t, saasInfo, 16384)
	layout, err := DiscoverWeComLayout(saasOnly)
	if err != nil {
		t.Fatalf("DiscoverWeComLayout(saasOnly): %v", err)
	}
	if layout.ProfileHash != "SAAS_ONLY_1" || layout.InfoDB != saasInfo {
		t.Fatalf("Saas fallback mismatch: %+v", layout)
	}

	// 3. 本地副本 wrapper directory (aligned with Python discovery.py)
	wrapped := filepath.Join(tmp, "BackupWrapper")
	wrappedInfo := filepath.Join(wrapped, "本地副本", "Profiles", "BAK_1", "Messages1", "Info.db")
	writeDummyFile(t, wrappedInfo, 16384)
	layout, err = DiscoverWeComLayout(wrapped)
	if err != nil {
		t.Fatalf("DiscoverWeComLayout(wrapped): %v", err)
	}
	if layout.ProfileHash != "BAK_1" || layout.InfoDB != wrappedInfo {
		t.Fatalf("本地副本 wrapper mismatch: %+v", layout)
	}
}

func TestDiscoverWeComLayoutPrefersLiveRecentProfileOverLargerDormantProfile(t *testing.T) {
	// Models the real Windows multi-profile handover scenario:
	// 4 Messages1 dirs under WXWorkLocal_data:
	//   - OLD_HUGE (Profiles): largest Info.db, last modified 10 months ago, no WAL/SHM
	//   - STALE_SMALL (Profiles): small dormant Info.db, no WAL/SHM
	//   - ACTIVE_OLDER (Saas): has WAL+SHM, modified 2 hours ago
	//   - ACTIVE_NOW (Profiles): smaller than OLD_HUGE, has WAL+SHM, modified now (plus Session WAL+SHM)
	tmp := t.TempDir()
	wxData := filepath.Join(tmp, "WXWorkLocal_data")

	now := time.Now().Truncate(time.Second)
	oldTime := now.Add(-300 * 24 * time.Hour)
	twoHoursAgo := now.Add(-2 * time.Hour)

	touch := func(p string, ts time.Time) {
		t.Helper()
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatalf("chtimes %s: %v", p, err)
		}
	}

	// 1. Dormant huge profile (no WAL/SHM)
	oldInfo := filepath.Join(wxData, "Profiles", "OLD_HUGE", "Messages1", "Info.db")
	writeDummyFile(t, oldInfo, 1024*1024)
	touch(oldInfo, oldTime)

	// 2. Small dormant profile
	staleInfo := filepath.Join(wxData, "Profiles", "STALE_SMALL", "Messages1", "Info.db")
	writeDummyFile(t, staleInfo, 16384)
	touch(staleInfo, oldTime)

	// 3. Secondary live profile in Saas/ (older by 2 hours)
	saasInfo := filepath.Join(wxData, "Saas", "ACTIVE_OLDER", "Messages1", "Info.db")
	writeDummyFile(t, saasInfo, 128*1024)
	writeDummyFile(t, saasInfo+"-wal", 4096)
	writeDummyFile(t, saasInfo+"-shm", 32768)
	touch(saasInfo, twoHoursAgo)
	touch(saasInfo+"-wal", twoHoursAgo)

	// 4. Currently active profile (smaller than OLD_HUGE, modified now with WAL+SHM)
	nowInfo := filepath.Join(wxData, "Profiles", "ACTIVE_NOW", "Messages1", "Info.db")
	nowSess := filepath.Join(wxData, "Profiles", "ACTIVE_NOW", "Messages1", "Session.db")
	writeDummyFile(t, nowInfo, 64*1024)
	writeDummyFile(t, nowInfo+"-wal", 8192)
	writeDummyFile(t, nowInfo+"-shm", 32768)
	writeDummyFile(t, nowSess, 32*1024)
	writeDummyFile(t, nowSess+"-wal", 4096)
	writeDummyFile(t, nowSess+"-shm", 32768)
	touch(nowInfo, now)
	touch(nowInfo+"-wal", now)
	touch(nowSess, now)
	touch(nowSess+"-wal", now)

	layout, err := DiscoverWeComLayout(wxData)
	if err != nil {
		t.Fatalf("DiscoverWeComLayout: %v", err)
	}
	if layout.ProfileHash != "ACTIVE_NOW" {
		t.Fatalf("expected active recent profile ACTIVE_NOW, got %q (candidates=%+v)", layout.ProfileHash, layout.CandidateProfiles)
	}
	if len(layout.CandidateProfiles) != 4 {
		t.Fatalf("expected all 4 candidate profiles reported, got %d", len(layout.CandidateProfiles))
	}
	if !layout.CandidateProfiles[0].Selected || layout.CandidateProfiles[0].Hash != "ACTIVE_NOW" {
		t.Fatalf("expected CandidateProfiles[0] to be selected ACTIVE_NOW, got %+v", layout.CandidateProfiles[0])
	}
	// Verify second candidate is ACTIVE_OLDER (live beats dormant), and OLD_HUGE ranks 3rd (larger dormant).
	if layout.CandidateProfiles[1].Hash != "ACTIVE_OLDER" {
		t.Fatalf("expected 2nd candidate ACTIVE_OLDER, got %+v", layout.CandidateProfiles[1])
	}
	if layout.CandidateProfiles[2].Hash != "OLD_HUGE" {
		t.Fatalf("expected 3rd candidate OLD_HUGE, got %+v", layout.CandidateProfiles[2])
	}
}
