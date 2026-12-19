package assistant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"wememo/internal/localai"
	"wememo/internal/platform"
)

type sidecarLlmConfig struct {
	Protocol      string `json:"protocol"`
	BaseURL       string `json:"baseUrl"`
	APIKey        string `json:"apiKey,omitempty"`
	Model         string `json:"model"`
	ContextWindow int    `json:"contextWindow,omitempty"`
	MaxTokens     int    `json:"maxTokens,omitempty"`
	IsLocal       bool   `json:"isLocal,omitempty"`
	Reasoning     *bool  `json:"reasoning,omitempty"`
}

// agentRunner is the narrow seam between Assistant Manager/turnCoordinator and the Pi Agent runtime.
// Production wires *sidecarSupervisor; unit tests inject an in-process fake without spawning processes.
type agentRunner interface {
	Available() bool
	ProbeLLM(ctx context.Context, llm sidecarLlmConfig) (ProbeResp, error)
	StreamTurn(ctx context.Context, req sidecarTurnReq, onEvent func(sidecarTurnEvent)) error
	AbortTurn(turnID string)
	Close()
}

type sidecarMcpConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

type sidecarHistoryMessage struct {
	ID      string `json:"id,omitempty"`
	Role    string `json:"role"`
	Content string `json:"content"`
}

type sidecarTurnReq struct {
	TurnID            string                  `json:"turnId"`
	ThreadID          string                  `json:"threadId"`
	UserMessageID     string                  `json:"userMessageId,omitempty"`
	UserMessage       string                  `json:"userMessage"`
	History           []sidecarHistoryMessage `json:"history,omitempty"`
	CompactionSummary string                  `json:"compactionSummary,omitempty"`
	Bindings          []ContextBinding        `json:"bindings,omitempty"`
	SelfUserName      string                  `json:"selfUserName,omitempty"`
	MCP               sidecarMcpConfig        `json:"mcp"`
	LLM               sidecarLlmConfig        `json:"llm"`
}

type sidecarTurnEvent struct {
	Type              string             `json:"type"`
	TurnID            string             `json:"turnId"`
	ThreadID          string             `json:"threadId,omitempty"`
	Model             string             `json:"model,omitempty"`
	Delta             string             `json:"delta,omitempty"`
	ToolCallID        string             `json:"toolCallId,omitempty"`
	ToolName          string             `json:"toolName,omitempty"`
	Input             map[string]any     `json:"input,omitempty"`
	Content           string             `json:"content,omitempty"`
	IsError           bool               `json:"isError,omitempty"`
	DurationMs        int64              `json:"durationMs,omitempty"`
	Text              string             `json:"text,omitempty"`
	Thinking          string             `json:"thinking,omitempty"`
	Citations         []Citation         `json:"citations,omitempty"`
	StopReason        string             `json:"stopReason,omitempty"`
	Error             string             `json:"error,omitempty"`
	Summary           string             `json:"summary,omitempty"`
	FirstKeptMsgID    string             `json:"firstKeptMsgId,omitempty"`
	TokensBefore      int                `json:"tokensBefore,omitempty"`
	TokensAfter       int                `json:"tokensAfter,omitempty"`
	GenerationMetrics *GenerationMetrics `json:"generationMetrics,omitempty"`
	ContextUsage      *ContextUsage      `json:"contextUsage,omitempty"`
}

// sidecarSupervisor manages the lifecycle of WeMemo's local Pi Agent HTTP/SSE sidecar.
type sidecarSupervisor struct {
	startMu    sync.Mutex
	mu         sync.Mutex
	closed     bool
	gen        uint64
	cmd        *exec.Cmd
	handle     *platform.ChildProcHandle
	waitDone   chan struct{}
	baseURL    string
	token      string
	httpClient *http.Client
}

func newSidecarSupervisor() *sidecarSupervisor {
	return &sidecarSupervisor{
		httpClient: &http.Client{Timeout: 0}, // streaming SSE calls bounded by request context
	}
}

func resolveAgentCommand() (cmdPath string, args []string, workDir string, ok bool) {
	// 1. Compiled standalone binary bundled in app resources or WEMEMO_AGENT_BIN.
	if bin := platform.ResolveBundledBinary("wememo-agent", "WEMEMO_AGENT_BIN"); bin != "" {
		return bin, nil, filepath.Dir(bin), true
	}
	// 2. Dev fallback: run TypeScript entrypoint directly with Bun if available,
	//    walking up from cwd/exe so `go test ./internal/assistant` locates the repo root cleanly.
	if bunPath, err := exec.LookPath("bun"); err == nil {
		var seeds []string
		if cwd, cerr := os.Getwd(); cerr == nil {
			seeds = append(seeds, cwd)
		}
		if exe, eerr := os.Executable(); eerr == nil {
			seeds = append(seeds, filepath.Dir(exe))
		}
		seen := make(map[string]struct{}, 8)
		for _, seed := range seeds {
			cur := seed
			for depth := 0; depth < 5 && cur != ""; depth++ {
				if _, dup := seen[cur]; !dup {
					seen[cur] = struct{}{}
					script := filepath.Join(cur, "tools", "wememo-agent", "src", "server.ts")
					if fileExistsNonEmpty(script) {
						return bunPath, []string{"run", script}, filepath.Join(cur, "tools", "wememo-agent"), true
					}
				}
				parent := filepath.Dir(cur)
				if parent == cur {
					break
				}
				cur = parent
			}
		}
	}
	return "", nil, "", false
}

func fileExistsNonEmpty(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func (s *sidecarSupervisor) Available() bool {
	_, _, _, ok := resolveAgentCommand()
	return ok
}

func (s *sidecarSupervisor) isAliveLocked() bool {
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

func (s *sidecarSupervisor) EnsureRunning(ctx context.Context) (string, string, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", "", errors.New("智能助手服务已关闭")
	}
	if s.isAliveLocked() && s.baseURL != "" {
		u, tok := s.baseURL, s.token
		s.mu.Unlock()
		return u, tok, nil
	}
	s.mu.Unlock()

	s.startMu.Lock()
	defer s.startMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", "", errors.New("智能助手服务已关闭")
	}
	if s.isAliveLocked() && s.baseURL != "" {
		u, tok := s.baseURL, s.token
		s.mu.Unlock()
		return u, tok, nil
	}
	startGen := s.gen
	s.mu.Unlock()

	cmdPath, args, workDir, ok := resolveAgentCommand()
	if !ok {
		return "", "", errors.New("未找到智能助手运行组件，请重新安装或构建客户端")
	}

	token := localai.RandomHex(24)
	cmd := exec.Command(cmdPath, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = append(os.Environ(),
		"WEMEMO_AGENT_PORT=0",
		"WEMEMO_AGENT_TOKEN="+token,
	)
	platform.ConfigureChildProc(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", "", err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", "", err
	}
	if err := cmd.Start(); err != nil {
		return "", "", fmt.Errorf("启动智能助手服务失败: %w", err)
	}
	handle, _ := platform.AttachChildJob(cmd)

	waitDone := make(chan struct{})
	readyCh := make(chan int, 1)
	var (
		logMu    sync.Mutex
		tailLogs []string
		pipesWG  sync.WaitGroup
	)
	pipesWG.Add(2)
	go func() {
		defer pipesWG.Done()
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			ln := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(ln, "WEMEMO_AGENT_READY ") {
				var payload struct {
					Port int `json:"port"`
				}
				if json.Unmarshal([]byte(strings.TrimPrefix(ln, "WEMEMO_AGENT_READY ")), &payload) == nil && payload.Port > 0 {
					select {
					case readyCh <- payload.Port:
					default:
					}
				}
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
	}()
	go func() {
		defer pipesWG.Done()
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			ln := sc.Text()
			logMu.Lock()
			if len(tailLogs) >= 16 {
				tailLogs = tailLogs[1:]
			}
			tailLogs = append(tailLogs, ln)
			logMu.Unlock()
		}
		_, _ = io.Copy(io.Discard, stderr)
	}()
	// Wait for BOTH stdout and stderr pipe readers to drain before cmd.Wait()
	// to satisfy os/exec.Cmd.StdoutPipe's contract without racing pipe closure.
	go func() {
		defer close(waitDone)
		pipesWG.Wait()
		_ = cmd.Wait()
	}()

	var port int
	select {
	case port = <-readyCh:
	case <-waitDone:
		handle.Close()
		logMu.Lock()
		msg := strings.Join(tailLogs, " | ")
		logMu.Unlock()
		return "", "", fmt.Errorf("智能助手服务提前退出: %s", truncateRunes(msg, 220))
	case <-ctx.Done():
		platform.TerminateChildProcess(cmd, waitDone, 2*time.Second)
		handle.Close()
		return "", "", ctx.Err()
	case <-time.After(12 * time.Second):
		platform.TerminateChildProcess(cmd, waitDone, 2*time.Second)
		handle.Close()
		return "", "", errors.New("等待智能助手服务启动超时")
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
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
	s.baseURL = baseURL
	s.token = token
	s.mu.Unlock()
	return baseURL, token, nil
}

func (s *sidecarSupervisor) StreamTurn(
	ctx context.Context,
	reqPayload sidecarTurnReq,
	onEvent func(sidecarTurnEvent),
) error {
	baseURL, token, err := s.EnsureRunning(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(reqPayload)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/turns", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := s.httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("连接智能助手服务失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("智能助手服务返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		var ev sidecarTurnEvent
		if json.Unmarshal([]byte(data), &ev) == nil && ev.Type != "" {
			if onEvent != nil {
				onEvent(ev)
			}
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func (s *sidecarSupervisor) AbortTurn(turnID string) {
	s.mu.Lock()
	baseURL, token, alive := s.baseURL, s.token, s.isAliveLocked()
	s.mu.Unlock()
	if !alive || baseURL == "" || strings.TrimSpace(turnID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/turns/"+url.PathEscape(turnID)+"/abort", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func (s *sidecarSupervisor) ProbeLLM(ctx context.Context, cfg sidecarLlmConfig) (ProbeResp, error) {
	baseURL, token, err := s.EnsureRunning(ctx)
	if err != nil {
		return ProbeResp{OK: false, Error: err.Error()}, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return ProbeResp{OK: false, Error: err.Error()}, err
	}
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodPost, baseURL+"/v1/probe", bytes.NewReader(raw))
	if err != nil {
		return ProbeResp{OK: false, Error: err.Error()}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return ProbeResp{OK: false, Error: err.Error()}, err
	}
	defer resp.Body.Close()

	var out ProbeResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return ProbeResp{OK: false, Error: err.Error()}, err
	}
	return out, nil
}

func (s *sidecarSupervisor) Stop() {
	s.stop(false)
}

func (s *sidecarSupervisor) Close() {
	s.stop(true)
}

func (s *sidecarSupervisor) stop(markClosed bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.gen++
	if markClosed {
		s.closed = true
	}
	cmd := s.cmd
	handle := s.handle
	waitDone := s.waitDone
	s.cmd = nil
	s.handle = nil
	s.waitDone = nil
	s.baseURL = ""
	s.token = ""
	s.mu.Unlock()
	if cmd != nil {
		platform.TerminateChildProcess(cmd, waitDone, 2*time.Second)
	}
	if handle != nil {
		handle.Close()
	}
}
