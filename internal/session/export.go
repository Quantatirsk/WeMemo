package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"wememo/internal/crypto"
	"wememo/internal/engine"
	"wememo/internal/mirror"
	"wememo/internal/offline"
	"wememo/internal/platform"
)

// ExportRequest configures an ephemeral headless offline bundle export (used by CLI & fallback web).
type ExportRequest struct {
	SourceRoot         string
	TargetDir          string
	KeysOut            string
	IncludeLargeFiles  bool
	SkipNetworkAvatars bool
	NoKeyExtract       bool
}

// ExportState snapshots the live state of an asynchronous offline export task.
type ExportState struct {
	Running   bool                    `json:"running"`
	Done      bool                    `json:"done"`
	Error     string                  `json:"error,omitempty"`
	TargetDir string                  `json:"targetDir,omitempty"`
	Progress  *offline.ExportProgress `json:"progress,omitempty"`
	Manifest  *offline.Manifest       `json:"manifest,omitempty"`
}

// ExportRunner coordinates a single cancellable background offline bundle export,
// ensuring at most one export runs at a time, tracking throttled progress, and waiting on shutdown.
type ExportRunner struct {
	mu     sync.Mutex
	state  ExportState
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewExportRunner creates a fresh idle ExportRunner.
func NewExportRunner() *ExportRunner {
	return &ExportRunner{}
}

// Running reports whether an export job is currently active.
func (r *ExportRunner) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.Running
}

// State returns a safe defensive copy of the latest ExportState.
func (r *ExportRunner) State() ExportState {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.state
	if r.state.Progress != nil {
		cp := *r.state.Progress
		st.Progress = &cp
	}
	st.Manifest = cloneManifest(r.state.Manifest)
	return st
}

// Cancel cancels the currently running export task if one is active.
func (r *ExportRunner) Cancel() {
	r.mu.Lock()
	cancel := r.cancel
	running := r.state.Running
	r.mu.Unlock()
	if running && cancel != nil {
		cancel()
	}
}

// CancelAndWait cancels any running export and waits for its goroutine to exit.
func (r *ExportRunner) CancelAndWait() {
	r.Cancel()
	r.wg.Wait()
}

// Start launches workFn asynchronously if no export is currently running.
// Initial progress is recorded immediately and emitted via onEmit (if non-nil); subsequent progress
// updates from workFn are stored and optionally throttled (when throttle > 0) before emitting.
func (r *ExportRunner) Start(
	initial offline.ExportProgress,
	throttle time.Duration,
	onEmit func(offline.ExportProgress),
	onSuccess func(manifest *offline.Manifest, outDir string),
	workFn func(ctx context.Context, report func(offline.ExportProgress)) (*offline.Manifest, string, error),
) error {
	exportCtx, cancel := context.WithCancel(context.Background())

	r.mu.Lock()
	if r.state.Running {
		r.mu.Unlock()
		cancel()
		return errors.New("离线副本正在导出中，请等待完成或先取消")
	}
	initCopy := initial
	r.cancel = cancel
	r.state = ExportState{
		Running:   true,
		TargetDir: initial.BundleDir,
		Progress:  &initCopy,
	}
	r.wg.Add(1)
	r.mu.Unlock()

	if onEmit != nil {
		onEmit(initial)
	}

	go func() {
		defer r.wg.Done()
		defer cancel()

		var (
			lastStage  string
			lastEmitAt time.Time
			finalProg  offline.ExportProgress
			hasFinal   bool
		)

		manifest, outDir, err := workFn(exportCtx, func(p offline.ExportProgress) {
			if p.Stage == "done" || p.Stage == "error" || p.Stage == "canceled" {
				finalProg = p
				hasFinal = true
				return
			}
			cp := p
			r.mu.Lock()
			r.state.Progress = &cp
			if cp.BundleDir != "" {
				r.state.TargetDir = cp.BundleDir
			}
			r.mu.Unlock()

			if onEmit != nil {
				now := time.Now()
				if throttle <= 0 || p.Stage != lastStage || p.Percent == 0 || p.Percent == 100 || now.Sub(lastEmitAt) >= throttle {
					lastStage = p.Stage
					lastEmitAt = now
					onEmit(p)
				}
			}
		})

		finalDir := outDir
		if finalDir == "" {
			finalDir = initial.BundleDir
		}

		if err == nil && manifest != nil {
			if onSuccess != nil {
				onSuccess(manifest, finalDir)
			}
			if !hasFinal {
				finalProg = offline.ExportProgress{
					Stage:      "done",
					StageLabel: "导出完成",
					Percent:    100,
					Detail:     "已成功导出离线副本",
					BundleDir:  finalDir,
				}
			}
		} else if !hasFinal {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				finalProg = offline.ExportProgress{
					Stage:      "canceled",
					StageLabel: "已取消导出",
					Percent:    0,
					Detail:     "导出操作已取消",
					BundleDir:  finalDir,
					Error:      err.Error(),
				}
			} else {
				errText := "导出失败"
				if err != nil {
					errText = err.Error()
				}
				finalProg = offline.ExportProgress{
					Stage:      "error",
					StageLabel: "导出失败",
					Percent:    0,
					Detail:     errText,
					BundleDir:  finalDir,
					Error:      errText,
				}
			}
		}

		fp := finalProg
		r.mu.Lock()
		r.state.Running = false
		r.cancel = nil
		r.state.Progress = &fp
		if finalDir != "" {
			r.state.TargetDir = finalDir
		}
		if err != nil {
			r.state.Done = false
			r.state.Error = err.Error()
		} else {
			r.state.Done = true
			r.state.Error = ""
			r.state.Manifest = cloneManifest(manifest)
		}
		r.mu.Unlock()

		if onEmit != nil {
			onEmit(finalProg)
		}
	}()

	return nil
}

// RunHeadlessExport executes the complete headless key-extract -> temporary decrypt mirror ->
// portable offline bundle export -> validation -> sudo ownership repair pipeline.
func RunHeadlessExport(
	ctx context.Context,
	req ExportRequest,
	onProgress func(offline.ExportProgress),
) (*offline.Manifest, string, error) {
	targetDir := strings.TrimSpace(req.TargetDir)
	if targetDir == "" {
		targetDir = platform.DefaultOfflineBundleDir()
	}
	if abs, err := filepath.Abs(targetDir); err == nil {
		targetDir = filepath.Clean(abs)
	} else {
		targetDir = filepath.Clean(targetDir)
	}

	emit := func(stage, label string, pct int, detail string) {
		if onProgress != nil {
			onProgress(offline.ExportProgress{
				Stage:      stage,
				StageLabel: label,
				Percent:    pct,
				Detail:     detail,
				BundleDir:  targetDir,
			})
		}
	}

	layout, all, encrypted, err := DiscoverLayoutDBs(req.SourceRoot)
	if err != nil {
		return nil, "", fmt.Errorf("未检测到三峡行云数据目录：%w（可使用 --source 手动指定）", err)
	}

	emit("prepare", "检测数据目录", 2, fmt.Sprintf("已定位 %s（共 %d 个库 / %d 个加密库）", layout.WeComRoot, len(all), len(encrypted)))

	if len(encrypted) > 0 {
		cached := crypto.LoadMatchingContexts(encrypted)
		if len(cached) < len(encrypted) {
			if req.NoKeyExtract {
				return nil, targetDir, fmt.Errorf("已有密钥仅匹配 %d / %d 个加密库，且已指定 --no-key-extract", len(cached), len(encrypted))
			}
			emit("key_extract", "提取解密密钥", 5, "正在只读扫描运行中的三峡行云进程内存…")
			found, msg := crypto.LocalSession(encrypted, func() error { return ctx.Err() })
			cached = found
			if msg != "" {
				emit("key_extract", "提取解密密钥", 8, msg)
			}
		} else {
			emit("key_extract", "校验密钥缓存", 8, fmt.Sprintf("已命中本地密钥缓存 %d / %d", len(cached), len(encrypted)))
		}

		if layout.InfoDB != "" && !crypto.IsPlaintextSQLite(layout.InfoDB) {
			if _, ok := cached[layout.InfoDB]; !ok {
				return nil, targetDir, fmt.Errorf("核心聊天库 %s 未匹配到解密密钥，请确认三峡行云已登录并使用 sudo 运行", layout.InfoDB)
			}
		}
		if strings.TrimSpace(req.KeysOut) != "" && len(cached) > 0 {
			_ = ExportKeysFile(req.KeysOut, cached)
		}
	}

	tmpCache, err := os.MkdirTemp("", "wememo-export-mirror-*")
	if err != nil {
		return nil, targetDir, fmt.Errorf("创建临时镜像缓存失败：%w", err)
	}
	defer os.RemoveAll(tmpCache)

	tmpAvatars := filepath.Join(tmpCache, "avatars")
	mgr := mirror.NewManager(mirror.Options{
		CustomRoot: req.SourceRoot,
		CacheDir:   filepath.Join(tmpCache, "mirror"),
	})
	defer mgr.Close()

	eng := engine.New(engine.Options{
		Manager:        mgr,
		AvatarCacheDir: tmpAvatars,
	})
	defer eng.Close()

	emit("mirror", "解密构建只读镜像", 12, "正在并行解密本地数据库…")
	if err := eng.Open(ctx); err != nil {
		return nil, targetDir, fmt.Errorf("打开数据库镜像失败：%w", err)
	}

	emit("insights", "计算拾光数据", 18, "正在预计算拾光统计数据…")
	manifest, err := eng.ExportOfflineBundle(ctx, offline.ExportOptions{
		TargetDir:          targetDir,
		IncludeLargeFiles:  req.IncludeLargeFiles,
		AvatarCacheDir:     tmpAvatars,
		SkipNetworkAvatars: req.SkipNetworkAvatars,
		OnProgress: func(p offline.ExportProgress) {
			if onProgress != nil {
				// Scale ExportBundle 0..100 into 20..98 so pre-steps feel continuous.
				scaled := p
				if p.Stage != "done" && p.Stage != "error" && p.Stage != "canceled" {
					scaled.Percent = 20 + (p.Percent * 78 / 100)
				}
				onProgress(scaled)
			}
		},
	})
	if err != nil {
		return nil, targetDir, fmt.Errorf("导出离线副本失败：%w", err)
	}

	if _, err := offline.ValidateBundleDir(targetDir); err != nil {
		return nil, targetDir, fmt.Errorf("离线副本自检未通过：%w", err)
	}

	platform.ChownTreeToSudoUser(targetDir)
	emit("done", "导出完成", 100, fmt.Sprintf("共导出 %d 个会话 / %d 条消息 / %d 个附件", manifest.Conversations, manifest.Messages, manifest.MediaCount))
	return manifest, targetDir, nil
}
