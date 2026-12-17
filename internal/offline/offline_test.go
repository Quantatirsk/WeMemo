package offline

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"wememo/internal/analytics"
	"wememo/internal/crypto"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/platform"
)

// Minimal protobuf wire helpers for building synthetic test payloads.
func pbVarint(v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return buf[:n]
}

func pbTagVarint(field int, v uint64) []byte {
	out := pbVarint(uint64(field<<3 | 0))
	return append(out, pbVarint(v)...)
}

func pbTagBytes(field int, b []byte) []byte {
	out := pbVarint(uint64(field<<3 | 2))
	out = append(out, pbVarint(uint64(len(b)))...)
	return append(out, b...)
}

func pbTagString(field int, s string) []byte {
	return pbTagBytes(field, []byte(s))
}

func pbConcat(chunks ...[]byte) []byte {
	var out []byte
	for _, c := range chunks {
		out = append(out, c...)
	}
	return out
}

func buildMemberBin(members ...struct {
	uid      uint64
	joinTime uint64
}) []byte {
	var out []byte
	for _, m := range members {
		item := pbConcat(pbTagVarint(1, m.uid), pbTagVarint(2, m.joinTime))
		out = append(out, 0x02)
		out = append(out, pbVarint(uint64(len(item)))...)
		out = append(out, item...)
	}
	return out
}

func samplePNG(size int) []byte {
	hdr := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R'}
	if size <= len(hdr) {
		return append([]byte(nil), hdr...)
	}
	out := make([]byte, size)
	copy(out, hdr)
	for i := len(hdr); i < size; i++ {
		out[i] = byte(i%251 + 1)
	}
	return out
}

func samplePDF(size int) []byte {
	hdr := []byte("%PDF-1.7\n%synthetic\n")
	if size <= len(hdr) {
		return append([]byte(nil), hdr...)
	}
	out := make([]byte, size)
	copy(out, hdr)
	for i := len(hdr); i < size; i++ {
		out[i] = byte('A' + (i % 26))
	}
	return out
}

func sampleMP4(size int) []byte {
	hdr := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0x00, 0x00, 0x02, 0x00}
	if size <= len(hdr) {
		return append([]byte(nil), hdr...)
	}
	out := make([]byte, size)
	copy(out, hdr)
	for i := len(hdr); i < size; i++ {
		out[i] = byte(i % 256)
	}
	return out
}

func sampleSilk(size int) []byte {
	hdr := []byte{0x02, '#', '!', 'S', 'I', 'L', 'K', '_', 'V', '3'}
	if size <= len(hdr) {
		return append([]byte(nil), hdr...)
	}
	out := make([]byte, size)
	copy(out, hdr)
	return out
}

func sampleWAV(size int) []byte {
	hdr := []byte{'R', 'I', 'F', 'F', 0x24, 0x00, 0x00, 0x00, 'W', 'A', 'V', 'E', 'f', 'm', 't', ' '}
	if size <= len(hdr) {
		return append([]byte(nil), hdr...)
	}
	out := make([]byte, size)
	copy(out, hdr)
	return out
}

func md5Hex(b []byte) string {
	s := md5.Sum(b)
	return hex.EncodeToString(s[:])
}

func createSQLiteDB(t *testing.T, path string, stmts ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite %s: %v", path, err)
	}
	defer db.Close()
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("exec on %s failed: %v\nsql: %s", path, err, s)
		}
	}
}

func writeFixtureFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

type testEnv struct {
	mgr            *mirror.Manager
	resolver       *media.Resolver
	mediaSrv       *media.MediaServer
	avatarCacheDir string
	remoteSrv      *httptest.Server
	groupHash      string
	fwdImgMD5      string
	favImgMD5      string
	mixedImg2MD5   string
}

func setupSyntheticEnv(t *testing.T, lightModeFixture bool) *testEnv {
	t.Helper()

	root := t.TempDir()
	containerRoot := filepath.Join(root, "container")
	wecomRoot := filepath.Join(containerRoot, "Library", "Application Support", "com.tencent.wecom")
	profileDir := filepath.Join(wecomRoot, "Profiles", "TESTPROFILE01")
	cacheDir := filepath.Join(profileDir, "Cache")
	mirrorCache := filepath.Join(root, "mirror_cache")
	avatarCache := filepath.Join(root, "avatar_cache")

	remotePNG := samplePNG(256)
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(remotePNG)
	}))
	t.Cleanup(remoteSrv.Close)

	// Media files inside container Cache/chat/...
	var imgBytes, pdfBytes, largePDFBytes, largeVideoBytes, voiceBytes, wavBytes []byte
	if lightModeFixture {
		imgBytes = samplePNG(2048)       // > 1024, image -> KEPT in light mode
		voiceBytes = sampleSilk(2048)    // > 1024, voice -> KEPT in light mode
		wavBytes = sampleWAV(1024)       // companion wav -> KEPT
		pdfBytes = samplePDF(512)        // <= 1024, small doc -> KEPT in light mode
		largePDFBytes = samplePDF(2048)  // > 1024, large doc -> SKIPPED in light mode
		largeVideoBytes = sampleMP4(2048) // > 1024, large video -> SKIPPED in light mode
	} else {
		imgBytes = samplePNG(384)
		voiceBytes = sampleSilk(256)
		wavBytes = sampleWAV(512)
		pdfBytes = samplePDF(600)
		largePDFBytes = samplePDF(700)
		largeVideoBytes = sampleMP4(800)
	}
	mixedImg1Bytes := samplePNG(300)
	mixedImg2Bytes := samplePNG(340)
	fwdImgBytes := samplePNG(410)
	favImgBytes := samplePNG(450)

	imgPath := filepath.Join(cacheDir, "chat", "image", "截图报告.tmp")
	voicePath := filepath.Join(cacheDir, "chat", "voice", "voice_103.silk")
	wavPath := voicePath + ".wav"
	pdfPath := filepath.Join(cacheDir, "chat", "file", "2026年度方案.pdf")
	largePDFPath := filepath.Join(cacheDir, "chat", "file", "大型归档包.pdf")
	largeVideoPath := filepath.Join(cacheDir, "chat", "video", "会议录像.mp4")
	mixedImg1Path := filepath.Join(cacheDir, "chat", "image", "mixed_1.png")
	mixedImg2Path := filepath.Join(cacheDir, "chat", "image", "mixed_2.png")
	fwdImgPath := filepath.Join(cacheDir, "chat", "image", "forward_nested.png")
	favImgPath := filepath.Join(cacheDir, "chat", "image", "favorite_only.png")

	writeFixtureFile(t, imgPath, imgBytes)
	writeFixtureFile(t, voicePath, voiceBytes)
	writeFixtureFile(t, wavPath, wavBytes)
	writeFixtureFile(t, pdfPath, pdfBytes)
	writeFixtureFile(t, largePDFPath, largePDFBytes)
	writeFixtureFile(t, largeVideoPath, largeVideoBytes)
	writeFixtureFile(t, mixedImg1Path, mixedImg1Bytes)
	writeFixtureFile(t, mixedImg2Path, mixedImg2Bytes)
	writeFixtureFile(t, fwdImgPath, fwdImgBytes)
	writeFixtureFile(t, favImgPath, favImgBytes)

	imgMD5 := md5Hex(imgBytes)
	voiceMD5 := md5Hex(voiceBytes)
	pdfMD5 := md5Hex(pdfBytes)
	largePDFMD5 := md5Hex(largePDFBytes)
	largeVideoMD5 := md5Hex(largeVideoBytes)
	mixedImg1MD5 := md5Hex(mixedImg1Bytes)
	mixedImg2MD5 := md5Hex(mixedImg2Bytes)
	fwdImgMD5 := md5Hex(fwdImgBytes)
	favImgMD5 := md5Hex(favImgBytes)

	// Pre-cached local user avatar u_1001 in avatarCacheDir
	writeFixtureFile(t, filepath.Join(avatarCache, "u_1001.img"), samplePNG(192))

	// User avatar URLs (u_1001 cached locally, u_1002 & u_1003 & u_1004 fetched via remoteSrv)
	u1001URL := remoteSrv.URL + "/u1001/0"
	u1002URL := remoteSrv.URL + "/u1002/0"
	u1003URL := remoteSrv.URL + "/u1003/0"
	u1004URL := remoteSrv.URL + "/u1004/0"
	appIconURL := remoteSrv.URL + "/app6001.png"
	corpAppIconURL := remoteSrv.URL + "/capp7001.png"

	// Group collage PNG in Cache/temp/<groupHash>_80
	groupHash := media.GroupAvatarMD5([]string{u1001URL, u1002URL, u1003URL})
	writeFixtureFile(t, filepath.Join(cacheDir, "temp", groupHash+"_80"), samplePNG(320))

	// Static icon cached in Cache/temp/<md5(appIconURL)>
	appIconSum := md5.Sum([]byte(appIconURL))
	writeFixtureFile(t, filepath.Join(cacheDir, "temp", hex.EncodeToString(appIconSum[:])), samplePNG(180))

	// Build protobuf message blobs.
	// ct=48 image
	pbImg := pbConcat(
		pbTagString(2, "截图报告.tmp"),
		pbTagVarint(4, uint64(len(imgBytes))),
		pbTagString(10, imgMD5),
		pbTagString(202, imgPath),
	)
	// ct=16 voice (.silk + .silk.wav)
	pbVoice := pbConcat(
		pbTagString(2, "voice_103.silk"),
		pbTagVarint(4, uint64(len(voiceBytes))),
		pbTagVarint(7, 8),
		pbTagString(10, voiceMD5),
	)
	// ct=15 small PDF
	pbSmallPDF := pbConcat(
		pbTagString(2, "2026年度方案.pdf"),
		pbTagVarint(4, uint64(len(pdfBytes))),
		pbTagString(10, pdfMD5),
	)
	// ct=15 large PDF
	pbLargePDF := pbConcat(
		pbTagString(2, "大型归档包.pdf"),
		pbTagVarint(4, uint64(len(largePDFBytes))),
		pbTagString(10, largePDFMD5),
	)
	// ct=17 large video
	pbLargeVideo := pbConcat(
		pbTagString(1, largeVideoPath),
		pbTagVarint(3, uint64(len(largeVideoBytes))),
		pbTagVarint(4, 30),
		pbTagString(9, largeVideoMD5),
		pbTagString(20, "会议录像.mp4"),
	)
	// ct=123 graphic mixed with text + 2 images (repeated #1 -> {#5: subCT, #101/#103: subPayload})
	seg1Payload := pbConcat(pbTagString(2, "mixed_1.png"), pbTagVarint(4, uint64(len(mixedImg1Bytes))), pbTagString(10, mixedImg1MD5), pbTagString(202, mixedImg1Path))
	seg2Payload := pbConcat(pbTagString(2, "mixed_2.png"), pbTagVarint(4, uint64(len(mixedImg2Bytes))), pbTagString(10, mixedImg2MD5), pbTagString(202, mixedImg2Path))
	pbMixed := pbConcat(
		pbTagBytes(1, pbConcat(pbTagVarint(5, 2), pbTagBytes(101, []byte("图文消息")))),
		pbTagBytes(1, pbConcat(pbTagVarint(5, 48), pbTagBytes(103, seg1Payload))),
		pbTagBytes(1, pbConcat(pbTagVarint(5, 48), pbTagBytes(103, seg2Payload))),
	)
	// ct=4 merged forward (#2: title, repeated #1: {#1: uid, #2: sendTime, #5: subCT, #11: senderName, #103: image})
	fwdInnerImg := pbConcat(
		pbTagString(2, "forward_nested.png"),
		pbTagVarint(4, uint64(len(fwdImgBytes))),
		pbTagString(10, fwdImgMD5),
		pbTagString(202, fwdImgPath),
	)
	fwdItem := pbConcat(
		pbTagVarint(1, 1002),
		pbTagVarint(2, 1700000100),
		pbTagVarint(5, 48),
		pbTagString(11, "转发发送者"),
		pbTagBytes(103, fwdInnerImg),
	)
	pbForward := pbConcat(
		pbTagBytes(1, fwdItem),
		pbTagString(2, "项目讨论记录"),
	)

	// Conversation blobs
	groupMembers := buildMemberBin(
		struct{ uid, joinTime uint64 }{1001, 100},
		struct{ uid, joinTime uint64 }{1002, 200},
		struct{ uid, joinTime uint64 }{1003, 300},
	)
	appConvExtras := pbTagBytes(102, pbTagString(1, appIconURL))

	// Info.db
	infoPath := filepath.Join(profileDir, "Messages1", "Info.db")
	createSQLiteDB(t, infoPath,
		`CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, name TEXT, is_sticky INTEGER, conversationtype INTEGER, sort_time INTEGER, member_bin BLOB, extras BLOB);`,
		`CREATE TABLE MESSAGE (LID INTEGER PRIMARY KEY, RID INTEGER, conv_id INTEGER, message_type INTEGER, sender_id INTEGER, content_type INTEGER, send_time INTEGER, flag INTEGER, content BLOB, extras BLOB, extracontent BLOB);`,
		`CREATE TABLE MSG_APPINFO (lid INTEGER PRIMARY KEY, appinfo BLOB);`,
	)
	infoSQL, err := sql.Open("sqlite", infoPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = infoSQL.Exec(`INSERT INTO CONVERSATION VALUES (1, 1001, '同事甲', 1, 0, 1700001000, NULL, NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = infoSQL.Exec(`INSERT INTO CONVERSATION VALUES (2, 2001, '研发群', 0, 1, 1700000900, ?, NULL)`, groupMembers)
	if err != nil {
		t.Fatal(err)
	}
	_, err = infoSQL.Exec(`INSERT INTO CONVERSATION VALUES (3, 6001, '审批通知', 0, 6, 1700000800, NULL, ?)`, appConvExtras)
	if err != nil {
		t.Fatal(err)
	}

	insertMsg := func(lid int64, convID int64, msgType int, sender int64, ct int, content []byte) {
		_, err := infoSQL.Exec(
			`INSERT INTO MESSAGE (LID, RID, conv_id, message_type, sender_id, content_type, send_time, flag, content) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?)`,
			lid, lid, convID, msgType, sender, ct, 1700000000+lid, content,
		)
		if err != nil {
			t.Fatalf("insert msg %d: %v", lid, err)
		}
	}
	insertMsg(101, 1001, 0, 1001, 2, []byte("普通文本消息"))
	insertMsg(102, 1001, 0, 1001, 48, pbImg)
	insertMsg(103, 1001, 0, 1002, 16, pbVoice)
	insertMsg(104, 1001, 0, 1001, 15, pbSmallPDF)
	insertMsg(105, 2001, 1, 1002, 15, pbSmallPDF) // duplicate reference to same PDF
	insertMsg(106, 2001, 1, 1003, 15, pbLargePDF)
	insertMsg(107, 2001, 1, 1001, 17, pbLargeVideo)
	if !lightModeFixture {
		insertMsg(108, 2001, 1, 1002, 123, pbMixed)
		insertMsg(109, 2001, 1, 1003, 4, pbForward)
	}
	_, _ = infoSQL.Exec(`INSERT INTO MSG_APPINFO VALUES (102, ?)`, []byte("appinfo-msg-102"))
	_ = infoSQL.Close()

	// Session.db
	sessPath := filepath.Join(profileDir, "Messages1", "Session.db")
	createSQLiteDB(t, sessPath,
		`CREATE TABLE USER (RID INTEGER PRIMARY KEY, name TEXT, avatarurl TEXT);`,
		`CREATE TABLE DEPARTMENT (RID INTEGER PRIMARY KEY, name TEXT, parent_RID INTEGER, to_be_del INTEGER DEFAULT 0);`,
		`INSERT INTO USER VALUES (1001, '同事甲', '`+u1001URL+`');`,
		`INSERT INTO USER VALUES (1002, '同事乙', '`+u1002URL+`');`,
		`INSERT INTO USER VALUES (1003, '同事丙', '`+u1003URL+`');`,
		`INSERT INTO USER VALUES (1004, '热门联系人', '`+u1004URL+`');`,
		`INSERT INTO DEPARTMENT VALUES (10, '技术中心', 0, 0);`,
		`INSERT INTO DEPARTMENT VALUES (11, '已删除部门', 0, 1);`,
	)

	// SessionFTS.db
	ftsPath := filepath.Join(profileDir, "Messages1", "SessionFTS.db")
	createSQLiteDB(t, ftsPath,
		`CREATE TABLE FTS5_HOT_USER2_content (id INTEGER PRIMARY KEY, c0 TEXT);`,
		`INSERT INTO FTS5_HOT_USER2_content VALUES (1004, '热门联系人');`,
	)

	// file_mapping.db
	fmPath := filepath.Join(profileDir, "FileMapping", "file_mapping.db")
	createSQLiteDB(t, fmPath,
		`CREATE TABLE file_mapping (businesstype INTEGER, businessid INTEGER, filepath TEXT);`,
		`INSERT INTO file_mapping VALUES (1, 103, '`+filepath.ToSlash(voicePath)+`');`,
	)

	// local_storage_index.db
	siPath := filepath.Join(wecomRoot, "local_storage_index.db")
	createSQLiteDB(t, siPath,
		`CREATE TABLE MD5Record (md5 TEXT PRIMARY KEY, rel_path TEXT);`,
		`INSERT INTO MD5Record VALUES ('`+favImgMD5+`', 'Cache/chat/image/favorite_only.png');`,
	)

	// Collection.db (tb_favorite with an embedded image not in MESSAGE)
	colPath := filepath.Join(profileDir, "collection", "Collection.db")
	createSQLiteDB(t, colPath,
		`CREATE TABLE tb_favorite (local_id INTEGER PRIMARY KEY, conv_id INTEGER, appinfo TEXT, fav_time INTEGER, filter_type INTEGER, size INTEGER, data BLOB);`,
	)
	favMsgContent := pbConcat(
		pbTagString(2, "favorite_only.png"),
		pbTagVarint(4, uint64(len(favImgBytes))),
		pbTagString(10, favImgMD5),
	)
	// MessageSnapshot protobuf: #6=senderUID, #7=contentType(48), #8=sendTime, #10=contentBytes
	favSnap := pbConcat(
		pbTagVarint(6, 1001),
		pbTagVarint(7, 48),
		pbTagVarint(8, 1700000500),
		pbTagBytes(10, favMsgContent),
	)
	favBlob := pbConcat(
		pbTagVarint(1, 1001),
		pbTagVarint(3, 1700000500),
		pbTagBytes(6, pbTagBytes(1, favSnap)),
	)
	colSQL, err := sql.Open("sqlite", colPath)
	if err != nil {
		t.Fatal(err)
	}
	if !lightModeFixture {
		_, err = colSQL.Exec(`INSERT INTO tb_favorite VALUES (1, 1001, 'fav-only-key', 1700000500, 2, ?, ?)`, len(favImgBytes), favBlob)
		if err != nil {
			t.Fatal(err)
		}
	}
	_ = colSQL.Close()

	// CorpAppService.db
	corpAppPath := filepath.Join(profileDir, "CorpAppService", "CorpAppService.db")
	createSQLiteDB(t, corpAppPath, `CREATE TABLE CORPAPPDETAIL (id INTEGER PRIMARY KEY, blob BLOB);`)
	corpAppBlob := pbConcat(
		pbTagVarint(2, 7001),
		pbTagString(6, "考勤打卡"),
		pbTagString(7, corpAppIconURL),
	)
	caSQL, err := sql.Open("sqlite", corpAppPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = caSQL.Exec(`INSERT INTO CORPAPPDETAIL VALUES (1, ?)`, corpAppBlob)
	if err != nil {
		t.Fatal(err)
	}
	_ = caSQL.Close()

	// WeDriveLocal
	wdPath := filepath.Join(containerRoot, "Library", "Application Support", "Tencent", "WXWorkLocal", "WXDriveLocal", "sqlite3", "uin123.sqlite")
	createSQLiteDB(t, wdPath,
		`CREATE TABLE File (local_id INTEGER PRIMARY KEY, name TEXT, file_type INTEGER);`,
		`INSERT INTO File VALUES (1, '架构图.pptx', 2);`,
		`INSERT INTO File VALUES (2, '设计文档.docx', 2);`,
	)

	layout := &platform.WeComLayout{
		ContainerRoot:       containerRoot,
		WeComRoot:           wecomRoot,
		ProfileHash:         "TESTPROFILE01",
		ProfileDir:          profileDir,
		CacheDir:            cacheDir,
		InfoDB:              infoPath,
		SessionDB:           sessPath,
		CollectionDB:        colPath,
		CorpAppDB:           corpAppPath,
		FileMappingDB:       fmPath,
		LocalStorageIndexDB: siPath,
		WeDriveLocalDB:      wdPath,
		SessionFTSDB:        ftsPath,
	}

	mgr := mirror.NewManager(mirror.Options{
		Layout:   layout,
		CacheDir: mirrorCache,
	})
	if err := mgr.Open(context.Background()); err != nil {
		t.Fatalf("mgr.Open: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	resolver := media.NewResolver(media.ResolverConfig{
		ContainerRoot:  containerRoot,
		WeComRoot:      wecomRoot,
		ProfileDir:     profileDir,
		CacheDir:       cacheDir,
		FileMappingDB:  mgr.DB(mirror.DBFileMapping),
		StorageIndexDB: mgr.DB(mirror.DBLocalStorageIndex),
	})

	mediaSrv, err := media.NewMediaServer(resolver)
	if err != nil {
		t.Fatalf("NewMediaServer: %v", err)
	}
	mediaSrv.SetAvatarCacheDir(avatarCache)
	mediaSrv.SetHTTPClient(remoteSrv.Client())
	t.Cleanup(func() { _ = mediaSrv.Close() })

	return &testEnv{
		mgr:            mgr,
		resolver:       resolver,
		mediaSrv:       mediaSrv,
		avatarCacheDir: avatarCache,
		remoteSrv:      remoteSrv,
		groupHash:      groupHash,
		fwdImgMD5:      fwdImgMD5,
		favImgMD5:      favImgMD5,
		mixedImg2MD5:   mixedImg2MD5,
	}
}

func TestExportBundleFullAndValidate(t *testing.T) {
	env := setupSyntheticEnv(t, false)
	targetDir := filepath.Join(t.TempDir(), "offline-bundle")

	sampleInsights := &analytics.Stats{
		Version: analytics.CurrentStatsVersion,
		Years: map[string]analytics.YearGlimmer{
			"2026": {Total: 9},
		},
		Total: 9,
		Chats: 3,
		First: "2023-11-14",
		Last:  "2023-11-15",
		Span:  2,
		Links: true,
	}

	var mu sync.Mutex
	var events []ExportProgress
	manifest, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, sampleInsights, ExportOptions{
		TargetDir:         targetDir,
		IncludeLargeFiles: true,
		AvatarCacheDir:    env.avatarCacheDir,
		OnProgress: func(p ExportProgress) {
			mu.Lock()
			events = append(events, p)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("ExportBundle failed: %v", err)
	}

	// ValidateBundleDir must succeed and match returned manifest.
	validated, err := ValidateBundleDir(targetDir)
	if err != nil {
		t.Fatalf("ValidateBundleDir failed: %v", err)
	}
	if validated.FormatVersion != ManifestVersion {
		t.Fatalf("FormatVersion=%d want %d", validated.FormatVersion, ManifestVersion)
	}
	if validated.Conversations != 3 || validated.Messages != 9 || validated.Users != 4 || validated.Departments != 1 {
		t.Fatalf("unexpected entity counts: %+v", validated)
	}
	if validated.Favorites != 1 || validated.WeDriveFiles != 2 {
		t.Fatalf("unexpected feature counts: fav=%d wedrive=%d", validated.Favorites, validated.WeDriveFiles)
	}
	if !validated.HasInsights {
		t.Fatal("expected HasInsights=true")
	}
	if validated.SkippedLargeFiles != 0 {
		t.Fatalf("expected SkippedLargeFiles=0, got %d", validated.SkippedLargeFiles)
	}
	if validated.MediaCount < 9 || validated.MediaBytes <= 0 {
		t.Fatalf("unexpected media stats: count=%d bytes=%d", validated.MediaCount, validated.MediaBytes)
	}
	if manifest.ProfileHash != "TESTPROFILE01" {
		t.Fatalf("unexpected ProfileHash: %q", manifest.ProfileHash)
	}

	// Check progress events end cleanly with "done" at 100%.
	if len(events) == 0 || events[len(events)-1].Stage != "done" || events[len(events)-1].Percent != 100 {
		t.Fatalf("unexpected final progress event: %+v", events)
	}

	// Check insights.json compatibility with analytics.LoadCache AND raw Stats JSON.
	insightsPath := filepath.Join(targetDir, "insights.json")
	fp := analytics.ComputeDBFingerprint(
		filepath.Join(targetDir, "db", "info.sqlite"),
		filepath.Join(targetDir, "db", "session.sqlite"),
	)
	if loaded, ok := analytics.LoadCache(insightsPath, fp); !ok || loaded.Total != 9 {
		t.Fatalf("analytics.LoadCache failed: ok=%v loaded=%+v", ok, loaded)
	}
	rawIns, err := os.ReadFile(insightsPath)
	if err != nil {
		t.Fatal(err)
	}
	var plainStats analytics.Stats
	if err := json.Unmarshal(rawIns, &plainStats); err != nil || plainStats.Total != 9 {
		t.Fatalf("plain json.Unmarshal into analytics.Stats failed: err=%v stats=%+v", err, plainStats)
	}

	// Verify offline_media.sqlite schema, POSIX paths, ASCII SHA-256 names, WAV companions, sub-media & avatars.
	idxDB, err := sql.Open("sqlite", filepath.Join(targetDir, "db", "offline_media.sqlite"))
	if err != nil {
		t.Fatalf("open offline_media.sqlite: %v", err)
	}
	defer idxDB.Close()

	mediaPathRe := regexp.MustCompile(`^media/[0-9a-f]{2}/[0-9a-f]{64}\.[a-z0-9]{1,8}$`)
	wavPathRe := regexp.MustCompile(`^media/[0-9a-f]{2}/[0-9a-f]{64}\.wav$`)
	avatarPathRe := regexp.MustCompile(`^avatars/[a-zA-Z0-9_-]+\.(img|png)$`)

	rows, err := idxDB.Query(`SELECT msg_lid, rel_path, wav_rel_path, md5, file_name, file_size, mime, is_poster_only FROM offline_media`)
	if err != nil {
		t.Fatalf("query offline_media: %v", err)
	}
	byLID := make(map[int64]offlineMediaRow)
	byMD5 := make(map[string]offlineMediaRow)
	for rows.Next() {
		var r offlineMediaRow
		var posterInt int
		if err := rows.Scan(&r.msgLID, &r.relPath, &r.wavRelPath, &r.md5, &r.fileName, &r.fileSize, &r.mime, &posterInt); err != nil {
			t.Fatal(err)
		}
		r.isPosterOnly = posterInt != 0
		if strings.Contains(r.relPath, `\`) || !mediaPathRe.MatchString(r.relPath) {
			t.Fatalf("non-portable rel_path for lid %d: %q", r.msgLID, r.relPath)
		}
		if !nonEmptyFile(filepath.Join(targetDir, filepath.FromSlash(r.relPath))) {
			t.Fatalf("archived media missing on disk: %s", r.relPath)
		}
		if r.wavRelPath != "" {
			if strings.Contains(r.wavRelPath, `\`) || !wavPathRe.MatchString(r.wavRelPath) {
				t.Fatalf("non-portable wav_rel_path for lid %d: %q", r.msgLID, r.wavRelPath)
			}
			if !nonEmptyFile(filepath.Join(targetDir, filepath.FromSlash(r.wavRelPath))) {
				t.Fatalf("archived wav missing on disk: %s", r.wavRelPath)
			}
		}
		byLID[r.msgLID] = r
		if r.md5 != "" {
			byMD5[r.md5] = r
		}
	}
	rows.Close()

	// Image with opaque .tmp extension must be normalized to .png via MIME sniff.
	if imgRow, ok := byLID[102]; !ok || !strings.HasSuffix(imgRow.relPath, ".png") {
		t.Fatalf("expected lid 102 PNG normalized ext, got %+v (ok=%v)", imgRow, ok)
	}
	// Voice message must archive BOTH .silk and companion .wav.
	if voiceRow, ok := byLID[103]; !ok || !strings.HasSuffix(voiceRow.relPath, ".silk") || !strings.HasSuffix(voiceRow.wavRelPath, ".wav") {
		t.Fatalf("expected lid 103 silk+wav, got %+v (ok=%v)", voiceRow, ok)
	}
	// Duplicate PDF references (104 & 105) must share the exact same deduplicated SHA-256 rel_path.
	if byLID[104].relPath == "" || byLID[104].relPath != byLID[105].relPath || !strings.HasSuffix(byLID[104].relPath, ".pdf") {
		t.Fatalf("expected deduplicated .pdf for lids 104 & 105: %+v vs %+v", byLID[104], byLID[105])
	}
	// Secondary mixed image, forward nested image, and favorite-only image must all be indexed by MD5.
	for label, wantMD5 := range map[string]string{
		"mixed_img_2": env.mixedImg2MD5,
		"forward_img": env.fwdImgMD5,
		"fav_img":     env.favImgMD5,
	} {
		if _, ok := byMD5[wantMD5]; !ok {
			t.Fatalf("missing archived sub-media %s (md5=%s) in offline_media", label, wantMD5)
		}
	}

	// Verify offline_avatars entries.
	avRows, err := idxDB.Query(`SELECT avatar_key, rel_path FROM offline_avatars`)
	if err != nil {
		t.Fatalf("query offline_avatars: %v", err)
	}
	avatars := make(map[string]string)
	for avRows.Next() {
		var k, p string
		if err := avRows.Scan(&k, &p); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(p, `\`) || !avatarPathRe.MatchString(p) {
			t.Fatalf("non-portable avatar rel_path for %s: %q", k, p)
		}
		if !nonEmptyFile(filepath.Join(targetDir, filepath.FromSlash(p))) {
			t.Fatalf("archived avatar missing on disk: %s", p)
		}
		avatars[k] = p
	}
	avRows.Close()

	for _, wantKey := range []string{"u_1001", "u_1002", "u_1003", "u_1004", "grp_" + env.groupHash, "app_6001", "capp_7001"} {
		if _, ok := avatars[wantKey]; !ok {
			t.Fatalf("expected avatar key %q in offline_avatars, got keys: %v", wantKey, avatars)
		}
	}
	if validated.AvatarCount != len(avatars) {
		t.Fatalf("Manifest.AvatarCount=%d != offline_avatars rows=%d", validated.AvatarCount, len(avatars))
	}
}

func TestExportBundleIncrementalPreservesCreatedAtAndSkipsExisting(t *testing.T) {
	env := setupSyntheticEnv(t, false)
	targetDir := filepath.Join(t.TempDir(), "incremental-bundle")

	m1, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:         targetDir,
		IncludeLargeFiles: true,
		AvatarCacheDir:    env.avatarCacheDir,
	})
	if err != nil {
		t.Fatalf("first export failed: %v", err)
	}

	// Backdate CreatedAt in manifest.json so incremental check is deterministic without sleeping.
	origCreatedAt := int64(1700000000)
	m1.CreatedAt = origCreatedAt
	raw, _ := json.MarshalIndent(m1, "", "  ")
	if err := os.WriteFile(filepath.Join(targetDir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Stamp a sentinel old ModTime on one archived media file and one archived avatar file.
	sentinelTime := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	var sampleMediaPath, sampleAvatarPath string

	idxDB, err := sql.Open("sqlite", filepath.Join(targetDir, "db", "offline_media.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	var mRel, aRel string
	if err := idxDB.QueryRow(`SELECT rel_path FROM offline_media WHERE msg_lid = 104`).Scan(&mRel); err != nil {
		t.Fatal(err)
	}
	if err := idxDB.QueryRow(`SELECT rel_path FROM offline_avatars WHERE avatar_key = 'u_1002'`).Scan(&aRel); err != nil {
		t.Fatal(err)
	}
	_ = idxDB.Close()

	sampleMediaPath = filepath.Join(targetDir, filepath.FromSlash(mRel))
	sampleAvatarPath = filepath.Join(targetDir, filepath.FromSlash(aRel))
	if err := os.Chtimes(sampleMediaPath, sentinelTime, sentinelTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(sampleAvatarPath, sentinelTime, sentinelTime); err != nil {
		t.Fatal(err)
	}

	// Re-export incrementally with SkipNetworkAvatars=true (reusing existing bundle avatars/media).
	m2, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
	})
	if err != nil {
		t.Fatalf("second incremental export failed: %v", err)
	}

	if m2.CreatedAt != origCreatedAt {
		t.Fatalf("CreatedAt was not preserved: got %d want %d", m2.CreatedAt, origCreatedAt)
	}
	if m2.UpdatedAt <= origCreatedAt {
		t.Fatalf("expected UpdatedAt > CreatedAt, got %d vs %d", m2.UpdatedAt, origCreatedAt)
	}
	if m2.MediaCount != m1.MediaCount || m2.MediaBytes != m1.MediaBytes || m2.AvatarCount != m1.AvatarCount {
		t.Fatalf("incremental counts drifted: m1=%+v m2=%+v", m1, m2)
	}

	mSt, err := os.Stat(sampleMediaPath)
	if err != nil {
		t.Fatal(err)
	}
	if !mSt.ModTime().Equal(sentinelTime) {
		t.Fatalf("expected existing media file to be skipped (ModTime %v), got %v", sentinelTime, mSt.ModTime())
	}
	aSt, err := os.Stat(sampleAvatarPath)
	if err != nil {
		t.Fatal(err)
	}
	if !aSt.ModTime().Equal(sentinelTime) {
		t.Fatalf("expected existing avatar file to be reused (ModTime %v), got %v", sentinelTime, aSt.ModTime())
	}
}

func TestExportBundleLightModeSkipsLargeFiles(t *testing.T) {
	env := setupSyntheticEnv(t, true)
	targetDir := filepath.Join(t.TempDir(), "light-bundle")

	// Light mode with 1 KiB threshold:
	// - lid 102: 2048B PNG image -> KEPT
	// - lid 103: 2048B SILK voice + 1024B WAV -> KEPT
	// - lid 104 & 105: 512B small PDF -> KEPT
	// - lid 106: 2048B large PDF -> SKIPPED
	// - lid 107: 2048B large MP4 video -> SKIPPED
	lightManifest, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  false,
		MaxLightFileBytes:  1024,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
	})
	if err != nil {
		t.Fatalf("light mode export failed: %v", err)
	}
	if lightManifest.IncludeLargeFiles {
		t.Fatal("expected IncludeLargeFiles=false")
	}
	if lightManifest.MaxFileSizeBytes != 1024 {
		t.Fatalf("expected MaxFileSizeBytes=1024, got %d", lightManifest.MaxFileSizeBytes)
	}
	if lightManifest.SkippedLargeFiles != 2 {
		t.Fatalf("expected SkippedLargeFiles=2 (large PDF + large video), got %d", lightManifest.SkippedLargeFiles)
	}

	idxDB, err := sql.Open("sqlite", filepath.Join(targetDir, "db", "offline_media.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	hasLID := func(lid int64) bool {
		var n int
		_ = idxDB.QueryRow(`SELECT COUNT(*) FROM offline_media WHERE msg_lid = ?`, lid).Scan(&n)
		return n > 0
	}
	if !hasLID(102) || !hasLID(103) || !hasLID(104) || !hasLID(105) {
		t.Fatal("light mode should keep images, voices, and small docs")
	}
	if hasLID(106) || hasLID(107) {
		t.Fatal("light mode should skip large PDF (106) and large video (107)")
	}
	_ = idxDB.Close()

	// Upgrade same directory to IncludeLargeFiles=true -> all 5 archived, 0 skipped.
	fullManifest, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
	})
	if err != nil {
		t.Fatalf("full mode re-export failed: %v", err)
	}
	if fullManifest.SkippedLargeFiles != 0 || fullManifest.MaxFileSizeBytes != 0 {
		t.Fatalf("expected full mode SkippedLargeFiles=0 & MaxFileSizeBytes=0, got %+v", fullManifest)
	}
	idxDB2, err := sql.Open("sqlite", filepath.Join(targetDir, "db", "offline_media.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer idxDB2.Close()
	for _, lid := range []int64{102, 103, 104, 105, 106, 107} {
		var n int
		if err := idxDB2.QueryRow(`SELECT COUNT(*) FROM offline_media WHERE msg_lid = ?`, lid).Scan(&n); err != nil || n != 1 {
			t.Fatalf("full mode missing msg_lid %d (count=%d err=%v)", lid, n, err)
		}
	}
}

func TestExportBundleContextCancellation(t *testing.T) {
	env := setupSyntheticEnv(t, false)

	// 1. Pre-canceled context returns immediately with "canceled" progress.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	var preStage string
	_, err := ExportBundle(preCtx, env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:      filepath.Join(t.TempDir(), "pre-cancel"),
		AvatarCacheDir: env.avatarCacheDir,
		OnProgress: func(p ExportProgress) {
			preStage = p.Stage
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if preStage != "canceled" {
		t.Fatalf("expected canceled progress stage, got %q", preStage)
	}

	// 2. Mid-export cancellation during Stage 1/2 aborts cleanly without leaving .tmp files.
	ctx, cancel := context.WithCancel(context.Background())
	targetDir := filepath.Join(t.TempDir(), "mid-cancel")
	var lastStage string
	_, err = ExportBundle(ctx, env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:      targetDir,
		AvatarCacheDir: env.avatarCacheDir,
		OnProgress: func(p ExportProgress) {
			lastStage = p.Stage
			if p.Stage == "avatars" {
				cancel()
			}
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected mid-export context.Canceled, got %v", err)
	}
	if lastStage != "canceled" {
		t.Fatalf("expected final stage 'canceled', got %q", lastStage)
	}
	if entries, err := os.ReadDir(filepath.Join(targetDir, "db")); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".tmp") {
				t.Fatalf("unexpected leftover temp file after cancel: %s", e.Name())
			}
		}
	}
}

func TestValidateBundleDirAndSafetyGuards(t *testing.T) {
	// Missing dir
	if _, err := ValidateBundleDir(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected error for missing dir")
	}

	// File instead of dir
	f := filepath.Join(t.TempDir(), "not-a-dir")
	_ = os.WriteFile(f, []byte("x"), 0o600)
	if _, err := ValidateBundleDir(f); err == nil {
		t.Fatal("expected error for regular file")
	}

	// Invalid formatVersion
	bDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(bDir, "db"), 0o700)
	_ = os.WriteFile(filepath.Join(bDir, "manifest.json"), []byte(`{"formatVersion":0}`), 0o600)
	if _, err := ValidateBundleDir(bDir); err == nil {
		t.Fatal("expected error for formatVersion=0")
	}

	// Valid manifest, encrypted/corrupt info.sqlite
	_ = os.WriteFile(filepath.Join(bDir, "manifest.json"), []byte(`{"formatVersion":1}`), 0o600)
	_ = os.WriteFile(filepath.Join(bDir, "db", "info.sqlite"), bytes.Repeat([]byte{0xAB}, 4096), 0o600)
	_ = os.WriteFile(filepath.Join(bDir, "db", "session.sqlite"), append(append([]byte(nil), crypto.SQLiteHeader...), make([]byte, 100)...), 0o600)
	if _, err := ValidateBundleDir(bDir); err == nil {
		t.Fatal("expected error for non-plaintext info.sqlite")
	}

	// Both plaintext -> valid!
	_ = os.WriteFile(filepath.Join(bDir, "db", "info.sqlite"), append(append([]byte(nil), crypto.SQLiteHeader...), make([]byte, 100)...), 0o600)
	if m, err := ValidateBundleDir(bDir); err != nil || m.FormatVersion != 1 {
		t.Fatalf("expected valid bundle, got m=%+v err=%v", m, err)
	}

	// Safety guard: refuse exporting inside WeCom container directory.
	env := setupSyntheticEnv(t, false)
	insideContainer := filepath.Join(env.mgr.Layout().ContainerRoot, "bad-export")
	if _, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir: insideContainer,
	}); err == nil {
		t.Fatal("expected error when exporting inside WeCom container root")
	}
}

func TestSafeASCIIExt(t *testing.T) {
	cases := []struct {
		file string
		mime string
		want string
	}{
		{"2026项目总结.PDF", "application/pdf", ".pdf"},
		{"截图.tmp", "image/png", ".png"},
		{"无扩展名", "image/jpeg", ".jpg"},
		{"中文扩展.文档", "application/pdf", ".pdf"},
		{"中文扩展.文档", "application/octet-stream", ".bin"},
		{"archive.7z", "application/octet-stream", ".7z"},
		{"voice.silk", "audio/silk", ".silk"},
		{"toolong.extensionname", "video/mp4", ".mp4"},
		{"toolong.extensionname", "", ".bin"},
		{"sheet.xlsx", "application/zip", ".xlsx"},
	}
	extRe := regexp.MustCompile(`^\.[a-z0-9]{1,8}$`)
	for _, tc := range cases {
		got := safeASCIIExt(tc.file, tc.mime)
		if got != tc.want {
			t.Errorf("safeASCIIExt(%q, %q) = %q, want %q", tc.file, tc.mime, got, tc.want)
		}
		if !extRe.MatchString(got) {
			t.Errorf("safeASCIIExt(%q, %q) = %q failed ASCII regex", tc.file, tc.mime, got)
		}
	}
}

func TestExportBundleCancelIncrementalPreservesExistingBundleAndInsightsPerm(t *testing.T) {
	env := setupSyntheticEnv(t, false)
	targetDir := filepath.Join(t.TempDir(), "atomic-bundle")

	sampleInsights := &analytics.Stats{
		Version: analytics.CurrentStatsVersion,
		Years: map[string]analytics.YearGlimmer{
			"2026": {Total: 9},
		},
		Total: 9,
		Chats: 3,
		First: "2023-11-14",
		Last:  "2023-11-15",
		Span:  2,
	}

	// 1. Initial valid export with insights.json.
	if _, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, sampleInsights, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
	}); err != nil {
		t.Fatalf("initial ExportBundle failed: %v", err)
	}

	infoPath := filepath.Join(targetDir, "db", "info.sqlite")
	manifestPath := filepath.Join(targetDir, "manifest.json")
	insightsPath := filepath.Join(targetDir, "insights.json")

	// Verify insights.json permissions are strictly 0600 on Unix.
	if runtime.GOOS != "windows" {
		ist, err := os.Stat(insightsPath)
		if err != nil {
			t.Fatalf("stat insights.json: %v", err)
		}
		if perm := ist.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected insights.json mode 0600, got %o", perm)
		}
	}

	// Stamp sentinel mtime and capture exact bytes of existing bundle files.
	sentinelTime := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	for _, p := range []string{infoPath, manifestPath, insightsPath} {
		if err := os.Chtimes(p, sentinelTime, sentinelTime); err != nil {
			t.Fatalf("chtimes %s: %v", p, err)
		}
	}
	infoBytesBefore, err := os.ReadFile(infoPath)
	if err != nil {
		t.Fatal(err)
	}
	manifestBytesBefore, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	insightsBytesBefore, err := os.ReadFile(insightsPath)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Start incremental re-export and cancel mid-flight during Stage 2 ("avatars") —
	// AFTER Stage 1 has already copied staged DBs.
	ctx, cancel := context.WithCancel(context.Background())
	_, err = ExportBundle(ctx, env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
		OnProgress: func(p ExportProgress) {
			if p.Stage == "avatars" {
				cancel()
			}
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Existing db/info.sqlite, manifest.json, and insights.json must be completely untouched!
	for label, pair := range map[string]struct {
		path   string
		before []byte
	}{
		"db/info.sqlite": {infoPath, infoBytesBefore},
		"manifest.json":  {manifestPath, manifestBytesBefore},
		"insights.json":  {insightsPath, insightsBytesBefore},
	} {
		st, err := os.Stat(pair.path)
		if err != nil {
			t.Fatalf("stat %s after cancel: %v", label, err)
		}
		if !st.ModTime().Equal(sentinelTime) {
			t.Fatalf("%s was modified by cancelled incremental export (mtime %v vs %v)", label, st.ModTime(), sentinelTime)
		}
		after, err := os.ReadFile(pair.path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, pair.before) {
			t.Fatalf("%s contents changed during cancelled incremental export", label)
		}
	}

	// Verify zero leftover .stage-* or .tmp files in targetDir or targetDir/db.
	for _, checkDir := range []string{targetDir, filepath.Join(targetDir, "db")} {
		entries, err := os.ReadDir(checkDir)
		if err != nil {
			t.Fatalf("ReadDir %s: %v", checkDir, err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".stage-") || strings.HasSuffix(e.Name(), ".tmp") {
				t.Fatalf("unexpected leftover staging/temp file in %s: %s", checkDir, e.Name())
			}
		}
	}

	// 3. Re-exporting cleanly with insights == nil must preserve existing insights.json!
	m2, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
	})
	if err != nil {
		t.Fatalf("incremental re-export with nil insights failed: %v", err)
	}
	if !m2.HasInsights {
		t.Fatal("expected HasInsights=true when existing insights.json is preserved")
	}
	insightsAfterNil, err := os.ReadFile(insightsPath)
	if err != nil {
		t.Fatalf("existing insights.json was deleted on nil insights re-export: %v", err)
	}
	if !bytes.Equal(insightsAfterNil, insightsBytesBefore) {
		t.Fatal("existing insights.json content altered on nil insights re-export")
	}
}

func TestExportBundleTargetDirWithSpecialURIChars(t *testing.T) {
	env := setupSyntheticEnv(t, false)
	dirName := "bundle?v=1#hash"
	if runtime.GOOS == "windows" {
		dirName = "bundle#hash"
	}
	targetDir := filepath.Join(t.TempDir(), dirName)

	manifest, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
	})
	if err != nil {
		t.Fatalf("ExportBundle to %q failed: %v", targetDir, err)
	}
	if manifest.MediaCount < 1 {
		t.Fatalf("expected archived media in special-char targetDir, got %+v", manifest)
	}
	if _, err := ValidateBundleDir(targetDir); err != nil {
		t.Fatalf("ValidateBundleDir(%q) failed: %v", targetDir, err)
	}

	idxPath := filepath.Join(targetDir, "db", "offline_media.sqlite")
	absIdx, _ := filepath.Abs(idxPath)
	slashIdx := filepath.ToSlash(absIdx)
	if runtime.GOOS == "windows" && !strings.HasPrefix(slashIdx, "/") {
		slashIdx = "/" + slashIdx
	}
	idxDB, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: slashIdx, RawQuery: "mode=ro"}).String())
	if err != nil {
		t.Fatalf("open offline_media.sqlite: %v", err)
	}
	defer idxDB.Close()
	var cnt int
	if err := idxDB.QueryRow(`SELECT COUNT(*) FROM offline_media`).Scan(&cnt); err != nil || cnt == 0 {
		t.Fatalf("expected offline_media rows in %q, got cnt=%d err=%v", targetDir, cnt, err)
	}
}

func TestExportBundleArchivesMiniProgramCoverCT78(t *testing.T) {
	env := setupSyntheticEnv(t, false)
	layout := env.mgr.Layout()

	coverBytes := samplePNG(512)
	coverMD5 := md5Hex(coverBytes)
	coverPath := filepath.Join(layout.CacheDir, "chat", "image", "mp_cover_78.png")
	writeFixtureFile(t, coverPath, coverBytes)

	// Index cover MD5 in local_storage_index.db.
	siDB, err := sql.Open("sqlite", layout.LocalStorageIndexDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := siDB.Exec(`INSERT INTO MD5Record VALUES (?, ?)`, coverMD5, "Cache/chat/image/mp_cover_78.png"); err != nil {
		_ = siDB.Close()
		t.Fatal(err)
	}
	_ = siDB.Close()

	// Insert a ct=78 MsgMiniProgram message into Info.db.
	mpSub := pbConcat(
		pbTagString(1, "gh_test@app"),
		pbTagString(2, "wx1234567890"),
		pbTagString(3, "pages/index/index"),
		pbTagString(7, "审批单卡片"),
		pbTagString(10, "审批小程序"),
		pbTagString(12, "MP_COVER_ID"),
		pbTagString(14, coverMD5),
		pbTagVarint(21, 320),
		pbTagVarint(22, 240),
	)
	mpBlob := pbConcat(
		pbTagString(1, "https://mp.example.test"),
		pbTagString(2, "https://mp.example.test/cover.png"),
		pbTagBytes(107, mpSub),
	)
	infoSQL, err := sql.Open("sqlite", layout.InfoDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := infoSQL.Exec(
		`INSERT INTO MESSAGE (LID, RID, conv_id, message_type, sender_id, content_type, send_time, flag, content) VALUES (200, 200, 1001, 0, 1001, 78, 1700000999, 0, ?)`,
		mpBlob,
	); err != nil {
		_ = infoSQL.Close()
		t.Fatal(err)
	}
	_ = infoSQL.Close()

	// Refresh mirrors and recreate resolver with refreshed DB handles.
	if _, err := env.mgr.Refresh(context.Background()); err != nil {
		t.Fatalf("mgr.Refresh: %v", err)
	}
	resolver := media.NewResolver(media.ResolverConfig{
		ContainerRoot:  layout.ContainerRoot,
		WeComRoot:      layout.WeComRoot,
		ProfileDir:     layout.ProfileDir,
		CacheDir:       layout.CacheDir,
		FileMappingDB:  env.mgr.DB(mirror.DBFileMapping),
		StorageIndexDB: env.mgr.DB(mirror.DBLocalStorageIndex),
	})

	targetDir := filepath.Join(t.TempDir(), "mp-ct78-bundle")
	if _, err := ExportBundle(context.Background(), env.mgr, resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
	}); err != nil {
		t.Fatalf("ExportBundle failed: %v", err)
	}

	idxDB, err := sql.Open("sqlite", filepath.Join(targetDir, "db", "offline_media.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer idxDB.Close()

	var relPath, gotMD5 string
	if err := idxDB.QueryRow(`SELECT rel_path, md5 FROM offline_media WHERE msg_lid = 200`).Scan(&relPath, &gotMD5); err != nil {
		t.Fatalf("ct=78 mini-program cover image was NOT archived in offline_media: %v", err)
	}
	if gotMD5 != coverMD5 {
		t.Fatalf("unexpected md5 for ct=78 cover: got %q want %q", gotMD5, coverMD5)
	}
	if !nonEmptyFile(filepath.Join(targetDir, filepath.FromSlash(relPath))) {
		t.Fatalf("ct=78 cover file missing on disk: %s", relPath)
	}
}

func TestIsPathWithinRejectsSymlinkIntoContainer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	tmp := t.TempDir()
	container := filepath.Join(tmp, "WeComContainer")
	subInside := filepath.Join(container, "Profiles", "P1")
	if err := os.MkdirAll(subInside, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Symlink pointing directly to container root.
	symDirect := filepath.Join(outside, "link_root")
	if err := os.Symlink(container, symDirect); err != nil {
		t.Fatal(err)
	}
	if !isPathWithin(container, symDirect) {
		t.Fatalf("expected symlink %q -> %q to be rejected by isPathWithin", symDirect, container)
	}

	// 2. Non-existent nested target beneath symlink pointing into container.
	nestedViaSym := filepath.Join(symDirect, "new-dir", "bundle")
	if !isPathWithin(container, nestedViaSym) {
		t.Fatalf("expected non-existent child %q via symlink to be rejected by isPathWithin", nestedViaSym)
	}

	// 3. Dangling symlink pointing to a non-existent path inside container.
	symDangling := filepath.Join(outside, "link_dangling")
	if err := os.Symlink(filepath.Join(container, "future-sub"), symDangling); err != nil {
		t.Fatal(err)
	}
	if !isPathWithin(container, filepath.Join(symDangling, "bundle")) {
		t.Fatalf("expected dangling symlink %q pointing inside container to be rejected by isPathWithin", symDangling)
	}

	// 4. Case-insensitive path comparison on darwin.
	if runtime.GOOS == "darwin" {
		upperInside := filepath.Join(tmp, "WECOMCONTAINER", "new-bundle")
		if !isPathWithin(container, upperInside) {
			t.Fatalf("expected case-variant %q to be detected within %q on darwin", upperInside, container)
		}
	}

	// 5. Legitimate sibling directory outside container must still be allowed.
	sibling := filepath.Join(tmp, "WeComContainer-export")
	if isPathWithin(container, sibling) {
		t.Fatalf("sibling path %q should NOT be considered within %q", sibling, container)
	}

	// 6. ExportBundle must also reject exporting through a symlink into ContainerRoot.
	env := setupSyntheticEnv(t, false)
	envSym := filepath.Join(t.TempDir(), "escape_link")
	if err := os.Symlink(env.mgr.Layout().ContainerRoot, envSym); err != nil {
		t.Fatal(err)
	}
	if _, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir: filepath.Join(envSym, "bundle"),
	}); err == nil {
		t.Fatal("expected ExportBundle to reject symlink target resolving inside ContainerRoot")
	}
}

func TestExportBundleFailsLoudlyOnDestinationWriteError(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("read-only directory permission test requires non-root Unix")
	}
	env := setupSyntheticEnv(t, false)
	targetDir := filepath.Join(t.TempDir(), "ro-media-bundle")

	// Pre-create media/ as read-only (0500) so Stage 3 media writes fail with EACCES.
	mediaDir := filepath.Join(targetDir, "media")
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(mediaDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(mediaDir, 0o700) })

	var lastStage string
	_, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
		OnProgress: func(p ExportProgress) {
			lastStage = p.Stage
		},
	})
	if err == nil {
		t.Fatal("expected ExportBundle to fail loudly when destination media/ is unwritable, got nil error")
	}
	if lastStage == "done" {
		t.Fatalf("ExportBundle must not report 'done' after destination write failure")
	}
	if _, statErr := os.Stat(filepath.Join(targetDir, "manifest.json")); !os.IsNotExist(statErr) {
		t.Fatalf("manifest.json must not be written when Stage 3 fails with destination write error")
	}
}

type fakeAvatarFetcher struct {
	mu    sync.Mutex
	calls []string
	data  []byte
}

func (f *fakeAvatarFetcher) FetchRemoteAvatar(_ context.Context, key, _ string) ([]byte, string, bool) {
	f.mu.Lock()
	f.calls = append(f.calls, key)
	f.mu.Unlock()
	return f.data, "", true
}

func TestExportBundleWithInProcessAvatarFetcher(t *testing.T) {
	env := setupSyntheticEnv(t, false)
	targetDir := filepath.Join(t.TempDir(), "fake-fetcher-bundle")

	// Minimal valid PNG payload returned directly in-process without starting any HTTP MediaServer.
	fake := &fakeAvatarFetcher{
		data: []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D},
	}

	manifest, err := ExportBundle(context.Background(), env.mgr, env.resolver, fake, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     filepath.Join(t.TempDir(), "empty-cache"),
		SkipNetworkAvatars: false,
	})
	if err != nil {
		t.Fatalf("ExportBundle with fake AvatarFetcher failed: %v", err)
	}
	if manifest.AvatarCount == 0 {
		t.Fatal("expected archived avatars")
	}
	fake.mu.Lock()
	called := len(fake.calls)
	fake.mu.Unlock()
	if called == 0 {
		t.Fatal("expected fake AvatarFetcher to be called for remote avatars without MediaServer")
	}
}

type countingAvatarFetcher struct {
	calls atomic.Int64
	fail  bool
	delay time.Duration
	data  []byte
}

func (f *countingAvatarFetcher) FetchRemoteAvatar(ctx context.Context, _, _ string) ([]byte, string, bool) {
	f.calls.Add(1)
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, "", false
		}
	}
	if f.fail {
		return nil, "", false
	}
	return f.data, "", true
}

func TestExportAvatarsDeduplicatesIdenticalURLs(t *testing.T) {
	root := t.TempDir()
	infoPath := filepath.Join(root, "info.sqlite")
	sessPath := filepath.Join(root, "session.sqlite")
	targetDir := filepath.Join(root, "bundle")
	if err := os.MkdirAll(filepath.Join(targetDir, "avatars"), 0o700); err != nil {
		t.Fatal(err)
	}

	const userCount = 24
	infoStmts := []string{
		`CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, conversationtype INTEGER, is_sticky INTEGER, sort_time INTEGER, modify_time INTEGER, member_bin BLOB, extras BLOB);`,
	}
	sessStmts := []string{
		`CREATE TABLE USER (RID INTEGER PRIMARY KEY, avatarurl TEXT);`,
	}
	sharedURL := "https://cdn.example.com/default-avatar/0"
	for i := 1; i <= userCount; i++ {
		uid := int64(2000 + i)
		infoStmts = append(infoStmts, fmt.Sprintf(`INSERT INTO CONVERSATION VALUES (%d, %d, 0, 0, %d, %d, NULL, NULL);`, i, uid, 1000+i, 1000+i))
		sessStmts = append(sessStmts, fmt.Sprintf(`INSERT INTO USER VALUES (%d, '%s');`, uid, sharedURL))
	}
	createSQLiteDB(t, infoPath, infoStmts...)
	createSQLiteDB(t, sessPath, sessStmts...)

	infoDB, err := openReadOnlySQLite(context.Background(), infoPath)
	if err != nil {
		t.Fatal(err)
	}
	defer infoDB.Close()
	sessDB, err := openReadOnlySQLite(context.Background(), sessPath)
	if err != nil {
		t.Fatal(err)
	}
	defer sessDB.Close()

	fetcher := &countingAvatarFetcher{
		delay: 15 * time.Millisecond,
		data:  samplePNG(128),
	}

	got, err := exportAvatars(
		context.Background(),
		targetDir,
		filepath.Join(root, "empty-cache"),
		infoDB,
		sessDB,
		nil,
		nil,
		nil,
		fetcher,
		100,
		false,
		nil,
	)
	if err != nil {
		t.Fatalf("exportAvatars failed: %v", err)
	}
	if len(got) != userCount {
		t.Fatalf("archived avatars=%d, want %d", len(got), userCount)
	}
	if calls := fetcher.calls.Load(); calls != 1 {
		t.Fatalf("expected identical normalized URL to be fetched exactly once, got %d calls", calls)
	}
	for i := 1; i <= userCount; i++ {
		key := "u_" + strconv.Itoa(2000+i)
		p := filepath.Join(targetDir, filepath.FromSlash(got[key]))
		if !nonEmptyFile(p) {
			t.Fatalf("missing archived avatar for %s at %s", key, p)
		}
	}
}

func TestExportAvatarsCircuitBreakerSkipsRemainingOnUnreachableNetwork(t *testing.T) {
	root := t.TempDir()
	infoPath := filepath.Join(root, "info.sqlite")
	sessPath := filepath.Join(root, "session.sqlite")
	cacheDir := filepath.Join(root, "avatar-cache")
	targetDir := filepath.Join(root, "bundle")
	if err := os.MkdirAll(filepath.Join(targetDir, "avatars"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}

	const userCount = 120
	infoStmts := []string{
		`CREATE TABLE CONVERSATION (LID INTEGER PRIMARY KEY, RID INTEGER, conversationtype INTEGER, is_sticky INTEGER, sort_time INTEGER, modify_time INTEGER, member_bin BLOB, extras BLOB);`,
	}
	sessStmts := []string{
		`CREATE TABLE USER (RID INTEGER PRIMARY KEY, avatarurl TEXT);`,
	}
	for i := 1; i <= userCount; i++ {
		uid := int64(3000 + i)
		infoStmts = append(infoStmts, fmt.Sprintf(`INSERT INTO CONVERSATION VALUES (%d, %d, 0, 0, %d, %d, NULL, NULL);`, i, uid, 2000+i, 2000+i))
		sessStmts = append(sessStmts, fmt.Sprintf(`INSERT INTO USER VALUES (%d, 'https://unreachable.example.com/u/%d/0');`, uid, uid))
	}
	// Pre-populate local cache for the last user so we prove cached avatars are still archived even after breaker trips.
	lastUID := 3000 + userCount
	writeFixtureFile(t, filepath.Join(cacheDir, fmt.Sprintf("u_%d.img", lastUID)), samplePNG(96))

	createSQLiteDB(t, infoPath, infoStmts...)
	createSQLiteDB(t, sessPath, sessStmts...)

	infoDB, err := openReadOnlySQLite(context.Background(), infoPath)
	if err != nil {
		t.Fatal(err)
	}
	defer infoDB.Close()
	sessDB, err := openReadOnlySQLite(context.Background(), sessPath)
	if err != nil {
		t.Fatal(err)
	}
	defer sessDB.Close()

	fetcher := &countingAvatarFetcher{
		fail:  true,
		delay: 10 * time.Millisecond,
	}

	got, err := exportAvatars(
		context.Background(),
		targetDir,
		cacheDir,
		infoDB,
		sessDB,
		nil,
		nil,
		nil,
		fetcher,
		200,
		false,
		nil,
	)
	if err != nil {
		t.Fatalf("exportAvatars failed: %v", err)
	}
	calls := fetcher.calls.Load()
	if calls >= int64(userCount) {
		t.Fatalf("expected circuit breaker to short-circuit unreachable fetches, got %d/%d calls", calls, userCount)
	}
	lastKey := fmt.Sprintf("u_%d", lastUID)
	if got[lastKey] == "" {
		t.Fatalf("expected locally cached avatar %s to still be archived after circuit breaker tripped", lastKey)
	}
}

func TestExportMediaIncrementalReusesExistingWithoutRewriting(t *testing.T) {
	env := setupSyntheticEnv(t, false)
	targetDir := filepath.Join(t.TempDir(), "incremental-fast")

	m1, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
	})
	if err != nil {
		t.Fatalf("first ExportBundle failed: %v", err)
	}

	// Mark every archived media file with an old sentinel mtime to verify incremental export
	// hits the zero-rehash reuse path and never touches existing files.
	sentinel := time.Date(2021, 5, 1, 0, 0, 0, 0, time.UTC)
	mediaDir := filepath.Join(targetDir, "media")
	checked := 0
	if err := filepath.Walk(mediaDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		checked++
		return os.Chtimes(path, sentinel, sentinel)
	}); err != nil {
		t.Fatalf("walk mediaDir: %v", err)
	}
	if checked == 0 {
		t.Fatal("expected at least one archived media file")
	}

	m2, err := ExportBundle(context.Background(), env.mgr, env.resolver, env.mediaSrv, nil, ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  true,
		AvatarCacheDir:     env.avatarCacheDir,
		SkipNetworkAvatars: true,
	})
	if err != nil {
		t.Fatalf("second ExportBundle failed: %v", err)
	}
	if m2.MediaCount != m1.MediaCount || m2.MediaBytes != m1.MediaBytes {
		t.Fatalf("incremental export mismatch: m1=(%d,%d) m2=(%d,%d)", m1.MediaCount, m1.MediaBytes, m2.MediaCount, m2.MediaBytes)
	}

	if err := filepath.Walk(mediaDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		if !info.ModTime().Equal(sentinel) {
			t.Errorf("expected existing media file %s to be reused untouched, mtime=%v", path, info.ModTime())
		}
		return nil
	}); err != nil {
		t.Fatalf("verify mediaDir: %v", err)
	}
}
