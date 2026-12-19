package localai

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"wememo/internal/platform"
)

// DefaultIdleTimeout sleeps an idle llama-server after 5 minutes to release RAM/VRAM.
const DefaultIdleTimeout = 5 * time.Minute

// ErrStartTimeout indicates llama-server did not answer /health within its startup budget.
var ErrStartTimeout = errors.New("等待本地推理模型就绪超时")

// LlamaSupervisor supervises one on-demand loopback llama-server subprocess with:
//   - cold-start serialization (`startMu`),
//   - generation/closed guards against Stop/Close races,
//   - active-operation refcounting (`AcquireOp`/`Touch`/`ReleaseOp`) so idle sleep never kills busy turns/batches,
//   - 24-line stderr ring buffer with guaranteed pipe draining, and
//   - clean cross-platform process-tree/Job Object termination.
type LlamaSupervisor struct {
	startMu     sync.Mutex
	mu          sync.Mutex
	idleTimeout time.Duration
	closed      bool
	gen         uint64
	activeOps   int
	cmd         *exec.Cmd
	handle      *platform.ChildProcHandle
	waitDone    chan struct{}
	endpoint    string
	apiKey      string
	accelMode   string
	loadedKey   string
	meta        any
	lastUsed    time.Time
	idleTimer   *time.Timer
	httpClient  *http.Client
}

// NewLlamaSupervisor constructs a dormant supervisor (0 MiB until first launch).
func NewLlamaSupervisor(idleTimeout time.Duration) *LlamaSupervisor {
	if idleTimeout <= 0 {
		idleTimeout = DefaultIdleTimeout
	}
	return &LlamaSupervisor{
		idleTimeout: idleTimeout,
		httpClient:  &http.Client{Timeout: 2 * time.Second},
	}
}

func (s *LlamaSupervisor) isAliveLocked() bool {
	if s.cmd == nil || s.waitDone == nil {
		return false
	}
	select {
	case <-s.waitDone:
		return false
	default:
		return true
	}
}

func (s *LlamaSupervisor) touchLocked() {
	s.lastUsed = time.Now()
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	timeout := s.idleTimeout
	s.idleTimer = time.AfterFunc(timeout, func() {
		s.mu.Lock()
		if !s.isAliveLocked() {
			s.mu.Unlock()
			return
		}
		if s.activeOps > 0 || time.Since(s.lastUsed) < timeout-time.Second {
			s.touchLocked()
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		s.Stop()
	})
}

// AcquireOp marks an active inference/embedding operation so idle sleep cannot kill llama-server mid-flight.
func (s *LlamaSupervisor) AcquireOp() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.activeOps++
	if s.isAliveLocked() {
		s.touchLocked()
	}
	s.mu.Unlock()
}

// Touch refreshes the idle sleep deadline during long streaming turns or multi-batch indexing.
func (s *LlamaSupervisor) Touch() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.isAliveLocked() {
		s.touchLocked()
	}
	s.mu.Unlock()
}

// ReleaseOp decrements the active operation count and resets the idle countdown.
func (s *LlamaSupervisor) ReleaseOp() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.activeOps > 0 {
		s.activeOps--
	}
	if s.isAliveLocked() {
		s.touchLocked()
	}
	s.mu.Unlock()
}

// RunningState reports whether the supervised process is alive and its active accelerator label.
func (s *LlamaSupervisor) RunningState() (running bool, accel string) {
	if s == nil {
		return false, "sleeping"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isAliveLocked() {
		return false, "sleeping"
	}
	return true, s.accelMode
}

// RunningEndpoint returns the live loopback endpoint, API key, and caller metadata if the process
// is alive and matches wantKey (empty wantKey matches any loaded process).
func (s *LlamaSupervisor) RunningEndpoint(wantKey string) (endpoint, apiKey string, meta any, ok bool) {
	if s == nil {
		return "", "", nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.isAliveLocked() || s.endpoint == "" {
		return "", "", nil, false
	}
	if wantKey != "" && s.loadedKey != wantKey {
		return "", "", nil, false
	}
	s.touchLocked()
	return s.endpoint, s.apiKey, s.meta, true
}

// IsClosed reports whether Close has been called.
func (s *LlamaSupervisor) IsClosed() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// SerializeStart holds the cold-start mutex for the duration of fn.
func (s *LlamaSupervisor) SerializeStart(fn func() error) error {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	return fn()
}

// PrepareFreshStart stops any previous process and returns the generation token for subsequent StartOnce calls.
func (s *LlamaSupervisor) PrepareFreshStart() (uint64, error) {
	s.Stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, errors.New("本地推理组件已关闭")
	}
	return s.gen, nil
}

// StartOnce launches llama-server on an ephemeral loopback port, waits for `/health`, and records
// it under s if startGen is still current.
func (s *LlamaSupervisor) StartOnce(
	ctx context.Context,
	startGen uint64,
	binPath string,
	loadedKey string,
	meta any,
	readyTimeout time.Duration,
	pollInterval time.Duration,
	buildArgs func(port int) (args []string, accelMode string),
) (endpoint, apiKey string, err error) {
	port, err := PickFreeLoopbackPort()
	if err != nil {
		return "", "", fmt.Errorf("分配本地端口失败: %w", err)
	}
	apiKey = RandomHex(20)
	args, accelMode := buildArgs(port)

	cmd := exec.Command(binPath, args...)
	cmd.Dir = filepath.Dir(binPath)
	cmd.Env = append(os.Environ(), "LLAMA_API_KEY="+apiKey)
	platform.ConfigureChildProc(cmd)
	cmd.Stdout = io.Discard
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", "", err
	}
	if err := cmd.Start(); err != nil {
		return "", "", fmt.Errorf("启动本地推理组件失败: %w", err)
	}
	handle, _ := platform.AttachChildJob(cmd)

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
		_, _ = io.Copy(io.Discard, stderr)
		_ = cmd.Wait()
	}()

	if readyTimeout <= 0 {
		readyTimeout = 30 * time.Second
	}
	if pollInterval <= 0 {
		pollInterval = 160 * time.Millisecond
	}

	endpoint = fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(readyTimeout)
	ready := false
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			platform.TerminateChildProcess(cmd, waitDone, 2*time.Second)
			handle.Close()
			return "", "", ctx.Err()
		}
		select {
		case <-waitDone:
			handle.Close()
			logMu.Lock()
			summary := strings.Join(tailLogs, " | ")
			logMu.Unlock()
			return "", "", fmt.Errorf("本地模型启动失败 (%s): %s", accelMode, TruncateRunes(summary, 220))
		default:
		}
		if s.checkHealth(ctx, endpoint) {
			ready = true
			break
		}
		time.Sleep(pollInterval)
	}
	if !ready {
		platform.TerminateChildProcess(cmd, waitDone, 2*time.Second)
		handle.Close()
		return "", "", fmt.Errorf("%w (%s)", ErrStartTimeout, accelMode)
	}

	s.mu.Lock()
	if s.closed || s.gen != startGen {
		s.mu.Unlock()
		platform.TerminateChildProcess(cmd, waitDone, 2*time.Second)
		handle.Close()
		return "", "", context.Canceled
	}
	s.cmd = cmd
	s.handle = handle
	s.waitDone = waitDone
	s.endpoint = endpoint
	s.apiKey = apiKey
	s.accelMode = accelMode
	s.loadedKey = loadedKey
	s.meta = meta
	s.touchLocked()
	s.mu.Unlock()
	return endpoint, apiKey, nil
}

func (s *LlamaSupervisor) checkHealth(ctx context.Context, endpoint string) bool {
	hctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(hctx, http.MethodGet, endpoint+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode == http.StatusOK
}

// Stop terminates the running llama-server and releases RAM/VRAM.
func (s *LlamaSupervisor) Stop() {
	s.stop(false)
}

// Close permanently stops the supervisor so no concurrent or future start can spawn a process.
func (s *LlamaSupervisor) Close() {
	s.stop(true)
}

func (s *LlamaSupervisor) stop(markClosed bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.gen++
	if markClosed {
		s.closed = true
	}
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	cmd := s.cmd
	handle := s.handle
	waitDone := s.waitDone
	s.cmd = nil
	s.handle = nil
	s.waitDone = nil
	s.endpoint = ""
	s.apiKey = ""
	s.accelMode = ""
	s.loadedKey = ""
	s.meta = nil
	s.mu.Unlock()

	if cmd != nil {
		platform.TerminateChildProcess(cmd, waitDone, 3*time.Second)
	}
	if handle != nil {
		handle.Close()
	}
}

// DefaultCPUThreads picks half of host cores clamped to [2, 8] so desktop apps stay responsive.
func DefaultCPUThreads() int {
	threads := runtime.NumCPU() / 2
	if threads < 2 {
		return 2
	}
	if threads > 8 {
		return 8
	}
	return threads
}

// PickFreeLoopbackPort binds an ephemeral 127.0.0.1 TCP port and returns its port number.
func PickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// RandomHex returns nBytes of cryptographically random hex characters.
func RandomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// TruncateRunes clips s to max runes with an ellipsis when longer.
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
