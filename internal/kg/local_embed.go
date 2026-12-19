package kg

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"wememo/internal/localai"
	"wememo/internal/platform"
)

// localEmbedRunner manages the WeMM-Embedding-Omni-0.9B-GGUF embedding profile on top of
// localai.LlamaSupervisor (inheriting stop-race guards, active-op refcounting, and 5-min idle sleep).
type localEmbedRunner struct {
	mu           sync.Mutex
	localRoot    string
	customDir    string
	cpuFallback  bool
	hasVision    bool
	visionCached bool
	sup          *localai.LlamaSupervisor
}

func newLocalEmbedRunner(localRoot, customModelDir string) *localEmbedRunner {
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	return &localEmbedRunner{
		localRoot: localRoot,
		customDir: strings.TrimSpace(customModelDir),
		sup:       localai.NewLlamaSupervisor(localai.DefaultIdleTimeout),
	}
}

func (r *localEmbedRunner) SetCustomModelDir(dir string) {
	if r == nil {
		return
	}
	trimmed := strings.TrimSpace(dir)
	r.mu.Lock()
	changed := r.customDir != trimmed
	r.customDir = trimmed
	r.visionCached = false
	if changed {
		r.cpuFallback = false
	}
	r.mu.Unlock()
	if changed {
		r.Stop()
	}
}

func (r *localEmbedRunner) Status(install LocalAIInstallProgress) LocalAIStatus {
	supported := localai.Supported()
	running, accel := r.sup.RunningState()

	r.mu.Lock()
	customDir := r.customDir
	r.mu.Unlock()

	rtBin := localai.ResolveRuntimeBinary(r.localRoot)
	modelDir, langPath, mmprojPath, modelBytes := resolveLocalModelFiles(r.localRoot, customDir)
	r.mu.Lock()
	r.hasVision = mmprojPath != ""
	r.visionCached = langPath != ""
	r.mu.Unlock()

	note := ""
	if !supported {
		note = fmt.Sprintf("当前平台 %s/%s 暂不支持内置本地引擎，请使用云端模型", runtime.GOOS, runtime.GOARCH)
	}
	return LocalAIStatus{
		Supported:        supported,
		UnsupportedNote:  note,
		RuntimeInstalled: rtBin != "",
		RuntimeVersion:   localai.PinnedLlamaVersion,
		RuntimePath:      rtBin,
		ModelInstalled:   langPath != "",
		VisionInstalled:  mmprojPath != "",
		ModelDir:         modelDir,
		ModelFile:        filepath.Base(langPath),
		ModelBytes:       modelBytes,
		Ready:            rtBin != "" && langPath != "",
		Running:          running,
		AccelMode:        accel,
		IdleSleepMin:     int(localai.DefaultIdleTimeout / time.Minute),
		Install:          install,
	}
}

// VisionSupportedCached returns whether the active local model supports vision without
// re-walking model directories on every image embed.
func (r *localEmbedRunner) VisionSupportedCached() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	if r.visionCached {
		ok := r.hasVision
		r.mu.Unlock()
		return ok
	}
	customDir := r.customDir
	r.mu.Unlock()

	_, langPath, mmprojPath, _ := resolveLocalModelFiles(r.localRoot, customDir)
	if langPath == "" {
		return true
	}
	r.mu.Lock()
	r.hasVision = mmprojPath != ""
	r.visionCached = true
	ok := r.hasVision
	r.mu.Unlock()
	return ok
}

// AcquireOp / Touch / ReleaseOp guard active embedding batches from idle sleep.
func (r *localEmbedRunner) AcquireOp() {
	if r != nil && r.sup != nil {
		r.sup.AcquireOp()
	}
}
func (r *localEmbedRunner) Touch() {
	if r != nil && r.sup != nil {
		r.sup.Touch()
	}
}
func (r *localEmbedRunner) ReleaseOp() {
	if r != nil && r.sup != nil {
		r.sup.ReleaseOp()
	}
}

// EnsureRunning wakes llama-server lazily if needed and returns its loopback endpoint & API key.
func (r *localEmbedRunner) EnsureRunning(ctx context.Context) (endpoint, apiKey string, err error) {
	if r == nil || r.sup == nil {
		return "", "", errors.New("本地向量引擎未初始化")
	}
	if ep, key, _, ok := r.sup.RunningEndpoint(""); ok {
		return ep, key, nil
	}

	var outEP, outKey string
	serr := r.sup.SerializeStart(func() error {
		if ep, key, _, ok := r.sup.RunningEndpoint(""); ok {
			outEP, outKey = ep, key
			return nil
		}
		if r.sup.IsClosed() {
			return errors.New("本地向量引擎已关闭")
		}
		r.mu.Lock()
		customDir := r.customDir
		forceCPU := r.cpuFallback
		r.mu.Unlock()

		rtBin := localai.ResolveRuntimeBinary(r.localRoot)
		if rtBin == "" {
			return errors.New("尚未安装本地推理引擎，请先在「设置」中点击一键下载并启用")
		}
		_, langPath, mmprojPath, _ := resolveLocalModelFiles(r.localRoot, customDir)
		if langPath == "" {
			return errors.New("尚未安装本地 WeMM-0.9B 模型，请先下载或导入离线模型目录")
		}

		startGen, err := r.sup.PrepareFreshStart()
		if err != nil {
			return err
		}
		loadedKey := langPath + "|" + mmprojPath

		tryGPU := !forceCPU && (runtime.GOOS == "darwin" || runtime.GOOS == "windows")
		if tryGPU {
			ep, key, gerr := r.sup.StartOnce(ctx, startGen, rtBin, loadedKey, nil, 25*time.Second, 150*time.Millisecond, func(port int) ([]string, string) {
				return buildLocalLlamaArgs(langPath, mmprojPath, port, true)
			})
			if gerr == nil {
				r.mu.Lock()
				r.hasVision = mmprojPath != ""
				r.visionCached = true
				r.mu.Unlock()
				outEP, outKey = ep, key
				return nil
			}
			if ctx.Err() != nil || errors.Is(gerr, context.Canceled) {
				return context.Canceled
			}
			r.mu.Lock()
			r.cpuFallback = true
			r.mu.Unlock()
		}

		ep, key, cerr := r.sup.StartOnce(ctx, startGen, rtBin, loadedKey, nil, 25*time.Second, 150*time.Millisecond, func(port int) ([]string, string) {
			return buildLocalLlamaArgs(langPath, mmprojPath, port, false)
		})
		if cerr != nil {
			return cerr
		}
		r.mu.Lock()
		r.hasVision = mmprojPath != ""
		r.visionCached = true
		r.mu.Unlock()
		outEP, outKey = ep, key
		return nil
	})
	return outEP, outKey, serr
}

// Stop terminates the managed llama-server child process and releases all RAM.
func (r *localEmbedRunner) Stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.visionCached = false
	r.mu.Unlock()
	if r.sup != nil {
		r.sup.Stop()
	}
}

// Close permanently shuts down the runner so no concurrent cold start can respawn a child.
func (r *localEmbedRunner) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.visionCached = false
	r.mu.Unlock()
	if r.sup != nil {
		r.sup.Close()
	}
}

// buildLocalLlamaArgs selects optimal memory, batching (-np 4 avoids slow GGML CPU GEMV),
// thread budget, and GPU flags for WeMM-0.9B multimodal embedding.
func buildLocalLlamaArgs(langPath, mmprojPath string, port int, useGPU bool) ([]string, string) {
	threads := localai.DefaultCPUThreads()
	args := []string{
		"--model", langPath,
		"--embedding",
		"--pooling", "last",
		"--image-min-tokens", "64",
		"--image-max-tokens", "512",
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--no-webui",
		"-t", strconv.Itoa(threads),
	}
	if mmprojPath != "" {
		args = append(args, "--mmproj", mmprojPath)
	}

	accelMode := "cpu"
	if useGPU && runtime.GOOS == "darwin" {
		accelMode = "metal"
		args = append(args, "-ngl", "99", "-np", "4", "-c", "8192", "-b", "2048", "-ub", "2048")
	} else if useGPU && runtime.GOOS == "windows" {
		accelMode = "vulkan"
		args = append(args, "-ngl", "99", "-np", "2", "-c", "4096", "-b", "1024", "-ub", "1024")
	} else {
		accelMode = "cpu"
		args = append(args, "--device", "none", "-ngl", "0", "--no-mmproj-offload", "-np", "2", "-c", "4096", "-b", "1024", "-ub", "1024")
	}
	return args, accelMode
}
