package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"wememo/internal/localai"
	"wememo/internal/platform"
)

// ManagerOptions configures the built-in Pi Agent assistant manager.
type ManagerOptions struct {
	BaseDir                string
	LocalAIRoot            string
	InitialConfig          Config
	PersistConfig          func(Config) error
	EnsureMCP              func(ctx context.Context) (url, token string, err error)
	SelfUserName           func() string
	OnStreamEvent          func(StreamEvent)
	OnModelInstallProgress func(ModelInstallProgress)
	Runner                 agentRunner // optional test seam overriding default sidecarSupervisor
}

// Manager coordinates assistant thread persistence, local offline chat LLM lifecycle,
// cloud/intranet LLM probing, and the read-only Pi Agent turn coordinator.
type Manager struct {
	mu            sync.Mutex
	persistMu     sync.Mutex
	cfg           Config
	persistConfig func(Config) error
	ensureMCP     func(ctx context.Context) (string, string, error)
	selfUserName  func() string
	onInstall     func(ModelInstallProgress)

	store  *threadStore
	local  *localChatRunner
	runner agentRunner
	turns  *turnCoordinator

	installMu     sync.Mutex
	installState  ModelInstallProgress
	installCancel context.CancelFunc
	installDone   chan struct{}
	installTier   string
}

// NewManager creates a dormant Assistant Manager (0 MiB RAM until user sends a message).
func NewManager(opts ManagerOptions) *Manager {
	baseDir := strings.TrimSpace(opts.BaseDir)
	if baseDir == "" {
		baseDir = platform.AssistantDataDir()
	}
	localRoot := strings.TrimSpace(opts.LocalAIRoot)
	if localRoot == "" {
		localRoot = platform.LocalAIDir()
	}
	cfg := NormalizeConfig(opts.InitialConfig)
	store := newThreadStore(baseDir)
	runner := opts.Runner
	if runner == nil {
		runner = newSidecarSupervisor()
	}
	return &Manager{
		cfg:           cfg,
		persistConfig: opts.PersistConfig,
		ensureMCP:     opts.EnsureMCP,
		selfUserName:  opts.SelfUserName,
		onInstall:     opts.OnModelInstallProgress,
		store:         store,
		local:         newLocalChatRunner(localRoot, cfg.LocalModelDir, cfg.LocalModelTier),
		runner:        runner,
		turns:         newTurnCoordinator(store, runner, opts.OnStreamEvent),
		installState:  ModelInstallProgress{Stage: "idle", StageLabel: "未开始下载"},
	}
}

// OpenProfile switches persisted assistant threads to the active WeCom profile.
func (m *Manager) OpenProfile(profileHash string) {
	if m == nil {
		return
	}
	m.store.SetProfile(profileHash)
}

// Close shuts down active turns, model downloads, local chat llama-server, and the Pi sidecar.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.cancelInstallAndWait("")
	m.turns.CancelAll()
	m.runner.Close()
	m.local.Close()
}

// Status returns a complete snapshot of assistant readiness, local model inventory, and active config.
func (m *Manager) Status(_ context.Context) Status {
	if m == nil {
		return Status{
			Mode:   ModeLocal,
			Config: DefaultConfig(),
		}
	}
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()

	m.installMu.Lock()
	inst := m.installState
	m.installMu.Unlock()

	models := m.local.Models(cfg.LocalModelTier)
	rtInstalled := localai.ResolveRuntimeBinary(m.local.localRoot) != ""
	localRunning, accel := m.local.RunningState()
	sidecarReady := m.runner.Available()

	ready := false
	activeLabel := ""
	hint := ""
	if cfg.Mode == ModeCloud {
		activeLabel = cfg.CloudModel
		if activeLabel == "" {
			activeLabel = "未配置云端模型"
		}
		if cfg.CloudBaseURL != "" && cfg.CloudModel != "" {
			ready = sidecarReady
			if !sidecarReady {
				hint = "智能助手运行组件未就绪"
			}
		} else {
			hint = "请填写服务地址与模型名称"
		}
	} else {
		spec := specForTier(cfg.LocalModelTier)
		activeLabel = "本地离线 · " + strings.Split(spec.Label, "（")[0]
		activeInstalled := false
		for _, opt := range models {
			if opt.Active && opt.Installed {
				activeInstalled = true
				break
			}
		}
		if !sidecarReady {
			hint = "智能助手运行组件未就绪"
		} else if !rtInstalled || !activeInstalled {
			if inst.Running {
				hint = "本地模型仍在下载中，请稍候…"
			} else {
				hint = "请先一键下载本地离线模型，或切换至云端/内网模型"
			}
		} else {
			ready = true
		}
	}

	sysMem := platform.TotalPhysicalMemoryBytes()
	return Status{
		Ready:             ready,
		Mode:              cfg.Mode,
		ActiveModelLabel:  activeLabel,
		Config:            cfg,
		SidecarReady:      sidecarReady,
		LocalSupported:    localai.Supported(),
		RuntimeInstalled:  rtInstalled,
		LocalRunning:      localRunning,
		LocalAccelMode:    accel,
		SystemMemoryBytes: sysMem,
		LowMemoryWarning:  isLowMemoryHost(sysMem),
		LocalModels:       models,
		Install:           inst,
		Hint:              hint,
	}
}

// SaveConfig validates, persists, and applies AssistantConfig immediately.
func (m *Manager) SaveConfig(ctx context.Context, next Config) (Status, error) {
	if m == nil {
		return Status{}, errors.New("智能助手未初始化")
	}
	norm := NormalizeConfig(next)
	m.persistMu.Lock()
	if m.persistConfig != nil {
		if err := m.persistConfig(norm); err != nil {
			m.persistMu.Unlock()
			return m.Status(ctx), err
		}
	}
	m.mu.Lock()
	m.cfg = norm
	m.mu.Unlock()
	m.persistMu.Unlock()
	m.local.Configure(norm.LocalModelDir, norm.LocalModelTier)
	if norm.Mode == ModeCloud {
		m.local.Stop()
	}
	return m.Status(ctx), nil
}

func (m *Manager) isInstalling() bool {
	if m == nil {
		return false
	}
	m.installMu.Lock()
	defer m.installMu.Unlock()
	return m.installCancel != nil || m.installState.Running
}

// resolveLlmConfig is the single source of truth turning AssistantConfig into sidecarLlmConfig
// for both ProbeConfig and live agent turns, including explicit reasoning capability for local tiers.
func (m *Manager) resolveLlmConfig(
	ctx context.Context,
	cfg Config,
	forProbe bool,
) (llm sidecarLlmConfig, touchLocal func(), release func(), err error) {
	norm := NormalizeConfig(cfg)
	if norm.Mode == ModeCloud {
		if norm.CloudBaseURL == "" || norm.CloudModel == "" {
			if forProbe {
				return sidecarLlmConfig{}, nil, nil, errors.New("请先填写服务地址与模型名称")
			}
			return sidecarLlmConfig{}, nil, nil, errors.New("请先在「对话模型设置」中配置云端/内网模型地址与名称，或切换为本地离线模型")
		}
		return sidecarLlmConfig{
			Protocol:      norm.CloudProtocol,
			BaseURL:       norm.CloudBaseURL,
			APIKey:        norm.CloudAPIKey,
			Model:         norm.CloudModel,
			ContextWindow: 131072,
			MaxTokens:     16384,
			IsLocal:       false,
		}, nil, nil, nil
	}

	if m.isInstalling() {
		return sidecarLlmConfig{}, nil, nil, errors.New("本地模型仍在下载中，请稍候下载完成后再试")
	}

	m.mu.Lock()
	curCfg := m.cfg
	m.mu.Unlock()

	runner := m.local
	if forProbe && (norm.LocalModelDir != curCfg.LocalModelDir || norm.LocalModelTier != curCfg.LocalModelTier) {
		tempRunner := newLocalChatRunner(m.local.localRoot, norm.LocalModelDir, norm.LocalModelTier)
		runner = tempRunner
		release = tempRunner.Close
	} else if !forProbe {
		m.local.AcquireTurn()
		release = m.local.ReleaseTurn
		touchLocal = m.local.Touch
	}

	baseURL, apiKey, modelID, ctxSize, lerr := runner.EnsureRunning(ctx)
	if lerr != nil {
		return sidecarLlmConfig{}, nil, release, lerr
	}
	maxOut := 16384
	if !forProbe && ctxSize > 0 && ctxSize < 32768 {
		maxOut = ctxSize / 2
	}
	spec := specForTier(norm.LocalModelTier)
	supportsReasoning := spec.supportsReasoning()
	return sidecarLlmConfig{
		Protocol:      ProtocolOpenAI,
		BaseURL:       baseURL,
		APIKey:        apiKey,
		Model:         modelID,
		ContextWindow: ctxSize,
		MaxTokens:     maxOut,
		IsLocal:       true,
		Reasoning:     &supportsReasoning,
	}, touchLocal, release, nil
}

// ProbeConfig tests connectivity of either the configured cloud/intranet endpoint or local offline model.
func (m *Manager) ProbeConfig(ctx context.Context, cfg Config) ProbeResp {
	if m == nil {
		return ProbeResp{OK: false, Error: "智能助手未初始化"}
	}
	llmCfg, _, release, err := m.resolveLlmConfig(ctx, cfg, true)
	if release != nil {
		defer release()
	}
	if err != nil {
		return ProbeResp{OK: false, Error: err.Error()}
	}
	res, _ := m.runner.ProbeLLM(ctx, llmCfg)
	return res
}

func (m *Manager) emitInstall(p ModelInstallProgress) {
	m.installMu.Lock()
	m.installState = p
	cb := m.onInstall
	m.installMu.Unlock()
	if cb != nil {
		cb(p)
	}
}

// StartModelInstall downloads the local runtime (if absent) and the selected GGUF weights
// via localai.InstallBundle with HTTP Range resume and SHA-256 verification.
func (m *Manager) StartModelInstall(_ context.Context, tier string) error {
	if m == nil {
		return errors.New("智能助手未初始化")
	}
	spec := specForTier(tier)
	if !localai.Supported() {
		return errors.New("当前系统平台暂不支持自动下载本地对话模型，请改用云端或企业内网模型")
	}

	m.installMu.Lock()
	if m.installCancel != nil {
		m.installMu.Unlock()
		return errors.New("已有模型正在下载中，请稍候")
	}
	dlCtx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})
	m.installCancel = cancel
	m.installDone = doneCh
	m.installTier = spec.Tier
	m.installMu.Unlock()

	localRoot := m.local.localRoot
	m.mu.Lock()
	customDir := m.cfg.LocalModelDir
	m.mu.Unlock()

	var jobs []localai.DownloadJob
	if resolveLocalChatModelPath(localRoot, customDir, spec) == "" {
		jobs = append(jobs, localai.DownloadJob{
			Stage:       "model",
			Label:       fmt.Sprintf("正在下载 %s (%.2f GB)", strings.Split(spec.Label, "（")[0], float64(spec.SizeBytes)/(1<<30)),
			FileName:    spec.FileName,
			DestPath:    localai.DefaultDestPath(localRoot, spec.mainGGUFSpec()),
			HFRepoDir:   spec.HFRepoDir,
			URLs:        []string{spec.MSURL, spec.HFURL},
			SHA256:      spec.SHA256,
			ApproxBytes: spec.SizeBytes,
			Detail:      fmt.Sprintf("支持断点续传 · ModelScope 国内直连 (%s)", spec.FileName),
		})
	}
	if spec.hasDraft() && resolveLocalChatDraftPath(localRoot, customDir, spec) == "" {
		jobs = append(jobs, localai.DownloadJob{
			Stage:       "draft",
			Label:       fmt.Sprintf("正在下载 DFlash2 加速模型 (%.0f MB)", float64(spec.DraftSizeBytes)/(1<<20)),
			FileName:    spec.DraftFileName,
			DestPath:    localai.DefaultDestPath(localRoot, spec.draftGGUFSpec()),
			HFRepoDir:   spec.DraftHFRepoDir,
			URLs:        []string{spec.DraftMSURL, spec.DraftHFURL},
			SHA256:      spec.DraftSHA256,
			ApproxBytes: spec.DraftSizeBytes,
			Detail:      fmt.Sprintf("支持断点续传 · ModelScope 国内直连 (%s)", spec.DraftFileName),
		})
	}

	m.emitInstall(ModelInstallProgress{
		Running:    true,
		Tier:       spec.Tier,
		Stage:      "runtime",
		StageLabel: "正在准备本地对话环境",
		Percent:    1,
	})

	clearInstallHandle := func() {
		m.installMu.Lock()
		if m.installDone == doneCh {
			m.installCancel = nil
			m.installTier = ""
		}
		m.installMu.Unlock()
	}

	go func() {
		defer func() {
			clearInstallHandle()
			cancel()
			close(doneCh)
		}()

		err := localai.InstallBundle(dlCtx, localRoot, jobs, "本地离线模型已就绪", func(p localai.InstallProgress) {
			if p.Stage == "done" {
				return
			}
			m.emitInstall(ModelInstallProgress{
				Running:    p.Running,
				Tier:       spec.Tier,
				Stage:      p.Stage,
				StageLabel: p.StageLabel,
				Percent:    max(1, p.Percent),
				BytesDone:  p.BytesDone,
				BytesTotal: p.BytesTotal,
				SpeedBps:   p.SpeedBps,
				Detail:     p.Detail,
				Error:      p.Error,
			})
		})
		if err != nil {
			clearInstallHandle()
			m.finishInstallError(spec.Tier, err)
			return
		}

		m.persistMu.Lock()
		m.mu.Lock()
		nextCfg := m.cfg
		nextCfg.LocalModelTier = spec.Tier
		if nextCfg.Mode != ModeCloud || (nextCfg.CloudBaseURL == "" && nextCfg.CloudModel == "") {
			nextCfg.Mode = ModeLocal
		}
		m.cfg = nextCfg
		persist := m.persistConfig
		m.mu.Unlock()
		if persist != nil {
			_ = persist(nextCfg)
		}
		m.persistMu.Unlock()
		m.local.Configure(nextCfg.LocalModelDir, nextCfg.LocalModelTier)

		doneBytes := spec.totalSizeBytes()
		clearInstallHandle()
		m.emitInstall(ModelInstallProgress{
			Running:    false,
			Tier:       spec.Tier,
			Stage:      "done",
			StageLabel: "本地离线模型已就绪",
			Percent:    100,
			BytesDone:  doneBytes,
			BytesTotal: doneBytes,
			Detail:     fmt.Sprintf("%s 已就绪，数据全程不出本机", strings.Split(spec.Label, "（")[0]),
		})
	}()

	return nil
}

func (m *Manager) finishInstallError(tier string, err error) {
	stage := "error"
	label := "下载失败"
	if errors.Is(err, context.Canceled) {
		stage = "canceled"
		label = "已暂停下载（已保留断点续传进度）"
	}
	m.emitInstall(ModelInstallProgress{
		Running:    false,
		Tier:       tier,
		Stage:      stage,
		StageLabel: label,
		Error:      err.Error(),
	})
}

func (m *Manager) cancelInstallAndWait(onlyTier string) {
	if m == nil {
		return
	}
	m.installMu.Lock()
	cancel := m.installCancel
	doneCh := m.installDone
	activeTier := m.installTier
	if onlyTier != "" && activeTier != onlyTier {
		cancel = nil
		doneCh = nil
	}
	m.installMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if doneCh != nil {
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-doneCh:
		case <-timer.C:
		}
	}
}

// CancelModelInstall pauses/cancels an in-progress local chat model download while keeping `.wememo.part`.
func (m *Manager) CancelModelInstall() error {
	if m == nil {
		return nil
	}
	m.installMu.Lock()
	cancel := m.installCancel
	m.installMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// DeleteLocalModel stops local chat inference and deletes a downloaded local chat model file.
func (m *Manager) DeleteLocalModel(ctx context.Context, tier string) (Status, error) {
	if m == nil {
		return Status{}, nil
	}
	spec := specForTier(tier)
	m.cancelInstallAndWait(spec.Tier)
	m.local.Stop()
	m.mu.Lock()
	customDir := m.cfg.LocalModelDir
	m.mu.Unlock()
	err := deleteLocalChatModel(m.local.localRoot, customDir, spec)
	return m.Status(ctx), err
}

// ListThreads returns all saved assistant threads for the active WeCom profile.
func (m *Manager) ListThreads() []ThreadSummary {
	if m == nil {
		return []ThreadSummary{}
	}
	return m.store.List()
}

// GetThread loads one saved thread with full message & tool trace history,
// overlaying any active in-flight streaming turn so switching sessions never loses streamed content.
func (m *Manager) GetThread(threadID string) (Thread, error) {
	if m == nil {
		return Thread{}, errors.New("智能助手未初始化")
	}
	return m.turns.OverlayThread(threadID)
}

// CreateThread creates and persists a new empty assistant conversation thread.
func (m *Manager) CreateThread(title string, bindings []ContextBinding) (Thread, error) {
	if m == nil {
		return Thread{}, errors.New("智能助手未初始化")
	}
	return m.store.Create(title, bindings)
}

// DeleteThread deletes a saved assistant thread (canceling any active streaming turn on it).
func (m *Manager) DeleteThread(threadID string) error {
	if m == nil {
		return nil
	}
	m.turns.CancelThread(threadID)
	return m.store.Delete(threadID)
}

// UpdateThreadBindings updates the pinned context bindings of a thread.
func (m *Manager) UpdateThreadBindings(threadID string, bindings []ContextBinding) (Thread, error) {
	if m == nil {
		return Thread{}, errors.New("智能助手未初始化")
	}
	return m.store.Update(threadID, func(th *Thread) {
		th.Bindings = append([]ContextBinding(nil), bindings...)
	})
}

// SendMessage appends the user message, creates a placeholder assistant turn, and runs
// the read-only Pi Agent loop asynchronously while streaming real-time StreamEvent updates.
func (m *Manager) SendMessage(_ context.Context, req SendMessageReq) (SendMessageResp, error) {
	if m == nil {
		return SendMessageResp{}, errors.New("智能助手未初始化")
	}
	return m.turns.Start(req, turnResolveDeps{
		ensureMCP:    m.ensureMCP,
		selfUserName: m.selfUserName,
		resolveLLM: func(ctx context.Context) (sidecarLlmConfig, func(), func(), error) {
			m.mu.Lock()
			cfg := m.cfg
			m.mu.Unlock()
			return m.resolveLlmConfig(ctx, cfg, false)
		},
	})
}

// AbortTurn cancels a streaming Pi Agent turn cleanly.
func (m *Manager) AbortTurn(turnID string) error {
	if m == nil {
		return nil
	}
	m.turns.Abort(turnID)
	return nil
}
