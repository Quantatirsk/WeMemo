package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wememo/internal/crypto"
	"wememo/internal/engine"
	"wememo/internal/mirror"
	"wememo/internal/openexport"
	"wememo/internal/platform"
	"wememo/internal/protobuf"
	"wememo/internal/storage"
)

// HeadlessExportRequest configures a headless HTML viewer + open-data export (used by CLI & legacy Linux fallback).
type HeadlessExportRequest struct {
	SourceRoot    string
	TargetDir     string
	TargetPID     int
	KeysOut       string
	MediaMode     string // "none" | "light" | "full" (default "light")
	IncludeCSV    bool
	IncludeSQLite bool
	NoKeyExtract  bool
}

// DefaultHeadlessExportDir returns a timestamped export directory under the OS default export root.
func DefaultHeadlessExportDir() string {
	stamp := time.Now().In(protobuf.BeijingTZ).Format("20060102_150405")
	return filepath.Join(openexport.DefaultExportRoot(), "WeMemo_HTML_"+stamp)
}

// RunHeadlessHTMLExport executes the complete headless key-extract -> temporary read-only decrypt mirror ->
// standalone HTML viewer + open-data export -> sudo ownership repair pipeline.
// Returns the export manifest, output directory, and viewer.html absolute path.
func RunHeadlessHTMLExport(
	ctx context.Context,
	req HeadlessExportRequest,
	onProgress func(openexport.OpenExportProgress),
) (*openexport.OpenExportManifest, string, error) {
	targetDir := strings.TrimSpace(req.TargetDir)
	if targetDir == "" {
		targetDir = DefaultHeadlessExportDir()
	}
	if abs, err := filepath.Abs(targetDir); err == nil {
		targetDir = filepath.Clean(abs)
	} else {
		targetDir = filepath.Clean(targetDir)
	}

	emit := func(stage, label string, pct int, detail string) {
		if onProgress != nil {
			onProgress(openexport.OpenExportProgress{
				Running:    true,
				Stage:      stage,
				StageLabel: label,
				Percent:    pct,
				Detail:     detail,
				OutputDir:  targetDir,
			})
		}
	}

	layout, all, encrypted, err := DiscoverLayoutDBs(req.SourceRoot)
	if err != nil {
		return nil, "", fmt.Errorf("未检测到三峡行云数据目录：%w（可使用 --source 手动指定）", err)
	}

	emit("prepare", "检测数据目录", 2, fmt.Sprintf("已定位 %s（共 %d 个库 / %d 个加密库）", layout.WeComRoot, len(all), len(encrypted)))

	scanTargets := collectMultiProfileEncryptedDBs(layout, encrypted)
	if len(scanTargets) > 0 {
		cached := crypto.LoadMatchingContexts(scanTargets)
		if len(cached) < len(encrypted) {
			if req.NoKeyExtract {
				return nil, targetDir, fmt.Errorf("已有密钥仅匹配 %d / %d 个加密库，且已指定 --no-key-extract", len(cached), len(encrypted))
			}
			emit("key_extract", "提取解密密钥", 5, "正在只读扫描运行中的三峡行云进程内存…")
			found, msg := crypto.LocalSession(scanTargets, req.TargetPID, func() error { return ctx.Err() })
			cached = found
			if msg != "" {
				emit("key_extract", "提取解密密钥", 9, msg)
			}
		} else {
			emit("key_extract", "校验密钥缓存", 9, fmt.Sprintf("已命中本地密钥缓存 %d / %d", len(cached), len(encrypted)))
		}

		if layout.InfoDB != "" && !crypto.IsPlaintextSQLite(layout.InfoDB) {
			if _, ok := cached[layout.InfoDB]; !ok {
				return nil, targetDir, fmt.Errorf("核心聊天库 %s 未匹配到解密密钥，请确认三峡行云已登录并使用 sudo 运行", layout.InfoDB)
			}
		}
		if strings.TrimSpace(req.KeysOut) != "" && len(cached) > 0 {
			if kerr := ExportKeysFile(req.KeysOut, cached); kerr != nil {
				return nil, targetDir, fmt.Errorf("导出 keys.json 失败：%w", kerr)
			}
		}
	}

	tmpCache, err := os.MkdirTemp("", "wememo-export-mirror-*")
	if err != nil {
		return nil, targetDir, fmt.Errorf("创建临时镜像缓存失败：%w", err)
	}
	defer os.RemoveAll(tmpCache)

	mgr := mirror.NewManager(mirror.Options{
		CustomRoot: req.SourceRoot,
		TargetPID:  req.TargetPID,
		CacheDir:   filepath.Join(tmpCache, "mirror"),
	})
	defer mgr.Close()

	eng := engine.New(engine.Options{
		Manager:        mgr,
		AvatarCacheDir: filepath.Join(tmpCache, "avatars"),
	})
	defer eng.Close()

	emit("mirror", "解密构建只读镜像", 14, "正在并行解密本地数据库…")
	if err := eng.Open(ctx); err != nil {
		return nil, targetDir, fmt.Errorf("打开数据库镜像失败：%w", err)
	}

	for _, protected := range eng.ProtectedRoots() {
		if protected != "" && storage.IsWithinDir(protected, targetDir) {
			return nil, targetDir, fmt.Errorf("导出目录不能位于企微原始数据目录内部（%s）", protected)
		}
	}

	mediaMode := strings.TrimSpace(req.MediaMode)
	if mediaMode == "" {
		mediaMode = openexport.MediaModeLight
	}
	manifest, outDir, err := openexport.Export(ctx, eng, openexport.OpenExportRequest{
		TargetDir:     targetDir,
		IncludeHTML:   true,
		MediaMode:     mediaMode,
		IncludeCSV:    req.IncludeCSV,
		IncludeSQLite: req.IncludeSQLite,
	}, func(p openexport.OpenExportProgress) {
		if onProgress != nil {
			scaled := p
			if p.Stage != "done" && p.Stage != "error" && p.Stage != "canceled" {
				scaled.Percent = 18 + (p.Percent * 80 / 100)
			}
			onProgress(scaled)
		}
	})
	if err != nil {
		return nil, targetDir, fmt.Errorf("导出离线 HTML 查看器失败：%w", err)
	}

	platform.ChownTreeToSudoUser(outDir)
	return manifest, outDir, nil
}
