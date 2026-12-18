package kg

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	reRelateHTTP = regexp.MustCompile(`HTTP enabled on (127\.0\.0\.1:\d+)`)
	reRelateMCP  = regexp.MustCompile(`MCP \(streamable HTTP\) listening on (http://127\.0\.0\.1:\d+)`)
)

type serveProcess struct {
	cmd      *exec.Cmd
	handle   *procHandle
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

func randomSecretHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func startServeProcess(ctx context.Context, opts serveOptions) (*serveProcess, error) {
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
	pass := randomSecretHex(24)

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
	configureChildProc(cmd)
	cmd.Stdout = io.Discard
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 relate serve 失败: %w", err)
	}
	handle, _ := attachChildJob(cmd)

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
		terminateChildProcess(cmd, waitDone, 2*time.Second)
		handle.Close()
		return nil, ctx.Err()
	case <-timer.C:
		terminateChildProcess(cmd, waitDone, 2*time.Second)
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
		terminateChildProcess(cmd, waitDone, 1*time.Second)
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
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = p.client.Checkpoint(ctx)
		cancel()
	}
	terminateChildProcess(p.cmd, p.waitDone, 3*time.Second)
	p.handle.Close()
}
