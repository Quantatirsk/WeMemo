package main

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"wememo/internal/crypto"
	"wememo/internal/engine"
	"wememo/internal/mirror"
	"wememo/internal/openexport"
	"wememo/internal/platform"
	"wememo/internal/session"
)

const (
	svcConvLID1 = "7553852506404138667"
	svcConvLID2 = "7553852506404138592"
	svcConvLID3 = "7553852506404138540"
	svcMsgLID1  = "7553852506404139991"
	svcMsgLID2  = "7553852506404139992"
	svcBotUID   = "33776997282278720"
)

func seedMinimalPlainFixture(t *testing.T) (containerRoot, zipInside, outsideFile string) {
	t.Helper()
	root := t.TempDir()
	containerRoot = filepath.Join(root, "Container", "Data")
	wecomRoot := filepath.Join(containerRoot, "Library", "Application Support", "com.tencent.wecom")
	profDir := filepath.Join(wecomRoot, "Profiles", "SVC01")
	cacheDir := filepath.Join(profDir, "Cache")

	// Create valid ZIP inside WeCom container
	zipInside = filepath.Join(cacheDir, "chat", "file", "202603", "demo.zip")
	if err := os.MkdirAll(filepath.Dir(zipInside), 0o755); err != nil {
		t.Fatal(err)
	}
	zf, err := os.Create(zipInside)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w, _ := zw.Create("报告.txt")
	_, _ = w.Write([]byte("zip body"))
	_ = zw.Close()
	_ = zf.Close()

	// Create a file OUTSIDE container to verify strict sandboxing
	outsideFile = filepath.Join(root, "outside_secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Info.db seeded with real 63-bit Snowflake colliding LIDs & 55-bit AI bot UID
	infoPath := filepath.Join(profDir, "Messages1", "Info.db")
	_ = os.MkdirAll(filepath.Dir(infoPath), 0o755)
	idb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(infoPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = idb.Exec(`
		PRAGMA page_size = 4096;
		CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, name TEXT, conversationtype INTEGER, is_sticky INTEGER DEFAULT 0, exited INTEGER DEFAULT 0, hidden INTEGER DEFAULT 0, sort_time INTEGER DEFAULT 0);
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, RID INTEGER, message_type INTEGER, conv_id INTEGER, seq INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, content BLOB, flag INTEGER DEFAULT 0, extras BLOB, extracontent BLOB);
		INSERT INTO CONVERSATION VALUES
			(7553852506404138667, 33776997282278720, '林知夏', 0, 1, 0, 0, 1772500000),
			(7553852506404138592, 7553852506404190002, '研发协作群A', 1, 0, 0, 0, 1772499000),
			(7553852506404138540, 7553852506404190003, '研发协作群B', 1, 0, 0, 0, 1772498000);
		INSERT INTO MESSAGE VALUES
			(7553852506404139991, 7553852506404139991, 0, 33776997282278720, 1, 1001, 2, 1772500000, CAST('你好，测试直读服务' AS BLOB), 2, NULL, NULL),
			(7553852506404139992, 7553852506404139992, 0, 33776997282278720, 2, 33776997282278720, 2, 1772500100, CAST('收到，已确认' AS BLOB), 18, NULL, NULL);
	`)
	_ = idb.Close()
	if err != nil {
		t.Fatal(err)
	}

	// Session.db
	sessPath := filepath.Join(profDir, "Messages1", "Session.db")
	sdb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(sessPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = sdb.Exec(`
		PRAGMA page_size = 4096;
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT, job TEXT);
		CREATE TABLE DEPARTMENT (RID INTEGER PRIMARY KEY, name TEXT, parent_RID INTEGER, usercount INTEGER, haschild INTEGER, disporder INTEGER);
		CREATE TABLE MYHEAD (UID INTEGER, departmentid INTEGER);
		INSERT INTO USER VALUES (1001, '测试本人', '工程师'), (33776997282278720, '林知夏', '架构师');
		INSERT INTO DEPARTMENT VALUES (1, '总部', 0, 2, 0, 1);
		INSERT INTO MYHEAD VALUES (1001, 1), (33776997282278720, 1);
	`)
	_ = sdb.Close()
	if err != nil {
		t.Fatal(err)
	}
	return containerRoot, zipInside, outsideFile
}

func TestDesktopShellLifecycleAndSecurity(t *testing.T) {
	containerRoot, zipInside, outsideFile := seedMinimalPlainFixture(t)
	cacheDir := filepath.Join(t.TempDir(), "mirror")
	insightsCache := filepath.Join(t.TempDir(), "insights.json")

	var openedPath, revealedPath string
	shell := newDesktopShell(session.Options{
		MirrorOpts: mirror.Options{
			CustomRoot: containerRoot,
			CacheDir:   cacheDir,
			KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(t.TempDir(), "keys.json")),
		},
		InsightsCachePath: insightsCache,
		AvatarCacheDir:    filepath.Join(t.TempDir(), "avatars"),
		ConfigPath:        filepath.Join(t.TempDir(), "config.json"),
		DisableWatch:      true,
		ClientProbe: func() platform.ClientStatus {
			return platform.ClientStatus{
				State:     platform.ClientLoggedIn,
				Installed: true,
				Running:   true,
				LoggedIn:  true,
				OpenDBs:   2,
				Message:   "ok",
			}
		},
		OpenPath: func(p string) error {
			openedPath = p
			return nil
		},
		RevealPath: func(p string) error {
			revealedPath = p
			return nil
		},
	})
	t.Cleanup(shell.shutdown)
	sessSvc := SessionService{sessionRPC: shell.ctrl}
	archSvc := ArchiveService{archiveRPC: shell.ctrl.Engine()}

	if err := shell.initRuntime(context.Background()); err != nil {
		t.Fatalf("initRuntime: %v", err)
	}

	st := sessSvc.GetAppStatus()
	if !st.Ready || st.NeedsKey || !st.Client.LoggedIn || st.MediaBaseURL == "" {
		t.Fatalf("unexpected GetAppStatus: %+v", st)
	}
	if st.Counts.Conversations != 3 || st.Counts.Messages != 2 || st.Counts.Users != 2 {
		t.Fatalf("unexpected status counts: %+v", st.Counts)
	}

	// Conversations & Messages RPCs with JSON round-trip verifying lossless 63-bit string IDs
	convsRaw, err := json.Marshal(archSvc.ListConversations(engine.ConvFilter{Tab: "all", Limit: 20}))
	if err != nil {
		t.Fatalf("marshal ListConversations: %v", err)
	}
	var convs engine.ConvPage
	if err := json.Unmarshal(convsRaw, &convs); err != nil {
		t.Fatalf("unmarshal ListConversations: %v", err)
	}
	if convs.Total != 3 || convs.Items[0].LID != svcConvLID1 || convs.Items[1].LID != svcConvLID2 || convs.Items[2].LID != svcConvLID3 {
		t.Fatalf("ListConversations 63-bit LID mismatch: %+v", convs)
	}
	win := archSvc.GetMessageWindow(engine.MessageWindowReq{ConvLID: convs.Items[0].LID, AnchorLID: svcMsgLID1, Offset: 0, Limit: 20})
	if win.Total != 2 || len(win.Items) != 2 || win.Items[0].LID != svcMsgLID1 || win.Items[1].LID != svcMsgLID2 {
		t.Fatalf("GetMessageWindow mismatch: %+v", win)
	}
	if meta := archSvc.GetConvFilterMeta(svcConvLID1); len(meta.Years) != 1 || meta.Years[0] != 2026 {
		t.Fatalf("GetConvFilterMeta mismatch: %+v", meta)
	}
	if gmeta := archSvc.GetGlobalFilterMeta(); len(gmeta.Years) != 1 {
		t.Fatalf("GetGlobalFilterMeta mismatch: %+v", gmeta)
	}
	if hits := archSvc.SearchMessages(engine.GlobalSearchReq{Query: "直读服务", Limit: 10}); len(hits) != 1 || hits[0].ConvLID != svcConvLID1 || hits[0].MsgLID != svcMsgLID1 {
		t.Fatalf("SearchMessages mismatch: %+v", hits)
	}
	if rc := archSvc.GetReadReceipts(svcMsgLID1); rc.MsgLID != svcMsgLID1 {
		t.Fatalf("GetReadReceipts mismatch: %+v", rc)
	}
	if insp, err := archSvc.GetConversationInspector(svcConvLID1); err != nil || insp.Conv.LID != svcConvLID1 {
		t.Fatalf("GetConversationInspector mismatch: err=%v insp=%+v", err, insp)
	}
	if hot := archSvc.GetHotContacts(10); len(hot) != 1 || hot[0].UID != svcBotUID || hot[0].DMConvLID != svcConvLID1 {
		t.Fatalf("GetHotContacts fallback mismatch: %+v", hot)
	}
	if org := archSvc.GetOrgChildren(""); len(org.Departments) != 1 {
		t.Fatalf("GetOrgChildren mismatch: %+v", org)
	}
	if cs := archSvc.SearchContacts("林知夏", 10); len(cs.Users) != 1 || cs.Users[0].UID != svcBotUID {
		t.Fatalf("SearchContacts mismatch: %+v", cs)
	}
	if prof, err := archSvc.GetUserProfile(svcBotUID); err != nil || prof.UID != svcBotUID || prof.DMConvLID != svcConvLID1 {
		t.Fatalf("GetUserProfile mismatch: err=%v prof=%+v", err, prof)
	}
	if favs := archSvc.ListFavorites("", ""); len(favs) != 0 {
		t.Fatalf("expected empty favorites on minimal fixture")
	}
	if arc := sessSvc.GetGlimmerArchive(context.Background(), "all", false); !arc.HasData || len(arc.Years) == 0 {
		t.Fatalf("GetGlimmerArchive failed: %+v", arc)
	}

	// RefreshLive
	ref, err := sessSvc.RefreshLive(context.Background())
	if err != nil || ref.Counts.Messages != 2 {
		t.Fatalf("RefreshLive failed: err=%v ref=%+v", err, ref)
	}

	// Security boundaries: InspectZip / OpenLocalFile / RevealLocalFile
	listing, err := sessSvc.InspectZip(zipInside)
	if err != nil || listing.TotalFiles != 1 || listing.Entries[0].Name != "报告.txt" {
		t.Fatalf("InspectZip inside container failed: err=%v listing=%+v", err, listing)
	}
	if _, err := sessSvc.InspectZip(outsideFile); err == nil {
		t.Fatalf("expected InspectZip to reject path outside container")
	}
	if err := sessSvc.OpenLocalFile(outsideFile); err == nil {
		t.Fatalf("expected OpenLocalFile to reject path outside container")
	}
	if err := sessSvc.RevealLocalFile(outsideFile); err == nil {
		t.Fatalf("expected RevealLocalFile to reject path outside container")
	}
	if err := sessSvc.OpenLocalFile(zipInside); err != nil || !strings.HasSuffix(openedPath, "demo.zip") {
		t.Fatalf("OpenLocalFile valid path failed: err=%v opened=%q", err, openedPath)
	}
	if err := sessSvc.RevealLocalFile(zipInside); err != nil || !strings.HasSuffix(revealedPath, "demo.zip") {
		t.Fatalf("RevealLocalFile valid path failed: err=%v revealed=%q", err, revealedPath)
	}
	if err := sessSvc.OpenWeComContainerDir(); err != nil || !strings.Contains(openedPath, "com.tencent.wecom") {
		t.Fatalf("OpenWeComContainerDir failed: err=%v opened=%q", err, openedPath)
	}
	if err := shell.JumpToChatWindow(svcConvLID1, svcMsgLID1); err != nil {
		t.Fatalf("JumpToChatWindow failed: %v", err)
	}
	for _, invalid := range []string{"", "0", "-1", "bad-id"} {
		if err := shell.JumpToChatWindow(invalid, ""); err == nil {
			t.Fatalf("expected error on invalid convLID=%q", invalid)
		}
		if err := shell.OpenForwardWindow(context.Background(), invalid); err == nil {
			t.Fatalf("expected error on invalid OpenForwardWindow msgLID=%q", invalid)
		}
	}

	// Verify JumpTarget JSON round-trip preserves 63-bit string IDs
	jtRaw, err := json.Marshal(JumpTarget{ConvLID: svcConvLID1, MsgLID: svcMsgLID1})
	if err != nil {
		t.Fatalf("marshal JumpTarget: %v", err)
	}
	var jtRT JumpTarget
	if err := json.Unmarshal(jtRaw, &jtRT); err != nil || jtRT.ConvLID != svcConvLID1 || jtRT.MsgLID != svcMsgLID1 {
		t.Fatalf("JumpTarget JSON round-trip mismatch: raw=%s rt=%+v err=%v", jtRaw, jtRT, err)
	}
}

func TestNativeServiceNeedsKeyStatus(t *testing.T) {
	root := t.TempDir()
	containerRoot := filepath.Join(root, "Container", "Data")
	profDir := filepath.Join(containerRoot, "Library", "Application Support", "com.tencent.wecom", "Profiles", "LOCKED01")
	infoPath := filepath.Join(profDir, "Messages1", "Info.db")
	_ = os.MkdirAll(filepath.Dir(infoPath), 0o755)

	// Build plaintext DB then encrypt with SM4 key NOT present in empty KeyStore
	seedPath := filepath.Join(root, "plain.sqlite")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(seedPath))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = db.Exec(`PRAGMA page_size = 4096; CREATE TABLE MESSAGE(LID INTEGER PRIMARY KEY);`)
	_ = db.Close()

	plain, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatal(err)
	}
	key := crypto.DBKey{Alg: "local", Key: []byte("K0123456789abcde")}
	var enc bytes.Buffer
	for p := 1; p <= len(plain)/4096; p++ {
		ep, err := crypto.EncryptPage(key, p, plain[(p-1)*4096:p*4096])
		if err != nil {
			t.Fatal(err)
		}
		enc.Write(ep)
	}
	if err := os.WriteFile(infoPath, enc.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	shell := newDesktopShell(session.Options{
		MirrorOpts: mirror.Options{
			CustomRoot: containerRoot,
			CacheDir:   filepath.Join(root, "mirror"),
			KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(root, "empty_keys.json")),
		},
		AvatarCacheDir: filepath.Join(root, "avatars"),
		ConfigPath:     filepath.Join(root, "config.json"),
		DisableWatch:   true,
		ClientProbe:    func() platform.ClientStatus { return platform.ClientStatus{State: platform.ClientNotRunning} },
	})
	t.Cleanup(shell.shutdown)

	if err := shell.initRuntime(context.Background()); err != nil {
		t.Fatalf("initRuntime should not hard-fail on missing key: %v", err)
	}
	st := shell.ctrl.GetAppStatus()
	if !st.NeedsKey || st.Ready || st.MirrorState != mirror.StateNeedsKeyExtraction || st.KeyExtractCmd == "" {
		t.Fatalf("expected NeedsKey status, got %+v", st)
	}
}

func TestOpenExportStandaloneViewerLifecycle(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	containerRoot, _, _ := seedMinimalPlainFixture(t)
	exportDir := filepath.Join(root, "open_export_out")

	var openedPath string
	shell := newDesktopShell(session.Options{
		MirrorOpts: mirror.Options{
			CustomRoot:  containerRoot,
			CacheDir:    filepath.Join(root, "mirror_cache"),
			KeyStore:    crypto.NewKeyStoreWithPaths(filepath.Join(root, "keys.json")),
			GracePeriod: 20 * time.Millisecond,
		},
		InsightsCachePath: filepath.Join(root, "insights.json"),
		AvatarCacheDir:    filepath.Join(root, "avatars"),
		ConfigPath:        filepath.Join(root, "config.json"),
		DisableWatch:      true,
		ClientProbe: func() platform.ClientStatus {
			return platform.ClientStatus{State: platform.ClientLoggedIn, Installed: true, Running: true, LoggedIn: true}
		},
		OpenPath: func(p string) error {
			openedPath = p
			return nil
		},
	})
	t.Cleanup(shell.shutdown)
	sessSvc := SessionService{sessionRPC: shell.ctrl}

	if err := shell.initRuntime(ctx); err != nil {
		t.Fatalf("initRuntime: %v", err)
	}
	if st := sessSvc.GetAppStatus(); !st.Ready {
		t.Fatalf("expected live ready status, got %+v", st)
	}

	if err := sessSvc.StartOpenExport(ctx, openexport.OpenExportRequest{
		TargetDir:     exportDir,
		IncludeHTML:   true,
		IncludeCSV:    true,
		IncludeSQLite: true,
		MediaMode:     openexport.MediaModeLight,
	}); err != nil {
		t.Fatalf("StartOpenExport: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		st := sessSvc.OpenExportState()
		if !st.Running {
			if st.Stage != "done" || st.MessageCount != 2 || st.ConvCount != 1 {
				t.Fatalf("open export ended unsuccessfully: %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for open export; state=%+v", st)
		}
		time.Sleep(25 * time.Millisecond)
	}

	for _, mustExist := range []string{
		filepath.Join(exportDir, "manifest.json"),
		filepath.Join(exportDir, "viewer.html"),
		filepath.Join(exportDir, "messages.jsonl"),
		filepath.Join(exportDir, "conversations.json"),
		filepath.Join(exportDir, "users.json"),
		filepath.Join(exportDir, "messages.csv"),
		filepath.Join(exportDir, "archive.sqlite"),
	} {
		if _, err := os.Stat(mustExist); err != nil {
			t.Fatalf("expected exported file %q to exist: %v", mustExist, err)
		}
	}

	// OpenExportedPath opens both viewer.html and directory, while rejecting .app and arbitrary directories.
	if err := sessSvc.OpenExportedPath("", true); err != nil || !strings.HasSuffix(openedPath, "viewer.html") {
		t.Fatalf("OpenExportedPath(viewer) failed: err=%v opened=%q", err, openedPath)
	}
	if err := sessSvc.OpenExportedPath("", false); err != nil || !strings.HasSuffix(openedPath, "open_export_out") {
		t.Fatalf("OpenExportedPath(dir) failed: err=%v opened=%q", err, openedPath)
	}
	fakeAppDir := filepath.Join(root, "Evil.app")
	_ = os.MkdirAll(fakeAppDir, 0o755)
	if err := sessSvc.OpenExportedPath(fakeAppDir, false); err == nil {
		t.Fatal("expected OpenExportedPath to reject .app bundle")
	}
	arbitraryDir := filepath.Join(root, "arbitrary_folder")
	_ = os.MkdirAll(arbitraryDir, 0o755)
	if err := sessSvc.OpenExportedPath(arbitraryDir, false); err == nil {
		t.Fatal("expected OpenExportedPath to reject unvalidated directory")
	}
}

func TestRefreshLiveRecoversFromStateError(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// Startup with missing WeCom container enters StateError; creating fixture + RefreshLive recovers cleanly
	delayedContainer := filepath.Join(root, "DelayedContainer", "Data")
	shell := newDesktopShell(session.Options{
		MirrorOpts: mirror.Options{
			CustomRoot: delayedContainer,
			CacheDir:   filepath.Join(root, "cache_recover"),
			KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(root, "keys_recover.json")),
		},
		ConfigPath:   filepath.Join(root, "cfg_recover.json"),
		DisableWatch: true,
		ClientProbe: func() platform.ClientStatus {
			return platform.ClientStatus{State: platform.ClientLoggedIn, Installed: true, Running: true, LoggedIn: true}
		},
	})
	t.Cleanup(shell.shutdown)
	sessSvc := SessionService{sessionRPC: shell.ctrl}

	if err := shell.initRuntime(ctx); err == nil {
		t.Fatal("expected initial initRuntime to fail before WeCom container exists")
	}
	if st := sessSvc.GetAppStatus(); st.MirrorState != mirror.StateError || st.Ready {
		t.Fatalf("expected StateError before recovery, got %+v", st)
	}

	// Populate valid fixture into delayedContainer
	srcContainer, _, _ := seedMinimalPlainFixture(t)
	if err := os.MkdirAll(filepath.Dir(delayedContainer), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(srcContainer, delayedContainer); err != nil {
		t.Fatal(err)
	}

	res, err := sessSvc.RefreshLive(ctx)
	if err != nil {
		t.Fatalf("RefreshLive failed to recover from StateError: %v", err)
	}
	if res.Counts.Conversations != 3 || res.Counts.Messages != 2 {
		t.Fatalf("unexpected recovered counts: %+v", res.Counts)
	}
	if st := sessSvc.GetAppStatus(); !st.Ready || st.MirrorState != mirror.StateReady {
		t.Fatalf("expected Ready after StateError recovery, got %+v", st)
	}
}
