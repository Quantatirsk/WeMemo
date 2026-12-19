package kg

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"wememo/internal/platform"
)

const (
	pinnedLlamaVersion = "b13494"
	r2LlamaBaseURL     = "https://software.cdn.ieeio.com/wememo/llama-cpp/" + pinnedLlamaVersion + "/"
	ghLlamaBaseURL     = "https://github.com/ggml-org/llama.cpp/releases/download/" + pinnedLlamaVersion + "/"

	modelScopeWeMMBaseURL = "https://modelscope.cn/models/WeChat-Vision/WeMM-Embedding-Omni-0.9B-GGUF/resolve/master/"
	hfWeMMBaseURL         = "https://huggingface.co/tencent/WeMM-Embedding-Omni-0.9B-GGUF/resolve/main/"

	hfWeMMRepoDirName = "models--tencent--WeMM-Embedding-Omni-0.9B-GGUF"
	hfWeMMCommitRev   = "2dad52f2b1d0f64e177fddc65dd1067a11582fed"

	localWeMMLangFile   = "language-Q6_K.gguf"
	localWeMMLangSize   = int64(1204521312)
	localWeMMLangSHA256 = "08171cda2db1d6f0d1a52d22ca527ad6f7b17b7ce5becec771fe4de3dafa1b9b"

	localWeMMVisionFile   = "mmproj.gguf"
	localWeMMVisionSize   = int64(204986688)
	localWeMMVisionSHA256 = "849e9e10dc96d2a71e71efcc0a54fc63d6926e9a11dde028e6dff126b5eda925"
)

type localRuntimeSpec struct {
	ArchiveName string
	SHA256      string
	ApproxBytes int64
}

func localRuntimeSpecFor(goos, goarch string) (localRuntimeSpec, bool) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return localRuntimeSpec{
			ArchiveName: "llama-" + pinnedLlamaVersion + "-bin-macos-arm64.tar.gz",
			SHA256:      "053381b49aa55299ff5027523268c7b7f9ead1b5be71856a2ba221b5f4ee2318",
			ApproxBytes: 17_800_000,
		}, true
	case "windows/amd64":
		return localRuntimeSpec{
			ArchiveName: "llama-" + pinnedLlamaVersion + "-bin-win-vulkan-x64.zip",
			SHA256:      "8f818781ad7e71cd4456761a57a8dde9b070dc4ec925d8aa76fc5ba84985452f",
			ApproxBytes: 31_000_000,
		}, true
	case "windows/arm64":
		return localRuntimeSpec{
			ArchiveName: "llama-" + pinnedLlamaVersion + "-bin-win-vulkan-arm64.zip",
			SHA256:      "f9a75fa87c915c50b29daf6b4da09c0667f0400435399292717d1bdb0b5b932e",
			ApproxBytes: 19_200_000,
		}, true
	case "linux/amd64":
		return localRuntimeSpec{
			ArchiveName: "llama-" + pinnedLlamaVersion + "-bin-ubuntu-x64.tar.gz",
			SHA256:      "915b07b75f909bde5609a7632738b19c3beff3f802b0af9cf014d39669248cb1",
			ApproxBytes: 24_700_000,
		}, true
	case "linux/arm64":
		return localRuntimeSpec{
			ArchiveName: "llama-" + pinnedLlamaVersion + "-bin-ubuntu-arm64.tar.gz",
			SHA256:      "179c2aaeb235d3831b5f15a227c6a8adefcece5e9a95059697d8b1503719ce4e",
			ApproxBytes: 20_200_000,
		}, true
	default:
		return localRuntimeSpec{}, false
	}
}

func localRuntimeDir(root string) string {
	return filepath.Join(root, "runtime", pinnedLlamaVersion)
}

func hfHubCacheRoot() string {
	if v := strings.TrimSpace(os.Getenv("HF_HUB_CACHE")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("HF_HOME")); v != "" {
		return filepath.Join(v, "hub")
	}
	home := platform.RealUserHome()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".cache", "huggingface", "hub")
}

func modelScopeCacheRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("MODELSCOPE_CACHE")); v != "" {
		roots = append(roots, v)
	}
	if home := platform.RealUserHome(); home != "" {
		roots = append(roots, filepath.Join(home, ".cache", "modelscope", "hub"))
	}
	return roots
}

// localDefaultModelDir returns the standard HuggingFace Hub snapshot directory for
// tencent/WeMM-Embedding-Omni-0.9B-GGUF so downloaded weights are shared cleanly with
// Unsloth Desktop, huggingface_hub, and other local AI tools without duplicating 1.32 GB.
func localDefaultModelDir(root string) string {
	if hub := hfHubCacheRoot(); hub != "" {
		return filepath.Join(hub, hfWeMMRepoDirName, "snapshots", hfWeMMCommitRev)
	}
	return filepath.Join(root, "models", "wemm-embedding-omni-0.9b")
}

// ensureHFHubRefsMain writes `<repo>/refs/main` atomically when downloading into the
// standard HuggingFace Hub cache so Unsloth Desktop and huggingface_hub discover it immediately.
func ensureHFHubRefsMain(modelDir string) {
	clean := filepath.Clean(modelDir)
	if filepath.Base(filepath.Dir(clean)) != "snapshots" {
		return
	}
	rev := filepath.Base(clean)
	repoDir := filepath.Dir(filepath.Dir(clean))
	if filepath.Base(repoDir) != hfWeMMRepoDirName || rev == "" {
		return
	}
	refsDir := filepath.Join(repoDir, "refs")
	if err := os.MkdirAll(refsDir, 0o755); err != nil {
		return
	}
	refPath := filepath.Join(refsDir, "main")
	if _, err := os.Stat(refPath); err == nil {
		return
	}
	tmp := refPath + ".wememo.tmp"
	if err := os.WriteFile(tmp, []byte(rev), 0o644); err == nil {
		_ = os.Rename(tmp, refPath)
	}
}

func localLlamaServerName() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

// resolveLocalRuntimeBinary finds WeMemo's installed llama-server binary (never falls back to arbitrary PATH).
func resolveLocalRuntimeBinary(localRoot string) string {
	if localRoot == "" {
		localRoot = platform.LocalAIDir()
	}
	want := localLlamaServerName()
	candidates := []string{
		filepath.Join(localRuntimeDir(localRoot), want),
		filepath.Join(localRuntimeDir(localRoot), "build", "bin", want),
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 1024 {
			return p
		}
	}
	return ""
}

// resolveLocalModelFiles locates language GGUF + optional mmproj.gguf across:
// 1. user-configured offline directory (cfg.LocalModelDir),
// 2. standard HuggingFace Hub cache (`~/.cache/huggingface/hub/models--tencent--WeMM-Embedding-Omni-0.9B-GGUF/snapshots/*`),
// 3. standard ModelScope cache (`~/.cache/modelscope/hub/[models/]WeChat-Vision/WeMM-Embedding-Omni-0.9B-GGUF`),
// 4. legacy WeMemo private directory (`<localAIDir>/models/wemm-embedding-omni-0.9b`).
func resolveLocalModelFiles(localRoot, customDir string) (modelDir, langPath, mmprojPath string, totalBytes int64) {
	if localRoot == "" {
		localRoot = platform.LocalAIDir()
	}
	checkDir := func(dir string) (string, string, int64) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return "", "", 0
		}
		var foundLang string
		var langSize int64
		for _, name := range []string{localWeMMLangFile, "language-Q8_0.gguf", "language-Q4_K_M.gguf"} {
			p := filepath.Join(dir, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 500<<20 {
				foundLang = p
				langSize = st.Size()
				break
			}
		}
		if foundLang == "" {
			return "", "", 0
		}
		var foundMM string
		var mmSize int64
		mp := filepath.Join(dir, localWeMMVisionFile)
		if st, err := os.Stat(mp); err == nil && !st.IsDir() && st.Size() > 50<<20 {
			foundMM = mp
			mmSize = st.Size()
		}
		return foundLang, foundMM, langSize + mmSize
	}

	if customDir != "" {
		if l, m, sz := checkDir(customDir); l != "" {
			return customDir, l, m, sz
		}
	}

	// Standard HuggingFace Hub cache (also discovered natively by Unsloth Desktop).
	if hub := hfHubCacheRoot(); hub != "" {
		snapRoot := filepath.Join(hub, hfWeMMRepoDirName, "snapshots")
		if entries, err := os.ReadDir(snapRoot); err == nil {
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				cand := filepath.Join(snapRoot, ent.Name())
				if l, m, sz := checkDir(cand); l != "" {
					return cand, l, m, sz
				}
			}
		}
	}

	// Standard ModelScope Hub cache.
	for _, msRoot := range modelScopeCacheRoots() {
		for _, rel := range []string{
			filepath.Join("models", "WeChat-Vision", "WeMM-Embedding-Omni-0.9B-GGUF"),
			filepath.Join("WeChat-Vision", "WeMM-Embedding-Omni-0.9B-GGUF"),
		} {
			cand := filepath.Join(msRoot, rel)
			if l, m, sz := checkDir(cand); l != "" {
				return cand, l, m, sz
			}
		}
	}

	// Legacy WeMemo private models dir fallback.
	legacyDir := filepath.Join(localRoot, "models", "wemm-embedding-omni-0.9b")
	if l, m, sz := checkDir(legacyDir); l != "" {
		return legacyDir, l, m, sz
	}
	return "", "", "", 0
}

// DeleteLocalAI removes WeMemo's private llama-server runtime (~25 MB) and, when deleteModel
// is true, safely deletes ONLY the WeMM-Embedding-Omni-0.9B-GGUF weight files from the active
// model directory without touching any other models in shared HF/ModelScope caches.
func DeleteLocalAI(localRoot, customModelDir string, deleteModel bool) error {
	if localRoot == "" {
		localRoot = platform.LocalAIDir()
	}
	// Always safe to remove WeMemo's own runtime binaries.
	_ = os.RemoveAll(filepath.Join(localRoot, "runtime"))

	if !deleteModel {
		return nil
	}
	modelDir, _, _, _ := resolveLocalModelFiles(localRoot, customModelDir)
	if modelDir == "" {
		modelDir = localDefaultModelDir(localRoot)
	}
	// Remove only known WeMM-0.9B model files & WeMemo partial files.
	for _, name := range []string{
		localWeMMLangFile,
		"language-Q8_0.gguf",
		"language-Q4_K_M.gguf",
		localWeMMVisionFile,
		localWeMMLangFile + ".wememo.part",
		localWeMMVisionFile + ".wememo.part",
	} {
		_ = os.Remove(filepath.Join(modelDir, name))
	}
	// Prune empty snapshot/repo directories if they belong to our HF repo or private dir.
	clean := filepath.Clean(modelDir)
	if entries, err := os.ReadDir(clean); err == nil && len(entries) == 0 {
		_ = os.Remove(clean)
		parent := filepath.Dir(clean)
		if filepath.Base(parent) == "snapshots" {
			if pEnt, perr := os.ReadDir(parent); perr == nil && len(pEnt) == 0 {
				_ = os.Remove(parent)
				repoDir := filepath.Dir(parent)
				if filepath.Base(repoDir) == hfWeMMRepoDirName {
					// If no blobs directory remains, also prune refs/main and the empty HF repo dir.
					if _, berr := os.Stat(filepath.Join(repoDir, "blobs")); os.IsNotExist(berr) {
						_ = os.Remove(filepath.Join(repoDir, "refs", "main"))
						_ = os.Remove(filepath.Join(repoDir, "refs"))
						if rEnt, rerr := os.ReadDir(repoDir); rerr == nil && len(rEnt) == 0 {
							_ = os.Remove(repoDir)
						}
					}
				}
			}
		}
	}
	return nil
}

// ValidateLocalModelDir verifies a user-selected offline directory contains a valid WeMM-0.9B GGUF model.
func ValidateLocalModelDir(dir string) (langPath, mmprojPath string, totalBytes int64, err error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", "", 0, errors.New("请选择模型所在文件夹")
	}
	st, statErr := os.Stat(dir)
	if statErr != nil || !st.IsDir() {
		return "", "", 0, errors.New("指定路径不是有效文件夹")
	}
	for _, name := range []string{localWeMMLangFile, "language-Q8_0.gguf", "language-Q4_K_M.gguf"} {
		p := filepath.Join(dir, name)
		if fst, ferr := os.Stat(p); ferr == nil && !fst.IsDir() && fst.Size() > 500<<20 {
			langPath = p
			totalBytes += fst.Size()
			break
		}
	}
	if langPath == "" {
		return "", "", 0, fmt.Errorf("未在该目录找到 %s（或 Q4_K_M / Q8_0 模型文件）", localWeMMLangFile)
	}
	mp := filepath.Join(dir, localWeMMVisionFile)
	if fst, ferr := os.Stat(mp); ferr == nil && !fst.IsDir() && fst.Size() > 50<<20 {
		mmprojPath = mp
		totalBytes += fst.Size()
	}
	return langPath, mmprojPath, totalBytes, nil
}

// installLocalAI downloads the pinned llama-server runtime (from Cloudflare R2 with GitHub fallback)
// and WeMM-Embedding-Omni-0.9B-GGUF (Q6_K + mmproj.gguf from ModelScope with HF fallback) with HTTP Range resume.
func installLocalAI(
	ctx context.Context,
	localRoot string,
	customModelDir string,
	report func(LocalAIInstallProgress),
) error {
	if localRoot == "" {
		localRoot = platform.LocalAIDir()
	}
	spec, ok := localRuntimeSpecFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return fmt.Errorf("当前平台 %s/%s 暂不支持自动下载本地推理引擎，请改用远程 API 模式", runtime.GOOS, runtime.GOARCH)
	}

	emit := func(p LocalAIInstallProgress) {
		if report != nil {
			report(p)
		}
	}

	needRuntime := resolveLocalRuntimeBinary(localRoot) == ""
	existingDir, existingLang, existingMM, _ := resolveLocalModelFiles(localRoot, customModelDir)
	needLang := existingLang == ""
	needMM := existingMM == ""

	var totalPlanned int64
	if needRuntime {
		totalPlanned += spec.ApproxBytes
	}
	if needLang {
		totalPlanned += localWeMMLangSize
	}
	if needMM {
		totalPlanned += localWeMMVisionSize
	}
	if totalPlanned == 0 {
		emit(LocalAIInstallProgress{
			Running:    false,
			Stage:      "done",
			StageLabel: "本地多模态引擎与模型已就绪",
			Percent:    100,
		})
		return nil
	}

	var completedPrefix int64
	dlClient := &http.Client{Timeout: 0} // bounded by ctx & per-read progress

	// Step 1: Download & extract llama-server runtime from R2 (with GitHub fallback).
	if needRuntime {
		rtDir := localRuntimeDir(localRoot)
		if err := os.MkdirAll(rtDir, 0o755); err != nil {
			return fmt.Errorf("创建本地引擎目录失败: %w", err)
		}
		arcPath := filepath.Join(rtDir, spec.ArchiveName)
		urls := []string{
			r2LlamaBaseURL + spec.ArchiveName,
			ghLlamaBaseURL + spec.ArchiveName,
		}
		err := downloadWithResume(ctx, dlClient, urls, arcPath, spec.SHA256, func(done, total, bps int64) {
			cur := completedPrefix + done
			pct := int(cur * 100 / max(int64(1), totalPlanned))
			if pct > 99 {
				pct = 99
			}
			emit(LocalAIInstallProgress{
				Running:    true,
				Stage:      "runtime",
				StageLabel: "下载本地推理引擎 (" + pinnedLlamaVersion + ")",
				FileName:   spec.ArchiveName,
				Percent:    pct,
				BytesDone:  cur,
				BytesTotal: totalPlanned,
				SpeedBps:   bps,
				Detail:     fmt.Sprintf("正在从 R2 加速节点拉取 %s", spec.ArchiveName),
			})
		})
		if err != nil {
			return fmt.Errorf("下载本地推理引擎失败: %w", err)
		}
		emit(LocalAIInstallProgress{
			Running:    true,
			Stage:      "extract",
			StageLabel: "解压并校验 llama-server",
			FileName:   spec.ArchiveName,
			Percent:    int((completedPrefix + spec.ApproxBytes) * 100 / max(int64(1), totalPlanned)),
			BytesDone:  completedPrefix + spec.ApproxBytes,
			BytesTotal: totalPlanned,
			Detail:     "仅提取 llama-server 与运行时依赖库",
		})
		if err := extractLlamaServerArchive(arcPath, rtDir); err != nil {
			_ = os.Remove(arcPath)
			return fmt.Errorf("解压本地推理引擎失败: %w", err)
		}
		_ = os.Remove(arcPath)
		if resolveLocalRuntimeBinary(localRoot) == "" {
			return errors.New("解压完成后未找到 llama-server 可执行文件")
		}
		completedPrefix += spec.ApproxBytes
	}

	// Step 2: Download WeMM-Embedding-Omni-0.9B-GGUF (Q6_K + mmproj.gguf) from ModelScope (with HF fallback)
	// into the standard shared HuggingFace Hub snapshot directory (or existing discovered directory).
	modelDir := localDefaultModelDir(localRoot)
	if existingDir != "" && (existingLang != "" || existingMM != "") {
		modelDir = existingDir
	}
	if needLang || needMM {
		if err := os.MkdirAll(modelDir, 0o755); err != nil {
			return fmt.Errorf("创建本地模型目录失败: %w", err)
		}
		ensureHFHubRefsMain(modelDir)
	}

	type modelJob struct {
		stage, label, fileName, sha256 string
		size                           int64
		need                           bool
	}
	jobs := []modelJob{
		{
			stage:    "model",
			label:    "下载 WeMM-0.9B 核心模型 (Q6_K · 1.12 GB)",
			fileName: localWeMMLangFile,
			sha256:   localWeMMLangSHA256,
			size:     localWeMMLangSize,
			need:     needLang,
		},
		{
			stage:    "mmproj",
			label:    "下载视觉多模态编码器 (mmproj · 195 MB)",
			fileName: localWeMMVisionFile,
			sha256:   localWeMMVisionSHA256,
			size:     localWeMMVisionSize,
			need:     needMM,
		},
	}

	for _, job := range jobs {
		if !job.need {
			continue
		}
		dest := filepath.Join(modelDir, job.fileName)
		urls := []string{
			modelScopeWeMMBaseURL + job.fileName,
			hfWeMMBaseURL + job.fileName,
		}
		err := downloadWithResume(ctx, dlClient, urls, dest, job.sha256, func(done, total, bps int64) {
			cur := completedPrefix + done
			pct := int(cur * 100 / max(int64(1), totalPlanned))
			if pct > 99 {
				pct = 99
			}
			emit(LocalAIInstallProgress{
				Running:    true,
				Stage:      job.stage,
				StageLabel: job.label,
				FileName:   job.fileName,
				Percent:    pct,
				BytesDone:  cur,
				BytesTotal: totalPlanned,
				SpeedBps:   bps,
				Detail:     fmt.Sprintf("支持断点续传 · ModelScope 国内直连 (%s)", job.fileName),
			})
		})
		if err != nil {
			return fmt.Errorf("下载 %s 失败: %w", job.fileName, err)
		}
		completedPrefix += job.size
	}

	emit(LocalAIInstallProgress{
		Running:    false,
		Stage:      "done",
		StageLabel: "本地多模态引擎安装完成（已支持断网/内网运行）",
		Percent:    100,
		BytesDone:  totalPlanned,
		BytesTotal: totalPlanned,
	})
	return nil
}

func downloadWithResume(
	ctx context.Context,
	client *http.Client,
	urls []string,
	destPath string,
	expectedSHA256 string,
	onProgress func(done, total, speedBps int64),
) error {
	// If final file already exists and matches SHA-256, skip immediately.
	if expectedSHA256 != "" {
		if ok, _ := verifyFileSHA256(destPath, expectedSHA256); ok {
			if st, err := os.Stat(destPath); err == nil && onProgress != nil {
				onProgress(st.Size(), st.Size(), 0)
			}
			return nil
		}
	}

	// Use a WeMemo-scoped temp suffix so partial downloads never clash with
	// huggingface_hub/Unsloth `.locks` or `blobs/*.incomplete` files.
	partPath := destPath + ".wememo.part"
	var lastErr error
	for _, rawURL := range urls {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := downloadOneURLWithResume(ctx, client, rawURL, partPath, onProgress)
		if err != nil {
			lastErr = err
			if errors.Is(err, context.Canceled) {
				return err
			}
			continue
		}
		if expectedSHA256 != "" {
			ok, got := verifyFileSHA256(partPath, expectedSHA256)
			if !ok {
				_ = os.Remove(partPath)
				lastErr = fmt.Errorf("SHA-256 校验失败: got %s want %s", got, expectedSHA256)
				continue
			}
		}
		// Remove any pre-existing invalid destination file first so os.Rename succeeds on Windows.
		_ = os.Remove(destPath)
		if err := os.Rename(partPath, destPath); err != nil {
			return err
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("所有下载地址均不可用")
	}
	return lastErr
}

func downloadOneURLWithResume(
	ctx context.Context,
	client *http.Client,
	rawURL string,
	partPath string,
	onProgress func(done, total, speedBps int64),
) error {
	var existing int64
	if st, err := os.Stat(partPath); err == nil && !st.IsDir() {
		existing = st.Size()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "WeMemo/0.0.1")
	if existing > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", existing))
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// If server rejected Range (416), maybe file is already complete or corrupted; restart cleanly.
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && existing > 0 {
		_ = os.Remove(partPath)
		return downloadOneURLWithResume(ctx, client, rawURL, partPath, onProgress)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	flags := os.O_CREATE | os.O_WRONLY
	var startOffset int64
	if resp.StatusCode == http.StatusPartialContent && existing > 0 {
		flags |= os.O_APPEND
		startOffset = existing
	} else {
		flags |= os.O_TRUNC
		startOffset = 0
	}

	f, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	var totalSize int64
	if resp.ContentLength > 0 {
		totalSize = startOffset + resp.ContentLength
	}

	buf := make([]byte, 256*1024)
	done := startOffset
	lastTick := time.Now()
	lastBytes := done
	var speed int64

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
			if now := time.Now(); now.Sub(lastTick) >= 250*time.Millisecond {
				dt := now.Sub(lastTick).Seconds()
				if dt > 0 {
					speed = int64(float64(done-lastBytes) / dt)
				}
				lastTick = now
				lastBytes = done
				if onProgress != nil {
					onProgress(done, totalSize, speed)
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				if onProgress != nil {
					onProgress(done, totalSize, speed)
				}
				return f.Sync()
			}
			return rerr
		}
	}
}

func verifyFileSHA256(path, expectedHex string) (bool, string) {
	f, err := os.Open(path)
	if err != nil {
		return false, ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, ""
	}
	got := hex.EncodeToString(h.Sum(nil))
	return strings.EqualFold(got, strings.TrimSpace(expectedHex)), got
}

// shouldKeepLlamaRuntimeFile keeps only llama-server and required shared libraries / shaders,
// skipping ~30 unused CLI binaries to minimize disk footprint.
func shouldKeepLlamaRuntimeFile(base string) bool {
	low := strings.ToLower(base)
	if low == "llama-server" || low == "llama-server.exe" {
		return true
	}
	if strings.HasSuffix(low, ".dll") ||
		strings.HasSuffix(low, ".dylib") ||
		strings.HasSuffix(low, ".metal") ||
		strings.HasSuffix(low, ".metallib") ||
		strings.HasSuffix(low, ".so") ||
		strings.Contains(low, ".so.") {
		return true
	}
	return false
}

func extractLlamaServerArchive(archivePath, destDir string) error {
	low := strings.ToLower(archivePath)
	if strings.HasSuffix(low, ".zip") {
		return extractLlamaZip(archivePath, destDir)
	}
	if strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz") {
		return extractLlamaTarGz(archivePath, destDir)
	}
	return fmt.Errorf("不支持的压缩包格式: %s", filepath.Base(archivePath))
}

func extractLlamaZip(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(f.Name)
		if !shouldKeepLlamaRuntimeFile(base) {
			continue
		}
		target := filepath.Join(destDir, base)
		if !strings.HasPrefix(filepath.Clean(target), filepath.Clean(destDir)+string(os.PathSeparator)) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.EqualFold(base, "llama-server") || strings.EqualFold(base, "llama-server.exe") {
			mode = 0o755
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			rc.Close()
			return err
		}
		_, cerr := io.Copy(out, rc)
		out.Close()
		rc.Close()
		if cerr != nil {
			return cerr
		}
	}
	return nil
}

func extractLlamaTarGz(tarGzPath, destDir string) error {
	f, err := os.Open(tarGzPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	cleanDest := filepath.Clean(destDir)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		base := filepath.Base(hdr.Name)
		if !shouldKeepLlamaRuntimeFile(base) {
			continue
		}
		target := filepath.Join(destDir, base)
		if !strings.HasPrefix(filepath.Clean(target), cleanDest+string(os.PathSeparator)) {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeReg, tar.TypeRegA:
			mode := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 || base == "llama-server" {
				mode = 0o755
			}
			_ = os.Remove(target)
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			out.Close()
		case tar.TypeSymlink:
			linkTarget := filepath.Base(hdr.Linkname)
			if linkTarget == "" || linkTarget == "." || linkTarget == ".." {
				continue
			}
			_ = os.Remove(target)
			_ = os.Symlink(linkTarget, target)
		}
	}
	return nil
}
