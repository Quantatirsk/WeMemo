package kg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"wememo/internal/docindex"
	"wememo/internal/platform"
)

const defaultAutoSyncInitialDelay = 60 * time.Second

var errKGNotReady = errors.New("请先在「图谱与搜索」设置中启用知识图谱并完成同步")

// Manager owns the RelateDB child process lifecycle, WeMM-Embedding-Omni client,
// incremental sync coordinator, analytics/anchor caches, and thread-safe query facade.
type Manager struct {
	lifeMu sync.Mutex // serializes OpenLive / Configure / ClearStore / StartSync / Close transitions
	mu     sync.Mutex // guards state fields and active process pointers

	baseDir             string
	ds                  DataSource
	persistConfig       func(Config) error
	onLocalInstall      func(LocalAIInstallProgress)
	onLifecycleChanged  func(ctx context.Context, cfg Config, ready bool)
	customEmbedder      embedderPort
	cfg                 Config
	relateBin           string
	relateVer           string
	docExtractor        *docindex.Extractor
	profileHash         string
	storePath           string
	indexMismatch       bool
	indexMismatchReason string
	indexedEmbedSpec    string
	state               string // "disabled" | "starting" | "ready" | "empty" | "error"
	closed              bool
	lastErr             string

	proc        *serveProcess
	embedder    embedderPort
	localRunner *localEmbedRunner
	cache       *analyticsCache
	anchors     *anchorCache
	counts      *countsCache
	syncer      *syncCoordinator

	localInstallMu     sync.Mutex
	localInstall       LocalAIInstallProgress
	localInstallCancel context.CancelFunc
	localInstallDone   chan struct{}

	probeMu       sync.Mutex
	probeAt       time.Time
	probeOnline   bool
	probeEndpoint string
}

// ManagerOptions configures a Manager instance.
type ManagerOptions struct {
	BaseDir                  string
	DataSource               DataSource
	Embedder                 embedderPort // optional test seam overriding default local/cloud embedder
	DocExtractor             *docindex.Extractor
	InitialConfig            Config
	PersistConfig            func(Config) error
	OnSyncProgress           func(SyncProgress)
	OnLocalInstallProgress   func(LocalAIInstallProgress)
	OnLifecycleChanged       func(ctx context.Context, cfg Config, ready bool)
	DisableAutoSync          bool
	AutoSyncInitialDelay     time.Duration
	AutoSyncIntervalOverride time.Duration
}

// NewManager creates a dormant KG Manager (0 MiB RAM until enabled).
func NewManager(opts ManagerOptions) *Manager {
	baseDir := strings.TrimSpace(opts.BaseDir)
	if baseDir == "" {
		baseDir = platform.KGDataDir()
	}
	cfg := NormalizeConfig(opts.InitialConfig)
	if cfg.EnableMCP && cfg.MCPToken == "" {
		cfg.MCPToken = GenerateMCPToken()
		if opts.PersistConfig != nil {
			_ = opts.PersistConfig(cfg)
		}
	}
	bin := resolveRelateBinary()
	ver := ""
	if bin != "" {
		ver = probeRelateVersion(context.Background(), bin)
	}
	docExt := opts.DocExtractor
	if docExt == nil {
		docExt = docindex.NewExtractor()
	}
	m := &Manager{
		baseDir:            baseDir,
		ds:                 opts.DataSource,
		persistConfig:      opts.PersistConfig,
		onLocalInstall:     opts.OnLocalInstallProgress,
		onLifecycleChanged: opts.OnLifecycleChanged,
		customEmbedder:     opts.Embedder,
		cfg:                cfg,
		relateBin:          bin,
		relateVer:          ver,
		docExtractor:       docExt,
		state:              "disabled",
		localRunner:        newLocalEmbedRunner(platform.LocalAIDir(), cfg.LocalModelDir),
		anchors:            newAnchorCache(),
		counts:             newCountsCache(),
		syncer:             newSyncCoordinator(opts.DisableAutoSync, opts.AutoSyncInitialDelay, opts.AutoSyncIntervalOverride, opts.OnSyncProgress),
		localInstall:       LocalAIInstallProgress{Stage: "idle", StageLabel: "未开始下载"},
	}
	m.embedder = m.buildEmbedClient(cfg)
	return m
}

func (m *Manager) buildEmbedClient(cfg Config) embedderPort {
	if m.customEmbedder != nil {
		return m.customEmbedder
	}
	if cfg.EmbedMode == EmbedModeLocal && m.localRunner != nil {
		m.localRunner.SetCustomModelDir(cfg.LocalModelDir)
		return newLocalLlamaEmbedder(m.localRunner, cfg.Dimensions, m.localInstallSnapshot)
	}
	return newCloudEmbedder(cfg)
}

func (m *Manager) notifyLifecycle(ctx context.Context) {
	if m == nil || m.onLifecycleChanged == nil {
		return
	}
	m.mu.Lock()
	cfg := m.cfg
	ready := !m.closed && m.proc != nil && m.state == "ready"
	m.mu.Unlock()
	m.onLifecycleChanged(ctx, cfg, ready)
}

// ConfigSnapshot returns a copy of the active KG Config.
func (m *Manager) ConfigSnapshot() Config {
	if m == nil {
		return DefaultConfig()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// IsReady reports whether the live RelateDB writer store is open and accepting queries.
func (m *Manager) IsReady() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && m.proc != nil && m.state == "ready"
}

// HasIndexedEpisodes reports whether at least one Episode node exists in the live store.
func (m *Manager) HasIndexedEpisodes(ctx context.Context) bool {
	client, _, _, _, _ := m.snapshotRuntime()
	if client == nil {
		return false
	}
	qr, err := client.Query(ctx, `MATCH (e:Episode) RETURN e.ep_id AS id LIMIT 1`, nil)
	return err == nil && qr != nil && len(qr.Rows) > 0
}

// StartReadOnlyFollower launches a dedicated --read-only=live --safe RelateDB follower
// over the active store path for the standalone mcpgateway package.
func (m *Manager) StartReadOnlyFollower(ctx context.Context) (mcpURL, user, pass string, stop func(), err error) {
	if m == nil {
		return "", "", "", nil, errors.New("知识图谱管理器未初始化")
	}
	m.mu.Lock()
	if m.closed || m.proc == nil || m.relateBin == "" || m.storePath == "" {
		m.mu.Unlock()
		return "", "", "", nil, errKGNotReady
	}
	bin := m.relateBin
	storePath := m.storePath
	m.mu.Unlock()

	f, ferr := startServeProcess(ctx, serveOptions{
		BinPath:    bin,
		DBPath:     storePath,
		FollowLive: true,
		EnableHTTP: false,
		EnableMCP:  true,
		MCPPort:    0,
	})
	if ferr != nil {
		return "", "", "", nil, ferr
	}
	return f.mcpURL, f.user, f.pass, func() { f.Stop(false) }, nil
}

// OpenLive attaches the KG Manager to a live WeCom profile. If cfg.Enabled is false, it stays dormant (0 MiB RAM).
func (m *Manager) OpenLive(ctx context.Context, profileHash string) error {
	if m == nil {
		return nil
	}
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	m.syncer.StopAutoLoop()
	m.CancelSyncAndWait()
	m.stopProcs(true)

	m.mu.Lock()
	m.profileHash = strings.TrimSpace(profileHash)
	sub := m.profileHash
	if sub == "" {
		sub = "default"
	}
	m.storePath = filepath.Join(m.baseDir, "live", sub)
	if !m.cfg.Enabled {
		m.state = "disabled"
		m.lastErr = ""
		m.mu.Unlock()
		m.notifyLifecycle(ctx)
		return nil
	}
	m.mu.Unlock()

	err := m.startActiveStoreLocked(ctx, true)
	m.notifyLifecycle(ctx)
	return err
}

func (m *Manager) normalizeAndPersistConfig(cfg Config) (Config, error) {
	norm := NormalizeConfig(cfg)
	m.mu.Lock()
	prevToken := m.cfg.MCPToken
	m.mu.Unlock()
	if norm.MCPToken == "" && prevToken != "" {
		norm.MCPToken = prevToken
	}
	if norm.EnableMCP && norm.MCPToken == "" {
		norm.MCPToken = GenerateMCPToken()
	}
	if m.persistConfig != nil {
		if err := m.persistConfig(norm); err != nil {
			return norm, err
		}
	}
	return norm, nil
}

// Configure normalizes, persists (when PersistConfig is injected), and applies KG settings,
// restarting or stopping the managed RelateDB process as needed.
func (m *Manager) Configure(ctx context.Context, cfg Config) error {
	if m == nil {
		return errors.New("知识图谱管理器未初始化")
	}
	norm, err := m.normalizeAndPersistConfig(cfg)
	if err != nil {
		return err
	}

	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	m.syncer.StopAutoLoop()
	m.CancelSyncAndWait()
	m.ensureRelateBinary(ctx)
	m.stopProcs(true)

	m.mu.Lock()
	wasEmpty := m.state == "empty"
	m.cfg = norm
	m.embedder = m.buildEmbedClient(norm)
	m.InvalidateProbeCache()
	if !norm.Enabled {
		m.state = "disabled"
		m.indexMismatch = false
		m.indexMismatchReason = ""
		m.indexedEmbedSpec = ""
		m.lastErr = ""
		m.mu.Unlock()
		m.notifyLifecycle(ctx)
		return nil
	}
	if m.storePath == "" {
		sub := m.profileHash
		if sub == "" {
			sub = "default"
		}
		m.storePath = filepath.Join(m.baseDir, "live", sub)
	}
	storePath := m.storePath
	m.mu.Unlock()

	if wasEmpty {
		if _, err := os.Stat(storePath); os.IsNotExist(err) {
			m.mu.Lock()
			m.state = "empty"
			m.indexMismatch = false
			m.indexMismatchReason = ""
			m.indexedEmbedSpec = ""
			m.lastErr = ""
			m.mu.Unlock()
			m.notifyLifecycle(ctx)
			return nil
		}
	}

	err = m.startActiveStoreLocked(ctx, true)
	m.notifyLifecycle(ctx)
	return err
}

// SaveConfig persists and applies updated KG settings, probing the active embedding runtime
// and tolerating ErrIndexMismatch (surfaced via Status.IndexMismatch for UI rebuild prompts).
func (m *Manager) SaveConfig(ctx context.Context, cfg Config) (Status, error) {
	if m == nil {
		norm := NormalizeConfig(cfg)
		return Status{State: "disabled", Config: norm}, errors.New("知识图谱管理器未初始化")
	}
	if err := m.Configure(ctx, cfg); err != nil && !errors.Is(err, ErrIndexMismatch) {
		return m.Status(ctx, false), err
	}
	return m.Status(ctx, true), nil
}

// RotateMCPToken mints a fresh 256-bit persistent MCP Bearer token, saves it via PersistConfig,
// and reloads the KG + MCP gateway lifecycle.
func (m *Manager) RotateMCPToken(ctx context.Context) (Status, error) {
	if m == nil {
		return Status{State: "disabled"}, errors.New("知识图谱管理器未初始化")
	}
	m.mu.Lock()
	next := m.cfg
	m.mu.Unlock()
	next.MCPToken = GenerateMCPToken()
	if err := m.Configure(ctx, next); err != nil && !errors.Is(err, ErrIndexMismatch) {
		return m.Status(ctx, false), err
	}
	return m.Status(ctx, false), nil
}

// ImportLocalModelDir validates an offline WeMM-0.9B-GGUF weight directory, switches EmbedMode to "local",
// persists the configuration, and reloads the KG runtime.
func (m *Manager) ImportLocalModelDir(ctx context.Context, dir string) (Status, error) {
	if m == nil {
		return Status{State: "disabled"}, errors.New("知识图谱管理器未初始化")
	}
	if _, _, _, err := ValidateLocalModelDir(dir); err != nil {
		return m.Status(ctx, false), err
	}
	m.mu.Lock()
	next := m.cfg
	m.mu.Unlock()
	next.EmbedMode = EmbedModeLocal
	next.LocalModelDir = strings.TrimSpace(dir)
	next.Enabled = true
	if next.Dimensions <= 0 || next.Dimensions > 1024 {
		next.Dimensions = DefaultDimensions
	}
	if err := m.Configure(ctx, next); err != nil && !errors.Is(err, ErrIndexMismatch) {
		return m.Status(ctx, false), err
	}
	return m.Status(ctx, false), nil
}

func (m *Manager) ensureRelateBinary(ctx context.Context) (string, string) {
	m.mu.Lock()
	bin := m.relateBin
	ver := m.relateVer
	m.mu.Unlock()
	if bin != "" {
		return bin, ver
	}
	resolved := resolveRelateBinary()
	if resolved == "" {
		return "", ""
	}
	probed := probeRelateVersion(ctx, resolved)
	m.mu.Lock()
	if m.relateBin == "" {
		m.relateBin = resolved
		m.relateVer = probed
	}
	bin, ver = m.relateBin, m.relateVer
	m.mu.Unlock()
	return bin, ver
}

// startActiveStoreLocked must be called with m.lifeMu held.
func (m *Manager) startActiveStoreLocked(ctx context.Context, allowAutoSync bool) error {
	bin, _ := m.ensureRelateBinary(ctx)
	m.mu.Lock()
	storePath := m.storePath
	cfg := m.cfg
	if bin == "" {
		m.state = "error"
		m.lastErr = "未检测到内置 relate 图谱引擎二进制文件"
		m.mu.Unlock()
		return errors.New(m.lastErr)
	}
	if storePath == "" {
		m.state = "disabled"
		m.mu.Unlock()
		return nil
	}
	if err := os.MkdirAll(storePath, 0o700); err != nil {
		m.state = "error"
		m.lastErr = fmt.Sprintf("创建图谱目录失败: %v", err)
		m.mu.Unlock()
		return errors.New(m.lastErr)
	}
	m.state = "starting"
	m.indexMismatch = false
	m.indexMismatchReason = ""
	m.indexedEmbedSpec = ""
	m.lastErr = ""
	m.mu.Unlock()

	sp, err := startServeProcess(ctx, serveOptions{
		BinPath:    bin,
		DBPath:     storePath,
		EnableHTTP: true,
		EnableMCP:  false,
	})
	if err != nil {
		m.mu.Lock()
		m.state = "error"
		m.lastErr = err.Error()
		m.mu.Unlock()
		return err
	}

	var smeta schemaMeta
	if sp.client != nil {
		var serr error
		smeta, serr = sp.client.EnsureSchema(ctx, cfg)
		if serr != nil {
			sp.Stop(false)
			m.mu.Lock()
			m.state = "error"
			m.indexMismatch = errors.Is(serr, ErrIndexMismatch) || smeta.Mismatch
			m.indexMismatchReason = smeta.MismatchReason
			m.indexedEmbedSpec = smeta.IndexedSpec
			m.lastErr = serr.Error()
			m.mu.Unlock()
			return serr
		}
		if wm, ok := readSyncWatermark(ctx, sp.client); ok {
			m.syncer.HydrateWatermark(wm)
		}
	}

	m.stopProcs(false)
	m.mu.Lock()
	m.proc = sp
	m.cache = newAnalyticsCache(storePath)
	m.state = "ready"
	m.indexMismatch = smeta.Mismatch
	m.indexMismatchReason = smeta.MismatchReason
	m.indexedEmbedSpec = smeta.IndexedSpec
	m.lastErr = ""
	shouldAutoSync := allowAutoSync && m.cfg.Enabled && m.cfg.AutoSyncMinutes > 0 && !smeta.Mismatch
	activeCfg := m.cfg
	m.mu.Unlock()
	m.counts.Invalidate()
	if sp != nil && sp.client != nil && storePath != "" {
		go func(cl graphQueryer, spath string) {
			wctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = m.counts.GetOrQuery(wctx, cl, spath, m.syncer.IsActive)
		}(sp.client, storePath)
	}
	if shouldAutoSync {
		m.syncer.StartAutoLoop(activeCfg, m.tryAutoSync)
	}
	return nil
}

func (m *Manager) tryAutoSync() {
	m.mu.Lock()
	ready := m.state == "ready" && m.cfg.Enabled && m.cfg.AutoSyncMinutes > 0 && !m.indexMismatch
	m.mu.Unlock()
	if !ready || m.syncer.IsPaused() {
		return
	}
	client, emb, cfg, ds, docExt := m.snapshotRuntime()
	if client == nil || ds == nil {
		return
	}
	_ = m.launchSync(client, emb, cfg, ds, docExt, false, true)
}

func (m *Manager) stopProcs(checkpoint bool) {
	m.syncer.CancelPrecomputeAndWait()
	m.counts.Invalidate()
	m.mu.Lock()
	proc := m.proc
	m.proc = nil
	m.mu.Unlock()

	var wg sync.WaitGroup
	if proc != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			proc.Stop(checkpoint)
		}()
	}
	if m.localRunner != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.localRunner.Stop()
		}()
	}
	wg.Wait()
}

// Close cancels any active sync, checkpoints the live store, and terminates child processes cleanly.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	_ = m.CancelLocalAIInstall()
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	m.syncer.StopAutoLoop()
	m.syncer.CancelAndWait(1200 * time.Millisecond)
	m.stopProcs(true)
	if m.localRunner != nil {
		m.localRunner.Close()
	}
	m.mu.Lock()
	m.closed = true
	m.state = "disabled"
	m.mu.Unlock()
	m.notifyLifecycle(context.Background())
}

// Status returns the current runtime status, live entity counts, and endpoint health probe.
func (m *Manager) Status(ctx context.Context, probeEndpoint bool) Status {
	if m == nil {
		return Status{State: "disabled", Config: DefaultConfig()}
	}
	m.ensureRelateBinary(ctx)
	anydocBin, anydocVer, pdfRend := m.docExtractor.Status(ctx)
	m.mu.Lock()
	st := Status{
		State:               m.state,
		Config:              m.cfg,
		RelateBin:           m.relateBin,
		RelateAvailable:     m.relateBin != "",
		RelateVersion:       m.relateVer,
		AnydocAvailable:     anydocBin != "",
		AnydocVersion:       anydocVer,
		PDFRenderer:         pdfRend.Kind,
		StorePath:           m.storePath,
		MCPReadOnly:         true,
		MCPToken:            m.cfg.MCPToken,
		IndexMismatch:       m.indexMismatch,
		IndexMismatchReason: m.indexMismatchReason,
		IndexedEmbedSpec:    m.indexedEmbedSpec,
		LastError:           m.lastErr,
	}
	var client graphQueryer
	if m.proc != nil {
		client = m.proc.client
	}
	emb := m.embedder
	m.mu.Unlock()

	if nextAt := m.syncer.NextAutoSyncTime(); !nextAt.IsZero() && st.Config.Enabled && st.Config.AutoSyncMinutes > 0 {
		st.NextAutoSyncText = FormatUnixBeijing(nextAt.Unix())
	}
	st.Sync = m.syncer.Snapshot()

	if m.localRunner != nil {
		loc := m.localRunner.Status(m.localInstallSnapshot())
		st.LocalAI = &loc
	}

	if client != nil && st.State == "ready" {
		st.Counts, st.AvailableYears = m.counts.GetOrQuery(ctx, client, st.StorePath, func() bool {
			return st.Sync.Running || m.syncer.IsActive()
		})
	} else if st.StorePath != "" {
		st.Counts.StoreBytes = dirOrFileSize(st.StorePath)
	}

	if probeEndpoint && emb != nil {
		pr := emb.ProbeWithAuthCheck(ctx)
		st.EndpointHealthy = pr.Healthy
		st.EndpointModel = pr.ModelName
		st.EndpointLatency = pr.LatencyMs
		st.EndpointError = pr.Error
	} else if emb != nil && st.Config.EmbedMode == EmbedModeLocal {
		pr := emb.Probe(ctx)
		st.EndpointHealthy = pr.Healthy
		st.EndpointModel = pr.ModelName
		st.EndpointLatency = pr.LatencyMs
		st.EndpointError = pr.Error
	}

	return st
}

// wipeStoreLocked stops all background loops/processes, clears caches, and deletes storePath completely.
// Caller must hold m.lifeMu.
func (m *Manager) wipeStoreLocked() (string, error) {
	m.mu.Lock()
	if m.storePath == "" && m.baseDir != "" {
		sub := m.profileHash
		if sub == "" {
			sub = "default"
		}
		m.storePath = filepath.Join(m.baseDir, "live", sub)
	}
	storePath := m.storePath
	m.mu.Unlock()

	m.syncer.StopAutoLoop()
	m.CancelSyncAndWait()
	m.stopProcs(false)
	m.anchors.Clear()

	m.mu.Lock()
	m.cache = nil
	m.indexMismatch = false
	m.indexMismatchReason = ""
	m.indexedEmbedSpec = ""
	m.lastErr = ""
	if m.cfg.Enabled {
		m.state = "empty"
	} else {
		m.state = "disabled"
	}
	m.mu.Unlock()

	if storePath != "" {
		if err := os.RemoveAll(storePath); err != nil {
			return storePath, fmt.Errorf("清理旧图谱目录失败: %w", err)
		}
	}
	m.counts.Invalidate()
	m.syncer.ResetIdle()
	return storePath, nil
}

// ClearStore deletes the active profile's RelateDB graph, vector indexes, analytics cache,
// and anchor caches completely.
func (m *Manager) ClearStore(ctx context.Context) error {
	if m == nil {
		return errors.New("知识图谱管理器未初始化")
	}
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	_, err := m.wipeStoreLocked()
	m.notifyLifecycle(ctx)
	return err
}

// StartSync launches an asynchronous, cancellable incremental (or full) KG & multimodal vector sync.
func (m *Manager) StartSync(ctx context.Context, fullRebuild bool) error {
	if m == nil {
		return errors.New("知识图谱管理器未初始化")
	}
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	m.mu.Lock()
	var persistAutoEnable *Config
	if !m.cfg.Enabled {
		m.cfg.Enabled = true
		cp := m.cfg
		persistAutoEnable = &cp
	}
	if m.storePath == "" {
		sub := m.profileHash
		if sub == "" {
			sub = "default"
		}
		m.storePath = filepath.Join(m.baseDir, "live", sub)
	}
	if !fullRebuild && m.indexMismatch {
		reason := m.indexMismatchReason
		m.mu.Unlock()
		if reason == "" {
			reason = "当前索引数据与新的模型设置不兼容，请先执行「清空数据」后重新构建"
		}
		return fmt.Errorf("%w: %s", ErrIndexMismatch, reason)
	}
	needStart := m.proc == nil || m.state != "ready"
	m.mu.Unlock()

	if persistAutoEnable != nil && m.persistConfig != nil {
		_ = m.persistConfig(*persistAutoEnable)
	}

	if fullRebuild {
		if _, err := m.wipeStoreLocked(); err != nil {
			m.notifyLifecycle(ctx)
			return err
		}
		needStart = true
	}

	if needStart {
		if err := m.startActiveStoreLocked(ctx, true); err != nil {
			m.notifyLifecycle(ctx)
			return err
		}
		m.notifyLifecycle(ctx)
	}

	client, emb, cfg, ds, docExt := m.snapshotRuntime()
	if client == nil {
		return errors.New("本地索引服务尚未就绪")
	}
	if ds == nil {
		return errors.New("数据源未就绪")
	}

	m.syncer.ClearPaused()
	return m.launchSync(client, emb, cfg, ds, docExt, fullRebuild, false)
}

func (m *Manager) launchSync(
	client graphQueryer,
	emb embedderPort,
	cfg Config,
	ds DataSource,
	docExtractor *docindex.Extractor,
	fullRebuild bool,
	isAuto bool,
) error {
	return m.syncer.Launch(syncRunDeps{
		client:           client,
		embedder:         emb,
		cfg:              cfg,
		ds:               ds,
		docExtractor:     docExtractor,
		fullRebuild:      fullRebuild,
		isAuto:           isAuto,
		invalidateCounts: m.counts.Invalidate,
		stopLocalRunner: func() {
			if m.localRunner != nil {
				m.localRunner.Stop()
			}
		},
		onDataChanged: func() {
			m.mu.Lock()
			c := m.cache
			m.mu.Unlock()
			if c != nil {
				c.Invalidate()
			}
			m.syncer.LaunchPrecompute(func(pctx context.Context, curYear string) {
				_, _ = m.Intelligence(pctx, curYear, "ego", false)
			})
		},
	})
}

func (m *Manager) snapshotRuntime() (graphQueryer, embedderPort, Config, DataSource, *docindex.Extractor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var client graphQueryer
	if m.proc != nil {
		client = m.proc.client
	}
	return client, m.embedder, m.cfg, m.ds, m.docExtractor
}

// CancelSync pauses an active background sync if running.
func (m *Manager) CancelSync() {
	if m == nil {
		return
	}
	m.syncer.Pause()
}

// CancelSyncAndWait cancels any running sync and waits for it to finish.
func (m *Manager) CancelSyncAndWait() {
	if m == nil {
		return
	}
	m.syncer.CancelAndWait(0)
}

func (m *Manager) resolveSelfUID(ctx context.Context, client graphQueryer, ds DataSource) string {
	if ds != nil {
		if uid := ds.SelfUID(); uid > 0 {
			return strconv.FormatInt(uid, 10)
		}
	}
	if wm, ok := readSyncWatermark(ctx, client); ok && wm.SelfUID != "" && wm.SelfUID != "0" {
		return wm.SelfUID
	}
	return ""
}

// Search executes unified 5-modality & inline-prefiltered hybrid WRRF search across Episodes, DocUnits, and Assets.
func (m *Manager) Search(ctx context.Context, req SearchReq) (SearchResult, error) {
	if m == nil {
		return SearchResult{}, errors.New("知识图谱未初始化")
	}
	client, emb, _, ds, _ := m.snapshotRuntime()
	if client == nil {
		return SearchResult{}, errKGNotReady
	}
	selfUID := m.resolveSelfUID(ctx, client, ds)
	return search(ctx, client, emb, ds, selfUID, req)
}

// FindExperts locates top domain experts for a free-text topic by concurrently fusing Episode, DocUnit, and Asset indexes.
func (m *Manager) FindExperts(ctx context.Context, topic, year string, limit int) (ExpertResp, error) {
	if m == nil {
		return ExpertResp{}, errors.New("知识图谱未初始化")
	}
	client, emb, _, ds, _ := m.snapshotRuntime()
	if client == nil {
		return ExpertResp{}, errors.New("请先启用并同步知识图谱")
	}
	selfUID := m.resolveSelfUID(ctx, client, ds)
	return findTopicExperts(ctx, client, emb, selfUID, topic, year, limit)
}

// QueryTopicDossier builds a real-time (<120ms) cross-modal dossier for any topic.
func (m *Manager) QueryTopicDossier(ctx context.Context, req TopicDossierReq) (TopicDossierResp, error) {
	if m == nil {
		return TopicDossierResp{}, errors.New("知识图谱未初始化")
	}
	client, emb, _, ds, _ := m.snapshotRuntime()
	if client == nil {
		return TopicDossierResp{}, errors.New("请先启用并同步知识图谱")
	}
	selfUID := m.resolveSelfUID(ctx, client, ds)
	return queryTopicDossier(ctx, client, emb, ds, selfUID, req)
}

// PersonCollab builds a real-time (<15ms DB) colleague relationship intelligence card.
func (m *Manager) PersonCollab(ctx context.Context, uid, year string) (PersonCollabResp, error) {
	if m == nil {
		return PersonCollabResp{}, errors.New("知识图谱未初始化")
	}
	client, _, _, ds, _ := m.snapshotRuntime()
	if client == nil {
		return PersonCollabResp{}, errors.New("请先启用并同步知识图谱")
	}
	selfUID := m.resolveSelfUID(ctx, client, ds)
	return computePersonCollabProfile(ctx, client, ds, selfUID, uid, year)
}

// GraphExplorer builds a bounded interactive entity/relationship graph for "协作生态" ("ego") or "存储模型" ("schema").
func (m *Manager) GraphExplorer(ctx context.Context, req GraphExplorerReq) (GraphExplorerResp, error) {
	if m == nil {
		return GraphExplorerResp{}, errors.New("知识图谱未初始化")
	}
	client, _, _, ds, _ := m.snapshotRuntime()
	if client == nil {
		return GraphExplorerResp{}, errors.New("请先启用并同步知识图谱")
	}
	selfUID := m.resolveSelfUID(ctx, client, ds)
	return buildGraphExplorer(ctx, client, ds, selfUID, req)
}

// GraphEdgeDetail queries the concrete shared conversations and dialogue episodes behind a graph edge.
func (m *Manager) GraphEdgeDetail(ctx context.Context, req GraphEdgeDetailReq) (GraphEdgeDetailResp, error) {
	if m == nil {
		return GraphEdgeDetailResp{}, errors.New("知识图谱未初始化")
	}
	client, _, _, ds, _ := m.snapshotRuntime()
	if client == nil {
		return GraphEdgeDetailResp{}, errors.New("请先启用并同步知识图谱")
	}
	return buildGraphEdgeDetail(ctx, client, ds, req)
}

// Intelligence returns the unified v2 analytics payload, backed by sync-versioned caching.
func (m *Manager) Intelligence(ctx context.Context, year, scope string, forceRefresh bool) (IntelligenceResp, error) {
	t0 := time.Now()
	year = strings.TrimSpace(year)
	if m == nil {
		return IntelligenceResp{}, nil
	}
	client, emb, cfg, ds, _ := m.snapshotRuntime()
	if client == nil {
		return IntelligenceResp{Ready: false, Year: year, Scope: scope}, nil
	}
	selfUID := m.resolveSelfUID(ctx, client, ds)
	normScope := normalizeScope(scope, selfUID)
	lastLID, lastSyncUnix := m.syncer.Watermark()

	m.mu.Lock()
	cache := m.cache
	m.mu.Unlock()

	if !forceRefresh && cache != nil && lastSyncUnix > 0 {
		if cached, ok := cache.Get(lastLID, lastSyncUnix, year, normScope, ds); ok {
			return cached, nil
		}
	}

	corpus, err := loadCleanEpisodes(ctx, client, selfUID, year, normScope)
	if err != nil {
		return IntelligenceResp{}, err
	}

	resp := IntelligenceResp{
		Year:               year,
		Scope:              normScope,
		AvailableYears:     corpus.AvailableYears,
		SelfUID:            selfUID,
		TotalEpisodes:      corpus.TotalMatched,
		AnalyzedEpisodes:   len(corpus.Episodes),
		NoiseFilteredCount: corpus.NoiseFilteredCount,
		Months:             []string{},
		Topics:             []TopicDossier{},
		Drifts:             []MonthlyDrift{},
		Archetypes:         []ArchetypeScore{},
		ArchetypeMonthly:   []ArchetypeMonthPoint{},
		Assets: AssetIntelligence{
			VisualTaxonomy:   []VisualCategoryBucket{},
			DocResonances:    []DocResonanceItem{},
			SemanticLineages: []SemanticLineage{},
			Cascades:         []AssetPropagationChain{},
			Broadcasts:       []AssetPropagationChain{},
		},
		SNA: OrgSNA{
			SelfUID:       selfUID,
			Collaborators: []EgoCollaborator{},
			Brokers:       []StructuralBroker{},
			DeptMatrix:    []DeptCollabRow{},
			Network:       CollabNetwork{Nodes: []CollabGraphNode{}, Edges: []CollabGraphEdge{}},
		},
	}

	if len(corpus.Episodes) > 0 && corpus.Dim > 0 {
		resp.Ready = true
		preprocessEpisodeVectors(corpus.Episodes, corpus.Dim)
	}

	var (
		wg         sync.WaitGroup
		months     []string
		topics     []TopicDossier
		topicMetas []discoveredCluster
		drifts     []MonthlyDrift

		archOK      bool
		archNote    string
		archScores  []ArchetypeScore
		archYearly  []ArchetypeYearPoint
		archMonthly []ArchetypeMonthPoint

		visOK         bool
		visNote       string
		visTotal      int
		visClassified int
		visBuckets    []VisualCategoryBucket

		lineages   []SemanticLineage
		resSummary ResonanceSummary
		resonances []DocResonanceItem

		cascades   []AssetPropagationChain
		broadcasts []AssetPropagationChain
		orgSNA     OrgSNA
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		if len(corpus.Episodes) == 0 || corpus.Dim == 0 {
			return
		}
		months, topics, topicMetas, drifts = discoverTopicEvolution(corpus.Episodes, corpus.Dim, corpus.KnownNames, corpus.KnownDepts...)
		attachDossierAssets(ctx, client, ds, corpus.Episodes, topics, topicMetas, corpus.EgoConvs, selfUID, year, normScope)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		if len(corpus.Episodes) == 0 || corpus.Dim == 0 {
			return
		}
		mSet := make(map[string]struct{})
		for _, e := range corpus.Episodes {
			if e.YM != "" {
				mSet[e.YM] = struct{}{}
			}
		}
		localMonths := make([]string, 0, len(mSet))
		for ym := range mSet {
			localMonths = append(localMonths, ym)
		}
		sort.Strings(localMonths)

		anchors, aerr := m.resolveArchetypeAnchors(ctx, emb, cfg)
		if aerr == nil && len(anchors) > 0 {
			archOK = true
			archScores, archYearly, archMonthly = scoreEnterpriseArchetypes(corpus.Episodes, localMonths, anchors)
		} else {
			archNote = "智能模型当前未运行，工作重心分布暂未生成"
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		visOK, visNote, visTotal, visClassified, visBuckets = computeVisualTaxonomy(
			ctx, client, ds, corpus.EgoConvs, year, normScope,
			func(rctx context.Context) (map[string][]float64, error) {
				return m.resolveVisualAnchors(rctx, emb, cfg)
			},
		)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		lineages, resSummary, resonances = computeDocLineageAndResonance(ctx, client, ds, corpus.Episodes, corpus.EgoConvs, year, normScope)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		cascades, broadcasts = computeAssetPropagations(ctx, client, selfUID, year)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		orgSNA = computeOrgSNA(ctx, client, selfUID, year, normScope)
	}()

	wg.Wait()

	resp.Months = months
	resp.Topics = topics
	resp.Drifts = drifts
	resp.ArchetypesAvailable = archOK
	resp.ArchetypesNote = archNote
	resp.Archetypes = archScores
	resp.ArchetypeYearly = archYearly
	resp.ArchetypeMonthly = archMonthly
	resp.Assets = AssetIntelligence{
		VisualAvailable:  visOK,
		VisualNote:       visNote,
		TotalImages:      visTotal,
		ClassifiedImages: visClassified,
		VisualTaxonomy:   visBuckets,
		ResonanceSummary: resSummary,
		DocResonances:    resonances,
		SemanticLineages: lineages,
		Cascades:         cascades,
		Broadcasts:       broadcasts,
	}
	resp.SNA = orgSNA
	resp.SelfName = orgSNA.SelfName
	resp.SelfL2Dept = orgSNA.SelfL2Dept
	if !resp.Ready && (len(lineages) > 0 || len(cascades) > 0 || len(orgSNA.Collaborators) > 0 || visTotal > 0) {
		resp.Ready = true
	}
	resp.GeneratedAt = FormatUnixBeijing(time.Now().Unix())
	resp.ElapsedMs = time.Since(t0).Milliseconds()

	archComplete := len(corpus.Episodes) == 0 || corpus.Dim == 0 || archOK
	visComplete := visTotal == 0 || visOK
	if cache != nil && lastSyncUnix > 0 && resp.Ready && ctx.Err() == nil && archComplete && visComplete {
		cache.Put(lastLID, lastSyncUnix, year, normScope, resp)
	}
	return resp, nil
}

func (m *Manager) storePathSnapshot() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.storePath
}

// InvalidateProbeCache clears the cached embedding reachability result.
func (m *Manager) InvalidateProbeCache() {
	if m == nil {
		return
	}
	m.probeMu.Lock()
	m.probeAt = time.Time{}
	m.probeMu.Unlock()
}

// ProbeEmbeddingFast checks embedding service reachability with a short bounded timeout (<=1.8s).
func (m *Manager) ProbeEmbeddingFast(ctx context.Context) (kgState string, embeddingOnline bool) {
	if m == nil {
		return "disabled", false
	}
	m.mu.Lock()
	state := m.state
	emb := m.embedder
	endpoint := m.cfg.Endpoint
	if m.cfg.EmbedMode == EmbedModeLocal {
		endpoint = "local://" + m.cfg.LocalModelDir
	}
	m.mu.Unlock()
	if state != "ready" || emb == nil {
		return state, false
	}
	m.probeMu.Lock()
	if !m.probeAt.IsZero() && m.probeEndpoint == endpoint && time.Since(m.probeAt) < 20*time.Second {
		cached := m.probeOnline
		m.probeMu.Unlock()
		return state, cached
	}
	m.probeMu.Unlock()

	pctx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
	defer cancel()
	pr := emb.Probe(pctx)

	m.probeMu.Lock()
	m.probeAt = time.Now()
	m.probeOnline = pr.Healthy
	m.probeEndpoint = endpoint
	m.probeMu.Unlock()
	return state, pr.Healthy
}

func (m *Manager) resolveArchetypeAnchors(ctx context.Context, emb embedderPort, cfg Config) (map[string][]float64, error) {
	names := make([]string, len(enterpriseArchetypes))
	prompts := make([]string, len(enterpriseArchetypes))
	for i, spec := range enterpriseArchetypes {
		names[i] = spec.Key
		prompts[i] = spec.Prompt
	}
	return m.anchors.Resolve(ctx, m.storePathSnapshot(), "arch", cfg, names, prompts, emb)
}

func (m *Manager) resolveVisualAnchors(ctx context.Context, emb embedderPort, cfg Config) (map[string][]float64, error) {
	names := make([]string, len(visualTaxonomySpecs))
	prompts := make([]string, len(visualTaxonomySpecs))
	for i, spec := range visualTaxonomySpecs {
		names[i] = spec.Key
		prompts[i] = spec.Prompt
	}
	return m.anchors.Resolve(ctx, m.storePathSnapshot(), "vis", cfg, names, prompts, emb)
}

func (m *Manager) localInstallSnapshot() LocalAIInstallProgress {
	m.localInstallMu.Lock()
	defer m.localInstallMu.Unlock()
	return m.localInstall
}

func (m *Manager) emitLocalInstall(p LocalAIInstallProgress) {
	m.localInstallMu.Lock()
	m.localInstall = p
	cb := m.onLocalInstall
	m.localInstallMu.Unlock()
	if cb != nil {
		cb(p)
	}
}

// StartLocalAIInstall downloads the pinned llama-server runtime and WeMM-Embedding-Omni-0.9B-GGUF weights.
func (m *Manager) StartLocalAIInstall(_ context.Context) error {
	if m == nil {
		return errors.New("知识图谱未初始化")
	}
	m.localInstallMu.Lock()
	if m.localInstall.Running {
		m.localInstallMu.Unlock()
		return errors.New("本地模型正在下载中，请稍候")
	}
	dlCtx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})
	m.localInstallCancel = cancel
	m.localInstallDone = doneCh
	initProg := LocalAIInstallProgress{
		Running:    true,
		Stage:      "runtime",
		StageLabel: "正在准备下载本地模型与运行组件",
		Percent:    1,
	}
	m.localInstall = initProg
	cb := m.onLocalInstall
	m.localInstallMu.Unlock()
	if cb != nil {
		cb(initProg)
	}

	m.mu.Lock()
	customDir := m.cfg.LocalModelDir
	localRoot := platform.LocalAIDir()
	if m.localRunner != nil && m.localRunner.localRoot != "" {
		localRoot = m.localRunner.localRoot
	}
	m.mu.Unlock()

	clearHandle := func() {
		m.localInstallMu.Lock()
		if m.localInstallDone == doneCh {
			m.localInstallCancel = nil
		}
		m.localInstallMu.Unlock()
	}

	go func() {
		defer func() {
			clearHandle()
			cancel()
			close(doneCh)
		}()
		err := installLocalAI(dlCtx, localRoot, customDir, func(p LocalAIInstallProgress) {
			if !p.Running {
				clearHandle()
			}
			m.emitLocalInstall(p)
		})
		if err != nil {
			stage := "error"
			label := "下载失败"
			if errors.Is(err, context.Canceled) {
				stage = "canceled"
				label = "已暂停下载（保留断点续传进度）"
			}
			clearHandle()
			m.emitLocalInstall(LocalAIInstallProgress{
				Running:    false,
				Stage:      stage,
				StageLabel: label,
				Error:      err.Error(),
			})
			return
		}
		m.InvalidateProbeCache()
	}()
	return nil
}

// CancelLocalAIInstall cancels an in-progress local AI download while preserving `.wememo.part` files.
func (m *Manager) CancelLocalAIInstall() error {
	if m == nil {
		return nil
	}
	m.localInstallMu.Lock()
	cancel := m.localInstallCancel
	m.localInstallMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (m *Manager) cancelLocalAIInstallAndWait() {
	if m == nil {
		return
	}
	m.localInstallMu.Lock()
	cancel := m.localInstallCancel
	doneCh := m.localInstallDone
	m.localInstallMu.Unlock()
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

// ClearLocalAI stops the managed llama-server, removes private runtime if unused, and optionally deletes weights.
func (m *Manager) ClearLocalAI(deleteModel bool) error {
	if m == nil {
		return nil
	}
	m.cancelLocalAIInstallAndWait()
	m.CancelSyncAndWait()
	if m.localRunner != nil {
		m.localRunner.Stop()
	}
	m.mu.Lock()
	customDir := m.cfg.LocalModelDir
	localRoot := platform.LocalAIDir()
	if m.localRunner != nil && m.localRunner.localRoot != "" {
		localRoot = m.localRunner.localRoot
	}
	m.mu.Unlock()

	if err := DeleteLocalAI(localRoot, customDir, deleteModel); err != nil {
		return err
	}
	m.emitLocalInstall(LocalAIInstallProgress{Stage: "idle", StageLabel: "未开始下载"})
	m.InvalidateProbeCache()
	return nil
}

func dirOrFileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	if !st.IsDir() {
		return st.Size()
	}
	var total int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
