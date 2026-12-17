package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxVideoCacheBytes int64 = 1 << 30 // 1 GiB persistent video transcode cache budget
	transcodeTimeout         = 3 * time.Minute
	staleVideoTmpAge         = time.Hour
)

var videoPruneMu sync.Mutex

type videoFlight struct {
	done      chan struct{}
	cachePath string
	err       error
}

// SetVideoCacheDir configures the local disk directory for persistent WebView-compatible
// H.264/AAC MP4 transcode outputs.
func (s *MediaServer) SetVideoCacheDir(dir string) {
	s.videoMu.Lock()
	s.videoCacheDir = cleanAbs(dir)
	s.videoMu.Unlock()
}

func (s *MediaServer) getVideoCacheDir() string {
	s.videoMu.RLock()
	dir := s.videoCacheDir
	s.videoMu.RUnlock()
	if dir != "" {
		return dir
	}
	return filepath.Join(os.TempDir(), "wememo-video-cache")
}

// handleMediaCompat serves a WebView-compatible H.264 (yuv420p) + AAC faststart MP4
// version of absPath, transcoding or remuxing on demand with persistent disk caching
// and per-file singleflight deduplication.
func (s *MediaServer) handleMediaCompat(w http.ResponseWriter, r *http.Request, absPath string) {
	st, err := os.Stat(absPath)
	if err != nil {
		writePathError(w, err)
		return
	}
	if st.IsDir() || !st.Mode().IsRegular() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if st.Size() == 0 {
		http.Error(w, "empty video file", http.StatusUnprocessableEntity)
		return
	}

	// Refuse to transcode image posters masquerading as .MOV/.MP4 video files.
	hdr := readFileHead(absPath, 32)
	sniffed := SniffBytesMime(hdr, "")
	if strings.HasPrefix(sniffed, "image/") {
		http.Error(w, "poster image only; original video is not cached locally", http.StatusUnsupportedMediaType)
		return
	}

	cacheDir := s.getVideoCacheDir()
	keyHash := sha256.Sum256([]byte(fmt.Sprintf("v1|%s|%d|%d", absPath, st.Size(), st.ModTime().UnixNano())))
	key := hex.EncodeToString(keyHash[:12])
	dstPath := filepath.Join(cacheDir, key+".mp4")

	// Fast path: persistent cache hit.
	if cst, cerr := os.Stat(dstPath); cerr == nil && cst.Mode().IsRegular() && cst.Size() > 0 {
		now := time.Now()
		_ = os.Chtimes(dstPath, now, now)
		serveMP4File(w, r, dstPath)
		return
	}

	// Singleflight deduplication across concurrent Range probes from WKWebView / AVFoundation.
	s.videoFlightMu.Lock()
	fl, joined := s.videoFlights[key]
	if !joined {
		fl = &videoFlight{done: make(chan struct{})}
		s.videoFlights[key] = fl
	}
	s.videoFlightMu.Unlock()

	if !joined {
		go s.runVideoTranscode(key, absPath, cacheDir, dstPath, fl)
	}

	select {
	case <-fl.done:
	case <-r.Context().Done():
		return
	case <-s.ctx.Done():
		return
	}

	if fl.err != nil || fl.cachePath == "" {
		http.Error(w, "video transcode failed: "+errString(fl.err), http.StatusUnprocessableEntity)
		return
	}
	serveMP4File(w, r, fl.cachePath)
}

func errString(err error) string {
	if err == nil {
		return "unknown error"
	}
	return err.Error()
}

func serveMP4File(w http.ResponseWriter, r *http.Request, path string) {
	preSt, err := os.Stat(path)
	if err != nil {
		writePathError(w, err)
		return
	}
	if !preSt.Mode().IsRegular() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writePathError(w, err)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}

func (s *MediaServer) runVideoTranscode(key, srcPath, cacheDir, dstPath string, fl *videoFlight) {
	defer func() {
		s.videoFlightMu.Lock()
		delete(s.videoFlights, key)
		s.videoFlightMu.Unlock()
		close(fl.done)
	}()

	// Re-check disk cache in case another flight finished just before acquiring semaphore.
	if cst, cerr := os.Stat(dstPath); cerr == nil && cst.Mode().IsRegular() && cst.Size() > 0 {
		now := time.Now()
		_ = os.Chtimes(dstPath, now, now)
		fl.cachePath = dstPath
		return
	}

	select {
	case s.videoSem <- struct{}{}:
		defer func() { <-s.videoSem }()
	case <-s.ctx.Done():
		fl.err = s.ctx.Err()
		return
	}

	if cst, cerr := os.Stat(dstPath); cerr == nil && cst.Mode().IsRegular() && cst.Size() > 0 {
		now := time.Now()
		_ = os.Chtimes(dstPath, now, now)
		fl.cachePath = dstPath
		return
	}

	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		fl.err = err
		return
	}

	tmpFile, err := os.CreateTemp(cacheDir, ".tmp-"+key+"-*.mp4")
	if err != nil {
		fl.err = err
		return
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer func() { _ = os.Remove(tmpPath) }()

	parentCtx := s.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, transcodeTimeout)
	defer cancel()

	if err := transcodeToCompatMP4(ctx, srcPath, tmpPath); err != nil {
		fl.err = err
		return
	}

	if tst, err := os.Stat(tmpPath); err != nil || tst.Size() == 0 {
		fl.err = errors.New("transcoded output is empty")
		return
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, dstPath); err != nil {
		fl.err = err
		return
	}

	fl.cachePath = dstPath
	go pruneVideoCache(cacheDir, maxVideoCacheBytes, dstPath)
}

// findToolBinary locates a CLI binary in PATH and common package-manager directories
// (macOS GUI .app bundles launched from Finder inherit a minimal PATH without Homebrew).
func findToolBinary(name string) string {
	if p, err := exec.LookPath(name); err == nil && p != "" {
		return p
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/opt/homebrew/bin/" + name,
			"/usr/local/bin/" + name,
			"/opt/local/bin/" + name,
			"/usr/bin/" + name,
		}
	case "linux":
		candidates = []string{
			"/usr/bin/" + name,
			"/usr/local/bin/" + name,
			"/snap/bin/" + name,
		}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func probeNeedsTranscode(ctx context.Context, ffprobePath, srcPath string) (canFastRemux bool) {
	if ffprobePath == "" {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(
		probeCtx,
		ffprobePath,
		"-v", "error",
		"-show_entries", "stream=codec_type,codec_name,pix_fmt",
		"-of", "compact=p=0:nk=1",
		"-protocol_whitelist", "file",
		"-i", srcPath,
	).Output()
	if err != nil {
		return false
	}

	hasCompatVideo := false
	audioCompat := true
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Split(strings.TrimSpace(line), "|")
		if len(parts) < 2 {
			continue
		}
		// compact output field order follows ffprobe's canonical stream field order:
		// codec_name, codec_type, pix_fmt (for video) or codec_name, codec_type (for audio).
		var codecName, codecType, pixFmt string
		for _, tok := range parts {
			switch tok {
			case "video", "audio", "subtitle", "data":
				codecType = tok
			default:
				if codecName == "" {
					codecName = tok
				} else if pixFmt == "" {
					pixFmt = tok
				}
			}
		}
		switch codecType {
		case "video":
			if codecName == "h264" && pixFmt == "yuv420p" {
				hasCompatVideo = true
			} else {
				return false
			}
		case "audio":
			if codecName != "aac" && codecName != "mp3" {
				audioCompat = false
			}
		}
	}
	return hasCompatVideo && audioCompat
}

func transcodeToCompatMP4(ctx context.Context, srcPath, dstPath string) error {
	ffmpegPath := findToolBinary("ffmpeg")
	if ffmpegPath != "" {
		ffprobePath := findToolBinary("ffprobe")
		if probeNeedsTranscode(ctx, ffprobePath, srcPath) {
			// Already H.264 yuv420p + AAC/MP3 (e.g. MKV/MOV/non-faststart MP4): lossless instant remux.
			args := []string{
				"-y", "-hide_banner", "-loglevel", "error",
				"-protocol_whitelist", "file",
				"-i", srcPath,
				"-map", "0:v:0", "-map", "0:a:0?",
				"-sn", "-dn",
				"-c", "copy",
				"-movflags", "+faststart",
				dstPath,
			}
			if err := exec.CommandContext(ctx, ffmpegPath, args...).Run(); err == nil {
				if st, serr := os.Stat(dstPath); serr == nil && st.Size() > 0 {
					return nil
				}
			}
			_ = os.Remove(dstPath)
		}

		// Ensure even dimensions for yuv420p compatibility (screen recordings frequently have odd height/width).
		vf := "scale=trunc(iw/2)*2:trunc(ih/2)*2"

		// On macOS, try Apple VideoToolbox hardware H.264 encoder first for blazing-fast transcoding.
		if runtime.GOOS == "darwin" {
			hwArgs := []string{
				"-y", "-hide_banner", "-loglevel", "error",
				"-protocol_whitelist", "file",
				"-i", srcPath,
				"-map", "0:v:0", "-map", "0:a:0?",
				"-sn", "-dn",
				"-vf", vf,
				"-c:v", "h264_videotoolbox", "-b:v", "4M", "-pix_fmt", "yuv420p",
				"-c:a", "aac", "-b:a", "128k", "-ac", "2",
				"-movflags", "+faststart",
				dstPath,
			}
			if err := exec.CommandContext(ctx, ffmpegPath, hwArgs...).Run(); err == nil {
				if st, serr := os.Stat(dstPath); serr == nil && st.Size() > 0 {
					return nil
				}
			}
			_ = os.Remove(dstPath)
		}

		// Universal software H.264 (Main profile, yuv420p) + AAC faststart MP4.
		swArgs := []string{
			"-y", "-hide_banner", "-loglevel", "error",
			"-protocol_whitelist", "file",
			"-i", srcPath,
			"-map", "0:v:0", "-map", "0:a:0?",
			"-sn", "-dn",
			"-vf", vf,
			"-c:v", "libx264", "-preset", "veryfast", "-crf", "23",
			"-profile:v", "main", "-level", "4.0", "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-b:a", "128k", "-ac", "2",
			"-movflags", "+faststart",
			dstPath,
		}
		if out, err := exec.CommandContext(ctx, ffmpegPath, swArgs...).CombinedOutput(); err == nil {
			if st, serr := os.Stat(dstPath); serr == nil && st.Size() > 0 {
				return nil
			}
		} else if runtime.GOOS != "darwin" {
			return fmt.Errorf("ffmpeg: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		_ = os.Remove(dstPath)
	}

	// macOS built-in AVFoundation hardware converter fallback (requires zero third-party installs).
	if runtime.GOOS == "darwin" {
		if avc := findToolBinary("avconvert"); avc != "" {
			args := []string{
				"--source", srcPath,
				"--output", dstPath,
				"--preset", "PresetHighestQuality",
				"--replace",
			}
			if out, err := exec.CommandContext(ctx, avc, args...).CombinedOutput(); err == nil {
				if st, serr := os.Stat(dstPath); serr == nil && st.Size() > 0 {
					return nil
				}
			} else {
				return fmt.Errorf("avconvert: %v (%s)", err, strings.TrimSpace(string(out)))
			}
		}
	}

	return errors.New("no compatible video transcoder available")
}

func pruneVideoCache(cacheDir string, maxBytes int64, keepPath string) {
	videoPruneMu.Lock()
	defer videoPruneMu.Unlock()

	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	cleanKeep := ""
	if keepPath != "" {
		cleanKeep = filepath.Clean(keepPath)
	}
	now := time.Now()

	type cacheFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []cacheFile
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		fullPath := filepath.Clean(filepath.Join(cacheDir, e.Name()))
		info, err := e.Info()
		if err != nil {
			continue
		}
		if strings.HasPrefix(e.Name(), ".tmp-") {
			if now.Sub(info.ModTime()) > staleVideoTmpAge {
				_ = os.Remove(fullPath)
			}
			continue
		}
		files = append(files, cacheFile{
			path:    fullPath,
			size:    info.Size(),
			modTime: info.ModTime(),
		})
		total += info.Size()
	}
	if total <= maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.Before(files[j].modTime)
	})
	for _, f := range files {
		if total <= maxBytes*3/4 {
			break
		}
		if cleanKeep != "" && f.path == cleanKeep {
			continue
		}
		if err := os.Remove(f.path); err == nil {
			total -= f.size
		}
	}
}
