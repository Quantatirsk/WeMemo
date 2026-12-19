package localai

import (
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

// GGUFSpec describes a local GGUF artifact discoverable across custom, HF Hub, ModelScope, and private caches.
type GGUFSpec struct {
	Subdir      string   // fallback subdirectory under localRoot/models/<Subdir>
	FileName    string   // exact canonical GGUF filename
	MatchHint   string   // optional fuzzy match substring when scanning customDir
	HFRepoDir   string   // primary HuggingFace Hub repo directory (e.g. "models--org--repo")
	HFAltRepos  []string // optional secondary HF Hub repo directories
	HFCommitRev string   // commit revision under snapshots/<rev>
	MSRepoPaths []string // ModelScope relative paths (e.g. "org/repo")
	MinBytes    int64    // minimum plausible file size to ignore truncated/placeholder files
}

// DownloadJob describes one resumable model-artifact download step inside InstallBundle.
type DownloadJob struct {
	Stage       string
	Label       string
	FileName    string
	DestPath    string
	HFRepoDir   string
	URLs        []string
	SHA256      string
	ApproxBytes int64
	Detail      string
}

// InstallProgress reports unified resumable runtime + model download progress.
type InstallProgress struct {
	Running    bool
	Stage      string // "idle"|"runtime"|"model"|"mmproj"|"draft"|"done"|"canceled"|"error"
	StageLabel string
	FileName   string
	Percent    int
	BytesDone  int64
	BytesTotal int64
	SpeedBps   int64
	Detail     string
	Error      string
}

// HFHubCacheRoot returns the standard HuggingFace Hub cache directory (`~/.cache/huggingface/hub`).
func HFHubCacheRoot() string {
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

// ModelScopeCacheRoots returns standard ModelScope local cache directories.
func ModelScopeCacheRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("MODELSCOPE_CACHE")); v != "" {
		roots = append(roots, v)
	}
	if home := platform.RealUserHome(); home != "" {
		roots = append(roots, filepath.Join(home, ".cache", "modelscope", "hub"))
	}
	return roots
}

// DefaultDestPath returns the standard HF Hub snapshot path for spec (falling back to localRoot/models/<Subdir>).
func DefaultDestPath(localRoot string, spec GGUFSpec) string {
	if hub := HFHubCacheRoot(); hub != "" && spec.HFRepoDir != "" {
		rev := strings.TrimSpace(spec.HFCommitRev)
		if rev == "" {
			rev = "main"
		}
		return filepath.Join(hub, spec.HFRepoDir, "snapshots", rev, spec.FileName)
	}
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	return filepath.Join(localRoot, "models", spec.Subdir, spec.FileName)
}

// EnsureHFHubRefsMain writes `<repo>/refs/main` atomically when downloading into the
// standard HuggingFace Hub cache so Unsloth Desktop and huggingface_hub discover it immediately.
func EnsureHFHubRefsMain(modelDir, repoDirName string) {
	clean := filepath.Clean(modelDir)
	if filepath.Base(filepath.Dir(clean)) != "snapshots" {
		return
	}
	rev := filepath.Base(clean)
	repoDir := filepath.Dir(filepath.Dir(clean))
	if repoDirName == "" || filepath.Base(repoDir) != repoDirName || rev == "" {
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

// PruneEmptyHFModelDirs removes empty snapshot/refs/repo directories belonging to repoDirName
// after deleting a model file, leaving unrelated HF cache entries and blobs untouched.
func PruneEmptyHFModelDirs(modelDir, repoDirName string) {
	clean := filepath.Clean(modelDir)
	if entries, err := os.ReadDir(clean); err == nil && len(entries) == 0 {
		_ = os.Remove(clean)
		parent := filepath.Dir(clean)
		if filepath.Base(parent) == "snapshots" {
			if pEnt, perr := os.ReadDir(parent); perr == nil && len(pEnt) == 0 {
				_ = os.Remove(parent)
				repoDir := filepath.Dir(parent)
				if repoDirName != "" && filepath.Base(repoDir) == repoDirName {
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
}

// FindGGUF searches customDir -> HuggingFace Hub cache -> ModelScope cache -> private localRoot
// for a valid GGUF artifact matching spec.
func FindGGUF(localRoot, customDir string, spec GGUFSpec) string {
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	checkFile := func(p string) string {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > spec.MinBytes {
			return p
		}
		return ""
	}

	if d := strings.TrimSpace(customDir); d != "" {
		if p := checkFile(filepath.Join(d, spec.FileName)); p != "" {
			return p
		}
		if spec.MatchHint != "" {
			if entries, err := os.ReadDir(d); err == nil {
				for _, ent := range entries {
					if ent.IsDir() {
						continue
					}
					low := strings.ToLower(ent.Name())
					if strings.HasSuffix(low, ".gguf") &&
						!strings.Contains(low, "mmproj") &&
						!strings.Contains(low, "dflash") &&
						!strings.Contains(low, "draft") &&
						strings.Contains(low, spec.MatchHint) {
						if p := checkFile(filepath.Join(d, ent.Name())); p != "" {
							return p
						}
					}
				}
			}
		}
	}

	if hub := HFHubCacheRoot(); hub != "" {
		repos := make([]string, 0, 1+len(spec.HFAltRepos))
		if spec.HFRepoDir != "" {
			repos = append(repos, spec.HFRepoDir)
		}
		repos = append(repos, spec.HFAltRepos...)
		for _, repo := range repos {
			if repo == "" {
				continue
			}
			snapRoot := filepath.Join(hub, repo, "snapshots")
			if entries, err := os.ReadDir(snapRoot); err == nil {
				for _, ent := range entries {
					if !ent.IsDir() {
						continue
					}
					if p := checkFile(filepath.Join(snapRoot, ent.Name(), spec.FileName)); p != "" {
						return p
					}
				}
			}
		}
	}

	for _, msRoot := range ModelScopeCacheRoots() {
		for _, rel := range spec.MSRepoPaths {
			if rel == "" {
				continue
			}
			for _, cand := range []string{
				filepath.Join(msRoot, "models", rel, spec.FileName),
				filepath.Join(msRoot, rel, spec.FileName),
			} {
				if p := checkFile(cand); p != "" {
					return p
				}
			}
		}
	}

	if spec.Subdir != "" {
		for _, cand := range []string{
			filepath.Join(localRoot, "models", spec.Subdir, spec.FileName),
			filepath.Join(localRoot, "chat-models", spec.Subdir, spec.FileName),
		} {
			if p := checkFile(cand); p != "" {
				return p
			}
		}
	}
	return ""
}

// DeleteModelFiles safely removes ONLY the specified GGUF artifacts (and their `.wememo.part` files),
// prunes empty HF snapshot dirs, and reclaims the shared llama-server runtime if no models remain.
func DeleteModelFiles(localRoot, customDir string, specs ...GGUFSpec) error {
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	var firstErr error
	recordErr := func(err error) {
		if err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}

	removeArtifact := func(filePath, hfRepo string) {
		recordErr(os.Remove(filePath))
		recordErr(os.Remove(filePath + ".wememo.part"))
		PruneEmptyHFModelDirs(filepath.Dir(filePath), hfRepo)
	}

	for _, spec := range specs {
		if spec.FileName == "" {
			continue
		}
		if d := strings.TrimSpace(customDir); d != "" {
			// Respect explicit customDir isolation without touching shared HF/ModelScope caches.
			removeArtifact(filepath.Join(d, spec.FileName), "")
			if spec.MatchHint != "" {
				if entries, err := os.ReadDir(d); err == nil {
					for _, ent := range entries {
						if ent.IsDir() {
							continue
						}
						low := strings.ToLower(ent.Name())
						if strings.HasSuffix(low, ".gguf") &&
							!strings.Contains(low, "mmproj") &&
							!strings.Contains(low, "dflash") &&
							!strings.Contains(low, "draft") &&
							strings.Contains(low, spec.MatchHint) {
							removeArtifact(filepath.Join(d, ent.Name()), "")
						}
					}
				}
			}
			continue
		}

		// Delete active discovered path if present.
		if p := FindGGUF(localRoot, "", spec); p != "" {
			removeArtifact(p, spec.HFRepoDir)
		}
		// Clean up partial downloads at default destinations.
		for _, dest := range []string{
			DefaultDestPath(localRoot, spec),
			filepath.Join(localRoot, "models", spec.Subdir, spec.FileName),
			filepath.Join(localRoot, "chat-models", spec.Subdir, spec.FileName),
		} {
			removeArtifact(dest, spec.HFRepoDir)
		}
	}

	RemoveRuntimeIfUnused(localRoot)
	return firstErr
}

// InstallBundle ensures the shared llama-server runtime and downloads all pending DownloadJobs
// sequentially with unified byte progress, HTTP Range resume, and SHA-256 verification.
func InstallBundle(
	ctx context.Context,
	localRoot string,
	jobs []DownloadJob,
	doneLabel string,
	report func(InstallProgress),
) error {
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	if !Supported() {
		return fmt.Errorf("当前平台 %s/%s 暂不支持自动下载本地推理引擎，请改用云端模型", runtime.GOOS, runtime.GOARCH)
	}
	emit := func(p InstallProgress) {
		if report != nil {
			report(p)
		}
	}

	needRuntime := ResolveRuntimeBinary(localRoot) == ""
	var totalPlanned int64
	if needRuntime {
		totalPlanned += ApproxRuntimeBytes()
	}
	for _, j := range jobs {
		totalPlanned += j.ApproxBytes
	}
	if totalPlanned <= 0 {
		totalPlanned = 1
	}

	var completedPrefix int64
	if needRuntime {
		rtApprox := ApproxRuntimeBytes()
		emit(InstallProgress{
			Running:    true,
			Stage:      "runtime",
			StageLabel: "下载本地推理组件",
			Percent:    1,
			BytesTotal: totalPlanned,
			Detail:     "首次安装需下载约 20 MB 推理组件",
		})
		if _, err := EnsureRuntimeBinary(ctx, localRoot, func(done, total, bps int64) {
			cur := completedPrefix + done
			pct := int(cur * 100 / max(int64(1), totalPlanned))
			if pct > 99 {
				pct = 99
			}
			emit(InstallProgress{
				Running:    true,
				Stage:      "runtime",
				StageLabel: "下载本地推理组件",
				Percent:    pct,
				BytesDone:  cur,
				BytesTotal: totalPlanned,
				SpeedBps:   bps,
				Detail:     "正在下载本地推理组件（支持断点续传）",
			})
		}); err != nil {
			return err
		}
		completedPrefix += rtApprox
	}

	dlClient := &http.Client{Timeout: 0}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		destDir := filepath.Dir(job.DestPath)
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return fmt.Errorf("创建模型目录失败: %w", err)
		}
		if job.HFRepoDir != "" {
			EnsureHFHubRefsMain(destDir, job.HFRepoDir)
		}
		detail := job.Detail
		if detail == "" {
			detail = fmt.Sprintf("支持断点续传 · 国内高速直连 (%s)", job.FileName)
		}
		err := downloadWithResume(ctx, dlClient, job.URLs, job.DestPath, job.SHA256, func(done, total, bps int64) {
			cur := completedPrefix + done
			pct := int(cur * 100 / max(int64(1), totalPlanned))
			if pct > 99 {
				pct = 99
			}
			emit(InstallProgress{
				Running:    true,
				Stage:      job.Stage,
				StageLabel: job.Label,
				FileName:   job.FileName,
				Percent:    pct,
				BytesDone:  cur,
				BytesTotal: totalPlanned,
				SpeedBps:   bps,
				Detail:     detail,
			})
		})
		if err != nil {
			return fmt.Errorf("下载 %s 失败: %w", job.FileName, err)
		}
		completedPrefix += job.ApproxBytes
	}

	if doneLabel == "" {
		doneLabel = "本地模型安装完成（已支持离线使用）"
	}
	emit(InstallProgress{
		Running:    false,
		Stage:      "done",
		StageLabel: doneLabel,
		Percent:    100,
		BytesDone:  totalPlanned,
		BytesTotal: totalPlanned,
	})
	return nil
}

// DownloadFileWithResume downloads a file with multi-mirror fallback, HTTP Range resume, and optional SHA-256 check.
func DownloadFileWithResume(ctx context.Context, urls []string, destPath, expectedSHA256 string, onProgress func(done, total, bps int64)) error {
	dlClient := &http.Client{Timeout: 0}
	return downloadWithResume(ctx, dlClient, urls, destPath, expectedSHA256, onProgress)
}

func downloadWithResume(
	ctx context.Context,
	client *http.Client,
	urls []string,
	destPath string,
	expectedSHA256 string,
	onProgress func(done, total, speedBps int64),
) error {
	if expectedSHA256 != "" {
		if ok, _ := verifyFileSHA256(destPath, expectedSHA256); ok {
			if st, err := os.Stat(destPath); err == nil && onProgress != nil {
				onProgress(st.Size(), st.Size(), 0)
			}
			return nil
		}
	}

	partPath := destPath + ".wememo.part"
	var lastErr error
	for _, rawURL := range urls {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := downloadOneURLWithResume(ctx, client, rawURL, partPath, onProgress, true)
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
	allow416Retry bool,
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

	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && existing > 0 && allow416Retry {
		if rerr := os.Remove(partPath); rerr != nil && !os.IsNotExist(rerr) {
			return fmt.Errorf("HTTP 416 且清理断点文件失败: %w", rerr)
		}
		return downloadOneURLWithResume(ctx, client, rawURL, partPath, onProgress, false)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	flags := os.O_CREATE | os.O_WRONLY
	var startOffset int64
	if resp.StatusCode == http.StatusPartialContent && existing > 0 {
		if cr := strings.TrimSpace(resp.Header.Get("Content-Range")); cr == "" || strings.HasPrefix(cr, fmt.Sprintf("bytes %d-", existing)) {
			flags |= os.O_APPEND
			startOffset = existing
		} else {
			flags |= os.O_TRUNC
			startOffset = 0
		}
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
