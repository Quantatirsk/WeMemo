package media

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	_ "modernc.org/sqlite"

	"wememo/internal/protobuf"
)

var (
	pngHeader  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
	jpegHeader = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	gifHeader  = []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	webpHeader = []byte("RIFF\x10\x00\x00\x00WEBPVP8 \x00\x00\x00\x00")
	mp4Header  = []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0}
	silkHeader = []byte{0x02, '#', '!', 'S', 'I', 'L', 'K', '_', 'V', '3', 0, 0}
	wavHeader  = []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00")
)

type testEnv struct {
	containerRoot string
	wecomRoot     string
	profileDir    string
	cacheDir      string
	tempDir       string
	outsideDir    string
	fmDB          *sql.DB
	siDB          *sql.DB
	resolver      *Resolver
}

func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()
	base := t.TempDir()
	containerRoot := filepath.Join(base, "container")
	wecomRoot := filepath.Join(containerRoot, "Documents", "com.tencent.wecom")
	profileDir := filepath.Join(wecomRoot, "Profiles", "TESTPROFILE")
	cacheDir := filepath.Join(profileDir, "Cache")
	tempDir := filepath.Join(cacheDir, "temp")
	outsideDir := filepath.Join(base, "outside")

	for _, dir := range []string{
		filepath.Join(cacheDir, "chat", "file", "202601"),
		filepath.Join(cacheDir, "chat", "image", "202601"),
		filepath.Join(cacheDir, "chat", "video", "202601"),
		filepath.Join(cacheDir, "chat", "voice", "202601"),
		tempDir,
		outsideDir,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	fmDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open file_mapping mem db: %v", err)
	}
	if _, err := fmDB.Exec(`CREATE TABLE file_mapping (mappingid_hashid INTEGER, mappingid TEXT, filepath_hashid INTEGER, filepath TEXT, businesstype INTEGER, businessid INTEGER)`); err != nil {
		t.Fatalf("create file_mapping: %v", err)
	}

	siDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open local_storage_index mem db: %v", err)
	}
	if _, err := siDB.Exec(`CREATE TABLE MD5Record (md5 TEXT PRIMARY KEY, rel_path TEXT, size INTEGER)`); err != nil {
		t.Fatalf("create MD5Record: %v", err)
	}

	t.Cleanup(func() {
		_ = fmDB.Close()
		_ = siDB.Close()
	})

	r := NewResolver(ResolverConfig{
		ContainerRoot:  containerRoot,
		WeComRoot:      wecomRoot,
		ProfileDir:     profileDir,
		CacheDir:       cacheDir,
		FileMappingDB:  fmDB,
		StorageIndexDB: siDB,
	})
	return &testEnv{
		containerRoot: containerRoot,
		wecomRoot:     wecomRoot,
		profileDir:    profileDir,
		cacheDir:      cacheDir,
		tempDir:       tempDir,
		outsideDir:    outsideDir,
		fmDB:          fmDB,
		siDB:          siDB,
		resolver:      r,
	}
}

func writeFile(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir parent %s: %v", p, err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func TestResolveMessageMediaFourTiersAndSpecialCases(t *testing.T) {
	env := setupTestEnv(t)

	// Tier 1: Direct LocalPaths (#202), skipping foreign Windows path first
	tier1Path := filepath.Join(env.tempDir, "uuid-tier1-preview")
	writeFile(t, tier1Path, pngHeader)
	res1 := env.resolver.ResolveMessageMedia(101, &protobuf.MediaMeta{
		LocalPaths: []string{`D:\Users\Win\image.png`, tier1Path},
	})
	if !res1.Exists || res1.MimeType != "image/png" || res1.IsPosterOnly {
		t.Fatalf("tier1 resolve = %+v", res1)
	}

	// Tier 2: file_mapping.db (businesstype = 1 AND businessid = lid)
	tier2Path := filepath.Join(env.cacheDir, "chat", "file", "202601", "合同模板.pdf")
	writeFile(t, tier2Path, []byte("%PDF-1.7 test content"))
	if _, err := env.fmDB.Exec(`INSERT INTO file_mapping(mappingid, filepath, businesstype, businessid) VALUES('WB1', ?, 1, 202)`, tier2Path); err != nil {
		t.Fatalf("insert file_mapping: %v", err)
	}
	res2 := env.resolver.ResolveMessageMedia(202, &protobuf.MediaMeta{FileName: "合同模板.pdf"})
	if !res2.Exists || res2.MimeType != "application/pdf" {
		t.Fatalf("tier2 resolve = %+v", res2)
	}

	// Tier 3: local_storage_index.db (MD5Record relative to WeComRoot)
	tier3Rel := "Profiles/TESTPROFILE/Cache/chat/image/202601/abc123.jpg"
	tier3Abs := filepath.Join(env.wecomRoot, filepath.FromSlash(tier3Rel))
	writeFile(t, tier3Abs, webpHeader) // WebP named .jpg!
	md5Tier3 := "1234567890abcdef1234567890abcdef"
	if _, err := env.siDB.Exec(`INSERT INTO MD5Record(md5, rel_path, size) VALUES(?, ?, ?)`, md5Tier3, tier3Rel, len(webpHeader)); err != nil {
		t.Fatalf("insert MD5Record: %v", err)
	}
	res3 := env.resolver.ResolveMessageMedia(303, &protobuf.MediaMeta{MD5: md5Tier3})
	if !res3.Exists || res3.MimeType != "image/webp" {
		t.Fatalf("tier3 resolve = %+v", res3)
	}

	// Tier 4: In-memory filename + size index in Cache/chat/voice + .silk.wav companion bonus!
	silkPath := filepath.Join(env.cacheDir, "chat", "voice", "202601", "2026_01_02_10_00_00.silk")
	wavPath := silkPath + ".wav"
	writeFile(t, silkPath, silkHeader)
	writeFile(t, wavPath, wavHeader)
	_ = env.resolver.RefreshIndex()

	res4 := env.resolver.ResolveMessageMedia(404, &protobuf.MediaMeta{
		FileName: "2026_01_02_10_00_00.silk",
		Size:     int64(len(silkHeader)),
	})
	if !res4.Exists || res4.MimeType != "audio/silk" || res4.AudioWavPath == "" {
		t.Fatalf("tier4 silk+wav resolve = %+v", res4)
	}
	if filepath.Base(res4.AudioWavPath) != "2026_01_02_10_00_00.silk.wav" {
		t.Fatalf("AudioWavPath = %q", res4.AudioWavPath)
	}

	// Video poster-stub test A: .mp4 starts with JPEG magic and no real video exists -> IsPosterOnly=true
	posterStubPath := filepath.Join(env.cacheDir, "chat", "video", "202601", "stub_only.mp4")
	writeFile(t, posterStubPath, jpegHeader)
	resPoster := env.resolver.ResolveMessageMedia(505, &protobuf.MediaMeta{
		FileName:   "stub_only.mp4",
		LocalPaths: []string{posterStubPath},
	})
	if !resPoster.Exists || !resPoster.IsPosterOnly || resPoster.MimeType != "image/jpeg" {
		t.Fatalf("poster-only video resolve = %+v", resPoster)
	}

	// Video poster-stub test B: Tier 1 is JPEG poster stub, Tier 3 MD5 resolves real MP4 -> upgrades!
	realMP4Rel := "Profiles/TESTPROFILE/Cache/chat/video/202601/real_clip.mp4"
	realMP4Abs := filepath.Join(env.wecomRoot, filepath.FromSlash(realMP4Rel))
	writeFile(t, realMP4Abs, mp4Header)
	realMD5 := "fedcba9876543210fedcba9876543210"
	if _, err := env.siDB.Exec(`INSERT INTO MD5Record(md5, rel_path, size) VALUES(?, ?, ?)`, realMD5, realMP4Rel, len(mp4Header)); err != nil {
		t.Fatalf("insert real mp4 MD5Record: %v", err)
	}
	resUpgraded := env.resolver.ResolveMessageMedia(506, &protobuf.MediaMeta{
		FileName:   "stub_only.mp4",
		MD5:        realMD5,
		LocalPaths: []string{posterStubPath},
	})
	if !resUpgraded.Exists || resUpgraded.IsPosterOnly || resUpgraded.MimeType != "video/mp4" {
		t.Fatalf("upgraded video resolve = %+v", resUpgraded)
	}
}

func TestGroupAvatarFormulaAndStaticIcon(t *testing.T) {
	env := setupTestEnv(t)

	// Verify exact URL rewriting and 9-member truncation
	urls := []string{
		"http://wwlocal.qq.com/cgi-bin/downloadfile?id=1/0",
		"", // skipped
		"https://wwlocal.qq.com/cgi-bin/downloadfile?id=2/0",
		"https://qywxdfs.ctg.com.cn:50443/avatar/3/0",
		"https://qywxdfs.ctg.com.cn:50443/avatar/4/100",
		"http://wwlocal.qq.com/a/5/0",
		"http://wwlocal.qq.com/a/6/0",
		"http://wwlocal.qq.com/a/7/0",
		"http://wwlocal.qq.com/a/8/0",
		"http://wwlocal.qq.com/a/9/0",
		"http://wwlocal.qq.com/a/10/0", // 10th non-empty must be excluded!
	}
	expectedJoined := "" +
		"https://qywx.ctg.com.cn:50443/cgi-bin/downloadfile?id=1/100;" +
		"https://qywx.ctg.com.cn:50443/cgi-bin/downloadfile?id=2/100;" +
		"https://qywxdfs.ctg.com.cn:50443/avatar/3/100;" +
		"https://qywxdfs.ctg.com.cn:50443/avatar/4/100;" +
		"https://qywx.ctg.com.cn:50443/a/5/100;" +
		"https://qywx.ctg.com.cn:50443/a/6/100;" +
		"https://qywx.ctg.com.cn:50443/a/7/100;" +
		"https://qywx.ctg.com.cn:50443/a/8/100;" +
		"https://qywx.ctg.com.cn:50443/a/9/100"
	sum := md5.Sum([]byte(expectedJoined))
	wantHash := hex.EncodeToString(sum[:])

	if got := GroupAvatarMD5(urls); got != wantHash {
		t.Fatalf("GroupAvatarMD5 = %q, want %q", got, wantHash)
	}

	// Only _64 exists initially -> picks _64
	p64 := filepath.Join(env.tempDir, wantHash+"_64")
	writeFile(t, p64, pngHeader)
	if got := env.resolver.ResolveGroupAvatar(urls); filepath.Base(got) != wantHash+"_64" {
		t.Fatalf("ResolveGroupAvatar(_64) = %q", got)
	}
	// Once _80 exists too -> prefers _80 over _64!
	p80 := filepath.Join(env.tempDir, wantHash+"_80")
	writeFile(t, p80, pngHeader)
	if got := env.resolver.ResolveGroupAvatar(urls); filepath.Base(got) != wantHash+"_80" {
		t.Fatalf("ResolveGroupAvatar(_80 priority) = %q", got)
	}

	// Single-URL list MUST NOT match local _80 collage (1-member _80 files have 20px gray padding)
	singleURL := []string{"http://wwlocal.qq.com/a/only/0"}
	singleHash := GroupAvatarMD5(singleURL)
	if singleHash == "" {
		t.Fatalf("expected non-empty GroupAvatarMD5 for single URL")
	}
	writeFile(t, filepath.Join(env.tempDir, singleHash+"_80"), pngHeader)
	if got := env.resolver.ResolveGroupAvatar(singleURL); got != "" {
		t.Fatalf("ResolveGroupAvatar should reject single-URL list, got %q", got)
	}
	if got := env.resolver.ResolveGroupAvatar([]string{"", singleURL[0], "   "}); got != "" {
		t.Fatalf("ResolveGroupAvatar should reject single non-empty URL with blanks, got %q", got)
	}

	// 2-URL list MUST match local _80 collage
	twoURLs := []string{"http://wwlocal.qq.com/a/m1/0", "https://qywxdfs.ctg.com.cn:50443/a/m2/0"}
	twoHash := GroupAvatarMD5(twoURLs)
	writeFile(t, filepath.Join(env.tempDir, twoHash+"_80"), pngHeader)
	if got := env.resolver.ResolveGroupAvatar(twoURLs); filepath.Base(got) != twoHash+"_80" {
		t.Fatalf("ResolveGroupAvatar(2 URLs) = %q, want %s_80", got, twoHash)
	}

	// Static CDN icon: <CacheDir>/temp/<md5(url)>
	iconURL := "https://wwcdn.weixin.qq.com/node/wework/images/demo_icon.png"
	iconSum := md5.Sum([]byte(iconURL))
	iconHex := hex.EncodeToString(iconSum[:])
	writeFile(t, filepath.Join(env.tempDir, iconHex), pngHeader)
	if got := env.resolver.ResolveStaticIcon(iconURL); filepath.Base(got) != iconHex {
		t.Fatalf("ResolveStaticIcon = %q, want basename %q", got, iconHex)
	}
}

func TestMediaServerRangeSniffCORSAndSecurity(t *testing.T) {
	env := setupTestEnv(t)

	// Create a PNG file named .jpg (tests magic-byte MIME sniffing)
	imgPath := filepath.Join(env.cacheDir, "chat", "image", "202601", "disguised.jpg")
	imgPayload := append(append([]byte{}, pngHeader...), bytes.Repeat([]byte("A"), 64)...)
	writeFile(t, imgPath, imgPayload)

	// Create a GIF file named .jpg
	gifPath := filepath.Join(env.cacheDir, "chat", "image", "202601", "anim.jpg")
	writeFile(t, gifPath, gifHeader)

	// Create an avatar file in Cache/temp
	avatarPath := filepath.Join(env.tempDir, "aabbccddeeff00112233445566778899_80")
	writeFile(t, avatarPath, pngHeader)

	// Create an external secret file + symlink escaping ContainerRoot
	outsideFile := filepath.Join(env.outsideDir, "secret.txt")
	writeFile(t, outsideFile, []byte("top-secret-outside"))
	escapeLink := filepath.Join(env.cacheDir, "chat", "file", "202601", "escape.txt")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatalf("symlink escape: %v", err)
	}
	avatarEscapeLink := filepath.Join(env.tempDir, "escape_avatar")
	if err := os.Symlink(outsideFile, avatarEscapeLink); err != nil {
		t.Fatalf("avatar symlink escape: %v", err)
	}

	srv, err := NewMediaServer(env.resolver)
	if err != nil {
		t.Fatalf("NewMediaServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	// 1. Serve via opaque token /<prefix>/media?p=tok_... with PNG magic sniffing + CORS
	mediaURL, err := srv.MediaTokenURL(imgPath)
	if err != nil {
		t.Fatalf("MediaTokenURL: %v", err)
	}
	if !strings.HasPrefix(mediaURL, srv.BaseURL()+srv.routePrefix+"/media?p=") {
		t.Fatalf("unexpected MediaTokenURL format: %q", mediaURL)
	}
	req, _ := http.NewRequest(http.MethodGet, mediaURL, nil)
	req.Header.Set("Origin", "mygo://localhost")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET media: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", ct)
	}
	if acao := resp.Header.Get("Access-Control-Allow-Origin"); acao != "mygo://localhost" {
		t.Fatalf("CORS Allow-Origin = %q", acao)
	}
	if !bytes.Equal(body, imgPayload) {
		t.Fatalf("body mismatch: got %d bytes", len(body))
	}

	// 2. Serve PNG via opaque token + HTTP Range 206 Partial Content!
	rangeReq, _ := http.NewRequest(http.MethodGet, mediaURL, nil)
	rangeReq.Header.Set("Range", "bytes=10-25")
	rangeResp, err := http.DefaultClient.Do(rangeReq)
	if err != nil {
		t.Fatalf("GET range: %v", err)
	}
	rangeBody, _ := io.ReadAll(rangeResp.Body)
	rangeResp.Body.Close()
	if rangeResp.StatusCode != http.StatusPartialContent {
		t.Fatalf("Range status = %d, want 206", rangeResp.StatusCode)
	}
	if cr := rangeResp.Header.Get("Content-Range"); cr != "bytes 10-25/80" {
		t.Fatalf("Content-Range = %q, want bytes 10-25/80", cr)
	}
	if !bytes.Equal(rangeBody, imgPayload[10:26]) {
		t.Fatalf("range slice mismatch: got %q", rangeBody)
	}

	// Verify GIF sniffing
	gifURL, err := srv.MediaTokenURL(gifPath)
	if err != nil {
		t.Fatalf("MediaTokenURL gif: %v", err)
	}
	gifResp, err := http.Get(gifURL)
	if err != nil {
		t.Fatalf("GET gif: %v", err)
	}
	_, _ = io.Copy(io.Discard, gifResp.Body)
	gifResp.Body.Close()
	if ct := gifResp.Header.Get("Content-Type"); ct != "image/gif" {
		t.Fatalf("gif Content-Type = %q, want image/gif", ct)
	}

	// 3. /<prefix>/avatar?file=<basename> valid serve
	avURL, err := srv.AvatarURL(avatarPath)
	if err != nil {
		t.Fatalf("AvatarURL: %v", err)
	}
	avResp, err := http.Get(avURL)
	if err != nil {
		t.Fatalf("GET avatar: %v", err)
	}
	_, _ = io.Copy(io.Discard, avResp.Body)
	avResp.Body.Close()
	if avResp.StatusCode != http.StatusOK || avResp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("avatar status=%d ct=%q", avResp.StatusCode, avResp.Header.Get("Content-Type"))
	}

	// 4a. Security: unprefixed routes MUST return 404 Not Found
	for _, u := range []string{
		srv.BaseURL() + "/media?p=Documents/com.tencent.wecom/Profiles/TESTPROFILE/Cache/chat/image/202601/disguised.jpg",
		srv.BaseURL() + "/avatar?file=aabbccddeeff00112233445566778899_80",
		srv.BaseURL() + "/remote-avatar?k=u_1",
	} {
		r, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET unprefixed %s: %v", u, err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 Not Found for unprefixed %s, got %d", u, r.StatusCode)
		}
	}

	// 4b. Security: non-token /<prefix>/media?p=..., path traversal & symlink escape MUST be blocked with 403 Forbidden
	prefixedBase := srv.BaseURL() + srv.routePrefix
	blockedURLs := []string{
		prefixedBase + "/media?p=../../../etc/passwd",
		prefixedBase + "/media?p=/etc/passwd",
		prefixedBase + "/media?p=Documents/com.tencent.wecom/Profiles/TESTPROFILE/Cache/chat/image/202601/disguised.jpg",
		prefixedBase + "/media?p=Documents/com.tencent.wecom/Profiles/TESTPROFILE/Cache/chat/file/202601/escape.txt",
		prefixedBase + "/media?p=tok_00000000000000000000000000000000",
		prefixedBase + "/avatar?file=../chat/image/202601/disguised.jpg",
		prefixedBase + "/avatar?file=sub/a.png",
		prefixedBase + "/avatar?file=escape_avatar",
	}
	for _, u := range blockedURLs {
		r, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for %s, got %d", u, r.StatusCode)
		}
	}

	// Also test ValidateAllowedPath directly against symlink escape & dangling symlink escape
	if _, err := env.resolver.ValidateAllowedPath(escapeLink); err == nil {
		t.Fatalf("ValidateAllowedPath should reject escaping symlink")
	}
	danglingLink := filepath.Join(env.cacheDir, "chat", "file", "202601", "dangling.txt")
	if err := os.Symlink(filepath.Join(env.outsideDir, "does_not_exist.txt"), danglingLink); err != nil {
		t.Fatalf("dangling symlink: %v", err)
	}
	if _, err := env.resolver.ValidateAllowedPath(danglingLink); err == nil {
		t.Fatalf("ValidateAllowedPath should reject dangling escaping symlink")
	}
	danglingResp, err := http.Get(prefixedBase + "/media?p=Documents/com.tencent.wecom/Profiles/TESTPROFILE/Cache/chat/file/202601/dangling.txt")
	if err != nil {
		t.Fatalf("GET dangling: %v", err)
	}
	_, _ = io.Copy(io.Discard, danglingResp.Body)
	danglingResp.Body.Close()
	if danglingResp.StatusCode != http.StatusForbidden {
		t.Fatalf("dangling symlink escape status = %d, want 403", danglingResp.StatusCode)
	}

	// 5. OPTIONS CORS preflight must return 204 No Content
	optReq, _ := http.NewRequest(http.MethodOptions, mediaURL, nil)
	optReq.Header.Set("Origin", "mygo://localhost")
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil {
		t.Fatalf("OPTIONS media: %v", err)
	}
	_, _ = io.Copy(io.Discard, optResp.Body)
	optResp.Body.Close()
	if optResp.StatusCode != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", optResp.StatusCode)
	}

	// 6. Concurrent refresh + resolve + HTTP requests under -race
	done := make(chan struct{}, 10)
	for i := 0; i < 10; i++ {
		go func(idx int) {
			defer func() { done <- struct{}{} }()
			if idx%3 == 0 {
				_ = env.resolver.RefreshIndex()
			}
			_ = env.resolver.ResolveMessageMedia(101, &protobuf.MediaMeta{LocalPaths: []string{imgPath}})
			r, err := http.Get(mediaURL)
			if err == nil {
				_, _ = io.Copy(io.Discard, r.Body)
				r.Body.Close()
			}
		}(i)
	}
	for i := 0; i < 10; i++ {
		<-done
	}
}

func TestInspectZipUTF8GB18030Big5AndMacOSFilter(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "归档测试.zip")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(f)

	// 1. UTF-8 entry without bit 11 (NonUTF8: true, macOS Finder style)
	w1, err := zw.CreateHeader(&zip.FileHeader{Name: "项目评审报告.pdf", NonUTF8: true})
	if err != nil {
		t.Fatalf("create utf8 entry: %v", err)
	}
	_, _ = w1.Write([]byte("pdf-bytes-12345"))

	// 2. GB18030 Chinese entry
	gbBytes, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("附件目录/中文报价单.xlsx"))
	if err != nil {
		t.Fatalf("encode gb18030: %v", err)
	}
	w2, err := zw.CreateHeader(&zip.FileHeader{Name: string(gbBytes), NonUTF8: true})
	if err != nil {
		t.Fatalf("create gb18030 entry: %v", err)
	}
	_, _ = w2.Write([]byte("xlsx-bytes"))

	// 3. Big5 Traditional Chinese entry (using a string invalid in UTF-8 & distinct in Big5)
	// Note: many Big5 byte pairs are also valid GB18030, so verify non-UTF8 decoding produces valid UTF-8 cleanly
	big5Bytes, err := traditionalchinese.Big5.NewEncoder().Bytes([]byte("測試檔案.txt"))
	if err != nil {
		t.Fatalf("encode big5: %v", err)
	}
	w3, err := zw.CreateHeader(&zip.FileHeader{Name: string(big5Bytes), NonUTF8: true})
	if err != nil {
		t.Fatalf("create big5 entry: %v", err)
	}
	_, _ = w3.Write([]byte("hello"))

	// 4. macOS noise entries that must be filtered
	for _, noise := range []string{
		"__MACOSX/",
		"__MACOSX/._项目评审报告.pdf",
		"附件目录/.DS_Store",
		"._hidden",
	} {
		wn, err := zw.CreateHeader(&zip.FileHeader{Name: noise})
		if err != nil {
			t.Fatalf("create noise %s: %v", noise, err)
		}
		if noise[len(noise)-1] != '/' {
			_, _ = wn.Write([]byte("meta"))
		}
	}

	if err := zw.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}
	_ = f.Close()

	listing, err := InspectZip(zipPath)
	if err != nil {
		t.Fatalf("InspectZip: %v", err)
	}
	if listing.TotalFiles != 3 {
		t.Fatalf("TotalFiles = %d, want 3 (entries=%+v)", listing.TotalFiles, listing.Entries)
	}
	if listing.HiddenMetaCount != 3 {
		t.Fatalf("HiddenMetaCount = %d, want 3", listing.HiddenMetaCount)
	}
	if listing.TotalSize != uint64(len("pdf-bytes-12345")+len("xlsx-bytes")+len("hello")) {
		t.Fatalf("TotalSize = %d", listing.TotalSize)
	}

	names := make(map[string]bool)
	for _, e := range listing.Entries {
		names[e.Name] = true
	}
	if !names["项目评审报告.pdf"] || !names["附件目录/中文报价单.xlsx"] {
		t.Fatalf("expected decoded UTF-8 and GB18030 names, got %+v", listing.Entries)
	}

	// Verify Resolver.InspectZip enforces ContainerRoot boundary
	env := setupTestEnv(t)
	if _, err := env.resolver.InspectZip(zipPath); err == nil {
		t.Fatalf("Resolver.InspectZip should reject zip outside ContainerRoot")
	}
}

func TestRemoteAvatarProxyDiskCacheFallbackAndSecurity(t *testing.T) {
	env := setupTestEnv(t)

	var hitsU1, hitsU2_100, hitsU2_0, hitsU3, hitsU4 atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/u1/100":
			hitsU1.Add(1)
			w.Header().Set("Content-Type", "application/octet-stream") // verify magic sniffing overrides
			_, _ = w.Write(pngHeader)
		case "/u2/100":
			hitsU2_100.Add(1)
			http.NotFound(w, r)
		case "/u2/0":
			hitsU2_0.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(jpegHeader)
		case "/u3/100", "/u3/0":
			hitsU3.Add(1)
			w.Header().Set("Content-Type", "image/png") // spoofed header for HTML login page
			_, _ = w.Write([]byte("<!DOCTYPE html><html><body>Login Required</body></html>"))
		case "/u4/100":
			hitsU4.Add(1)
			time.Sleep(40 * time.Millisecond)
			_, _ = w.Write(pngHeader)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	srv, err := NewMediaServer(env.resolver)
	if err != nil {
		t.Fatalf("NewMediaServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	avatarCacheDir := filepath.Join(t.TempDir(), "avatars")
	srv.SetAvatarCacheDir(avatarCacheDir)
	srv.SetHTTPClient(upstream.Client())

	// 1. Validate RegisterRemoteAvatar rejects unsafe keys & non-HTTP schemes
	for _, badKey := range []string{"", "../evil", "a/b", "u.1", strings.Repeat("a", 65)} {
		if got := srv.RegisterRemoteAvatar(badKey, upstream.URL+"/u1/0"); got != "" {
			t.Fatalf("expected empty URL for invalid key %q, got %q", badKey, got)
		}
	}
	for _, badURL := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "ftp://example.com/a.png"} {
		if got := srv.RegisterRemoteAvatar("u_bad", badURL); got != "" {
			t.Fatalf("expected empty URL for invalid rawURL %q, got %q", badURL, got)
		}
	}

	u1URL := srv.RegisterRemoteAvatar("u_1", upstream.URL+"/u1/0")
	u2URL := srv.RegisterRemoteAvatar("u_2", upstream.URL+"/u2/0")
	u3URL := srv.RegisterRemoteAvatar("u_3", upstream.URL+"/u3/0")
	u4URL := srv.RegisterRemoteAvatar("u_4", upstream.URL+"/u4/0")
	if !strings.HasSuffix(u1URL, "/remote-avatar?k=u_1") || !strings.HasSuffix(u2URL, "/remote-avatar?k=u_2") {
		t.Fatalf("unexpected registered URLs: u1=%q u2=%q", u1URL, u2URL)
	}

	// 2. Security: invalid keys return 400; unregistered key returns 404
	prefixedBase := srv.BaseURL() + srv.routePrefix
	for _, badReq := range []string{
		prefixedBase + "/remote-avatar",
		prefixedBase + "/remote-avatar?k=../etc/passwd",
		prefixedBase + "/remote-avatar?k=sub/a",
		prefixedBase + "/remote-avatar?k=a.img",
	} {
		resp, err := http.Get(badReq)
		if err != nil {
			t.Fatalf("GET %s: %v", badReq, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET %s status = %d, want 400", badReq, resp.StatusCode)
		}
	}
	unregResp, err := http.Get(prefixedBase + "/remote-avatar?k=u_999999")
	if err != nil {
		t.Fatalf("GET unregistered: %v", err)
	}
	_, _ = io.Copy(io.Discard, unregResp.Body)
	unregResp.Body.Close()
	if unregResp.StatusCode != http.StatusNotFound {
		t.Fatalf("unregistered status = %d, want 404", unregResp.StatusCode)
	}

	// 3. First fetch for u_1 -> HTTP 200 image/png + persisted to disk
	r1, err := http.Get(u1URL)
	if err != nil {
		t.Fatalf("GET u1: %v", err)
	}
	b1, _ := io.ReadAll(r1.Body)
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK || r1.Header.Get("Content-Type") != "image/png" || !bytes.Equal(b1, pngHeader) {
		t.Fatalf("u1 first fetch failed: status=%d ct=%q len=%d", r1.StatusCode, r1.Header.Get("Content-Type"), len(b1))
	}
	if hitsU1.Load() != 1 {
		t.Fatalf("hitsU1 = %d, want 1", hitsU1.Load())
	}
	if st, err := os.Stat(filepath.Join(avatarCacheDir, "u_1.img")); err != nil || st.Size() != int64(len(pngHeader)) {
		t.Fatalf("expected u_1.img persisted on disk: err=%v st=%v", err, st)
	}

	// 4. Fallback /100 -> /0 for u_2 -> HTTP 200 image/jpeg + persisted to disk
	r2, err := http.Get(u2URL)
	if err != nil {
		t.Fatalf("GET u2: %v", err)
	}
	b2, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if r2.StatusCode != http.StatusOK || r2.Header.Get("Content-Type") != "image/jpeg" || !bytes.Equal(b2, jpegHeader) {
		t.Fatalf("u2 fallback fetch failed: status=%d ct=%q len=%d", r2.StatusCode, r2.Header.Get("Content-Type"), len(b2))
	}
	if hitsU2_100.Load() != 1 || hitsU2_0.Load() != 1 {
		t.Fatalf("expected /100 then /0 fallback, got hits /100=%d /0=%d", hitsU2_100.Load(), hitsU2_0.Load())
	}

	// 5. HTML error rejection + negative caching for u_3
	r3, err := http.Get(u3URL)
	if err != nil {
		t.Fatalf("GET u3: %v", err)
	}
	_, _ = io.Copy(io.Discard, r3.Body)
	r3.Body.Close()
	if r3.StatusCode != http.StatusNotFound {
		t.Fatalf("u3 HTML response status = %d, want 404", r3.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(avatarCacheDir, "u_3.img")); !os.IsNotExist(err) {
		t.Fatalf("HTML response must not be cached on disk")
	}
	hitsAfterFirstFail := hitsU3.Load()
	r3Again, err := http.Get(u3URL)
	if err != nil {
		t.Fatalf("GET u3 second: %v", err)
	}
	_, _ = io.Copy(io.Discard, r3Again.Body)
	r3Again.Body.Close()
	if r3Again.StatusCode != http.StatusNotFound || hitsU3.Load() != hitsAfterFirstFail {
		t.Fatalf("expected fast negative-cache 404 without upstream retry: status=%d hits=%d->%d", r3Again.StatusCode, hitsAfterFirstFail, hitsU3.Load())
	}

	// 6. Singleflight deduplication for u_4 under concurrency
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(u4URL)
			if err != nil {
				t.Errorf("concurrent GET u4: %v", err)
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" || !bytes.Equal(body, pngHeader) {
				t.Errorf("concurrent u4 unexpected: status=%d ct=%q len=%d", resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
			}
		}()
	}
	wg.Wait()
	if hitsU4.Load() != 1 {
		t.Fatalf("singleflight expected 1 upstream hit for u4, got %d", hitsU4.Load())
	}

	// 7. Shut down upstream completely -> cached avatars STILL serve HTTP 200 straight from local disk!
	upstream.Close()

	for _, tc := range []struct {
		name string
		url  string
		mime string
		want []byte
	}{
		{"u1-offline", u1URL, "image/png", pngHeader},
		{"u2-offline", u2URL, "image/jpeg", jpegHeader},
	} {
		resp, err := http.Get(tc.url)
		if err != nil {
			t.Fatalf("GET %s offline: %v", tc.name, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != tc.mime || !bytes.Equal(body, tc.want) {
			t.Fatalf("%s offline cache failed: status=%d ct=%q len=%d", tc.name, resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
		}
	}
}

func TestResolverAndServerOfflineBundleAirGapped(t *testing.T) {
	tmp := t.TempDir()
	liveRoot := filepath.Join(tmp, "live_container")
	liveFile := filepath.Join(liveRoot, "Cache", "chat", "image", "live.png")
	if err := os.MkdirAll(filepath.Dir(liveFile), 0o755); err != nil {
		t.Fatal(err)
	}
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d}
	wavBytes := []byte{'R', 'I', 'F', 'F', 0x24, 0x00, 0x00, 0x00, 'W', 'A', 'V', 'E', 'f', 'm', 't', ' '}
	silkBytes := []byte("#!SILK_V3_OFFLINE")
	if err := os.WriteFile(liveFile, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Build synthetic offline bundle
	bundleDir := filepath.Join(tmp, "bundle")
	mediaImgRel := "media/aa/aabbccdd.png"
	mediaSilkRel := "media/bb/bbccddee.silk"
	mediaWavRel := "media/cc/ccddeeff.wav"
	avUserRel := "avatars/u_1001.img"
	avGrpRel := "avatars/grp_deadbeef.png"
	avDiskOnlyRel := "avatars/u_2002.img"

	for rel, data := range map[string][]byte{
		mediaImgRel:   pngBytes,
		mediaSilkRel:  silkBytes,
		mediaWavRel:   wavBytes,
		avUserRel:     pngBytes,
		avGrpRel:      pngBytes,
		avDiskOnlyRel: pngBytes,
	} {
		dst := filepath.Join(bundleDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	idxPath := filepath.Join(bundleDir, "db", "offline_media.sqlite")
	if err := os.MkdirAll(filepath.Dir(idxPath), 0o755); err != nil {
		t.Fatal(err)
	}
	idxDB, err := sql.Open("sqlite", "file:"+filepath.ToSlash(idxPath))
	if err != nil {
		t.Fatal(err)
	}
	defer idxDB.Close()
	_, err = idxDB.Exec(`
		CREATE TABLE offline_media (
			msg_lid INTEGER PRIMARY KEY,
			rel_path TEXT NOT NULL,
			wav_rel_path TEXT DEFAULT '',
			md5 TEXT DEFAULT '',
			file_name TEXT DEFAULT '',
			file_size INTEGER DEFAULT 0,
			mime TEXT DEFAULT '',
			is_poster_only INTEGER DEFAULT 0
		);
		CREATE INDEX idx_offline_media_md5 ON offline_media(md5);
		CREATE TABLE offline_avatars (
			avatar_key TEXT PRIMARY KEY,
			rel_path TEXT NOT NULL
		);
		INSERT INTO offline_media VALUES
			(100, 'media/aa/aabbccdd.png', '', '11111111111111111111111111111111', 'pic.png', 12, 'image/png', 0),
			(101, 'media/bb/bbccddee.silk', 'media/cc/ccddeeff.wav', '22222222222222222222222222222222', 'v.silk', 17, 'audio/silk', 0);
		INSERT INTO offline_avatars VALUES
			('u_1001', 'avatars/u_1001.img'),
			('grp_deadbeef', 'avatars/grp_deadbeef.png');
	`)
	if err != nil {
		t.Fatal(err)
	}

	resolver := NewResolver(ResolverConfig{ContainerRoot: liveRoot, CacheDir: filepath.Join(liveRoot, "Cache")})
	srv, err := NewMediaServer(resolver)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Register an upstream avatar server BEFORE switching to offline mode; verify ZERO hits once offline!
	var upstreamHits int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pngBytes)
	}))
	defer upstream.Close()
	srv.SetHTTPClient(upstream.Client())
	_ = srv.RegisterRemoteAvatar("u_9999", upstream.URL+"/9999/0")

	// Switch to offline bundle mode.
	resolver.SetOfflineBundle(bundleDir, idxDB)
	srv.SetOfflineMode(true, filepath.Join(bundleDir, "avatars"))

	if !resolver.IsOffline() || resolver.OfflineBundleDir() != bundleDir {
		t.Fatalf("expected offline bundle %q", bundleDir)
	}
	// Live file MUST be rejected when confined to offline bundle!
	if _, err := resolver.ValidateAllowedPath(liveFile); err == nil {
		t.Fatal("expected ValidateAllowedPath to reject live container file in offline mode")
	}
	// Offline media MUST NOT fall through to live meta.LocalPaths!
	if res := resolver.ResolveMessageMedia(999, &protobuf.MediaMeta{LocalPaths: []string{liveFile}}); res.Exists {
		t.Fatalf("offline ResolveMessageMedia leaked live file: %+v", res)
	}
	// Resolve by msg_lid + companion WAV
	silkRes := resolver.ResolveMessageMedia(101, &protobuf.MediaMeta{})
	if !silkRes.Exists || silkRes.MimeType != "audio/silk" || silkRes.AudioWavPath == "" {
		t.Fatalf("unexpected offline silk resolution: %+v", silkRes)
	}
	// Resolve by MD5 fallback (e.g. forward item with lid=0)
	md5Res := resolver.ResolveMessageMedia(0, &protobuf.MediaMeta{MD5: "11111111111111111111111111111111"})
	if !md5Res.Exists || md5Res.MimeType != "image/png" {
		t.Fatalf("unexpected offline md5 resolution: %+v", md5Res)
	}
	// MediaTokenURL serves offline file over HTTP 200
	tokURL, err := srv.MediaTokenURL(md5Res.LocalPath)
	if err != nil {
		t.Fatalf("MediaTokenURL offline: %v", err)
	}
	resp, err := http.Get(tokURL)
	if err != nil {
		t.Fatalf("GET offline media: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, pngBytes) {
		t.Fatalf("offline media GET failed: status=%d len=%d", resp.StatusCode, len(body))
	}

	// Offline avatars: DB hit, group PNG hit, disk fallback hit, and missing key returns "" + HTTP 404 with ZERO upstream hits!
	for _, k := range []string{"u_1001", "grp_deadbeef", "u_2002"} {
		avURL := srv.OfflineAvatarURL(k)
		if avURL == "" {
			t.Fatalf("expected OfflineAvatarURL for %q", k)
		}
		r, err := http.Get(avURL)
		if err != nil {
			t.Fatalf("GET offline avatar %q: %v", k, err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK || !bytes.Equal(b, pngBytes) {
			t.Fatalf("offline avatar %q failed: status=%d len=%d", k, r.StatusCode, len(b))
		}
	}
	if u := srv.OfflineAvatarURL("u_9999"); u != "" {
		t.Fatalf("expected empty OfflineAvatarURL for missing key u_9999, got %q", u)
	}
	r404, err := http.Get(srv.BaseURL() + srv.routePrefix + "/remote-avatar?k=u_9999")
	if err != nil {
		t.Fatalf("GET missing offline avatar: %v", err)
	}
	r404.Body.Close()
	if r404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing offline avatar, got %d", r404.StatusCode)
	}
	if upstreamHits != 0 {
		t.Fatalf("expected ZERO upstream HTTP requests in offline mode, got %d", upstreamHits)
	}

	// ClearOfflineBundle restores live mode cleanly.
	resolver.ClearOfflineBundle()
	srv.SetOfflineMode(false, "")
	if resolver.IsOffline() || resolver.OfflineBundleDir() != "" {
		t.Fatal("expected live mode after ClearOfflineBundle")
	}
	if _, err := resolver.ValidateAllowedPath(liveFile); err != nil {
		t.Fatalf("expected live file valid after ClearOfflineBundle: %v", err)
	}
}

func TestMediaServerCORSSecFetchSiteAndActiveContent(t *testing.T) {
	t.Setenv("MYGO_DEV", "")
	env := setupTestEnv(t)

	imgPath := filepath.Join(env.cacheDir, "chat", "image", "202601", "ok.png")
	htmlPath := filepath.Join(env.cacheDir, "chat", "file", "202601", "payload.html")
	svgPath := filepath.Join(env.cacheDir, "chat", "file", "202601", "vector.svg")
	writeFile(t, imgPath, pngHeader)
	writeFile(t, htmlPath, []byte("<!DOCTYPE html><html><body><script>alert(1)</script></body></html>"))
	writeFile(t, svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))

	srv, err := NewMediaServer(env.resolver)
	if err != nil {
		t.Fatalf("NewMediaServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	imgURL, err := srv.MediaTokenURL(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	htmlURL, err := srv.MediaTokenURL(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	svgURL, err := srv.MediaTokenURL(svgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Allowed origins (including with Sec-Fetch-Site: cross-site, which WKWebView/WebView2 send for mygo://localhost & localhost -> 127.0.0.1)
	for _, origin := range []string{
		"mygo://localhost",
		"http://mygo.localhost",
		"http://localhost:5179",
		"http://127.0.0.1:5179",
	} {
		req, _ := http.NewRequest(http.MethodGet, imgURL, nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET with origin %s: %v", origin, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("origin %s: status = %d, want 200", origin, resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != origin {
			t.Fatalf("origin %s: ACAO = %q, want %q", origin, got, origin)
		}
	}

	// Plain <img> from mygo://localhost or localhost:5179 sends Sec-Fetch-Site: cross-site with no Origin -> 200 OK
	for _, ref := range []string{"", "mygo://localhost/", "http://localhost:5179/"} {
		req, _ := http.NewRequest(http.MethodGet, imgURL, nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		if ref != "" {
			req.Header.Set("Referer", ref)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET cross-site img ref=%q: %v", ref, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("cross-site img ref=%q: status = %d, want 200", ref, resp.StatusCode)
		}
	}

	// Disallowed origins & disallowed Referer -> 403 Forbidden
	for _, tc := range []struct {
		name         string
		origin       string
		referer      string
		secFetchSite string
	}{
		{"evil-origin", "https://evil.com", "", ""},
		{"arbitrary-localhost-port", "http://localhost:9999", "", ""},
		{"arbitrary-127-port", "http://127.0.0.1:9999", "", ""},
		{"evil-referer-img", "", "https://evil.com/page.html", "cross-site"},
		{"arbitrary-localhost-referer", "", "http://localhost:9999/app", "cross-site"},
	} {
		req, _ := http.NewRequest(http.MethodGet, imgURL, nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.referer != "" {
			req.Header.Set("Referer", tc.referer)
		}
		if tc.secFetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.name, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: status = %d, want 403", tc.name, resp.StatusCode)
		}
	}

	// MYGO_DEV=1 allows localhost:<port> but still rejects spoofed subdomains/evil origins
	t.Setenv("MYGO_DEV", "1")
	devReq, _ := http.NewRequest(http.MethodGet, imgURL, nil)
	devReq.Header.Set("Origin", "http://localhost:9999")
	devResp, err := http.DefaultClient.Do(devReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, devResp.Body)
	devResp.Body.Close()
	if devResp.StatusCode != http.StatusOK || devResp.Header.Get("Access-Control-Allow-Origin") != "http://localhost:9999" {
		t.Fatalf("MYGO_DEV localhost:9999 status=%d acao=%q", devResp.StatusCode, devResp.Header.Get("Access-Control-Allow-Origin"))
	}
	spoofReq, _ := http.NewRequest(http.MethodGet, imgURL, nil)
	spoofReq.Header.Set("Origin", "http://localhost:9999.evil.com")
	spoofResp, err := http.DefaultClient.Do(spoofReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, spoofResp.Body)
	spoofResp.Body.Close()
	if spoofResp.StatusCode != http.StatusForbidden {
		t.Fatalf("spoofed localhost origin status = %d, want 403", spoofResp.StatusCode)
	}

	// HTML and SVG active content MUST set Content-Security-Policy: sandbox and Content-Disposition: attachment
	for _, tc := range []struct {
		name string
		url  string
	}{
		{"html", htmlURL},
		{"svg", svgURL},
	} {
		resp, err := http.Get(tc.url)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.name, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", tc.name, resp.StatusCode)
		}
		if csp := resp.Header.Get("Content-Security-Policy"); csp != "sandbox" {
			t.Fatalf("%s CSP = %q, want sandbox", tc.name, csp)
		}
		if cd := resp.Header.Get("Content-Disposition"); cd != "attachment" {
			t.Fatalf("%s Content-Disposition = %q, want attachment", tc.name, cd)
		}
	}
}

func TestOfflineAvatarSymlinkEscapeBlocked(t *testing.T) {
	env := setupTestEnv(t)
	offlineAvDir := filepath.Join(t.TempDir(), "offline-avatars")
	if err := os.MkdirAll(offlineAvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideSecret := filepath.Join(env.outsideDir, "secret.img")
	writeFile(t, outsideSecret, pngHeader)

	escapeLink := filepath.Join(offlineAvDir, "u_escape.img")
	if err := os.Symlink(outsideSecret, escapeLink); err != nil {
		t.Fatal(err)
	}
	legitFile := filepath.Join(offlineAvDir, "u_legit.img")
	writeFile(t, legitFile, pngHeader)

	srv, err := NewMediaServer(env.resolver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.SetOfflineMode(true, offlineAvDir)

	if u := srv.OfflineAvatarURL("u_escape"); u != "" {
		t.Fatalf("expected empty OfflineAvatarURL for symlink escape, got %q", u)
	}
	resp, err := http.Get(srv.BaseURL() + srv.routePrefix + "/remote-avatar?k=u_escape")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for escaping offline avatar symlink, got %d", resp.StatusCode)
	}

	legitURL := srv.OfflineAvatarURL("u_legit")
	if legitURL == "" {
		t.Fatal("expected valid OfflineAvatarURL for legitimate offline avatar")
	}
	lResp, err := http.Get(legitURL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, lResp.Body)
	lResp.Body.Close()
	if lResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for legitimate offline avatar, got %d", lResp.StatusCode)
	}
}

func TestDefaultAvatarHTTPClientBlocksSSRF(t *testing.T) {
	client := defaultAvatarHTTPClient()

	// Ensure TLS certificate verification is NOT disabled.
	if tr, ok := client.Transport.(*http.Transport); !ok || (tr.TLSClientConfig != nil && tr.TLSClientConfig.InsecureSkipVerify) {
		t.Fatalf("defaultAvatarHTTPClient must not set InsecureSkipVerify")
	}

	// Verify CheckRedirect enforces max 5 hops, http/https only, and blocks private/loopback IP literals.
	reqOK, _ := http.NewRequest(http.MethodGet, "https://example.com/a.png", nil)
	if err := client.CheckRedirect(reqOK, make([]*http.Request, 5)); err != nil {
		t.Fatalf("expected 5th redirect hop to be allowed, got: %v", err)
	}
	if err := client.CheckRedirect(reqOK, make([]*http.Request, 6)); err == nil {
		t.Fatal("expected >5 redirect hops to be rejected")
	}
	for _, badRedirect := range []string{
		"file:///etc/passwd",
		"http://127.0.0.1/secret",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/internal",
		"http://[::1]/secret",
	} {
		r, _ := http.NewRequest(http.MethodGet, badRedirect, nil)
		if err := client.CheckRedirect(r, make([]*http.Request, 1)); err == nil {
			t.Fatalf("expected CheckRedirect to reject %s", badRedirect)
		}
	}

	// Spin up a real loopback HTTP server to verify defaultAvatarHTTPClient refuses to connect to 127.0.0.1.
	var loopbackHits atomic.Int32
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loopbackHits.Add(1)
		_, _ = w.Write(pngHeader)
	}))
	defer localSrv.Close()

	for _, blockedURL := range []string{
		localSrv.URL + "/avatar.png",
		"http://127.0.0.1:80/secret",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:80/secret",
		"http://10.0.0.1/internal",
		"http://[fc00::1]/ula",
		"http://[fe80::1]/link-local",
		"http://localhost/local",
	} {
		resp, err := client.Get(blockedURL)
		if err == nil {
			resp.Body.Close()
			t.Fatalf("expected SSRF block for %s, but request succeeded with status %d", blockedURL, resp.StatusCode)
		}
	}
	if loopbackHits.Load() != 0 {
		t.Fatalf("expected 0 hits on loopback server, got %d", loopbackHits.Load())
	}
}

func TestRemoteAvatarEvictsStaleCacheOnURLChange(t *testing.T) {
	env := setupTestEnv(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/100":
			_, _ = w.Write(pngHeader)
		case "/v2/100":
			_, _ = w.Write(jpegHeader)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	srv, err := NewMediaServer(env.resolver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	cacheDir := filepath.Join(t.TempDir(), "avatars")
	srv.SetAvatarCacheDir(cacheDir)
	srv.SetHTTPClient(upstream.Client())

	u1 := srv.RegisterRemoteAvatar("u_swap", upstream.URL+"/v1/0")
	r1, err := http.Get(u1)
	if err != nil {
		t.Fatal(err)
	}
	b1, _ := io.ReadAll(r1.Body)
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK || !bytes.Equal(b1, pngHeader) {
		t.Fatalf("initial fetch failed: status=%d len=%d", r1.StatusCode, len(b1))
	}

	// Updating URL for same key must delete stale disk cache file and fetch v2.
	u2 := srv.RegisterRemoteAvatar("u_swap", upstream.URL+"/v2/0")
	if _, err := os.Stat(filepath.Join(cacheDir, "u_swap.img")); !os.IsNotExist(err) {
		t.Fatalf("expected stale u_swap.img to be removed on URL change, stat err=%v", err)
	}
	r2, err := http.Get(u2)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if r2.StatusCode != http.StatusOK || !bytes.Equal(b2, jpegHeader) {
		t.Fatalf("updated fetch failed: status=%d len=%d", r2.StatusCode, len(b2))
	}
}

func TestInspectZipCapsReturnedEntriesAt5000(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "many.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	const total = 5050
	for i := 0; i < total; i++ {
		w, err := zw.Create(fmt.Sprintf("f_%05d.txt", i))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("ab"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	listing, err := InspectZip(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != maxZipEntries {
		t.Fatalf("Entries len = %d, want %d", len(listing.Entries), maxZipEntries)
	}
	if listing.TotalFiles != total {
		t.Fatalf("TotalFiles = %d, want %d", listing.TotalFiles, total)
	}
	if listing.TotalSize != uint64(total*2) {
		t.Fatalf("TotalSize = %d, want %d", listing.TotalSize, total*2)
	}
}

func TestResolverWindowsBackslashDriveRelativeAndOfflineMultiAttachment(t *testing.T) {
	env := setupTestEnv(t)

	// ValidateRelativePath rejects Windows drive-relative paths.
	if _, err := env.resolver.ValidateRelativePath("C:foo/bar.png"); err == nil {
		t.Fatal("expected ValidateRelativePath to reject drive-relative path C:foo/bar.png")
	}

	// resolveCandidatePath handles relative paths with Windows backslashes.
	imgRel := filepath.Join("Profiles", "TESTPROFILE", "Cache", "chat", "image", "202601", "win_rel.png")
	imgAbs := filepath.Join(env.wecomRoot, imgRel)
	writeFile(t, imgAbs, pngHeader)
	res := env.resolver.ResolveMessageMedia(0, &protobuf.MediaMeta{
		LocalPaths: []string{`.\Profiles\TESTPROFILE\Cache\chat\image\202601\win_rel.png`},
	})
	if !res.Exists || res.MimeType != "image/png" {
		t.Fatalf("expected backslash relative path to resolve, got %+v", res)
	}

	// Offline multi-attachment (ct=123): mismatched MD5 on msg_lid falls back to queryByMD5,
	// and when the secondary MD5 is absent, does NOT return the mismatched primary attachment.
	bundleDir := filepath.Join(t.TempDir(), "bundle")
	primaryPath := filepath.Join(bundleDir, "media", "p1.png")
	secondaryPath := filepath.Join(bundleDir, "media", "p2.jpg")
	writeFile(t, primaryPath, pngHeader)
	writeFile(t, secondaryPath, jpegHeader)

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE offline_media (
			msg_lid INTEGER PRIMARY KEY,
			rel_path TEXT NOT NULL,
			wav_rel_path TEXT DEFAULT '',
			md5 TEXT DEFAULT '',
			file_name TEXT DEFAULT '',
			file_size INTEGER DEFAULT 0,
			mime TEXT DEFAULT '',
			is_poster_only INTEGER DEFAULT 0
		);
		INSERT INTO offline_media VALUES
			(500, 'media/p1.png', '', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 'p1.png', 16, 'image/png', 0),
			(-1,  'media/p2.jpg', '', 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', 'p2.jpg', 12, 'image/jpeg', 0);
	`)
	if err != nil {
		t.Fatal(err)
	}

	env.resolver.SetOfflineBundle(bundleDir, db)
	defer env.resolver.ClearOfflineBundle()

	sec := env.resolver.ResolveMessageMedia(500, &protobuf.MediaMeta{MD5: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"})
	if !sec.Exists || sec.MimeType != "image/jpeg" {
		t.Fatalf("expected secondary MD5 match (image/jpeg), got %+v", sec)
	}
	missing := env.resolver.ResolveMessageMedia(500, &protobuf.MediaMeta{MD5: "cccccccccccccccccccccccccccccccc"})
	if missing.Exists {
		t.Fatalf("expected missing secondary MD5 not to return primary attachment, got %+v", missing)
	}
}
