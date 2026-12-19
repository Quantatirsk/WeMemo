package kg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"wememo/internal/localai"
	"wememo/internal/platform"
)

func resolveRelateBinary() string {
	return platform.ResolveBundledBinary("relate", "WEMEMO_RELATE_BIN")
}

func probeRelateVersion(ctx context.Context, binPath string) string {
	return platform.ProbeBinaryVersion(ctx, binPath, "--version")
}

var (
	reRelateHTTP = regexp.MustCompile(`HTTP enabled on (127\.0\.0\.1:\d+)`)
	reRelateMCP  = regexp.MustCompile(`MCP \(streamable HTTP\) listening on (http://127\.0\.0\.1:\d+)`)
)

type serveProcess struct {
	cmd      *exec.Cmd
	handle   *platform.ChildProcHandle
	waitDone chan struct{}
	httpURL  string
	mcpURL   string
	user     string
	pass     string
	client   *relateClient
}

type serveOptions struct {
	BinPath    string
	DBPath     string
	FollowLive bool // --read-only=live (WAL follower for external read-only MCP)
	EnableHTTP bool
	EnableMCP  bool
	MCPPort    int
}

func isRelateStorageLockedErr(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "storage locked") || strings.Contains(low, ".relate.writer")
}

func startServeProcess(ctx context.Context, opts serveOptions) (*serveProcess, error) {
	if !opts.FollowLive && strings.TrimSpace(opts.DBPath) != "" {
		// If a previous crash or dev hot-restart SIGKILL left an orphaned (PPID==1) `relate serve`
		// holding `.relate.writer`, reap it cleanly before attempting to acquire the writer lock.
		if _, err := os.Stat(filepath.Join(opts.DBPath, ".relate.writer")); err == nil {
			if platform.ReapOrphanedRelateForDB(opts.DBPath) > 0 {
				time.Sleep(120 * time.Millisecond)
			}
		}
	}

	sp, err := startServeProcessOnce(ctx, opts)
	if err == nil || opts.FollowLive || !isRelateStorageLockedErr(err) {
		return sp, err
	}

	// Retry once if an orphaned `relate serve` just became orphaned or was still releasing flock.
	if platform.ReapOrphanedRelateForDB(opts.DBPath) > 0 {
		time.Sleep(200 * time.Millisecond)
		if sp2, err2 := startServeProcessOnce(ctx, opts); err2 == nil {
			return sp2, nil
		} else {
			err = err2
		}
	}
	if isRelateStorageLockedErr(err) {
		return nil, fmt.Errorf("知识图谱存储正被其他运行中的企微拾光进程占用（.relate.writer 已锁定），请先关闭重复开启的实例后重试: %w", err)
	}
	return nil, err
}

func startServeProcessOnce(ctx context.Context, opts serveOptions) (*serveProcess, error) {
	if strings.TrimSpace(opts.BinPath) == "" {
		return nil, errors.New("未找到内置 relate 二进制文件")
	}
	if strings.TrimSpace(opts.DBPath) == "" {
		return nil, errors.New("RelateDB 存储路径为空")
	}
	if !opts.FollowLive {
		if err := os.MkdirAll(opts.DBPath, 0o700); err != nil {
			return nil, fmt.Errorf("创建图谱目录失败: %w", err)
		}
	}

	user := "wememo"
	pass := localai.RandomHex(24)

	args := []string{
		"serve",
		"--database", opts.DBPath,
		"--preview", "hybrid-search",
		"--logical-graph-size-limit", "512mib",
		"--max-traversal-depth", "5",
	}
	if opts.FollowLive {
		args = append(args, "--read-only=live", "--safe")
	}
	if opts.EnableHTTP {
		args = append(args, "--http", "0")
	}
	if opts.EnableMCP {
		port := opts.MCPPort
		if port < 0 {
			port = 0
		}
		args = append(args, "--mcp", strconv.Itoa(port))
	}

	cmd := exec.Command(opts.BinPath, args...)
	// Pass credentials via RELATE_AUTH env var instead of CLI flags so secrets never appear in `ps` argv.
	cmd.Env = append(os.Environ(), "RELATE_AUTH="+user+":"+pass)
	platform.ConfigureChildProc(cmd)
	cmd.Stdout = io.Discard
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 relate serve 失败: %w", err)
	}
	handle, _ := platform.AttachChildJob(cmd)

	waitDone := make(chan struct{})
	readyCh := make(chan struct{})
	var (
		mu       sync.Mutex
		httpURL  string
		mcpURL   string
		tailLogs []string
		readyHit bool
	)

	go func() {
		defer close(waitDone)
		sc := bufio.NewScanner(stderr)
		buf := make([]byte, 0, 64*1024)
		sc.Buffer(buf, 512*1024)
		for sc.Scan() {
			line := sc.Text()
			mu.Lock()
			if len(tailLogs) < 30 {
				tailLogs = append(tailLogs, line)
			} else {
				tailLogs = append(tailLogs[1:], line)
			}
			if m := reRelateHTTP.FindStringSubmatch(line); m != nil {
				httpURL = "http://" + m[1]
			}
			if m := reRelateMCP.FindStringSubmatch(line); m != nil {
				mcpURL = m[1]
			}
			needHTTP := opts.EnableHTTP
			needMCP := opts.EnableMCP
			if !readyHit && (!needHTTP || httpURL != "") && (!needMCP || mcpURL != "") {
				readyHit = true
				close(readyCh)
			}
			mu.Unlock()
		}
		// Drain remaining stderr if scanner hit an oversized (>512 KiB) line so the child cannot deadlock on pipe write.
		if sc.Err() != nil {
			_, _ = io.Copy(io.Discard, stderr)
		}
		_ = cmd.Wait()
		mu.Lock()
		if !readyHit {
			readyHit = true
			close(readyCh)
		}
		mu.Unlock()
	}()

	startTimeout := 20 * time.Second
	timer := time.NewTimer(startTimeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		platform.TerminateChildProcess(cmd, waitDone, 2*time.Second)
		handle.Close()
		return nil, ctx.Err()
	case <-timer.C:
		platform.TerminateChildProcess(cmd, waitDone, 2*time.Second)
		handle.Close()
		mu.Lock()
		logs := strings.Join(tailLogs, " | ")
		mu.Unlock()
		return nil, fmt.Errorf("等待 relate serve 就绪超时: %s", logs)
	case <-readyCh:
	}

	mu.Lock()
	hURL := httpURL
	mURL := mcpURL
	logs := strings.Join(tailLogs, " | ")
	mu.Unlock()

	if (opts.EnableHTTP && hURL == "") || (opts.EnableMCP && mURL == "") {
		platform.TerminateChildProcess(cmd, waitDone, 1*time.Second)
		handle.Close()
		return nil, fmt.Errorf("relate serve 启动异常退出: %s", logs)
	}

	sp := &serveProcess{
		cmd:      cmd,
		handle:   handle,
		waitDone: waitDone,
		httpURL:  hURL,
		mcpURL:   mURL,
		user:     user,
		pass:     pass,
	}
	if hURL != "" {
		sp.client = newRelateClient(hURL, user, pass)
	}
	return sp, nil
}

func (p *serveProcess) Stop(checkpoint bool) {
	if p == nil {
		return
	}
	if checkpoint && p.client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = p.client.Checkpoint(ctx)
		cancel()
	}
	platform.TerminateChildProcess(p.cmd, p.waitDone, 2*time.Second)
	p.handle.Close()
}
