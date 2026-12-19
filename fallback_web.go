package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"wememo/internal/crypto"
	"wememo/internal/openexport"
	"wememo/internal/platform"
	"wememo/internal/session"
)

type fallbackStatusResp struct {
	AppName        string              `json:"appName"`
	AppNameEn      string              `json:"appNameEn"`
	AppVersion     string              `json:"appVersion"`
	Platform       string              `json:"platform"`
	FallbackReason string              `json:"fallbackReason"`
	ExePath        string              `json:"exePath"`
	SudoExportCmd  string              `json:"sudoExportCmd"`
	SudoWebCmd     string              `json:"sudoWebCmd"`
	DefaultTarget  string              `json:"defaultTarget"`
	SourceDetected bool                `json:"sourceDetected"`
	SourceRoot     string              `json:"sourceRoot"`
	ProfileHash    string              `json:"profileHash"`
	SourceError    string              `json:"sourceError,omitempty"`
	TotalDBs       int                 `json:"totalDbs"`
	EncryptedDBs   int                 `json:"encryptedDbs"`
	CachedKeys     int                 `json:"cachedKeys"`
	NeedsSudo      bool                `json:"needsSudo"`
	Doctor         crypto.DoctorReport `json:"doctor"`
}

type fallbackWebServer struct {
	token         string
	reason        string
	initialSource string
	initialTarget string
	initialPID    int
	shutdownCh    chan struct{}
	shutdownOnce  sync.Once
	exporter      *session.OpenExportRunner
}

func newFallbackWebServer(reason string, req session.HeadlessExportRequest) (*fallbackWebServer, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	target := strings.TrimSpace(req.TargetDir)
	if target == "" {
		target = session.DefaultHeadlessExportDir()
	}
	return &fallbackWebServer{
		token:         hex.EncodeToString(raw[:]),
		reason:        reason,
		initialSource: req.SourceRoot,
		initialTarget: target,
		initialPID:    req.TargetPID,
		shutdownCh:    make(chan struct{}),
		exporter:      session.NewOpenExportRunner(),
	}, nil
}

func (s *fallbackWebServer) requestShutdown() {
	s.shutdownOnce.Do(func() {
		close(s.shutdownCh)
	})
}

const fallbackTokenCookie = "wememo_fallback_token"

func (s *fallbackWebServer) tokenMatches(got string) bool {
	got = strings.TrimSpace(got)
	return len(got) == len(s.token) && subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func (s *fallbackWebServer) validToken(r *http.Request) bool {
	if s.tokenMatches(r.Header.Get("X-WeMemo-Token")) {
		return true
	}
	if c, err := r.Cookie(fallbackTokenCookie); err == nil && s.tokenMatches(c.Value) {
		return true
	}
	return s.tokenMatches(r.URL.Query().Get("token"))
}

func (s *fallbackWebServer) buildStatus(sourceRoot string, targetPID int) fallbackStatusResp {
	exePath, _ := os.Executable()
	if exePath == "" {
		exePath = "./wememo"
	}
	if targetPID <= 0 {
		targetPID = s.initialPID
	}
	env := session.InspectEnvironment(sourceRoot, targetPID)

	resp := fallbackStatusResp{
		AppName:        platform.AppName,
		AppNameEn:      platform.AppNameEn,
		AppVersion:     platform.AppVersion,
		Platform:       platform.PlatformLabel(),
		FallbackReason: s.reason,
		ExePath:        exePath,
		SudoExportCmd:  fmt.Sprintf("sudo %q --export-html %q", exePath, s.initialTarget),
		SudoWebCmd:     fmt.Sprintf("sudo %q --fallback-web", exePath),
		DefaultTarget:  s.initialTarget,
		TotalDBs:       len(env.AllDBs),
		EncryptedDBs:   len(env.EncryptedDBs),
		CachedKeys:     len(env.CachedKeys),
		NeedsSudo:      env.NeedsSudo,
		Doctor:         env.Doctor,
	}
	if env.DiscoverErr != nil {
		resp.SourceError = env.DiscoverErr.Error()
	} else if env.Layout != nil {
		resp.SourceDetected = true
		resp.SourceRoot = env.Layout.WeComRoot
		resp.ProfileHash = env.Layout.ProfileHash
	}
	return resp
}

//go:embed resources/fallback.html
var fallbackWebHTML []byte

func (s *fallbackWebServer) handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		// Exchange one-time query token for an HttpOnly SameSite=Strict cookie and strip it from the URL.
		if qTok := strings.TrimSpace(r.URL.Query().Get("token")); qTok != "" {
			if !s.tokenMatches(qTok) {
				http.Error(w, "invalid session token", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name:     fallbackTokenCookie,
				Value:    s.token,
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
			})
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if !s.validToken(r) {
			http.Error(w, "invalid session token", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(fallbackWebHTML)
	})

	mux.HandleFunc("/icon.png", func(w http.ResponseWriter, r *http.Request) {
		icon := runtimeAppIconPNG()
		if len(icon) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(icon)
	})

	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		if !s.validToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		src := strings.TrimSpace(r.URL.Query().Get("source"))
		if src == "" {
			src = s.initialSource
		}
		writeJSON(w, s.buildStatus(src, s.initialPID))
	})

	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		if !s.validToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		writeJSON(w, s.exporter.State())
	})

	mux.HandleFunc("/api/key-extract", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !s.validToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req struct {
			Source  string `json:"source"`
			PID     int    `json:"pid"`
			KeysOut string `json:"keysOut"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		pid := req.PID
		if pid <= 0 {
			pid = s.initialPID
		}
		res := session.ExtractKeys(req.Source, req.KeysOut, pid, nil)
		writeJSON(w, map[string]any{
			"ok":           res.OK,
			"matched":      res.Matched,
			"total":        res.Total,
			"keyStorePath": res.KeyStorePath,
			"message":      res.Message,
		})
	})

	mux.HandleFunc("/api/export", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !s.validToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req struct {
			Source        string `json:"source"`
			TargetDir     string `json:"targetDir"`
			PID           int    `json:"pid"`
			MediaMode     string `json:"mediaMode"`
			IncludeCSV    bool   `json:"includeCsv"`
			IncludeSQLite bool   `json:"includeSqlite"`
			NoKeyExtract  bool   `json:"noKeyExtract"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		pid := req.PID
		if pid <= 0 {
			pid = s.initialPID
		}
		targetDir := strings.TrimSpace(req.TargetDir)
		if targetDir == "" {
			targetDir = s.initialTarget
		}

		err := s.exporter.Start(
			openexport.OpenExportProgress{
				Running:    true,
				Stage:      "prepare",
				StageLabel: "准备导出",
				Percent:    1,
				Detail:     "正在初始化离线 HTML 查看器导出流程…",
				OutputDir:  targetDir,
			},
			nil,
			func(exportCtx context.Context, report func(openexport.OpenExportProgress)) (*openexport.OpenExportManifest, string, error) {
				return session.RunHeadlessHTMLExport(exportCtx, session.HeadlessExportRequest{
					SourceRoot:    req.Source,
					TargetDir:     targetDir,
					TargetPID:     pid,
					MediaMode:     req.MediaMode,
					IncludeCSV:    req.IncludeCSV,
					IncludeSQLite: req.IncludeSQLite,
					NoKeyExtract:  req.NoKeyExtract,
				}, report)
			},
		)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/cancel", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !s.validToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		s.exporter.Cancel()
		writeJSON(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/open-dir", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !s.validToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req struct {
			Dir string `json:"dir"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		validTarget, verr := s.validateOpenDirTarget(s.resolveRequestedDir(req.Dir))
		if verr != nil {
			writeJSON(w, map[string]any{"ok": false, "error": verr.Error()})
			return
		}
		if err := platform.OpenPath(validTarget); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/open-viewer", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !s.validToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req struct {
			Dir string `json:"dir"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		viewerPath, verr := s.validateViewerTarget(s.resolveRequestedDir(req.Dir))
		if verr != nil {
			writeJSON(w, map[string]any{"ok": false, "error": verr.Error()})
			return
		}
		if err := platform.OpenPath(viewerPath); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !s.validToken(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
		go func() {
			time.Sleep(150 * time.Millisecond)
			s.requestShutdown()
		}()
	})

	return mux
}

func (s *fallbackWebServer) resolveRequestedDir(dir string) string {
	target := strings.TrimSpace(dir)
	if target == "" {
		target = s.exporter.LastDir()
	}
	if target == "" {
		target = s.initialTarget
	}
	return target
}

func (s *fallbackWebServer) validateOpenDirTarget(target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", fmt.Errorf("未指定导出目录")
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("无效目录路径")
	}
	absTarget = filepath.Clean(absTarget)
	if hasAppSegment(absTarget) {
		return "", fmt.Errorf("拒绝打开应用程序包路径")
	}
	st, err := os.Stat(absTarget)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("目标目录不存在")
	}
	realTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		return "", fmt.Errorf("无法解析目标目录")
	}
	realTarget = filepath.Clean(realTarget)
	if hasAppSegment(realTarget) {
		return "", fmt.Errorf("拒绝打开应用程序包路径")
	}
	if last := strings.TrimSpace(s.exporter.LastDir()); last != "" {
		if kabs, kerr := filepath.Abs(last); kerr == nil {
			kreal := filepath.Clean(kabs)
			if r, rerr := filepath.EvalSymlinks(kreal); rerr == nil {
				kreal = filepath.Clean(r)
			}
			if kreal == realTarget {
				return realTarget, nil
			}
		}
	}
	if isValidOpenExportDir(realTarget) {
		return realTarget, nil
	}
	return "", fmt.Errorf("仅允许打开已验证的企微拾光离线导出目录")
}

func (s *fallbackWebServer) validateViewerTarget(target string) (string, error) {
	realDir, err := s.validateOpenDirTarget(target)
	if err != nil {
		return "", err
	}
	viewerPath := filepath.Join(realDir, "viewer.html")
	vst, verr := os.Lstat(viewerPath)
	if verr != nil || vst.Mode()&os.ModeSymlink != 0 || !vst.Mode().IsRegular() {
		return "", fmt.Errorf("导出目录中未包含有效的 viewer.html")
	}
	return viewerPath, nil
}

func isValidOpenExportDir(dir string) bool {
	manifestPath := filepath.Join(dir, "manifest.json")
	mst, err := os.Lstat(manifestPath)
	if err != nil || mst.Mode()&os.ModeSymlink != 0 || !mst.Mode().IsRegular() {
		return false
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return false
	}
	var m openexport.OpenExportManifest
	return json.Unmarshal(raw, &m) == nil && m.Schema == "wememo.open_export.v1"
}

func hasAppSegment(path string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(path), "/") {
		if strings.HasSuffix(strings.ToLower(seg), ".app") {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func runFallbackWebGuide(ctx context.Context, reason string, req session.HeadlessExportRequest) int {
	srvLogic, err := newFallbackWebServer(reason, req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动本地离线引导页失败：%v\n", err)
		return 1
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "监听本地端口失败：%v\n", err)
		return 1
	}
	defer ln.Close()

	httpSrv := &http.Server{
		Handler:           srvLogic.handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	url := fmt.Sprintf("http://%s/?token=%s", ln.Addr().String(), srvLogic.token)
	fmt.Printf("%s (%s) 离线 HTML 查看器引导页已启动：%s\n", platform.AppName, platform.AppNameEn, url)
	if strings.TrimSpace(reason) != "" {
		fmt.Printf("降级原因：%s\n", reason)
	}
	fmt.Println("按 Ctrl+C 或在网页右上角点击「退出本地服务」可结束。")

	go func() {
		_ = httpSrv.Serve(ln)
	}()

	if err := platform.OpenPath(url); err != nil {
		fmt.Fprintf(os.Stderr, "自动打开浏览器失败（请手动在浏览器访问上述地址）：%v\n", err)
	}

	select {
	case <-ctx.Done():
	case <-srvLogic.shutdownCh:
	}

	srvLogic.exporter.CancelAndWait()
	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
	return 0
}

func hasGraphicalSession() bool {
	if runtime.GOOS != "linux" {
		return true
	}
	return strings.TrimSpace(os.Getenv("DISPLAY")) != "" || strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != ""
}

func tryLaunchLinuxTerminal() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return false
	}
	candidates := [][]string{
		{"deepin-terminal", "-e", exe, "--fallback-cli"},
		{"x-terminal-emulator", "-e", exe, "--fallback-cli"},
		{"gnome-terminal", "--", exe, "--fallback-cli"},
		{"konsole", "-e", exe, "--fallback-cli"},
		{"xterm", "-e", exe, "--fallback-cli"},
	}
	for _, cmdArgs := range candidates {
		if path, err := exec.LookPath(cmdArgs[0]); err == nil && path != "" {
			cmd := exec.Command(path, cmdArgs[1:]...)
			if err := cmd.Start(); err == nil {
				return true
			}
		}
	}
	return false
}

// runUnsupportedGUIFallback handles legacy Linux (e.g. UOS 20) where GTK4/WebKitGTK 6.0 is unavailable:
// - Interactive terminal (TTY) -> interactive CLI HTML viewer export wizard
// - Double-clicked in desktop without TTY -> local browser guide that exports viewer.html and opens it directly
func runUnsupportedGUIFallback(ctx context.Context, reason string, req session.HeadlessExportRequest) int {
	if isInteractiveTTY() {
		return runInteractiveCLIFallback(ctx, reason, req)
	}
	if hasGraphicalSession() {
		return runFallbackWebGuide(ctx, reason, req)
	}
	if tryLaunchLinuxTerminal() {
		return 0
	}
	return runCLIExportHTML(ctx, req)
}

func isDesktopGUIUnsupportedErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, kw := range []string{
		"gtk",
		"webkit",
		"libgtk-4",
		"libwebkitgtk",
		"libsoup",
		"cannot open display",
		"unsupported platform",
	} {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}
