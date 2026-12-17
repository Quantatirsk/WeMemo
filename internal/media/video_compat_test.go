package media

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMediaCompatRejectsPosterImage(t *testing.T) {
	root := t.TempDir()
	cacheDir := filepath.Join(root, "Cache")
	videoDir := filepath.Join(cacheDir, "chat", "video", "202602")
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate WeCom storing a JPEG thumbnail under a .MOV filename.
	fakeMov := filepath.Join(videoDir, "poster_only.MOV")
	jpegBytes := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01, 0x00, 0xff, 0xd9}
	if err := os.WriteFile(fakeMov, jpegBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	res := NewResolver(ResolverConfig{ContainerRoot: root, CacheDir: cacheDir})
	srv, err := NewMediaServer(res)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.SetVideoCacheDir(filepath.Join(t.TempDir(), "vcache"))

	u, err := srv.MediaTokenURL(fakeMov)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.Get(u + "&compat=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 Unsupported Media Type for poster-only .MOV, got %d", resp.StatusCode)
	}
}

func TestMediaCompatTranscodesNonWebKitVideoAndCaches(t *testing.T) {
	ffmpegPath := findToolBinary("ffmpeg")
	if ffmpegPath == "" {
		t.Skip("ffmpeg not installed; skipping transcode integration test")
	}

	root := t.TempDir()
	cacheDir := filepath.Join(root, "Cache")
	fileDir := filepath.Join(cacheDir, "chat", "file", "202604")
	if err := os.MkdirAll(fileDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Generate a 1-second odd-dimension (160x121) AVI with mpeg4 video + mp2 audio
	// (container + codecs WKWebView cannot natively play).
	aviPath := filepath.Join(fileDir, "legacy_clip.avi")
	gen := exec.Command(
		ffmpegPath,
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=1:size=160x121:rate=15",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-c:v", "mpeg4", "-c:a", "mp2",
		aviPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("unable to synthesize test avi with ffmpeg: %v (%s)", err, string(out))
	}

	res := NewResolver(ResolverConfig{ContainerRoot: root, CacheDir: cacheDir})
	srv, err := NewMediaServer(res)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	vCache := filepath.Join(t.TempDir(), "video-cache")
	srv.SetVideoCacheDir(vCache)

	u, err := srv.MediaTokenURL(aviPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. First request triggers on-demand transcode to H.264/AAC faststart MP4.
	resp, err := http.Get(u + "&compat=1")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from compat endpoint, got %d: %s", resp.StatusCode, buf.String())
	}
	if ct := resp.Header.Get("Content-Type"); ct != "video/mp4" {
		t.Fatalf("Content-Type = %q, want video/mp4", ct)
	}
	if buf.Len() < 12 || !bytes.Equal(buf.Bytes()[4:8], []byte("ftyp")) {
		t.Fatalf("transcoded response is not a valid MP4 (len=%d)", buf.Len())
	}

	// 2. Verify persistent disk cache file was created and is H.264 yuv420p.
	entries, err := os.ReadDir(vCache)
	if err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".mp4") {
		t.Fatalf("expected 1 cached .mp4 in %s, got %v (err=%v)", vCache, entries, err)
	}
	if ffprobePath := findToolBinary("ffprobe"); ffprobePath != "" {
		out, err := exec.Command(
			ffprobePath,
			"-v", "error",
			"-show_entries", "stream=codec_type,codec_name,pix_fmt,height",
			"-of", "compact=p=0:nk=1",
			filepath.Join(vCache, entries[0].Name()),
		).Output()
		if err != nil {
			t.Fatalf("ffprobe transcoded mp4: %v", err)
		}
		probeStr := string(out)
		if !strings.Contains(probeStr, "h264") || !strings.Contains(probeStr, "yuv420p") || !strings.Contains(probeStr, "aac") {
			t.Fatalf("expected h264 + yuv420p + aac in transcoded mp4, got: %s", probeStr)
		}
	}

	// 3. Second request with HTTP Range header serves 206 Partial Content from disk cache and updates mtime (LRU).
	cachedPath := filepath.Join(vCache, entries[0].Name())
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(cachedPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, u+"&compat=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=0-1023")
	rangeResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rangeResp.Body.Close()
	if rangeResp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content on ranged compat request, got %d", rangeResp.StatusCode)
	}
	if cr := rangeResp.Header.Get("Content-Range"); !strings.HasPrefix(cr, "bytes 0-1023/") {
		t.Fatalf("unexpected Content-Range %q", cr)
	}
	if st, err := os.Stat(cachedPath); err != nil || !st.ModTime().After(oldTime.Add(time.Hour)) {
		t.Fatalf("expected cache hit to refresh mtime for LRU; err=%v modTime=%v", err, st.ModTime())
	}
}

func TestMediaCompatZeroByteReturns422(t *testing.T) {
	root := t.TempDir()
	cacheDir := filepath.Join(root, "Cache")
	videoDir := filepath.Join(cacheDir, "chat", "video", "202602")
	if err := os.MkdirAll(videoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	emptyVid := filepath.Join(videoDir, "empty.mp4")
	if err := os.WriteFile(emptyVid, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	res := NewResolver(ResolverConfig{ContainerRoot: root, CacheDir: cacheDir})
	srv, err := NewMediaServer(res)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.SetVideoCacheDir(filepath.Join(t.TempDir(), "vcache"))

	u, err := srv.MediaTokenURL(emptyVid)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.Get(u + "&compat=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 Unprocessable Entity for 0-byte video, got %d", resp.StatusCode)
	}
}

func TestPruneVideoCacheKeepsKeepPathAndCleansStaleTmp(t *testing.T) {
	cacheDir := t.TempDir()

	// Create old cached video, keepPath exceeding maxBytes, stale .tmp (>1h old), and fresh .tmp.
	oldFile := filepath.Join(cacheDir, "old.mp4")
	keepFile := filepath.Join(cacheDir, "keep.mp4")
	staleTmp := filepath.Join(cacheDir, ".tmp-abc-123.mp4")
	freshTmp := filepath.Join(cacheDir, ".tmp-def-456.mp4")

	if err := os.WriteFile(oldFile, bytes.Repeat([]byte("A"), 500), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keepFile, bytes.Repeat([]byte("B"), 2000), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staleTmp, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freshTmp, []byte("fresh"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Make keepFile OLDEST and larger than maxBytes (1000) to prove it is STILL preserved!
	now := time.Now()
	if err := os.Chtimes(keepFile, now.Add(-3*time.Hour), now.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(oldFile, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(staleTmp, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}

	pruneVideoCache(cacheDir, 1000, keepFile)

	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("keepPath must never be deleted even when > maxBytes: %v", err)
	}
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expected old cached file to be pruned, stat err=%v", err)
	}
	if _, err := os.Stat(staleTmp); !os.IsNotExist(err) {
		t.Fatalf("expected stale .tmp-* file older than 1h to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(freshTmp); err != nil {
		t.Fatalf("expected fresh .tmp-* file to be kept: %v", err)
	}
}
