package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"wememo/internal/openexport"
	"wememo/internal/platform"
	"wememo/internal/protobuf"
	"wememo/internal/storage"
)

// OpenExportRunner coordinates a single cancellable background HTML / open-data export job.
// LastDir only records directories of completed, successful exports so failed runs never
// bypass directory validation guards.
type OpenExportRunner struct {
	mu       sync.Mutex
	running  bool
	lastDir  string
	progress openexport.OpenExportProgress
	cancel   context.CancelFunc
	doneCh   chan struct{}
}

// NewOpenExportRunner creates a fresh idle OpenExportRunner.
func NewOpenExportRunner() *OpenExportRunner {
	return &OpenExportRunner{
		progress: openexport.OpenExportProgress{Stage: "idle"},
	}
}

func (r *OpenExportRunner) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

func (r *OpenExportRunner) LastDir() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastDir
}

func (r *OpenExportRunner) Cancel() {
	r.mu.Lock()
	cancel := r.cancel
	running := r.running
	r.mu.Unlock()
	if running && cancel != nil {
		cancel()
	}
}

func (r *OpenExportRunner) CancelAndWait() {
	r.mu.Lock()
	cancel := r.cancel
	done := r.doneCh
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (r *OpenExportRunner) State() openexport.OpenExportProgress {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := r.progress
	cp.Running = r.running
	if len(r.progress.Files) > 0 {
		cp.Files = append([]string(nil), r.progress.Files...)
	}
	return cp
}

func (r *OpenExportRunner) Start(
	initial openexport.OpenExportProgress,
	onEmit func(openexport.OpenExportProgress),
	workFn func(ctx context.Context, report func(openexport.OpenExportProgress)) (*openexport.OpenExportManifest, string, error),
	onSuccess ...func(outDir string),
) error {
	runCtx, cancel := context.WithCancel(context.Background())

	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		cancel()
		return errors.New("开放数据正在导出中，请等待完成或先取消")
	}
	doneCh := make(chan struct{})
	r.running = true
	r.progress = initial
	r.cancel = cancel
	r.doneCh = doneCh
	r.mu.Unlock()

	if onEmit != nil {
		onEmit(initial)
	}

	var successHook func(string)
	if len(onSuccess) > 0 {
		successHook = onSuccess[0]
	}

	go func() {
		defer close(doneCh)
		defer cancel()

		var (
			finalProg openexport.OpenExportProgress
			hasFinal  bool
		)

		manifest, outDir, err := workFn(runCtx, func(p openexport.OpenExportProgress) {
			if p.Stage == "done" || p.Stage == "error" || p.Stage == "canceled" {
				finalProg = p
				hasFinal = true
				return
			}
			r.mu.Lock()
			r.progress = p
			r.mu.Unlock()
			if onEmit != nil {
				onEmit(p)
			}
		})

		finalDir := strings.TrimSpace(outDir)
		if finalDir == "" {
			finalDir = initial.OutputDir
		}

		if err == nil && manifest != nil {
			if !hasFinal || finalProg.Stage != "done" {
				finalProg = openexport.OpenExportProgress{
					Running:      false,
					Stage:        "done",
					StageLabel:   "开放数据导出完成",
					Percent:      100,
					OutputDir:    finalDir,
					Files:        manifest.Files,
					MessageCount: manifest.MessageCount,
					ConvCount:    manifest.ConvCount,
					MediaCount:   manifest.MediaCount,
					MediaBytes:   manifest.MediaBytes,
				}
			} else {
				finalProg.Running = false
				if finalProg.OutputDir == "" {
					finalProg.OutputDir = finalDir
				}
			}
			if successHook != nil && finalDir != "" {
				successHook(finalDir)
			}
		} else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			finalProg = openexport.OpenExportProgress{
				Running:    false,
				Stage:      "canceled",
				StageLabel: "已取消导出",
				OutputDir:  finalDir,
				Detail:     "开放数据导出已取消",
				Error:      err.Error(),
			}
		} else {
			errText := "开放数据导出失败"
			if err != nil {
				errText = err.Error()
			}
			finalProg = openexport.OpenExportProgress{
				Running:    false,
				Stage:      "error",
				StageLabel: "导出失败",
				OutputDir:  finalDir,
				Detail:     errText,
				Error:      errText,
			}
		}

		r.mu.Lock()
		r.running = false
		r.cancel = nil
		r.doneCh = nil
		r.progress = finalProg
		if err == nil && manifest != nil && finalDir != "" {
			r.lastDir = finalDir
		}
		r.mu.Unlock()

		if onEmit != nil {
			onEmit(finalProg)
		}
	}()

	return nil
}

// DefaultOpenExportDir returns a fresh timestamped default directory under ~/Documents/企微拾光开放导出/.
func (c *Controller) DefaultOpenExportDir() string {
	stamp := time.Now().In(protobuf.BeijingTZ).Format("20060102_150405")
	return filepath.Join(openexport.DefaultExportRoot(), "WeMemo_Export_"+stamp)
}

// ResolveOpenExportPickerDir returns an existing parent directory for the OS folder picker.
func (c *Controller) ResolveOpenExportPickerDir() string {
	appCfg := c.loadAppConfig()
	candidates := []string{
		c.openExporter.LastDir(),
		appCfg.LastExportDir,
		openexport.DefaultExportRoot(),
		filepath.Dir(openexport.DefaultExportRoot()),
		platform.RealUserHome(),
	}
	for _, cand := range uniqueNonEmptyStrings(candidates...) {
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand
		}
	}
	return ""
}

// OpenExportState returns the latest snapshot of the background open data export task.
func (c *Controller) OpenExportState() openexport.OpenExportProgress {
	return c.openExporter.State()
}

// StartOpenExport launches an asynchronous, cancellable open data & HTML viewer export from the active live mirrors.
func (c *Controller) StartOpenExport(_ context.Context, req openexport.OpenExportRequest) error {
	if !c.eng.MirrorStatus().Ready {
		return errors.New("消息库尚未就绪，请先完成解密或刷新本地镜像")
	}

	req = openexport.NormalizeRequest(req)
	if req.TargetDir == "" {
		req.TargetDir = c.DefaultOpenExportDir()
	}

	for _, protected := range c.eng.ProtectedRoots() {
		if protected != "" && storage.IsWithinDir(protected, req.TargetDir) {
			return errors.New("导出目录不能位于企微原始数据目录内部")
		}
	}

	initial := openexport.OpenExportProgress{
		Running:    true,
		Stage:      "prepare",
		StageLabel: "准备开放数据导出",
		Percent:    1,
		Detail:     "正在初始化导出任务…",
		OutputDir:  req.TargetDir,
	}

	return c.openExporter.Start(
		initial,
		c.emitOpenExportProgress,
		func(exportCtx context.Context, report func(openexport.OpenExportProgress)) (*openexport.OpenExportManifest, string, error) {
			return openexport.Export(exportCtx, c.eng, req, report)
		},
		func(outDir string) {
			_ = c.updateAppConfig(func(cfg *platform.AppConfig) {
				cfg.LastExportDir = outDir
			})
		},
	)
}

// CancelOpenExport cancels an active background open data export if running.
func (c *Controller) CancelOpenExport() error {
	c.openExporter.Cancel()
	return nil
}

// OpenExportedPath opens either the validated open export directory or its viewer.html in the OS shell/browser,
// rejecting symlinks to .app bundles or files outside the export directory.
func (c *Controller) OpenExportedPath(dir string, openViewerHTML bool) error {
	target := strings.TrimSpace(dir)
	if target == "" {
		target = c.openExporter.LastDir()
	}
	if target == "" {
		return errors.New("未找到可打开的导出目录")
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return errors.New("无效的导出目录路径")
	}
	absTarget = filepath.Clean(absTarget)
	if hasAppBundleSegment(absTarget) {
		return errors.New("安全拦截：禁止直接打开应用程序包")
	}

	st, err := os.Stat(absTarget)
	if err != nil || !st.IsDir() {
		return errors.New("导出目录不存在")
	}

	realTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		return errors.New("无法解析导出目录路径")
	}
	realTarget = filepath.Clean(realTarget)
	if hasAppBundleSegment(realTarget) {
		return errors.New("安全拦截：禁止直接打开应用程序包")
	}

	// Verify target matches either the last completed open export dir or contains a valid wememo.open_export.v1 manifest.
	valid := false
	if last := c.openExporter.LastDir(); last != "" && sameResolvedDir(last, realTarget) {
		valid = true
	}
	if !valid {
		manifestPath := filepath.Join(realTarget, "manifest.json")
		if mst, merr := os.Lstat(manifestPath); merr == nil && mst.Mode()&os.ModeSymlink == 0 && mst.Mode().IsRegular() {
			if raw, rerr := os.ReadFile(manifestPath); rerr == nil {
				var m openexport.OpenExportManifest
				if json.Unmarshal(raw, &m) == nil && m.Schema == "wememo.open_export.v1" {
					valid = true
				}
			}
		}
	}
	if !valid {
		return errors.New("安全拦截：目标目录不是有效的企微拾光开放导出目录")
	}

	if openViewerHTML {
		viewerPath := filepath.Join(realTarget, "viewer.html")
		vst, verr := os.Lstat(viewerPath)
		if verr != nil || vst.Mode()&os.ModeSymlink != 0 || !vst.Mode().IsRegular() {
			return errors.New("该导出目录中未包含有效的 viewer.html")
		}
		return c.openPath(viewerPath)
	}
	return c.openPath(realTarget)
}

func (c *Controller) emitOpenExportProgress(p openexport.OpenExportProgress) {
	if c.onOpenExportProgress != nil {
		c.onOpenExportProgress(p)
	}
}
