package localai

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"wememo/internal/platform"
)

const (
	// PinnedLlamaVersion is the verified llama.cpp release used by both KG embedding and Assistant chat.
	PinnedLlamaVersion = "b13494"

	r2LlamaBaseURL = "https://software.cdn.ieeio.com/wememo/llama-cpp/" + PinnedLlamaVersion + "/"
	ghLlamaBaseURL = "https://github.com/ggml-org/llama.cpp/releases/download/" + PinnedLlamaVersion + "/"
)

type runtimeSpec struct {
	ArchiveName string
	SHA256      string
	ApproxBytes int64
}

func runtimeSpecFor(goos, goarch string) (runtimeSpec, bool) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return runtimeSpec{
			ArchiveName: "llama-" + PinnedLlamaVersion + "-bin-macos-arm64.tar.gz",
			SHA256:      "053381b49aa55299ff5027523268c7b7f9ead1b5be71856a2ba221b5f4ee2318",
			ApproxBytes: 17_800_000,
		}, true
	case "windows/amd64":
		return runtimeSpec{
			ArchiveName: "llama-" + PinnedLlamaVersion + "-bin-win-vulkan-x64.zip",
			SHA256:      "8f818781ad7e71cd4456761a57a8dde9b070dc4ec925d8aa76fc5ba84985452f",
			ApproxBytes: 31_000_000,
		}, true
	case "windows/arm64":
		return runtimeSpec{
			ArchiveName: "llama-" + PinnedLlamaVersion + "-bin-win-vulkan-arm64.zip",
			SHA256:      "f9a75fa87c915c50b29daf6b4da09c0667f0400435399292717d1bdb0b5b932e",
			ApproxBytes: 19_200_000,
		}, true
	case "linux/amd64":
		return runtimeSpec{
			ArchiveName: "llama-" + PinnedLlamaVersion + "-bin-ubuntu-x64.tar.gz",
			SHA256:      "915b07b75f909bde5609a7632738b19c3beff3f802b0af9cf014d39669248cb1",
			ApproxBytes: 24_700_000,
		}, true
	case "linux/arm64":
		return runtimeSpec{
			ArchiveName: "llama-" + PinnedLlamaVersion + "-bin-ubuntu-arm64.tar.gz",
			SHA256:      "179c2aaeb235d3831b5f15a227c6a8adefcece5e9a95059697d8b1503719ce4e",
			ApproxBytes: 20_200_000,
		}, true
	default:
		return runtimeSpec{}, false
	}
}

func runtimeDir(localRoot string) string {
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	return filepath.Join(localRoot, "runtime", PinnedLlamaVersion)
}

func llamaServerExeName() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

var (
	runtimeDownloadMu sync.Mutex

	knownReposMu sync.RWMutex
	knownHFRepos = make(map[string]struct{})
	knownMSPaths = make(map[string]struct{})
)

// RegisterKnownModelRepo registers a model's HF Hub repo directory name and ModelScope relative paths
// so shared runtime cleanup preserves llama-server while ANY registered KG or Assistant GGUF exists.
func RegisterKnownModelRepo(hfRepo string, msRelPaths ...string) {
	knownReposMu.Lock()
	defer knownReposMu.Unlock()
	if r := strings.TrimSpace(hfRepo); r != "" {
		knownHFRepos[r] = struct{}{}
	}
	for _, rel := range msRelPaths {
		if r := strings.TrimSpace(rel); r != "" {
			knownMSPaths[r] = struct{}{}
		}
	}
}

// Supported reports whether the current OS/arch supports auto-downloading llama-server.
func Supported() bool {
	_, ok := runtimeSpecFor(runtime.GOOS, runtime.GOARCH)
	return ok
}

// ApproxRuntimeBytes returns the approximate download size of the pinned llama-server archive.
func ApproxRuntimeBytes() int64 {
	spec, ok := runtimeSpecFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return 0
	}
	return spec.ApproxBytes
}

// ResolveRuntimeBinary locates WeMemo's installed pinned llama-server binary (never arbitrary PATH).
func ResolveRuntimeBinary(localRoot string) string {
	rtDir := runtimeDir(localRoot)
	want := llamaServerExeName()
	for _, p := range []string{
		filepath.Join(rtDir, want),
		filepath.Join(rtDir, "build", "bin", want),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 1024 {
			return p
		}
	}
	return ""
}

// EnsureRuntimeBinary downloads and extracts the pinned llama-server runtime if missing.
// Serialized across KG and Assistant callers so concurrent installs never corrupt partial files.
func EnsureRuntimeBinary(ctx context.Context, localRoot string, onProgress func(done, total, bps int64)) (string, error) {
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	runtimeDownloadMu.Lock()
	defer runtimeDownloadMu.Unlock()

	if bin := ResolveRuntimeBinary(localRoot); bin != "" {
		return bin, nil
	}
	spec, ok := runtimeSpecFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return "", fmt.Errorf("当前平台 %s/%s 暂不支持自动下载本地推理引擎", runtime.GOOS, runtime.GOARCH)
	}
	rtDir := runtimeDir(localRoot)
	if err := os.MkdirAll(rtDir, 0o755); err != nil {
		return "", fmt.Errorf("创建本地引擎目录失败: %w", err)
	}
	arcPath := filepath.Join(rtDir, spec.ArchiveName)
	urls := []string{
		r2LlamaBaseURL + spec.ArchiveName,
		ghLlamaBaseURL + spec.ArchiveName,
	}
	dlClient := &http.Client{Timeout: 0}
	if err := downloadWithResume(ctx, dlClient, urls, arcPath, spec.SHA256, onProgress); err != nil {
		return "", fmt.Errorf("下载本地推理引擎失败: %w", err)
	}
	if err := extractLlamaServerArchive(arcPath, rtDir); err != nil {
		_ = os.Remove(arcPath)
		return "", fmt.Errorf("解压本地推理引擎失败: %w", err)
	}
	_ = os.Remove(arcPath)
	bin := ResolveRuntimeBinary(localRoot)
	if bin == "" {
		return "", errors.New("解压完成后未找到本地推理组件")
	}
	return bin, nil
}

// HasAnyInstalledModel reports whether any GGUF model weight exists in registered HF/ModelScope caches
// or inside WeMemo's private localRoot model directories.
func HasAnyInstalledModel(localRoot string) bool {
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	knownReposMu.RLock()
	hfRepos := make([]string, 0, len(knownHFRepos))
	for r := range knownHFRepos {
		hfRepos = append(hfRepos, r)
	}
	msRels := make([]string, 0, len(knownMSPaths))
	for r := range knownMSPaths {
		msRels = append(msRels, r)
	}
	knownReposMu.RUnlock()

	if hub := HFHubCacheRoot(); hub != "" {
		for _, repo := range hfRepos {
			snapDir := filepath.Join(hub, repo, "snapshots")
			if entries, err := os.ReadDir(snapDir); err == nil {
				for _, ent := range entries {
					if !ent.IsDir() {
						continue
					}
					if dirHasGGUF(filepath.Join(snapDir, ent.Name())) {
						return true
					}
				}
			}
		}
	}
	for _, msRoot := range ModelScopeCacheRoots() {
		for _, rel := range msRels {
			for _, cand := range []string{filepath.Join(msRoot, "models", rel), filepath.Join(msRoot, rel)} {
				if dirHasGGUF(cand) {
					return true
				}
			}
		}
	}
	for _, sub := range []string{filepath.Join(localRoot, "models"), filepath.Join(localRoot, "chat-models")} {
		if dirHasGGUF(sub) {
			return true
		}
		entries, err := os.ReadDir(sub)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() && dirHasGGUF(filepath.Join(sub, ent.Name())) {
				return true
			}
		}
	}
	return false
}

// RemoveRuntimeIfUnused removes localRoot/runtime when no local GGUF models remain installed.
func RemoveRuntimeIfUnused(localRoot string) {
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	if !HasAnyInstalledModel(localRoot) {
		_ = os.RemoveAll(filepath.Join(localRoot, "runtime"))
	}
}

func dirHasGGUF(dir string) bool {
	files, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, f := range files {
		if !f.IsDir() && strings.HasSuffix(strings.ToLower(f.Name()), ".gguf") {
			return true
		}
	}
	return false
}

func shouldKeepLlamaRuntimeFile(base string) bool {
	low := strings.ToLower(base)
	if low == "llama-server" || low == "llama-server.exe" {
		return true
	}
	return strings.HasSuffix(low, ".dll") ||
		strings.HasSuffix(low, ".dylib") ||
		strings.HasSuffix(low, ".metal") ||
		strings.HasSuffix(low, ".metallib") ||
		strings.HasSuffix(low, ".so") ||
		strings.Contains(low, ".so.")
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

	cleanDest := filepath.Clean(destDir)
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(f.Name)
		if !shouldKeepLlamaRuntimeFile(base) {
			continue
		}
		target := filepath.Join(destDir, base)
		if !strings.HasPrefix(filepath.Clean(target), cleanDest+string(os.PathSeparator)) {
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
