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
	"runtime"
	"strings"
	"sync"
	"time"

	"wememo/internal/crypto"
	"wememo/internal/offline"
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
	shutdownCh    chan struct{}
	shutdownOnce  sync.Once
	exporter      *session.ExportRunner
}

func newFallbackWebServer(reason string, req session.ExportRequest) (*fallbackWebServer, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	target := strings.TrimSpace(req.TargetDir)
	if target == "" {
		target = platform.DefaultOfflineBundleDir()
	}
	return &fallbackWebServer{
		token:         hex.EncodeToString(raw[:]),
		reason:        reason,
		initialSource: req.SourceRoot,
		initialTarget: target,
		shutdownCh:    make(chan struct{}),
		exporter:      session.NewExportRunner(),
	}, nil
}

func (s *fallbackWebServer) requestShutdown() {
	s.shutdownOnce.Do(func() {
		close(s.shutdownCh)
	})
}

func (s *fallbackWebServer) validToken(r *http.Request) bool {
	got := strings.TrimSpace(r.Header.Get("X-WeMemo-Token"))
	if got == "" {
		got = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	return len(got) == len(s.token) && subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func (s *fallbackWebServer) buildStatus(sourceRoot string) fallbackStatusResp {
	exePath, _ := os.Executable()
	if exePath == "" {
		exePath = "./wememo"
	}
	env := session.InspectEnvironment(sourceRoot)

	resp := fallbackStatusResp{
		AppName:        platform.AppName,
		AppNameEn:      platform.AppNameEn,
		AppVersion:     platform.AppVersion,
		Platform:       platform.PlatformLabel(),
		FallbackReason: s.reason,
		ExePath:        exePath,
		SudoExportCmd:  fmt.Sprintf("sudo %q --export-offline %q --skip-network-avatars", exePath, s.initialTarget),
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
		writeJSON(w, s.buildStatus(src))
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
		if req.PID > 0 {
			crypto.SetTargetPID(req.PID)
		}
		res := session.ExtractKeys(req.Source, req.KeysOut, nil)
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
			Source             string `json:"source"`
			TargetDir          string `json:"targetDir"`
			PID                int    `json:"pid"`
			IncludeLargeFiles  bool   `json:"includeLargeFiles"`
			SkipNetworkAvatars bool   `json:"skipNetworkAvatars"`
			NoKeyExtract       bool   `json:"noKeyExtract"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if req.PID > 0 {
			crypto.SetTargetPID(req.PID)
		}

		err := s.exporter.Start(
			offline.ExportProgress{
				Stage:      "prepare",
				StageLabel: "准备导出",
				Percent:    1,
				Detail:     "正在初始化采集流程…",
				BundleDir:  req.TargetDir,
			},
			0,
			nil,
			nil,
			func(exportCtx context.Context, report func(offline.ExportProgress)) (*offline.Manifest, string, error) {
				return session.RunHeadlessExport(exportCtx, session.ExportRequest{
					SourceRoot:         req.Source,
					TargetDir:          req.TargetDir,
					IncludeLargeFiles:  req.IncludeLargeFiles,
					SkipNetworkAvatars: req.SkipNetworkAvatars,
					NoKeyExtract:       req.NoKeyExtract,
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
		target := strings.TrimSpace(req.Dir)
		if target == "" {
			target = s.exporter.State().TargetDir
		}
		if target == "" {
			target = s.initialTarget
		}
		if err := platform.OpenPath(target); err != nil {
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

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func runFallbackWebGuide(ctx context.Context, reason string, req session.ExportRequest) int {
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
	fmt.Printf("%s (%s) 离线采集引导页已启动：%s\n", platform.AppName, platform.AppNameEn, url)
	if strings.TrimSpace(reason) != "" {
		fmt.Printf("降级原因：%s\n", reason)
	}
	fmt.Println("按 Ctrl+C 或在网页右上角点击「退出采集服务」可结束。")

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

// runUnsupportedGUIFallback implements Way B:
// - Interactive terminal (TTY) -> clean interactive CLI offline export wizard
// - Double-clicked in desktop without TTY -> local browser offline export guide (with terminal fallback)
func runUnsupportedGUIFallback(ctx context.Context, reason string, req session.ExportRequest) int {
	if isInteractiveTTY() {
		return runInteractiveCLIFallback(ctx, reason, req)
	}
	if hasGraphicalSession() {
		return runFallbackWebGuide(ctx, reason, req)
	}
	if tryLaunchLinuxTerminal() {
		return 0
	}
	return runCLIExportOffline(ctx, req)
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
