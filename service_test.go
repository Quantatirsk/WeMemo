package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"wememo/internal/crypto"
	"wememo/internal/engine"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/platform"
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

func TestNativeServiceLifecycleAndSecurity(t *testing.T) {
	containerRoot, zipInside, outsideFile := seedMinimalPlainFixture(t)
	cacheDir := filepath.Join(t.TempDir(), "mirror")
	insightsCache := filepath.Join(t.TempDir(), "insights.json")

	var openedPath, revealedPath string
	svc := newNativeService(nativeServiceConfig{
		mirrorOpts: mirror.Options{
			CustomRoot: containerRoot,
			CacheDir:   cacheDir,
			KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(t.TempDir(), "keys.json")),
		},
		insightsCachePath: insightsCache,
		avatarCacheDir:    filepath.Join(t.TempDir(), "avatars"),
		configPath:        filepath.Join(t.TempDir(), "config.json"),
		defaultOfflineDir: filepath.Join(t.TempDir(), "default_offline"),
		disableWatch:      true,
		clientProbe: func() platform.ClientStatus {
			return platform.ClientStatus{
				State:     platform.ClientLoggedIn,
				Installed: true,
				Running:   true,
				LoggedIn:  true,
				OpenDBs:   2,
				Message:   "ok",
			}
		},
		openPathFn: func(p string) error {
			openedPath = p
			return nil
		},
		revealPathFn: func(p string) error {
			revealedPath = p
			return nil
		},
	})
	t.Cleanup(svc.shutdown)

	if err := svc.initRuntime(context.Background()); err != nil {
		t.Fatalf("initRuntime: %v", err)
	}

	st := svc.GetAppStatus()
	if !st.Ready || st.NeedsKey || !st.Client.LoggedIn || st.MediaBaseURL == "" {
		t.Fatalf("unexpected GetAppStatus: %+v", st)
	}
	if st.Counts.Conversations != 3 || st.Counts.Messages != 2 || st.Counts.Users != 2 {
		t.Fatalf("unexpected status counts: %+v", st.Counts)
	}

	// Conversations & Messages RPCs with JSON round-trip verifying lossless 63-bit string IDs
	convsRaw, err := json.Marshal(svc.ListConversations(engine.ConvFilter{Tab: "all", Limit: 20}))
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
	win := svc.GetMessageWindow(engine.MessageWindowReq{ConvLID: convs.Items[0].LID, AnchorLID: svcMsgLID1, Offset: 0, Limit: 20})
	if win.Total != 2 || len(win.Items) != 2 || win.Items[0].LID != svcMsgLID1 || win.Items[1].LID != svcMsgLID2 {
		t.Fatalf("GetMessageWindow mismatch: %+v", win)
	}
	if meta := svc.GetConvFilterMeta(svcConvLID1); len(meta.Years) != 1 || meta.Years[0] != 2026 {
		t.Fatalf("GetConvFilterMeta mismatch: %+v", meta)
	}
	if gmeta := svc.GetGlobalFilterMeta(); len(gmeta.Years) != 1 {
		t.Fatalf("GetGlobalFilterMeta mismatch: %+v", gmeta)
	}
	if hits := svc.SearchMessages(engine.GlobalSearchReq{Query: "直读服务", Limit: 10}); len(hits) != 1 || hits[0].ConvLID != svcConvLID1 || hits[0].MsgLID != svcMsgLID1 {
		t.Fatalf("SearchMessages mismatch: %+v", hits)
	}
	if rc := svc.GetReadReceipts(svcMsgLID1); rc.MsgLID != svcMsgLID1 {
		t.Fatalf("GetReadReceipts mismatch: %+v", rc)
	}
	if insp, err := svc.GetConversationInspector(svcConvLID1); err != nil || insp.Conv.LID != svcConvLID1 {
		t.Fatalf("GetConversationInspector mismatch: err=%v insp=%+v", err, insp)
	}
	if hot := svc.GetHotContacts(10); len(hot) != 1 || hot[0].UID != svcBotUID || hot[0].DMConvLID != svcConvLID1 {
		t.Fatalf("GetHotContacts fallback mismatch: %+v", hot)
	}
	if org := svc.GetOrgChildren(""); len(org.Departments) != 1 {
		t.Fatalf("GetOrgChildren mismatch: %+v", org)
	}
	if cs := svc.SearchContacts("林知夏", 10); len(cs.Users) != 1 || cs.Users[0].UID != svcBotUID {
		t.Fatalf("SearchContacts mismatch: %+v", cs)
	}
	if prof, err := svc.GetUserProfile(svcBotUID); err != nil || prof.UID != svcBotUID || prof.DMConvLID != svcConvLID1 {
		t.Fatalf("GetUserProfile mismatch: err=%v prof=%+v", err, prof)
	}
	if favs := svc.ListFavorites("", ""); len(favs) != 0 {
		t.Fatalf("expected empty favorites on minimal fixture")
	}
	if yb := svc.GetGlimmerData(); !yb.HasRealData || yb.Stats == nil {
		t.Fatalf("GetGlimmerData failed: %+v", yb)
	}

	// RefreshLive
	ref, err := svc.RefreshLive(context.Background())
	if err != nil || ref.Counts.Messages != 2 {
		t.Fatalf("RefreshLive failed: err=%v ref=%+v", err, ref)
	}

	// Security boundaries: InspectZip / OpenLocalFile / RevealLocalFile
	listing, err := svc.InspectZip(zipInside)
	if err != nil || listing.TotalFiles != 1 || listing.Entries[0].Name != "报告.txt" {
		t.Fatalf("InspectZip inside container failed: err=%v listing=%+v", err, listing)
	}
	if _, err := svc.InspectZip(outsideFile); err == nil {
		t.Fatalf("expected InspectZip to reject path outside container")
	}
	if err := svc.OpenLocalFile(outsideFile); err == nil {
		t.Fatalf("expected OpenLocalFile to reject path outside container")
	}
	if err := svc.RevealLocalFile(outsideFile); err == nil {
		t.Fatalf("expected RevealLocalFile to reject path outside container")
	}
	if err := svc.OpenLocalFile(zipInside); err != nil || !strings.HasSuffix(openedPath, "demo.zip") {
		t.Fatalf("OpenLocalFile valid path failed: err=%v opened=%q", err, openedPath)
	}
	if err := svc.RevealLocalFile(zipInside); err != nil || !strings.HasSuffix(revealedPath, "demo.zip") {
		t.Fatalf("RevealLocalFile valid path failed: err=%v revealed=%q", err, revealedPath)
	}
	if err := svc.OpenWeComContainerDir(); err != nil || !strings.Contains(openedPath, "com.tencent.wecom") {
		t.Fatalf("OpenWeComContainerDir failed: err=%v opened=%q", err, openedPath)
	}
	if err := svc.JumpToChatWindow(svcConvLID1, svcMsgLID1); err != nil {
		t.Fatalf("JumpToChatWindow failed: %v", err)
	}
	for _, invalid := range []string{"", "0", "-1", "bad-id"} {
		if err := svc.JumpToChatWindow(invalid, ""); err == nil {
			t.Fatalf("expected error on invalid convLID=%q", invalid)
		}
		if err := svc.OpenForwardWindow(context.Background(), invalid); err == nil {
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

	svc := newNativeService(nativeServiceConfig{
		mirrorOpts: mirror.Options{
			CustomRoot: containerRoot,
			CacheDir:   filepath.Join(root, "mirror"),
			KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(root, "empty_keys.json")),
		},
		avatarCacheDir:    filepath.Join(root, "avatars"),
		configPath:        filepath.Join(root, "config.json"),
		defaultOfflineDir: filepath.Join(root, "default_offline"),
		disableWatch:      true,
		clientProbe:       func() platform.ClientStatus { return platform.ClientStatus{State: platform.ClientNotRunning} },
	})
	t.Cleanup(svc.shutdown)

	if err := svc.initRuntime(context.Background()); err != nil {
		t.Fatalf("initRuntime should not hard-fail on missing key: %v", err)
	}
	st := svc.GetAppStatus()
	if !st.NeedsKey || st.Ready || st.MirrorState != mirror.StateNeedsKeyExtraction || st.KeyExtractCmd == "" {
		t.Fatalf("expected NeedsKey status, got %+v", st)
	}
}

func testPBVarint(v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return buf[:n]
}

func testPBTagVarint(field int, v uint64) []byte {
	out := testPBVarint(uint64(field<<3 | 0))
	return append(out, testPBVarint(v)...)
}

func testPBTagBytes(field int, b []byte) []byte {
	out := testPBVarint(uint64(field<<3 | 2))
	out = append(out, testPBVarint(uint64(len(b)))...)
	return append(out, b...)
}

func testPBTagString(field int, s string) []byte {
	return testPBTagBytes(field, []byte(s))
}

func testPBConcat(chunks ...[]byte) []byte {
	var out []byte
	for _, c := range chunks {
		out = append(out, c...)
	}
	return out
}

func testBuildMemberBin(uids ...uint64) []byte {
	var out []byte
	for i, uid := range uids {
		item := testPBConcat(testPBTagVarint(1, uid), testPBTagVarint(2, uint64(100+i*10)))
		out = append(out, 0x02)
		out = append(out, testPBVarint(uint64(len(item)))...)
		out = append(out, item...)
	}
	return out
}

func testMD5Hex(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}

func TestAirGappedFullOfflineLifecycle(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	liveContainer := filepath.Join(root, "LiveContainer", "Data")
	wecomRoot := filepath.Join(liveContainer, "Library", "Application Support", "com.tencent.wecom")
	profDir := filepath.Join(wecomRoot, "Profiles", "AIRGAP01")
	cacheDir := filepath.Join(profDir, "Cache")
	liveAvatarCache := filepath.Join(root, "live_avatars")
	mirrorCache := filepath.Join(root, "mirror_cache")
	insightsCache := filepath.Join(root, "live_insights.json")
	configPath := filepath.Join(root, "config.json")
	bundleDir := filepath.Join(root, "exported_offline_bundle")
	outsideSecret := filepath.Join(root, "outside_secret.txt")
	if err := os.WriteFile(outsideSecret, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Synthetic payloads
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R', 1, 2, 3, 4}
	silkBytes := []byte{0x02, '#', '!', 'S', 'I', 'L', 'K', '_', 'V', '3', 9, 8, 7, 6}
	wavBytes := []byte{'R', 'I', 'F', 'F', 0x24, 0x00, 0x00, 0x00, 'W', 'A', 'V', 'E', 'f', 'm', 't', ' ', 1, 2, 3, 4}
	avatarPNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R', 9, 9, 9, 9}
	collagePNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R', 7, 7, 7, 7}

	// Seed media files inside live container
	imgPath := filepath.Join(cacheDir, "chat", "image", "202603", "chart.png")
	silkPath := filepath.Join(cacheDir, "chat", "voice", "202603", "msg_voice.silk")
	wavPath := silkPath + ".wav"
	zipPath := filepath.Join(cacheDir, "chat", "file", "202603", "archive.zip")
	for _, p := range []string{imgPath, silkPath, wavPath, zipPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(silkPath, silkBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wavPath, wavBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	zf, _ := zw.Create("离线文档.txt")
	_, _ = zf.Write([]byte("offline zip content"))
	_ = zw.Close()
	zipBytes := zipBuf.Bytes()
	if err := os.WriteFile(zipPath, zipBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Pre-cached user avatars in liveAvatarCache + group collage in Cache/temp
	if err := os.MkdirAll(liveAvatarCache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(liveAvatarCache, "u_1001.img"), avatarPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(liveAvatarCache, "u_33776997282278720.img"), avatarPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	u1001AvURL := "http://wwlocal.qq.com/avatar/u1001/0"
	uBotAvURL := "http://wwlocal.qq.com/avatar/ubot/0"
	grpHash := media.GroupAvatarMD5([]string{u1001AvURL, uBotAvURL})
	tempDir := filepath.Join(cacheDir, "temp")
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, grpHash+"_80"), collagePNG, 0o600); err != nil {
		t.Fatal(err)
	}

	// Build protobuf blobs for media messages & group members
	imgMD5 := testMD5Hex(pngBytes)
	silkMD5 := testMD5Hex(silkBytes)
	zipMD5 := testMD5Hex(zipBytes)

	pbImg := testPBConcat(
		testPBTagString(2, "chart.png"),
		testPBTagVarint(4, uint64(len(pngBytes))),
		testPBTagString(10, imgMD5),
		testPBTagString(202, imgPath),
	)
	pbVoice := testPBConcat(
		testPBTagString(2, "msg_voice.silk"),
		testPBTagVarint(4, uint64(len(silkBytes))),
		testPBTagVarint(7, 6),
		testPBTagString(10, silkMD5),
	)
	pbZip := testPBConcat(
		testPBTagString(2, "archive.zip"),
		testPBTagVarint(4, uint64(len(zipBytes))),
		testPBTagString(10, zipMD5),
		testPBTagString(202, zipPath),
	)
	grpMembers := testBuildMemberBin(1001, 33776997282278720)

	const (
		msgImgLID   = "7553852506404139993"
		msgVoiceLID = "7553852506404139994"
		msgZipLID   = "7553852506404139995"
	)

	// 1. Info.db (63-bit colliding LIDs + text + image + voice + zip)
	infoPath := filepath.Join(profDir, "Messages1", "Info.db")
	_ = os.MkdirAll(filepath.Dir(infoPath), 0o755)
	idb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(infoPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = idb.Exec(`
		PRAGMA page_size = 4096;
		CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, name TEXT, conversationtype INTEGER, is_sticky INTEGER DEFAULT 0, exited INTEGER DEFAULT 0, hidden INTEGER DEFAULT 0, sort_time INTEGER DEFAULT 0, member_bin BLOB, extras BLOB);
		CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, RID INTEGER, message_type INTEGER, conv_id INTEGER, seq INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, content BLOB, flag INTEGER DEFAULT 0, extras BLOB, extracontent BLOB);
		CREATE TABLE MSG_APPINFO (lid INTEGER PRIMARY KEY, appinfo BLOB);
	`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = idb.Exec(`INSERT INTO CONVERSATION VALUES
		(7553852506404138667, 33776997282278720, '林知夏', 0, 1, 0, 0, 1772500500, NULL, NULL),
		(7553852506404138592, 7553852506404190002, '研发协作群A', 1, 0, 0, 0, 1772499000, ?, NULL),
		(7553852506404138540, 7553852506404190003, '研发协作群B', 1, 0, 0, 0, 1772498000, NULL, NULL)`,
		grpMembers,
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = idb.Exec(`INSERT INTO MESSAGE VALUES
		(7553852506404139991, 7553852506404139991, 0, 33776997282278720, 1, 1001, 2, 1772500000, CAST('你好，准备导出离线副本' AS BLOB), 2, NULL, NULL),
		(7553852506404139992, 7553852506404139992, 0, 33776997282278720, 2, 33776997282278720, 2, 1772500100, CAST('收到，开始归档全部素材' AS BLOB), 18, NULL, NULL),
		(7553852506404139993, 7553852506404139993, 0, 33776997282278720, 3, 33776997282278720, 48, 1772500200, ?, 18, NULL, NULL),
		(7553852506404139994, 7553852506404139994, 0, 33776997282278720, 4, 33776997282278720, 16, 1772500300, ?, 18, NULL, NULL),
		(7553852506404139995, 7553852506404139995, 0, 33776997282278720, 5, 1001, 15, 1772500400, ?, 2, NULL, NULL)`,
		pbImg, pbVoice, pbZip,
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = idb.Exec(`INSERT INTO MSG_APPINFO VALUES (7553852506404139991, CAST('appinfo-9991' AS BLOB))`)
	if err != nil {
		t.Fatal(err)
	}
	_ = idb.Close()

	// 2. Session.db
	sessPath := filepath.Join(profDir, "Messages1", "Session.db")
	sdb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(sessPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = sdb.Exec(`
		PRAGMA page_size = 4096;
		CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT, job TEXT, avatarurl TEXT, email TEXT);
		CREATE TABLE DEPARTMENT (RID INTEGER PRIMARY KEY, name TEXT, parent_RID INTEGER, usercount INTEGER, haschild INTEGER, disporder INTEGER);
		CREATE TABLE MYHEAD (UID INTEGER, departmentid INTEGER);
		INSERT INTO USER VALUES
			(1001, '测试本人', '高级工程师', ?, 'self@example.com'),
			(33776997282278720, '林知夏', '系统架构师', ?, 'lin@example.com');
		INSERT INTO DEPARTMENT VALUES (1, '研发中心', 0, 2, 0, 1);
		INSERT INTO MYHEAD VALUES (1001, 1), (33776997282278720, 1);
	`, u1001AvURL, uBotAvURL)
	_ = sdb.Close()
	if err != nil {
		t.Fatal(err)
	}

	// 3. file_mapping.db (links voice msg LID -> .silk path)
	fmPath := filepath.Join(profDir, "FileMapping", "file_mapping.db")
	_ = os.MkdirAll(filepath.Dir(fmPath), 0o755)
	fmdb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(fmPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmdb.Exec(`
		PRAGMA page_size = 4096;
		CREATE TABLE file_mapping (businesstype INTEGER, businessid INTEGER, filepath TEXT);
		INSERT INTO file_mapping VALUES (1, 7553852506404139994, ?);
	`, filepath.ToSlash(silkPath))
	_ = fmdb.Close()
	if err != nil {
		t.Fatal(err)
	}

	// 4. Collection.db (favorites)
	colPath := filepath.Join(profDir, "collection", "Collection.db")
	_ = os.MkdirAll(filepath.Dir(colPath), 0o755)
	cdb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(colPath))
	if err != nil {
		t.Fatal(err)
	}
	favSnap := testPBConcat(
		testPBTagVarint(6, 1001),
		testPBTagVarint(7, 2),
		testPBTagVarint(8, 1772500000),
		testPBTagBytes(10, []byte("离线收藏条目正文")),
	)
	favBlob := testPBConcat(
		testPBTagVarint(1, 1001),
		testPBTagVarint(3, 1772500000),
		testPBTagBytes(6, testPBTagBytes(1, favSnap)),
	)
	_, err = cdb.Exec(`
		PRAGMA page_size = 4096;
		CREATE TABLE tb_favorite (local_id INTEGER PRIMARY KEY, conv_id INTEGER, appinfo TEXT, fav_time INTEGER, filter_type INTEGER, size INTEGER, data BLOB);
		INSERT INTO tb_favorite VALUES (501, 33776997282278720, 'appinfo-9991', 1772500050, 1, 24, ?);
	`, favBlob)
	_ = cdb.Close()
	if err != nil {
		t.Fatal(err)
	}

	// 5. WXDriveLocal (WeDrive)
	wdPath := filepath.Join(liveContainer, "Library", "Application Support", "Tencent", "WXWorkLocal", "WXDriveLocal", "sqlite3", "uin1001.sqlite")
	_ = os.MkdirAll(filepath.Dir(wdPath), 0o755)
	wddb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(wdPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = wddb.Exec(`
		PRAGMA page_size = 4096;
		CREATE TABLE Corp (name TEXT, selfCapacity TEXT, selfMaxCapacity TEXT, corpCapacity TEXT, corpMaxCapacity TEXT, userCapacityUnlimited INTEGER);
		CREATE TABLE Room (local_id INTEGER PRIMARY KEY, space_id TEXT, name TEXT, type INTEGER, creater_name TEXT, file_cnt TEXT, size TEXT, ctime INTEGER, mtime INTEGER, sticky_time INTEGER DEFAULT 0, icon_url TEXT DEFAULT '');
		CREATE TABLE File (local_id INTEGER PRIMARY KEY, file_id TEXT, space_id TEXT, roomName TEXT, father_id TEXT, name TEXT, size TEXT, ctime INTEGER, mtime INTEGER, file_type INTEGER, creater_name TEXT, update_name TEXT, md5 TEXT, doc_url TEXT, relativePath TEXT, star INTEGER, share INTEGER, uploadFilePath TEXT);
		CREATE TABLE RecentFileItem (id INTEGER PRIMARY KEY, fileItemId TEXT, modifyTime INTEGER);
		INSERT INTO Corp VALUES ('示范企业', '1024', '1048576', '2048', '10485760', 0);
		INSERT INTO Room VALUES (1, 'sp_1', '项目资料空间', 1, '林知夏', '1', '2048', 1772400000, 1772500000, 0, '');
		INSERT INTO File VALUES (10, 'f_10', 'sp_1', '项目资料空间', 'sp_1', '离线归档规范.pdf', '2048', 1772400000, 1772500000, 2, '林知夏', '林知夏', '', '', '/离线归档规范.pdf', 1, 0, '');
		INSERT INTO RecentFileItem VALUES (1, 'f_10', 1772500000);
	`)
	_ = wddb.Close()
	if err != nil {
		t.Fatal(err)
	}

	// Step 1: Boot NativeService in Live mode
	var openedDir string
	svc := newNativeService(nativeServiceConfig{
		mirrorOpts: mirror.Options{
			CustomRoot:  liveContainer,
			CacheDir:    mirrorCache,
			KeyStore:    crypto.NewKeyStoreWithPaths(filepath.Join(root, "keys.json")),
			GracePeriod: 20 * time.Millisecond,
		},
		insightsCachePath:  insightsCache,
		avatarCacheDir:     liveAvatarCache,
		configPath:         configPath,
		defaultOfflineDir:  bundleDir,
		skipNetworkAvatars: true,
		disableWatch:       true,
		clientProbe: func() platform.ClientStatus {
			return platform.ClientStatus{State: platform.ClientLoggedIn, Installed: true, Running: true, LoggedIn: true}
		},
		openPathFn: func(p string) error {
			openedDir = p
			return nil
		},
	})
	t.Cleanup(svc.shutdown)

	if err := svc.initRuntime(ctx); err != nil {
		t.Fatalf("live initRuntime: %v", err)
	}
	liveSt := svc.GetAppStatus()
	if !liveSt.Ready || liveSt.DataSourceMode != platform.DataSourceLive {
		t.Fatalf("expected live ready status, got %+v", liveSt)
	}

	// Step 2: Export Offline Bundle via StartOfflineExport and wait for "done"
	if err := svc.StartOfflineExport(ctx, OfflineExportReq{TargetDir: bundleDir, IncludeLargeFiles: true}); err != nil {
		t.Fatalf("StartOfflineExport: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		st := svc.GetAppStatus()
		if !st.ExportingOffline {
			if st.ExportProgress == nil || st.ExportProgress.Stage != "done" {
				t.Fatalf("export ended unsuccessfully: %+v", st.ExportProgress)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for offline export; progress=%+v", st.ExportProgress)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Validate exported artifacts on disk
	manifest, err := svc.InspectOfflineBundle(bundleDir)
	if err != nil {
		t.Fatalf("InspectOfflineBundle: %v", err)
	}
	if manifest.Conversations != 3 || manifest.Messages != 5 || manifest.MediaCount < 3 || manifest.AvatarCount < 3 || !manifest.HasInsights {
		t.Fatalf("unexpected exported manifest: %+v", manifest)
	}
	for _, mustExist := range []string{
		filepath.Join(bundleDir, "manifest.json"),
		filepath.Join(bundleDir, "insights.json"),
		filepath.Join(bundleDir, "db", "info.sqlite"),
		filepath.Join(bundleDir, "db", "session.sqlite"),
		filepath.Join(bundleDir, "db", "offline_media.sqlite"),
		filepath.Join(bundleDir, "avatars", "u_33776997282278720.img"),
		filepath.Join(bundleDir, "avatars", "grp_"+grpHash+".png"),
	} {
		if _, err := os.Stat(mustExist); err != nil {
			t.Fatalf("expected exported artifact %q to exist: %v", mustExist, err)
		}
	}

	// Step 3: COMPLETELY DELETE the entire synthetic Live WeCom container & live avatar cache!
	if err := os.RemoveAll(liveContainer); err != nil {
		t.Fatalf("remove liveContainer: %v", err)
	}
	if err := os.RemoveAll(liveAvatarCache); err != nil {
		t.Fatalf("remove liveAvatarCache: %v", err)
	}
	if _, err := os.Stat(liveContainer); !os.IsNotExist(err) {
		t.Fatalf("liveContainer must be completely deleted before air-gapped offline checks")
	}

	// Step 4: Switch to Offline Bundle mode and verify 100% air-gapped functionality!
	offSt, err := svc.SwitchDataSource(ctx, platform.DataSourceOffline, bundleDir)
	if err != nil {
		t.Fatalf("SwitchDataSource(offline): %v", err)
	}
	if offSt.DataSourceMode != platform.DataSourceOffline || !offSt.Ready || offSt.NeedsKey || offSt.OfflineBundleDir != bundleDir || offSt.OfflineManifest == nil {
		t.Fatalf("unexpected offline AppStatus: %+v", offSt)
	}

	// Verify RefreshLive in offline mode is a clean no-op
	if ref, err := svc.RefreshLive(ctx); err != nil || len(ref.Changed) != 0 || ref.Counts.Messages != 5 {
		t.Fatalf("unexpected RefreshLive in offline mode: ref=%+v err=%v", ref, err)
	}

	// Verify ListConversations returns all 63-bit conversations + offline user & group collage avatars
	convs := svc.ListConversations(engine.ConvFilter{Tab: "all", Limit: 20})
	if convs.Total != 3 || convs.Items[0].LID != svcConvLID1 || convs.Items[1].LID != svcConvLID2 || convs.Items[2].LID != svcConvLID3 {
		t.Fatalf("offline ListConversations mismatch: %+v", convs)
	}
	dmAvatarURL := convs.Items[0].AvatarURL
	grpAvatarURL := convs.Items[1].AvatarURL
	if !strings.Contains(dmAvatarURL, "/remote-avatar?k=u_33776997282278720") {
		t.Fatalf("expected offline DM avatar URL, got %q", dmAvatarURL)
	}
	if !strings.Contains(grpAvatarURL, "/remote-avatar?k=grp_"+grpHash) {
		t.Fatalf("expected offline group collage avatar URL, got %q", grpAvatarURL)
	}

	// Verify GetMessageWindow returns all 5 messages with valid offline /media, .silk.wav, and /remote-avatar URLs
	win := svc.GetMessageWindow(engine.MessageWindowReq{ConvLID: svcConvLID1, Offset: 0, Limit: 20})
	if win.Total != 5 || len(win.Items) != 5 {
		t.Fatalf("offline GetMessageWindow mismatch: total=%d len=%d", win.Total, len(win.Items))
	}
	msgByLID := make(map[string]engine.MessageItem, len(win.Items))
	for _, it := range win.Items {
		msgByLID[it.LID] = it
	}
	imgMsg := msgByLID[msgImgLID]
	voiceMsg := msgByLID[msgVoiceLID]
	zipMsg := msgByLID[msgZipLID]

	realBundleDir := bundleDir
	if r, err := filepath.EvalSymlinks(bundleDir); err == nil {
		realBundleDir = r
	}
	if imgMsg.Media == nil || !imgMsg.Media.MediaExists || imgMsg.Media.MediaURL == "" || !strings.HasPrefix(imgMsg.Media.LocalPath, realBundleDir) {
		t.Fatalf("offline image message media invalid: %+v", imgMsg.Media)
	}
	if voiceMsg.Media == nil || !voiceMsg.Media.MediaExists || voiceMsg.Media.MediaURL == "" || voiceMsg.Media.AudioWavURL == "" {
		t.Fatalf("offline voice message media/wav invalid: %+v", voiceMsg.Media)
	}
	if zipMsg.Media == nil || !zipMsg.Media.MediaExists || zipMsg.Media.LocalPath == "" {
		t.Fatalf("offline zip message media invalid: %+v", zipMsg.Media)
	}
	if !strings.Contains(imgMsg.SenderAvatarURL, "/remote-avatar?k=u_33776997282278720") {
		t.Fatalf("expected offline sender avatar URL, got %q", imgMsg.SenderAvatarURL)
	}

	// Real HTTP GET checks against loopback MediaServer (100% air-gapped, ZERO network)
	httpChecks := []struct {
		name     string
		url      string
		wantBody []byte
		wantMime string
	}{
		{"offline-image", imgMsg.Media.MediaURL, pngBytes, "image/png"},
		{"offline-silk-wav", voiceMsg.Media.AudioWavURL, wavBytes, "audio/wav"},
		{"offline-dm-avatar", dmAvatarURL, avatarPNG, "image/png"},
		{"offline-group-collage", grpAvatarURL, collagePNG, "image/png"},
	}
	for _, tc := range httpChecks {
		resp, err := http.Get(tc.url)
		if err != nil {
			t.Fatalf("HTTP GET %s (%s): %v", tc.name, tc.url, err)
		}
		gotBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !bytes.Equal(gotBody, tc.wantBody) || resp.Header.Get("Content-Type") != tc.wantMime {
			t.Fatalf("HTTP GET %s failed: status=%d mime=%q len=%d (want 200 %q %d)",
				tc.name, resp.StatusCode, resp.Header.Get("Content-Type"), len(gotBody), tc.wantMime, len(tc.wantBody))
		}
	}

	// Security boundaries in offline mode: InspectZip inside bundle succeeds; outside path rejected!
	listing, err := svc.InspectZip(zipMsg.Media.LocalPath)
	if err != nil || listing.TotalFiles != 1 || listing.Entries[0].Name != "离线文档.txt" {
		t.Fatalf("offline InspectZip failed: err=%v listing=%+v", err, listing)
	}
	if _, err := svc.InspectZip(outsideSecret); err == nil {
		t.Fatal("expected offline InspectZip to reject path outside bundleDir")
	}
	if err := svc.OpenLocalFile(outsideSecret); err == nil {
		t.Fatal("expected offline OpenLocalFile to reject path outside bundleDir")
	}

	// Verify GetUserProfile, ListFavorites, GetGlimmerData ALL succeed offline!
	prof, err := svc.GetUserProfile(svcBotUID)
	if err != nil || prof.UID != svcBotUID || prof.Name != "林知夏" || prof.DMConvLID != svcConvLID1 || prof.AvatarURL == "" {
		t.Fatalf("offline GetUserProfile failed: err=%v prof=%+v", err, prof)
	}
	favs := svc.ListFavorites("", "")
	if len(favs) != 1 || !strings.Contains(favs[0].Text, "离线收藏条目正文") {
		t.Fatalf("offline ListFavorites failed: %+v", favs)
	}
	yb := svc.GetGlimmerData()
	if !yb.HasRealData || yb.Stats == nil || yb.Stats.Total != 5 {
		t.Fatalf("offline GetGlimmerData failed: %+v", yb)
	}
	if err := svc.OpenOfflineBundleDir(""); err != nil || openedDir != bundleDir {
		t.Fatalf("OpenOfflineBundleDir failed: err=%v opened=%q", err, openedDir)
	}
	// Security: OpenOfflineBundleDir must reject arbitrary directories and .app bundles
	fakeAppDir := filepath.Join(root, "Evil.app")
	if err := os.MkdirAll(fakeAppDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := svc.OpenOfflineBundleDir(fakeAppDir); err == nil {
		t.Fatal("expected OpenOfflineBundleDir to reject .app bundle")
	}
	arbitraryDir := filepath.Join(root, "arbitrary_folder")
	if err := os.MkdirAll(arbitraryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := svc.OpenOfflineBundleDir(arbitraryDir); err == nil {
		t.Fatal("expected OpenOfflineBundleDir to reject arbitrary non-bundle directory")
	}

	// Step 5: Cold-boot a brand-new NativeService simulating Windows/Linux (NO WeCom installed, NO keys.json):
	// (a) Boot via persisted config.json (DataSourceMode="offline")
	coldFromCfg := newNativeService(nativeServiceConfig{
		mirrorOpts: mirror.Options{
			CustomRoot: filepath.Join(root, "does_not_exist"),
			CacheDir:   filepath.Join(root, "cold_cache_1"),
			KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(root, "no_keys.json")),
		},
		configPath:        configPath,
		defaultOfflineDir: filepath.Join(root, "unused_default"),
		disableWatch:      true,
		clientProbe:       func() platform.ClientStatus { return platform.ClientStatus{State: platform.ClientNotInstalled, Installed: false} },
	})
	t.Cleanup(coldFromCfg.shutdown)
	if err := coldFromCfg.initRuntime(ctx); err != nil {
		t.Fatalf("cold boot from saved offline config failed: %v", err)
	}
	if st := coldFromCfg.GetAppStatus(); !st.Ready || st.DataSourceMode != platform.DataSourceOffline || st.Counts.Messages != 5 {
		t.Fatalf("unexpected cold boot (config) status: %+v", st)
	}

	// (b) Boot via CLI --offline flag
	coldFromCLI := newNativeService(nativeServiceConfig{
		mirrorOpts: mirror.Options{
			CustomRoot: filepath.Join(root, "does_not_exist"),
			CacheDir:   filepath.Join(root, "cold_cache_2"),
			KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(root, "no_keys.json")),
		},
		configPath:        filepath.Join(root, "fresh_config.json"),
		initialOfflineDir: bundleDir,
		defaultOfflineDir: filepath.Join(root, "unused_default"),
		disableWatch:      true,
		clientProbe:       func() platform.ClientStatus { return platform.ClientStatus{State: platform.ClientNotInstalled, Installed: false} },
	})
	t.Cleanup(coldFromCLI.shutdown)
	if err := coldFromCLI.initRuntime(ctx); err != nil {
		t.Fatalf("cold boot from --offline CLI flag failed: %v", err)
	}
	if st := coldFromCLI.GetAppStatus(); !st.Ready || st.DataSourceMode != platform.DataSourceOffline || st.OfflineBundleDir != bundleDir {
		t.Fatalf("unexpected cold boot (--offline) status: %+v", st)
	}

	// (c) Auto-fallback on uninstalled client (Windows/Linux) when bundle sits at DefaultOfflineDir
	coldAutoFallback := newNativeService(nativeServiceConfig{
		mirrorOpts: mirror.Options{
			CustomRoot: filepath.Join(root, "does_not_exist"),
			CacheDir:   filepath.Join(root, "cold_cache_3"),
			KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(root, "no_keys.json")),
		},
		configPath:        filepath.Join(root, "empty_config.json"),
		defaultOfflineDir: bundleDir,
		disableWatch:      true,
		clientProbe:       func() platform.ClientStatus { return platform.ClientStatus{State: platform.ClientNotInstalled, Installed: false} },
	})
	t.Cleanup(coldAutoFallback.shutdown)
	if err := coldAutoFallback.initRuntime(ctx); err != nil {
		t.Fatalf("cold boot auto-fallback on uninstalled client failed: %v", err)
	}
	if st := coldAutoFallback.GetAppStatus(); !st.Ready || st.DataSourceMode != platform.DataSourceOffline || st.Counts.Conversations != 3 {
		t.Fatalf("unexpected auto-fallback status: %+v", st)
	}
}

func TestRefreshLiveRecoversFromStateErrorAndInvalidOfflineSurfacesError(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// 1. Invalid --offline path must surface a clear LastError in GetAppStatus
	badOffline := newNativeService(nativeServiceConfig{
		mirrorOpts: mirror.Options{
			CustomRoot: filepath.Join(root, "none"),
			CacheDir:   filepath.Join(root, "cache_bad"),
			KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(root, "keys_bad.json")),
		},
		configPath:        filepath.Join(root, "cfg_bad.json"),
		initialOfflineDir: filepath.Join(root, "missing_bundle"),
		defaultOfflineDir: filepath.Join(root, "def_bad"),
		disableWatch:      true,
		clientProbe:       func() platform.ClientStatus { return platform.ClientStatus{Installed: true} },
	})
	t.Cleanup(badOffline.shutdown)
	if err := badOffline.initRuntime(ctx); err == nil {
		t.Fatal("expected initRuntime to fail on invalid --offline path")
	}
	if st := badOffline.GetAppStatus(); st.LastError == "" {
		t.Fatalf("expected invalid --offline error surfaced in AppStatus.LastError, got %+v", st)
	}

	// 2. Startup with missing WeCom container enters StateError; creating fixture + RefreshLive recovers cleanly
	delayedContainer := filepath.Join(root, "DelayedContainer", "Data")
	svc := newNativeService(nativeServiceConfig{
		mirrorOpts: mirror.Options{
			CustomRoot: delayedContainer,
			CacheDir:   filepath.Join(root, "cache_recover"),
			KeyStore:   crypto.NewKeyStoreWithPaths(filepath.Join(root, "keys_recover.json")),
		},
		configPath:        filepath.Join(root, "cfg_recover.json"),
		defaultOfflineDir: filepath.Join(root, "def_recover"),
		disableWatch:      true,
		clientProbe: func() platform.ClientStatus {
			return platform.ClientStatus{State: platform.ClientLoggedIn, Installed: true, Running: true, LoggedIn: true}
		},
	})
	t.Cleanup(svc.shutdown)

	if err := svc.initRuntime(ctx); err == nil {
		t.Fatal("expected initial initRuntime to fail before WeCom container exists")
	}
	if st := svc.GetAppStatus(); st.MirrorState != mirror.StateError || st.Ready {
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

	res, err := svc.RefreshLive(ctx)
	if err != nil {
		t.Fatalf("RefreshLive failed to recover from StateError: %v", err)
	}
	if res.Counts.Conversations != 3 || res.Counts.Messages != 2 {
		t.Fatalf("unexpected recovered counts: %+v", res.Counts)
	}
	if st := svc.GetAppStatus(); !st.Ready || st.MirrorState != mirror.StateReady {
		t.Fatalf("expected Ready after StateError recovery, got %+v", st)
	}
}
