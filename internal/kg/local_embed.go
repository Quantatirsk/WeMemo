package kg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"wememo/internal/platform"
)

const localLlamaIdleTimeout = 5 * time.Minute

// localEmbedRunner manages an on-demand local `llama-server` child process serving
// WeMM-Embedding-Omni-0.9B-GGUF on an ephemeral loopback port with a random API key.
// It wakes lazily (~1.2s), automatically falls back from GPU (Vulkan) to CPU if needed,
// and sleeps after 5 minutes of inactivity so idle memory usage drops to 0 MB.
type localEmbedRunner struct {
	startMu     sync.Mutex // serializes cold startups so concurrent callers never spawn duplicate processes
	mu          sync.Mutex
	localRoot   string
	customDir   string
	cmd         *exec.Cmd
	handle      *procHandle
	waitDone    chan struct{}
	endpoint    string
	apiKey      string
	accelMode   string // "metal"|"vulkan"|"cpu"
	cpuFallback bool
	lastUsed    time.Time
	idleTimer   *time.Timer
	httpClient  *http.Client
}

func newLocalEmbedRunner(localRoot, customModelDir string) *localEmbedRunner {
	if strings.TrimSpace(localRoot) == "" {
		localRoot = platform.LocalAIDir()
	}
	return &localEmbedRunner{
		localRoot:  localRoot,
		customDir:  strings.TrimSpace(customModelDir),
		httpClient: &http.Client{Timeout: 2 * time.Second},
	}
}

func (r *localEmbedRunner) SetCustomModelDir(dir string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	changed := r.customDir != strings.TrimSpace(dir)
	r.customDir = strings.TrimSpace(dir)
	r.mu.Unlock()
	if changed {
		r.Stop()
	}
}

func (r *localEmbedRunner) Status(install LocalAIInstallProgress) LocalAIStatus {
	_, supported := localRuntimeSpecFor(runtime.GOOS, runtime.GOARCH)

	r.mu.Lock()
	customDir := r.customDir
	running := r.isAliveLocked()
	accel := "sleeping"
	if running {
		accel = r.accelMode
	}
	r.mu.Unlock()

	rtBin := resolveLocalRuntimeBinary(r.localRoot)
	modelDir, langPath, mmprojPath, modelBytes := resolveLocalModelFiles(r.localRoot, customDir)

	note := ""
	if !supported {
		note = fmt.Sprintf("当前平台 %s/%s 暂不支持内置本地引擎，请使用云端模型", runtime.GOOS, runtime.GOARCH)
	}
	return LocalAIStatus{
		Supported:        supported,
		UnsupportedNote:  note,
		RuntimeInstalled: rtBin != "",
		RuntimeVersion:   pinnedLlamaVersion,
		RuntimePath:      rtBin,
		ModelInstalled:   langPath != "",
		VisionInstalled:  mmprojPath != "",
		ModelDir:         modelDir,
		ModelFile:        filepath.Base(langPath),
		ModelBytes:       modelBytes,
		Ready:            rtBin != "" && langPath != "",
		Running:          running,
		AccelMode:        accel,
		IdleSleepMin:     int(localLlamaIdleTimeout / time.Minute),
		Install:          install,
	}
}

func (r *localEmbedRunner) isAliveLocked() bool {
	if r.cmd == nil || r.waitDone == nil {
		return false
	}
	select {
	case <-r.waitDone:
		return false
	default:
		return true
	}
}

func (r *localEmbedRunner) touchLocked() {
	r.lastUsed = time.Now()
	if r.idleTimer != nil {
		r.idleTimer.Stop()
	}
	r.idleTimer = time.AfterFunc(localLlamaIdleTimeout, func() {
		r.mu.Lock()
		if r.isAliveLocked() && time.Since(r.lastUsed) >= localLlamaIdleTimeout-time.Second {
			r.mu.Unlock()
			r.Stop()
			return
		}
		r.mu.Unlock()
	})
}

// EnsureRunning wakes llama-server lazily if needed and returns its loopback endpoint & API key.
func (r *localEmbedRunner) EnsureRunning(ctx context.Context) (endpoint, apiKey string, err error) {
	if r == nil {
		return "", "", errors.New("本地向量引擎未初始化")
	}
	r.mu.Lock()
	if r.isAliveLocked() && r.endpoint != "" {
		r.touchLocked()
		ep, key := r.endpoint, r.apiKey
		r.mu.Unlock()
		return ep, key, nil
	}
	r.mu.Unlock()

	// Serialize cold startup so concurrent callers share one llama-server instead of spawning duplicates.
	r.startMu.Lock()
	defer r.startMu.Unlock()

	r.mu.Lock()
	if r.isAliveLocked() && r.endpoint != "" {
		r.touchLocked()
		ep, key := r.endpoint, r.apiKey
		r.mu.Unlock()
		return ep, key, nil
	}
	customDir := r.customDir
	forceCPU := r.cpuFallback
	r.mu.Unlock()

	rtBin := resolveLocalRuntimeBinary(r.localRoot)
	if rtBin == "" {
		return "", "", errors.New("尚未安装本地推理引擎，请先在「设置」中点击一键下载并启用")
	}
	_, langPath, mmprojPath, _ := resolveLocalModelFiles(r.localRoot, customDir)
	if langPath == "" {
		return "", "", errors.New("尚未安装本地 WeMM-0.9B 模型，请先下载或导入离线模型目录")
	}

	// Attempt hardware-accelerated launch first (Metal on Apple Silicon, Vulkan on Windows),
	// falling back seamlessly to pure CPU mode on Vulkan/driver errors.
	tryGPU := !forceCPU && (runtime.GOOS == "darwin" || runtime.GOOS == "windows")
	if tryGPU {
		ep, key, serr := r.startOnce(ctx, rtBin, langPath, mmprojPath, true)
		if serr == nil {
			return ep, key, nil
		}
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		// Remember CPU fallback for this session so future wakes boot directly in ~1.2s.
		r.mu.Lock()
		r.cpuFallback = true
		r.mu.Unlock()
	}

	return r.startOnce(ctx, rtBin, langPath, mmprojPath, false)
}

func (r *localEmbedRunner) startOnce(ctx context.Context, binPath, langPath, mmprojPath string, useGPU bool) (string, string, error) {
	port, err := pickFreeLoopbackPort()
	if err != nil {
		return "", "", fmt.Errorf("分配本地端口失败: %w", err)
	}
	apiKey := randomSecretHex(20)
	args, accelMode := buildLocalLlamaArgs(langPath, mmprojPath, port, useGPU)

	cmd := exec.Command(binPath, args...)
	cmd.Dir = filepath.Dir(binPath)
	// Pass API key via environment variable so it never appears in process argv.
	cmd.Env = append(os.Environ(), "LLAMA_API_KEY="+apiKey)
	configureChildProc(cmd)
	cmd.Stdout = io.Discard
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", "", err
	}
	if err := cmd.Start(); err != nil {
		return "", "", fmt.Errorf("启动本地 llama-server 失败: %w", err)
	}
	handle, _ := attachChildJob(cmd)

	waitDone := make(chan struct{})
	var (
		logMu    sync.Mutex
		tailLogs []string
	)
	go func() {
		defer close(waitDone)
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 32*1024), 512*1024)
		for sc.Scan() {
			ln := sc.Text()
			logMu.Lock()
			if len(tailLogs) >= 24 {
				tailLogs = tailLogs[1:]
			}
			tailLogs = append(tailLogs, ln)
			logMu.Unlock()
		}
		// Always drain remaining stderr even if a single log line exceeded Scanner's buffer,
		// preventing OS pipe backpressure from ever freezing llama-server.
		_, _ = io.Copy(io.Discard, stderr)
		_ = cmd.Wait()
	}()

	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(25 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			terminateChildProcess(cmd, waitDone, 2*time.Second)
			handle.Close()
			return "", "", ctx.Err()
		}
		select {
		case <-waitDone:
			handle.Close()
			logMu.Lock()
			summary := strings.Join(tailLogs, " | ")
			logMu.Unlock()
			return "", "", fmt.Errorf("llama-server (%s) 提前退出: %s", accelMode, truncateRunes(summary, 220))
		default:
		}
		if r.checkHealth(ctx, endpoint) {
			ready = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !ready {
		terminateChildProcess(cmd, waitDone, 2*time.Second)
		handle.Close()
		return "", "", fmt.Errorf("等待本地 llama-server (%s) 就绪超时", accelMode)
	}

	r.mu.Lock()
	r.cmd = cmd
	r.handle = handle
	r.waitDone = waitDone
	r.endpoint = endpoint
	r.apiKey = apiKey
	r.accelMode = accelMode
	r.touchLocked()
	r.mu.Unlock()

	return endpoint, apiKey, nil
}

func (r *localEmbedRunner) checkHealth(ctx context.Context, endpoint string) bool {
	hctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(hctx, http.MethodGet, endpoint+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode == http.StatusOK
}

// Stop terminates the managed llama-server child process and releases all RAM.
func (r *localEmbedRunner) Stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.idleTimer != nil {
		r.idleTimer.Stop()
		r.idleTimer = nil
	}
	cmd := r.cmd
	handle := r.handle
	waitDone := r.waitDone
	r.cmd = nil
	r.handle = nil
	r.waitDone = nil
	r.endpoint = ""
	r.apiKey = ""
	r.accelMode = ""
	r.mu.Unlock()

	if cmd != nil {
		terminateChildProcess(cmd, waitDone, 3*time.Second)
	}
	if handle != nil {
		handle.Close()
	}
}

func pickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// buildLocalLlamaArgs selects optimal memory, batching (-np 4 avoids slow GGML CPU GEMV),
// thread budget (<= half physical cores on CPU so office apps stay responsive), and GPU flags.
func buildLocalLlamaArgs(langPath, mmprojPath string, port int, useGPU bool) ([]string, string) {
	cpus := runtime.NumCPU()
	threads := cpus / 2
	if threads < 2 {
		threads = 2
	}
	if threads > 8 {
		threads = 8
	}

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
		// -c is split across -np slots: 8192 / 4 = 2048 tokens per slot so long episodes never overflow.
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
