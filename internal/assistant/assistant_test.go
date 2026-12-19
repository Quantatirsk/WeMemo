package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wememo/internal/engine"
	"wememo/internal/localai"
	"wememo/internal/mcpgateway"
)

func TestThreadStoreLifecycleAndSanitization(t *testing.T) {
	dir := t.TempDir()
	store := newThreadStore(dir)
	store.SetProfile("prof_abc")

	th, err := store.Create("测试复盘", []ContextBinding{{Kind: "conv", ID: "1001", ConvLID: "1001", Label: "项目群"}})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if th.ID == "" || th.Title != "测试复盘" || len(th.Bindings) != 1 {
		t.Fatalf("unexpected created thread: %+v", th)
	}

	updated, err := store.Update(th.ID, func(cur *Thread) {
		cur.Messages = append(cur.Messages, Message{
			ID:      "msg_1",
			Role:    "user",
			Content: "总结一下近期结论",
		})
	})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if len(updated.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(updated.Messages))
	}

	list := store.List()
	if len(list) != 1 || list[0].MessageCount != 1 || list[0].Preview == "" {
		t.Fatalf("unexpected thread list: %+v", list)
	}

	if _, err := store.Get("../escape"); err == nil {
		t.Fatalf("expected path traversal rejection")
	}

	if err := store.Delete(th.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if got := store.List(); len(got) != 0 {
		t.Fatalf("expected empty list after delete, got %+v", got)
	}
}

func TestManagerStatusAndConfigPersistence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HF_HUB_CACHE", filepath.Join(dir, "isolated-hf-hub"))
	t.Setenv("MODELSCOPE_CACHE", filepath.Join(dir, "isolated-ms-hub"))

	var persisted Config
	mgr := NewManager(ManagerOptions{
		BaseDir:       filepath.Join(dir, "assistant"),
		LocalAIRoot:   filepath.Join(dir, "local-ai"),
		InitialConfig: DefaultConfig(),
		PersistConfig: func(c Config) error {
			persisted = c
			return nil
		},
	})
	defer mgr.Close()

	st := mgr.Status(context.Background())
	if st.Mode != ModeLocal || len(st.LocalModels) != 2 || st.LocalModels[0].Tier != LocalTierDefault {
		t.Fatalf("unexpected default status: %+v", st)
	}
	if st.LocalModels[0].FileName != localLFM3Q6File || st.LocalModels[0].SizeBytes != localLFM3Q6Size || st.LocalModels[0].HasDraft {
		t.Fatalf("unexpected default model option: %+v", st.LocalModels[0])
	}
	if st.LocalModels[1].Tier != LocalTierNanbeige || st.LocalModels[1].FileName != localNanbeigeQ4File || st.LocalModels[1].SizeBytes != localNanbeigeQ4Size+localNanbeigeDraftSize || !st.LocalModels[1].HasDraft {
		t.Fatalf("unexpected nanbeige model option: %+v", st.LocalModels[1])
	}

	// Valid Nanbeige tier is preserved; unknown/legacy tiers normalize cleanly to LFM3-1.7B default.
	if got := NormalizeConfig(Config{LocalModelTier: LocalTierNanbeige}).LocalModelTier; got != LocalTierNanbeige {
		t.Fatalf("NormalizeConfig(nanbeige) = %q, want %q", got, LocalTierNanbeige)
	}
	for _, legacy := range []string{"", "qwen3-4b", "qwen3-8b", "unknown"} {
		norm := NormalizeConfig(Config{LocalModelTier: legacy})
		if norm.LocalModelTier != LocalTierDefault {
			t.Fatalf("NormalizeConfig(%q) = %q, want %q", legacy, norm.LocalModelTier, LocalTierDefault)
		}
	}

	st2, err := mgr.SaveConfig(context.Background(), Config{
		Mode:          ModeCloud,
		CloudProtocol: ProtocolOpenAI,
		CloudBaseURL:  "http://127.0.0.1:18080/v1/",
		CloudModel:    "qwen3-32b",
	})
	if err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	if persisted.Mode != ModeCloud || persisted.CloudBaseURL != "http://127.0.0.1:18080/v1" {
		t.Fatalf("unexpected persisted config: %+v", persisted)
	}
	if st2.ActiveModelLabel != "qwen3-32b" {
		t.Fatalf("unexpected ActiveModelLabel: %q", st2.ActiveModelLabel)
	}

	// Verify local model path discovery inside custom directory.
	customDir := filepath.Join(dir, "offline")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	dummyPath := filepath.Join(customDir, localLFM3Q6File)
	f, err := os.Create(dummyPath)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := f.Truncate(520 << 20); err != nil {
		_ = f.Close()
		t.Fatalf("truncate: %v", err)
	}
	_ = f.Close()

	spec := specForTier(LocalTierDefault)
	found := resolveLocalChatModelPath(filepath.Join(dir, "local-ai"), customDir, spec)
	if found != dummyPath {
		t.Fatalf("expected custom model %q, got %q", dummyPath, found)
	}
}

func TestNanbeigeLocalModelSpecDiscoveryDeleteAndLlamaArgs(t *testing.T) {
	spec := specForTier(LocalTierNanbeige)
	if spec.FileName != localNanbeigeQ4File ||
		spec.SizeBytes != localNanbeigeQ4Size ||
		len(spec.SHA256) != 64 ||
		spec.HFRepoDir != hfNanbeigeRepoDirName ||
		spec.HFCommitRev != hfNanbeigeCommitRev ||
		!strings.HasPrefix(spec.MSURL, "https://modelscope.cn/models/nanbeige/Nanbeige4.3-3B-GGUF/resolve/master/") ||
		!strings.HasPrefix(spec.HFURL, "https://huggingface.co/Nanbeige/Nanbeige4.3-3B-GGUF/resolve/main/") ||
		!spec.hasDraft() ||
		spec.DraftFileName != localNanbeigeDraftFile ||
		spec.DraftSizeBytes != localNanbeigeDraftSize ||
		len(spec.DraftSHA256) != 64 ||
		spec.DraftHFRepoDir != hfNanbeigeDraftRepoDirName ||
		spec.DraftHFCommitRev != hfNanbeigeDraftCommitRev ||
		spec.DraftSpecType != "draft-dflash2" ||
		spec.DraftNMax != 7 ||
		!strings.HasPrefix(spec.DraftMSURL, "https://modelscope.cn/models/nanbeige/Nanbeige4.3-3B-Dflash2-GGUF/resolve/master/") ||
		!strings.HasPrefix(spec.DraftHFURL, "https://huggingface.co/Nanbeige/Nanbeige4.3-3B-Dflash2-GGUF/resolve/main/") {
		t.Fatalf("unexpected Nanbeige4.3-3B + DFlash2 spec: %+v", spec)
	}

	root := t.TempDir()
	hfHub := filepath.Join(root, "hf-hub")
	msHub := filepath.Join(root, "ms-hub")
	localRoot := filepath.Join(root, "local-ai")
	t.Setenv("HF_HUB_CACHE", hfHub)
	t.Setenv("MODELSCOPE_CACHE", msHub)

	// 1. HF Hub snapshot layout + refs/main + safe deletion pruning.
	dest := localai.DefaultDestPath(localRoot, spec.mainGGUFSpec())
	wantDest := filepath.Join(hfHub, hfNanbeigeRepoDirName, "snapshots", hfNanbeigeCommitRev, localNanbeigeQ4File)
	if dest != wantDest {
		t.Fatalf("DefaultDestPath = %q, want %q", dest, wantDest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatalf("mkdir hf snapshot: %v", err)
	}
	localai.EnsureHFHubRefsMain(filepath.Dir(dest), spec.HFRepoDir)
	refBytes, err := os.ReadFile(filepath.Join(hfHub, hfNanbeigeRepoDirName, "refs", "main"))
	if err != nil || string(refBytes) != hfNanbeigeCommitRev {
		t.Fatalf("expected refs/main=%q, got %q err=%v", hfNanbeigeCommitRev, string(refBytes), err)
	}

	createSparseFile := func(p string, sz int64) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		f, err := os.Create(p)
		if err != nil {
			t.Fatalf("create %s: %v", p, err)
		}
		if err := f.Truncate(sz); err != nil {
			_ = f.Close()
			t.Fatalf("truncate %s: %v", p, err)
		}
		_ = f.Close()
	}

	createSparseFile(dest, 520<<20)
	if got := resolveLocalChatModelPath(localRoot, "", spec); got != dest {
		t.Fatalf("HF cache discovery: got %q, want %q", got, dest)
	}

	draftDest := localai.DefaultDestPath(localRoot, spec.draftGGUFSpec())
	wantDraftDest := filepath.Join(hfHub, hfNanbeigeDraftRepoDirName, "snapshots", hfNanbeigeDraftCommitRev, localNanbeigeDraftFile)
	if draftDest != wantDraftDest {
		t.Fatalf("DefaultDestPath(draft) = %q, want %q", draftDest, wantDraftDest)
	}
	createSparseFile(draftDest, 150<<20)
	localai.EnsureHFHubRefsMain(filepath.Dir(draftDest), spec.DraftHFRepoDir)
	if got := resolveLocalChatDraftPath(localRoot, "", spec); got != draftDest {
		t.Fatalf("HF draft cache discovery: got %q, want %q", got, draftDest)
	}

	// Safe delete removes target + draft models and prunes both empty HF snapshot/refs/repo dirs.
	if err := deleteLocalChatModel(localRoot, "", spec); err != nil {
		t.Fatalf("deleteLocalChatModel: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hfHub, hfNanbeigeRepoDirName)); !os.IsNotExist(err) {
		t.Fatalf("expected empty HF repo dir to be pruned, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(hfHub, hfNanbeigeDraftRepoDirName)); !os.IsNotExist(err) {
		t.Fatalf("expected empty HF draft repo dir to be pruned, stat err=%v", err)
	}

	// 2. ModelScope cache discovery (target + DFlash2 draft).
	msFile := filepath.Join(msHub, "models", "nanbeige", "Nanbeige4.3-3B-GGUF", localNanbeigeQ4File)
	createSparseFile(msFile, 520<<20)
	if got := resolveLocalChatModelPath(localRoot, "", spec); got != msFile {
		t.Fatalf("ModelScope cache discovery: got %q, want %q", got, msFile)
	}
	msDraftFile := filepath.Join(msHub, "models", "nanbeige", "Nanbeige4.3-3B-Dflash2-GGUF", localNanbeigeDraftFile)
	createSparseFile(msDraftFile, 150<<20)
	if got := resolveLocalChatDraftPath(localRoot, "", spec); got != msDraftFile {
		t.Fatalf("ModelScope draft cache discovery: got %q, want %q", got, msDraftFile)
	}

	// Custom dir with ONLY draft file must NOT falsely resolve as the main target model.
	draftOnlyDir := filepath.Join(root, "draft-only")
	createSparseFile(filepath.Join(draftOnlyDir, localNanbeigeDraftFile), 520<<20)
	if got := resolveLocalChatModelPath(localRoot, draftOnlyDir, spec); got == filepath.Join(draftOnlyDir, localNanbeigeDraftFile) {
		t.Fatalf("resolveLocalChatModelPath must ignore dflash draft gguf, got %q", got)
	}

	// Custom dir isolation: deleting with explicit customDir must NOT touch shared ModelScope cache or unrelated files.
	customDir := filepath.Join(root, "custom")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(customDir, "other.gguf")
	if err := os.WriteFile(unrelated, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := deleteLocalChatModel(localRoot, customDir, spec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(msFile); err != nil {
		t.Fatalf("customDir delete must not touch ModelScope target cache: %v", err)
	}
	if _, err := os.Stat(msDraftFile); err != nil {
		t.Fatalf("customDir delete must not touch ModelScope draft cache: %v", err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("delete must not touch unrelated files: %v", err)
	}

	// 3. Verify llama-server flags for Nanbeige4.3-3B + DFlash2 draft & CPU fallback at 128K context.
	cpuArgs, cpuMode := buildLocalChatLlamaArgs("/tmp/Nanbeige4.3-3B-Q4_K_M.gguf", "/tmp/Nanbeige4.3-3B-Dflash2-Q4_K_M.gguf", spec, 18081, localChatDefaultCtxSize, false)
	joined := " " + strings.Join(cpuArgs, " ") + " "
	for _, want := range []string{
		" --jinja ",
		" --reasoning-format deepseek ",
		" --reasoning auto ",
		" --flash-attn on ",
		" --ctx-size 131072 ",
		" --cache-type-k q8_0 ",
		" --cache-type-v q4_0 ",
		" --spec-draft-model /tmp/Nanbeige4.3-3B-Dflash2-Q4_K_M.gguf ",
		" --spec-type draft-dflash2 ",
		" --spec-draft-n-max 7 ",
		" --cache-type-k-draft q8_0 ",
		" --cache-type-v-draft q4_0 ",
		" --temp 0.6 ",
		" --top-p 0.95 ",
		" --top-k 20 ",
		" --device none ",
		" --n-gpu-layers 0 ",
		" --device-draft none ",
		" --n-gpu-layers-draft 0 ",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected CPU+draft args to contain %q, got %v", strings.TrimSpace(want), cpuArgs)
		}
	}
	if cpuMode != "cpu" {
		t.Fatalf("expected cpu mode, got %q", cpuMode)
	}

	// Without draft path, no speculative flags should be emitted.
	noDraftArgs, _ := buildLocalChatLlamaArgs("/tmp/Nanbeige4.3-3B-Q4_K_M.gguf", "", spec, 18082, localChatDefaultCtxSize, false)
	if strings.Contains(strings.Join(noDraftArgs, " "), "--spec-") {
		t.Fatalf("expected no --spec-* flags when draftPath is empty, got %v", noDraftArgs)
	}
}

type e2eStubArchive struct {
	docPath string
}

func (m *e2eStubArchive) ReadChatContext(req engine.ChatContextReq) engine.ChatContextResp {
	return engine.ChatContextResp{
		ConvLID:   req.ConvLID,
		ConvTitle: "数智化审计工作组",
		Total:     1,
		Items: []engine.ChatContextMessage{
			{MsgLID: "8801", SenderName: "李琼", TimeText: "2026-10-15 14:20", Kind: "文件", Text: "[文件] 验收清单.md", FileName: "验收清单.md", HasAttachment: true},
		},
	}
}

func (m *e2eStubArchive) ResolveMessageAttachment(msgLID, _ int64, _ string) (engine.MessageAttachmentInfo, bool) {
	if msgLID != 8801 {
		return engine.MessageAttachmentInfo{}, false
	}
	return engine.MessageAttachmentInfo{
		ConvLID:    "1001",
		ConvTitle:  "数智化审计工作组",
		MsgLID:     "8801",
		SenderName: "李琼",
		TimeText:   "2026-10-15 14:20",
		FileName:   "验收清单.md",
		FileExt:    ".md",
		SizeBytes:  64,
		LocalPath:  m.docPath,
	}, true
}

func (m *e2eStubArchive) SearchArchiveMessages(_, _, _, _ string, _ int) []engine.ArchiveSearchHit {
	return nil
}

func TestEndToEndSidecarWithRealMCPAndAnyDoc(t *testing.T) {
	// Skip gracefully if neither compiled wememo-agent binary nor bun dev entrypoint is available.
	if !newSidecarSupervisor().Available() {
		t.Skip("wememo-agent sidecar not available in test environment")
	}

	tmpDir := t.TempDir()
	docPath := filepath.Join(tmpDir, "验收清单.md")
	if err := os.WriteFile(docPath, []byte("# 二期验收清单\n\n- 韦玮负责第14页联调截图\n- 王飞进负责审核接口耗时"), 0o644); err != nil {
		t.Fatalf("write doc: %v", err)
	}

	gw := mcpgateway.New(mcpgateway.Options{
		Archive: &e2eStubArchive{docPath: docPath},
	})
	defer gw.Close()

	// Fake OpenAI SSE server driving 1 tool call (read_document) then a cited final answer.
	var stepMu sync.Mutex
	step := 0
	var sawDocContent bool
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []map[string]any `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		rawMsgs, _ := json.Marshal(body.Messages)
		stepMu.Lock()
		if strings.Contains(string(rawMsgs), "第14页联调截图") {
			sawDocContent = true
		}
		step++
		cur := step
		stepMu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		if cur == 1 {
			c1 := `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"mock-llm","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"tc_1","type":"function","function":{"name":"read_document","arguments":"{\"msg_lid\":\"8801\"}"}}]},"finish_reason":null}]}`
			c2 := `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"mock-llm","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", c1, c2)
		} else {
			c1 := `{"id":"c2","object":"chat.completion.chunk","created":2,"model":"mock-llm","choices":[{"index":0,"delta":{"role":"assistant","content":"根据《验收清单.md》，韦玮负责第14页联调截图 [cite:1001:8801]。"},"finish_reason":null}]}`
			c2 := `{"id":"c2","object":"chat.completion.chunk","created":2,"model":"mock-llm","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", c1, c2)
		}
	}))
	defer llmSrv.Close()

	doneCh := make(chan StreamEvent, 4)
	mgr := NewManager(ManagerOptions{
		BaseDir:     filepath.Join(tmpDir, "assistant"),
		LocalAIRoot: filepath.Join(tmpDir, "local-ai"),
		InitialConfig: Config{
			Mode:          ModeCloud,
			CloudProtocol: ProtocolOpenAI,
			CloudBaseURL:  llmSrv.URL + "/v1",
			CloudModel:    "mock-llm",
		},
		EnsureMCP: func(ctx context.Context) (string, string, error) {
			return gw.EnsureInternal(ctx)
		},
		OnStreamEvent: func(ev StreamEvent) {
			if ev.Type == "done" || ev.Type == "error" {
				select {
				case doneCh <- ev:
				default:
				}
			}
		},
	})
	defer mgr.Close()

	resp, err := mgr.SendMessage(context.Background(), SendMessageReq{
		Content: "读一下验收清单里谁负责第14页",
		Bindings: []ContextBinding{
			{Kind: "conv", ID: "1001", ConvLID: "1001", Label: "数智化审计工作组"},
		},
	})
	if err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}

	select {
	case finalEv := <-doneCh:
		if finalEv.Type != "done" {
			t.Fatalf("expected done event, got %+v", finalEv)
		}
		stepMu.Lock()
		gotDoc := sawDocContent
		stepMu.Unlock()
		if !gotDoc {
			t.Fatalf("expected LLM round 2 to receive extracted document markdown from read_document")
		}
		if !strings.Contains(finalEv.Text, "[1]") || len(finalEv.Citations) != 1 || finalEv.Citations[0].MsgLID != "8801" {
			t.Fatalf("unexpected final citations/text: text=%q citations=%+v", finalEv.Text, finalEv.Citations)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for end-to-end Pi Agent turn completion")
	}

	// Verify persisted thread contains both messages, tool trace, and citations.
	th, err := mgr.GetThread(resp.ThreadID)
	if err != nil {
		t.Fatalf("GetThread failed: %v", err)
	}
	if len(th.Messages) != 2 || len(th.Messages[1].Activities) != 1 || th.Messages[1].Activities[0].ToolName != "read_document" {
		t.Fatalf("unexpected persisted thread: %+v", th)
	}
	if th.ActiveTurnID != "" {
		t.Fatalf("expected ActiveTurnID cleared after completion, got %q", th.ActiveTurnID)
	}
}

type fakeAgentRunner struct {
	streamFn func(ctx context.Context, req sidecarTurnReq, onEvent func(sidecarTurnEvent)) error
	probeFn  func(ctx context.Context, llm sidecarLlmConfig) (ProbeResp, error)
}

func (f *fakeAgentRunner) Available() bool { return true }
func (f *fakeAgentRunner) ProbeLLM(ctx context.Context, llm sidecarLlmConfig) (ProbeResp, error) {
	if f.probeFn != nil {
		return f.probeFn(ctx, llm)
	}
	return ProbeResp{OK: true, Model: llm.Model}, nil
}
func (f *fakeAgentRunner) StreamTurn(ctx context.Context, req sidecarTurnReq, onEvent func(sidecarTurnEvent)) error {
	if f.streamFn != nil {
		return f.streamFn(ctx, req, onEvent)
	}
	return nil
}
func (f *fakeAgentRunner) AbortTurn(string) {}
func (f *fakeAgentRunner) Close()           {}

func TestGetThreadOverlaysLiveStreamingTurn(t *testing.T) {
	dir := t.TempDir()
	streamEntered := make(chan struct{})
	releaseStream := make(chan struct{})
	doneCh := make(chan StreamEvent, 4)

	mgr := NewManager(ManagerOptions{
		BaseDir:     filepath.Join(dir, "assistant"),
		LocalAIRoot: filepath.Join(dir, "local-ai"),
		InitialConfig: Config{
			Mode:          ModeCloud,
			CloudProtocol: ProtocolOpenAI,
			CloudBaseURL:  "http://127.0.0.1:9999/v1",
			CloudModel:    "test-model",
		},
		EnsureMCP: func(context.Context) (string, string, error) {
			return "http://127.0.0.1:9998", "tok", nil
		},
		Runner: &fakeAgentRunner{
			streamFn: func(ctx context.Context, req sidecarTurnReq, onEvent func(sidecarTurnEvent)) error {
				onEvent(sidecarTurnEvent{Type: "start", Model: "test-model"})
				onEvent(sidecarTurnEvent{Type: "thinking_delta", Delta: "先核对群聊原话"})
				onEvent(sidecarTurnEvent{Type: "tool_start", ToolCallID: "tc1", ToolName: "read_chat"})
				onEvent(sidecarTurnEvent{Type: "tool_result", ToolCallID: "tc1", ToolName: "read_chat", Content: "ok"})
				onEvent(sidecarTurnEvent{Type: "text_delta", Delta: "第一段流式输出内容"})
				onEvent(sidecarTurnEvent{Type: "generation_metrics", GenerationMetrics: &GenerationMetrics{OutputTokens: 256, ElapsedMs: 4000, Estimated: true}})
				onEvent(sidecarTurnEvent{Type: "context_usage", ContextUsage: &ContextUsage{UsedTokens: 18400, LimitTokens: 98304, ContextWindow: 131072, IsEstimate: true}})
				onEvent(sidecarTurnEvent{Type: "compacting"})
				close(streamEntered)
				select {
				case <-releaseStream:
				case <-ctx.Done():
					return ctx.Err()
				}
				onEvent(sidecarTurnEvent{Type: "done", Text: "第一段流式输出内容", Thinking: "先核对群聊原话", StopReason: "stop"})
				return nil
			},
		},
		OnStreamEvent: func(ev StreamEvent) {
			if ev.Type == "done" {
				doneCh <- ev
			}
		},
	})
	defer mgr.Close()

	resp, err := mgr.SendMessage(context.Background(), SendMessageReq{Content: "总结本周进展"})
	if err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}
	<-streamEntered

	snap, err := mgr.GetThread(resp.ThreadID)
	if err != nil {
		t.Fatalf("GetThread failed: %v", err)
	}
	if snap.ActiveTurnID != resp.TurnID || snap.StreamingMessageID != resp.AssistantMessageID || snap.StreamSeq < 7 || !snap.Compacting {
		t.Fatalf("expected live metadata on GetThread, got activeTurn=%q msg=%q seq=%d compacting=%v", snap.ActiveTurnID, snap.StreamingMessageID, snap.StreamSeq, snap.Compacting)
	}
	if snap.Messages[1].Content != "第一段流式输出内容" || snap.Messages[1].Thinking != "先核对群聊原话" || len(snap.Messages[1].Activities) != 1 {
		t.Fatalf("expected live streamed fields overlaid, got %+v", snap.Messages[1])
	}
	if snap.Messages[1].GenerationMetrics == nil || snap.Messages[1].GenerationMetrics.OutputTokens != 256 {
		t.Fatalf("expected live GenerationMetrics overlaid, got %+v", snap.Messages[1].GenerationMetrics)
	}
	if snap.ContextUsage == nil || snap.ContextUsage.UsedTokens != 18400 || snap.ContextUsage.ContextWindow != 131072 {
		t.Fatalf("expected live ContextUsage overlaid, got %+v", snap.ContextUsage)
	}

	close(releaseStream)
	<-doneCh
}

func TestSelectLocalChatCtxCandidates(t *testing.T) {
	const GiB = uint64(1) << 30
	nanbeige := specForTier(LocalTierNanbeige)
	lfm3 := specForTier(LocalTierDefault)

	cases := []struct {
		name string
		spec localChatModelSpec
		mem  uint64
		want []int
	}{
		{"nanbeige_8GB", nanbeige, 8 * GiB, []int{32768, 16384}},
		{"nanbeige_12GB", nanbeige, 12 * GiB, []int{32768, 16384}},
		{"nanbeige_16GB_with_iGPU_reserve", nanbeige, 15*GiB + 512<<20, []int{65536, 32768}},
		{"nanbeige_16GB", nanbeige, 16 * GiB, []int{65536, 32768}},
		{"nanbeige_18GB", nanbeige, 18 * GiB, []int{65536, 32768}},
		{"nanbeige_24GB", nanbeige, 24 * GiB, []int{131072, 65536, 32768}},
		{"nanbeige_32GB_with_reserve", nanbeige, 31*GiB + 512<<20, []int{131072, 65536, 32768}},
		{"nanbeige_64GB", nanbeige, 64 * GiB, []int{131072, 65536, 32768}},
		{"nanbeige_unknown", nanbeige, 0, []int{65536, 32768}},
		{"lfm3_4GB", lfm3, 4 * GiB, []int{32768, 16384}},
		{"lfm3_8GB", lfm3, 8 * GiB, []int{65536, 32768}},
		{"lfm3_16GB", lfm3, 16 * GiB, []int{131072, 65536, 32768}},
		{"lfm3_unknown", lfm3, 0, []int{65536, 32768}},
	}
	for _, tc := range cases {
		got := selectLocalChatCtxCandidates(tc.spec, tc.mem)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
			}
		}
	}

	// Verify low-memory (< 8 GB) detection with iGPU reservation tolerance.
	if !isLowMemoryHost(4 * GiB) || !isLowMemoryHost(6 * GiB) {
		t.Fatalf("expected 4GB and 6GB hosts to trigger lowMemoryWarning")
	}
	if isLowMemoryHost(7*GiB+512<<20) || isLowMemoryHost(8*GiB) || isLowMemoryHost(0) {
		t.Fatalf("expected 8GB (incl. iGPU reserve) and unknown hosts NOT to trigger lowMemoryWarning")
	}

	// Verify LFM3-1.7B official sampling flags (no deepseek reasoning, no speculative draft).
	if lfm3.hasDraft() || lfm3.Tier != LocalTierLight {
		t.Fatalf("unexpected LFM3 spec: %+v", lfm3)
	}
	lfmArgs, _ := buildLocalChatLlamaArgs("/tmp/LFM3-1.7B-Q6_K.gguf", "", lfm3, 18083, localChatCtx64K, false)
	lfmJoined := " " + strings.Join(lfmArgs, " ") + " "
	for _, want := range []string{
		" --jinja ",
		" --flash-attn on ",
		" --ctx-size 65536 ",
		" --temp 0.1 ",
		" --top-k 50 ",
		" --repeat-penalty 1.1 ",
	} {
		if !strings.Contains(lfmJoined, want) {
			t.Fatalf("expected LFM3 args to contain %q, got %v", strings.TrimSpace(want), lfmArgs)
		}
	}
	for _, forbid := range []string{"--reasoning-format", "--spec-draft-model", "--top-p"} {
		if strings.Contains(lfmJoined, forbid) {
			t.Fatalf("expected LFM3 args NOT to contain %q, got %v", forbid, lfmArgs)
		}
	}
}

func TestStoreSetProfileRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	store := newThreadStore(dir)
	store.SetProfile("../../etc")
	store.mu.Lock()
	gotInvalid := store.threadsDirLocked()
	store.mu.Unlock()
	if gotInvalid != filepath.Join(dir, "default", "threads") {
		t.Fatalf("expected invalid profile hash to fall back to default, got %q", gotInvalid)
	}
	store.SetProfile("valid_profile-01")
	store.mu.Lock()
	gotValid := store.threadsDirLocked()
	store.mu.Unlock()
	if gotValid != filepath.Join(dir, "valid_profile-01", "threads") {
		t.Fatalf("expected valid profile hash to be accepted, got %q", gotValid)
	}
}

func TestProbeConfigDoesNotMutateLocalRunner(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HF_HUB_CACHE", filepath.Join(dir, "hf"))
	t.Setenv("MODELSCOPE_CACHE", filepath.Join(dir, "ms"))

	mgr := NewManager(ManagerOptions{
		BaseDir:       filepath.Join(dir, "assistant"),
		LocalAIRoot:   filepath.Join(dir, "local-ai"),
		InitialConfig: DefaultConfig(),
	})
	defer mgr.Close()

	// Probe an unsaved Nanbeige tier and custom dir; saved runner must stay on default tier with empty customDir.
	res := mgr.ProbeConfig(context.Background(), Config{
		Mode:           ModeLocal,
		LocalModelTier: LocalTierNanbeige,
		LocalModelDir:  filepath.Join(dir, "unsaved-custom"),
	})
	if res.OK {
		t.Fatalf("expected probe to fail when model is not downloaded, got %+v", res)
	}
	mgr.local.mu.Lock()
	gotTier := mgr.local.activeTier
	gotCustom := mgr.local.customDir
	mgr.local.mu.Unlock()
	if gotTier != LocalTierDefault || gotCustom != "" {
		t.Fatalf("ProbeConfig mutated saved localChatRunner: tier=%q customDir=%q", gotTier, gotCustom)
	}
}

func TestGetThreadConcurrentWithLiveTurnHandoff(t *testing.T) {
	dir := t.TempDir()
	textEmitted := make(chan struct{})
	releaseFinish := make(chan struct{})
	doneCh := make(chan StreamEvent, 4)

	mgr := NewManager(ManagerOptions{
		BaseDir:     filepath.Join(dir, "assistant"),
		LocalAIRoot: filepath.Join(dir, "local-ai"),
		InitialConfig: Config{
			Mode:          ModeCloud,
			CloudProtocol: ProtocolOpenAI,
			CloudBaseURL:  "http://127.0.0.1:9999/v1",
			CloudModel:    "m",
		},
		EnsureMCP: func(context.Context) (string, string, error) {
			return "http://127.0.0.1:9998", "tok", nil
		},
		Runner: &fakeAgentRunner{
			streamFn: func(_ context.Context, _ sidecarTurnReq, onEvent func(sidecarTurnEvent)) error {
				onEvent(sidecarTurnEvent{Type: "text_delta", Delta: "已生成的完整回答"})
				close(textEmitted)
				<-releaseFinish
				onEvent(sidecarTurnEvent{Type: "done", Text: "已生成的完整回答", StopReason: "stop"})
				return nil
			},
		},
		OnStreamEvent: func(ev StreamEvent) {
			if ev.Type == "done" {
				doneCh <- ev
			}
		},
	})
	defer mgr.Close()

	resp, err := mgr.SendMessage(context.Background(), SendMessageReq{Content: "测试"})
	if err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}
	<-textEmitted

	var wg sync.WaitGroup
	errCh := make(chan error, 1)
	stopCh := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopCh:
				return
			default:
				snap, gerr := mgr.GetThread(resp.ThreadID)
				if gerr != nil {
					select {
					case errCh <- gerr:
					default:
					}
					return
				}
				if len(snap.Messages) < 2 || snap.Messages[1].Content == "" {
					select {
					case errCh <- fmt.Errorf("observed empty assistant message during live->persisted handoff: %+v", snap.Messages):
					default:
					}
					return
				}
			}
		}
	}()

	time.Sleep(15 * time.Millisecond)
	close(releaseFinish)
	<-doneCh
	time.Sleep(15 * time.Millisecond)
	close(stopCh)
	wg.Wait()

	select {
	case err := <-errCh:
		t.Fatal(err)
	default:
	}
}

func TestPrepareTurnHistoryCompactionBoundaryAndRewind(t *testing.T) {
	th := Thread{
		Compaction: &CompactionState{
			Summary:        "early summary",
			FirstKeptMsgID: "u2",
		},
		Messages: []Message{
			{ID: "u1", Role: "user", Content: "first question"},
			{ID: "a1", Role: "assistant", Content: "first answer"},
			{ID: "u2", Role: "user", Content: "second question"},
			{ID: "a2", Role: "assistant", Content: "second answer"},
			{ID: "u3", Role: "user", Content: "third question"},
			{ID: "a3", Role: "assistant", Content: "third answer"},
		},
	}

	// Normal follow-up replays from FirstKeptMsgID with summary.
	normal := prepareTurnHistory(th, "")
	if normal.compactionSummary != "early summary" || normal.clearStaleCompaction || len(normal.history) != 4 || normal.history[0].ID != "u2" {
		t.Fatalf("unexpected normal history: %+v", normal)
	}

	// Retrying the exact boundary turn keeps summary and sends empty prior history.
	atBoundary := prepareTurnHistory(th, "a2")
	if atBoundary.replaceUserIdx != 2 || atBoundary.compactionSummary != "early summary" || atBoundary.clearStaleCompaction || len(atBoundary.history) != 0 {
		t.Fatalf("unexpected boundary retry history: %+v", atBoundary)
	}

	// Retrying BEFORE the compaction checkpoint clears stale compaction cleanly.
	beforeBoundary := prepareTurnHistory(th, "a1")
	if beforeBoundary.replaceUserIdx != 0 || beforeBoundary.compactionSummary != "" || !beforeBoundary.clearStaleCompaction || len(beforeBoundary.history) != 0 {
		t.Fatalf("unexpected rewind history: %+v", beforeBoundary)
	}
}
