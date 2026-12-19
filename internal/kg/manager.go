package kg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"wememo/internal/docindex"
	"wememo/internal/platform"
)

// Manager owns the RelateDB child process lifecycle, WeMM-Embedding-Omni-3B client,
// incremental sync worker, read-only MCP follower, and thread-safe query facade.
type Manager struct {
	lifeMu sync.Mutex // serializes OpenLive / Configure / Close transitions
	mu     sync.Mutex // guards state fields and active process pointers

	baseDir        string
	ds             DataSource
	persistConfig  func(Config) error
	onProgress     func(SyncProgress)
	onLocalInstall func(LocalAIInstallProgress)
	cfg            Config
	relateBin   string
	relateVer   string
	anydocBin   string
	anydocVer   string
	pdfRenderer docindex.PDFRenderer
	profileHash         string
	storePath           string
	indexMismatch       bool
	indexMismatchReason string
	indexedEmbedSpec    string
	state               string // "disabled" | "starting" | "ready" | "error"
	lastErr     string
	mcpErr      string

	proc        *serveProcess
	mcpProc     *serveProcess // private ephemeral --read-only[=live] --safe follower with RELATE_AUTH
	mcpGate     *mcpProxy     // hardened loopback proxy enforcing Host, no-Origin, and Bearer token
	embedder    embedderPort
	localRunner *localEmbedRunner
	cache       *analyticsCache

	localInstallMu     sync.Mutex
	localInstall       LocalAIInstallProgress
	localInstallCancel context.CancelFunc

	anchorMu     sync.Mutex
	anchorKey    string
	anchorVecs   map[string][]float64
	visAnchorKey string
	visAnchors   map[string][]float64

	probeMu       sync.Mutex
	probeAt       time.Time
	probeOnline   bool
	probeEndpoint string

	countsMu        sync.Mutex
	countsGen       uint64
	countsValidGen  uint64
	countsWhileSync bool
	countsStore     string
	countsCached    Counts
	yearsCached     []string
	countsCachedAt  time.Time

	syncMu     sync.Mutex
	syncState  SyncProgress
	syncCancel context.CancelFunc
	syncDone   chan struct{}
	userPaused bool

	precomputeMu     sync.Mutex
	precomputeCancel context.CancelFunc
	precomputeDone   chan struct{}

	disableAutoSync  bool
	autoInitialDelay time.Duration
	autoIntervalTest time.Duration
	autoCancel       context.CancelFunc
	autoDone         chan struct{}
	nextAutoSyncAt   time.Time
}

// ManagerOptions configures a Manager instance.
type ManagerOptions struct {
	BaseDir                  string
	DataSource               DataSource
	InitialConfig            Config
	PersistConfig            func(Config) error
	OnSyncProgress           func(SyncProgress)
	OnLocalInstallProgress   func(LocalAIInstallProgress)
	DisableAutoSync          bool
	AutoSyncInitialDelay     time.Duration
	AutoSyncIntervalOverride time.Duration
}

const defaultAutoSyncInitialDelay = 60 * time.Second

// NewManager creates a dormant KG Manager (0 MiB RAM until enabled).
func NewManager(opts ManagerOptions) *Manager {
	baseDir := strings.TrimSpace(opts.BaseDir)
	if baseDir == "" {
		baseDir = platform.KGDataDir()
	}
	cfg := platform.NormalizeKGConfig(opts.InitialConfig)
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
	anydocBin := docindex.ResolveAnydocBinary()
	anydocVer := ""
	if anydocBin != "" {
		anydocVer = docindex.ProbeAnydocVersion(context.Background(), anydocBin)
	}
	pdfRend := docindex.DetectPDFRenderer()
	m := &Manager{
		baseDir:          baseDir,
		ds:               opts.DataSource,
		persistConfig:    opts.PersistConfig,
		onProgress:       opts.OnSyncProgress,
		onLocalInstall:   opts.OnLocalInstallProgress,
		cfg:              cfg,
		relateBin:        bin,
		relateVer:        ver,
		anydocBin:        anydocBin,
		anydocVer:        anydocVer,
		pdfRenderer:      pdfRend,
		state:            "disabled",
		localRunner:      newLocalEmbedRunner(platform.LocalAIDir(), cfg.LocalModelDir),
		syncState:        SyncProgress{Stage: "idle", StageLabel: "未开始同步"},
		localInstall:     LocalAIInstallProgress{Stage: "idle", StageLabel: "未开始下载"},
		disableAutoSync:  opts.DisableAutoSync,
		autoInitialDelay: opts.AutoSyncInitialDelay,
		autoIntervalTest: opts.AutoSyncIntervalOverride,
	}
	m.embedder = m.buildEmbedClient(cfg)
	return m
}

func (m *Manager) buildEmbedClient(cfg Config) embedderPort {
	if cfg.EmbedMode == platform.KGEmbedModeLocal && m.localRunner != nil {
		m.localRunner.SetCustomModelDir(cfg.LocalModelDir)
		return newLocalLlamaEmbedder(m.localRunner, cfg.Dimensions, m.localInstallSnapshot)
	}
	return newCloudEmbedder(cfg)
}

// OpenLive attaches the KG Manager to a live WeCom profile. If cfg.Enabled is false, it stays dormant (0 MiB RAM).
func (m *Manager) OpenLive(ctx context.Context, profileHash string) error {
	if m == nil {
		return nil
	}
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	m.stopAutoSyncLoop()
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
		m.mcpErr = ""
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	return m.startActiveStoreLocked(ctx, true)
}

func (m *Manager) normalizeAndPersistConfig(cfg Config) (Config, error) {
	norm := platform.NormalizeKGConfig(cfg)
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

	m.stopAutoSyncLoop()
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
		m.mcpErr = ""
		m.mu.Unlock()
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
			m.mcpErr = ""
			m.mu.Unlock()
			return nil
		}
	}

	return m.startActiveStoreLocked(ctx, true)
}

// SaveConfig persists and applies updated KG settings, probing the active embedding runtime
// and tolerating ErrIndexMismatch (which is surfaced via Status.IndexMismatch for UI rebuild prompts).
func (m *Manager) SaveConfig(ctx context.Context, cfg Config) (Status, error) {
	if m == nil {
		norm := platform.NormalizeKGConfig(cfg)
		return Status{State: "disabled", Config: norm}, errors.New("知识图谱管理器未初始化")
	}
	if err := m.Configure(ctx, cfg); err != nil && !errors.Is(err, ErrIndexMismatch) {
		return m.Status(ctx, false), err
	}
	return m.Status(ctx, true), nil
}

// RotateMCPToken mints a fresh 256-bit persistent MCP Bearer token, saves it via PersistConfig,
// and reloads the read-only MCP gateway.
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
	next.EmbedMode = platform.KGEmbedModeLocal
	next.LocalModelDir = strings.TrimSpace(dir)
	next.Enabled = true
	if next.Dimensions <= 0 || next.Dimensions > 1024 {
		next.Dimensions = platform.DefaultKGDimensions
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
	m.mcpErr = ""
	m.mu.Unlock()

	opts := serveOptions{
		BinPath:    bin,
		DBPath:     storePath,
		EnableHTTP: true,
		EnableMCP:  false,
	}

	sp, err := startServeProcess(ctx, opts)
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
		if qr, qerr := sp.client.Query(ctx, "MATCH (m:SyncMeta {key:'watermark'}) RETURN CASE WHEN COALESCE(m.last_lid_str, '') <> '' THEN m.last_lid_str WHEN m.last_lid IS NOT NULL THEN toString(m.last_lid) ELSE '0' END AS lid, m.last_sync_unix AS ts, COALESCE(m.user_paused, false) AS paused", nil); qerr == nil && len(qr.Rows) > 0 {
			lid := asInt64(qr.Rows[0]["lid"])
			ts := asInt64(qr.Rows[0]["ts"])
			paused := asBool(qr.Rows[0]["paused"])
			m.syncMu.Lock()
			m.syncState.LastSyncedID = lid
			m.syncState.LastSyncUnix = ts
			m.syncState.LastSyncText = FormatUnixBeijing(ts)
			m.userPaused = paused
			if paused {
				m.syncState.Stage = "paused"
				m.syncState.StageLabel = "已暂停"
				m.syncState.Detail = "上次任务已暂停，点击继续即可从断点恢复"
			}
			m.syncMu.Unlock()
		}
	}

	// Dedicated private read-only MCP process (with private RELATE_AUTH) fronted by a hardened
	// Go loopback proxy (Host check + Origin rejection + 256-bit Bearer token).
	var mcpFollower *serveProcess
	var gate *mcpProxy
	var mcpErrText string
	if cfg.EnableMCP {
		f, ferr := startServeProcess(ctx, serveOptions{
			BinPath:    bin,
			DBPath:     storePath,
			FollowLive: true,
			EnableHTTP: false,
			EnableMCP:  true,
			MCPPort:    0, // always bind private ephemeral port behind mcpProxy
		})
		if ferr != nil {
			mcpErrText = fmt.Sprintf("只读 MCP 服务启动失败: %v", ferr)
		} else {
			p, perr := startMCPProxy(cfg.MCPPort, cfg.MCPToken, f.mcpURL, f.user, f.pass, mcpGatewayHooks{
				Search:            m.Search,
				FindExperts:       m.FindExperts,
				QueryTopicDossier: m.QueryTopicDossier,
				PersonCollab:      m.PersonCollab,
				Intelligence:      m.Intelligence,
			})
			if perr != nil {
				f.Stop(false)
				mcpErrText = fmt.Sprintf("只读 MCP 代理端口绑定失败: %v", perr)
			} else {
				mcpFollower = f
				gate = p
			}
		}
	}

	m.stopProcs(false)
	m.mu.Lock()
	m.proc = sp
	m.mcpProc = mcpFollower
	m.mcpGate = gate
	m.mcpErr = mcpErrText
	m.cache = newAnalyticsCache(storePath)
	m.state = "ready"
	m.indexMismatch = smeta.Mismatch
	m.indexMismatchReason = smeta.MismatchReason
	m.indexedEmbedSpec = smeta.IndexedSpec
	m.lastErr = ""
	shouldAutoSync := allowAutoSync && !m.disableAutoSync && m.cfg.Enabled && m.cfg.AutoSyncMinutes > 0 && !smeta.Mismatch
	m.mu.Unlock()
	m.invalidateCountsCache()
	if sp != nil && sp.client != nil && storePath != "" {
		go func(cl *relateClient, spath string) {
			wctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = m.getOrQueryCounts(wctx, cl, spath, false)
		}(sp.client, storePath)
	}
	if shouldAutoSync {
		m.startAutoSyncLoop()
	}
	return nil
}

func (m *Manager) stopAutoSyncLoop() {
	m.mu.Lock()
	cancel := m.autoCancel
	done := m.autoDone
	m.autoCancel = nil
	m.autoDone = nil
	m.nextAutoSyncAt = time.Time{}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (m *Manager) startAutoSyncLoop() {
	m.stopAutoSyncLoop()

	m.mu.Lock()
	if m.disableAutoSync || !m.cfg.Enabled || m.cfg.AutoSyncMinutes <= 0 {
		m.mu.Unlock()
		return
	}
	interval := time.Duration(m.cfg.AutoSyncMinutes) * time.Minute
	if m.autoIntervalTest > 0 {
		interval = m.autoIntervalTest
	}
	initialDelay := m.autoInitialDelay
	if initialDelay <= 0 {
		initialDelay = defaultAutoSyncInitialDelay
	}
	if initialDelay > interval {
		initialDelay = interval
	}
	autoCtx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})
	m.autoCancel = cancel
	m.autoDone = doneCh
	m.nextAutoSyncAt = time.Now().Add(initialDelay)
	m.mu.Unlock()

	go func() {
		defer close(doneCh)
		firstTimer := time.NewTimer(initialDelay)
		defer firstTimer.Stop()
		select {
		case <-autoCtx.Done():
			return
		case <-firstTimer.C:
		}

		m.tryAutoSync()
		m.mu.Lock()
		m.nextAutoSyncAt = time.Now().Add(interval)
		m.mu.Unlock()

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-autoCtx.Done():
				return
			case <-ticker.C:
				m.tryAutoSync()
				m.mu.Lock()
				m.nextAutoSyncAt = time.Now().Add(interval)
				m.mu.Unlock()
			}
		}
	}()
}

func (m *Manager) tryAutoSync() {
	m.mu.Lock()
	ready := m.state == "ready" && m.cfg.Enabled && m.cfg.AutoSyncMinutes > 0 && !m.indexMismatch
	m.mu.Unlock()
	if !ready {
		return
	}
	m.syncMu.Lock()
	paused := m.userPaused
	m.syncMu.Unlock()
	if paused {
		return
	}
	client, emb, cfg, ds, docOpts := m.snapshotRuntime()
	if client == nil || ds == nil {
		return
	}
	_ = m.launchSync(client, emb, cfg, ds, docOpts, false, true)
}

// stopProcs detaches the MCP gateway and RelateDB child processes under m.mu, then stops them
// outside m.mu so active MCP HTTP handlers calling m.Search()/m.FindExperts() never deadlock.
func (m *Manager) stopProcs(checkpoint bool) {
	m.cancelPrecomputeAndWait()
	m.invalidateCountsCache()
	m.mu.Lock()
	gate := m.mcpGate
	mcpProc := m.mcpProc
	proc := m.proc
	m.mcpGate = nil
	m.mcpProc = nil
	m.proc = nil
	m.mu.Unlock()

	if gate != nil {
		gate.Close()
	}
	if mcpProc != nil {
		mcpProc.Stop(false)
	}
	if proc != nil {
		proc.Stop(checkpoint)
	}
	if m.localRunner != nil {
		m.localRunner.Stop()
	}
}

// Close cancels any active sync, checkpoints the live store, and terminates child processes cleanly.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	_ = m.CancelLocalAIInstall()
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	m.stopAutoSyncLoop()
	m.CancelSyncAndWait()
	m.stopProcs(true)
	m.mu.Lock()
	m.state = "disabled"
	m.mcpErr = ""
	m.mu.Unlock()
}

// Status returns the current runtime status, live entity counts, and endpoint health probe.
func (m *Manager) Status(ctx context.Context, probeEndpoint bool) Status {
	if m == nil {
		return Status{State: "disabled", Config: DefaultConfig()}
	}
	m.ensureRelateBinary(ctx)
	m.mu.Lock()
	st := Status{
		State:           m.state,
		Config:          m.cfg,
		RelateBin:       m.relateBin,
		RelateAvailable: m.relateBin != "",
		RelateVersion:   m.relateVer,
		AnydocAvailable: m.anydocBin != "",
		AnydocVersion:   m.anydocVer,
		PDFRenderer:     m.pdfRenderer.Kind,
		StorePath:       m.storePath,
		MCPReadOnly:         true,
		MCPError:            m.mcpErr,
		IndexMismatch:       m.indexMismatch,
		IndexMismatchReason: m.indexMismatchReason,
		IndexedEmbedSpec:    m.indexedEmbedSpec,
		LastError:           m.lastErr,
	}
	if !m.nextAutoSyncAt.IsZero() && m.cfg.Enabled && m.cfg.AutoSyncMinutes > 0 {
		st.NextAutoSyncText = FormatUnixBeijing(m.nextAutoSyncAt.Unix())
	}
	if m.mcpGate != nil {
		st.MCPURL = m.mcpGate.url
		st.MCPToken = m.mcpGate.token
	} else if m.cfg.MCPToken != "" {
		st.MCPToken = m.cfg.MCPToken
	}
	var client *relateClient
	if m.proc != nil {
		client = m.proc.client
	}
	emb := m.embedder
	m.mu.Unlock()

	m.syncMu.Lock()
	st.Sync = m.syncState
	m.syncMu.Unlock()

	if m.localRunner != nil {
		loc := m.localRunner.Status(m.localInstallSnapshot())
		st.LocalAI = &loc
	}

	if client != nil && st.State == "ready" {
		st.Counts, st.AvailableYears = m.getOrQueryCounts(ctx, client, st.StorePath, st.Sync.Running)
	} else if st.StorePath != "" {
		st.Counts.StoreBytes = dirOrFileSize(st.StorePath)
	}

	if probeEndpoint && emb != nil {
		pr := emb.ProbeWithAuthCheck(ctx)
		st.EndpointHealthy = pr.Healthy
		st.EndpointModel = pr.ModelName
		st.EndpointLatency = pr.LatencyMs
		st.EndpointError = pr.Error
	} else if emb != nil && st.Config.EmbedMode == platform.KGEmbedModeLocal {
		pr := emb.Probe(ctx)
		st.EndpointHealthy = pr.Healthy
		st.EndpointModel = pr.ModelName
		st.EndpointLatency = pr.LatencyMs
		st.EndpointError = pr.Error
	}

	return st
}

func (m *Manager) invalidateCountsCache() {
	if m == nil {
		return
	}
	m.countsMu.Lock()
	m.countsGen++
	m.countsValidGen = 0
	m.countsMu.Unlock()
}

func (m *Manager) hasActiveSync() bool {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	return m.syncDone != nil || m.syncState.Running
}

func (m *Manager) getOrQueryCounts(ctx context.Context, client *relateClient, storePath string, syncRunning bool) (Counts, []string) {
	syncActive := syncRunning || m.hasActiveSync()
	m.countsMu.Lock()
	if m.countsGen == 0 {
		m.countsGen = 1
	}
	gen := m.countsGen
	if m.countsValidGen == gen && m.countsStore == storePath {
		if !syncActive && !m.countsWhileSync {
			c := m.countsCached
			yrs := slices.Clone(m.yearsCached)
			m.countsMu.Unlock()
			return c, yrs
		}
		if syncActive && m.countsWhileSync && time.Since(m.countsCachedAt) < 1200*time.Millisecond {
			c := m.countsCached
			yrs := slices.Clone(m.yearsCached)
			m.countsMu.Unlock()
			return c, yrs
		}
	}
	m.countsMu.Unlock()

	storeBytes := dirOrFileSize(storePath)
	qctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	counts, ok1 := m.queryCounts(qctx, client, storeBytes)
	years, ok2 := m.queryAvailableYears(qctx, client)
	qErr := qctx.Err()
	cancel()

	if ok1 && ok2 && qErr == nil {
		nowActive := syncRunning || m.hasActiveSync()
		m.countsMu.Lock()
		if m.countsGen == gen {
			m.countsValidGen = gen
			m.countsWhileSync = nowActive
			m.countsStore = storePath
			m.countsCached = counts
			m.yearsCached = slices.Clone(years)
			m.countsCachedAt = time.Now()
		}
		m.countsMu.Unlock()
	}
	return counts, years
}

func (m *Manager) queryCounts(ctx context.Context, client *relateClient, storeBytes int64) (Counts, bool) {
	c := Counts{StoreBytes: storeBytes}
	qr1, err1 := client.Query(ctx, `
		CALL db.stats.retrieve('GRAPH COUNTS') YIELD data
		RETURN data
	`, nil)
	if err1 == nil && qr1 != nil && len(qr1.Rows) > 0 {
		if data, ok := qr1.Rows[0]["data"].(map[string]any); ok {
			if nodes, ok := data["nodes"].([]any); ok {
				for _, item := range nodes {
					mp, ok := item.(map[string]any)
					if !ok {
						continue
					}
					cnt := asInt(mp["count"])
					switch asString(mp["label"]) {
					case "Person":
						c.Persons = cnt
					case "Department":
						c.Departments = cnt
					case "Conversation":
						c.Conversations = cnt
					case "Episode":
						c.Episodes = cnt
					case "Asset":
						c.Assets = cnt
					}
				}
			}
			if rels, ok := data["relationships"].([]any); ok {
				for _, item := range rels {
					mp, ok := item.(map[string]any)
					if !ok {
						continue
					}
					if asString(mp["relationshipType"]) == "" {
						c.Edges = asInt(mp["count"])
					}
				}
			}
		}
	}
	qr2, err2 := client.Query(ctx, `
		OPTIONAL MATCH (e:Episode)
		WITH sum(CASE WHEN e.embedding IS NOT NULL THEN 1 ELSE 0 END) AS ep_emb,
		     sum(CASE WHEN e.embedding IS NULL AND COALESCE(e.embed_skip, false) = false AND COALESCE(e.snippet, '') <> '' THEN 1 ELSE 0 END) AS ep_pend
		OPTIONAL MATCH (a:Asset) WHERE a.embedding IS NOT NULL
		WITH ep_emb, ep_pend,
		     sum(CASE WHEN a.modality = 'image' THEN 1 ELSE 0 END) AS img_emb,
		     sum(CASE WHEN a.modality = 'audio' THEN 1 ELSE 0 END) AS aud_emb,
		     sum(CASE WHEN a.modality = 'video' THEN 1 ELSE 0 END) AS vid_emb
		OPTIONAL MATCH (u:DocUnit) WHERE u.embedding IS NOT NULL
		RETURN ep_emb, ep_pend, img_emb, aud_emb, vid_emb,
		       count(u) AS doc_units,
		       sum(CASE WHEN u.unit_kind = 'text' THEN 1 ELSE 0 END) AS doc_txt,
		       sum(CASE WHEN u.unit_kind = 'visual_page' THEN 1 ELSE 0 END) AS doc_vpage,
		       sum(CASE WHEN u.unit_kind = 'embedded_image' THEN 1 ELSE 0 END) AS doc_eimg
	`, nil)
	if err2 == nil && qr2 != nil && len(qr2.Rows) > 0 {
		r := qr2.Rows[0]
		c.EmbeddedEpisodes = asInt(r["ep_emb"])
		c.PendingEpisodes = asInt(r["ep_pend"])
		c.EmbeddedImages = asInt(r["img_emb"])
		c.EmbeddedAudios = asInt(r["aud_emb"])
		c.EmbeddedVideos = asInt(r["vid_emb"])
		c.DocUnits = asInt(r["doc_units"])
		c.DocTextChunks = asInt(r["doc_txt"])
		c.DocVisualPages = asInt(r["doc_vpage"])
		c.DocEmbeddedImages = asInt(r["doc_eimg"])
	}
	return c, err1 == nil && err2 == nil
}

func (m *Manager) queryAvailableYears(ctx context.Context, client *relateClient) ([]string, bool) {
	qr, err := client.Query(ctx, `
		MATCH (e:Episode)
		WHERE COALESCE(e.ym, '') <> ''
		RETURN DISTINCT substring(e.ym, 0, 4) AS yr
		ORDER BY yr DESC
	`, nil)
	if err != nil || qr == nil {
		return nil, false
	}
	years := make([]string, 0, len(qr.Rows))
	for _, r := range qr.Rows {
		if yr := strings.TrimSpace(asString(r["yr"])); len(yr) == 4 {
			years = append(years, yr)
		}
	}
	return years, true
}

// wipeStoreLocked stops all background loops/processes, clears all in-memory & on-disk graph,
// vector, analytics, and anchor caches for the active profile, and deletes storePath completely.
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

	m.stopAutoSyncLoop()
	m.CancelSyncAndWait()
	m.stopProcs(false)

	m.anchorMu.Lock()
	m.anchorKey = ""
	m.anchorVecs = nil
	m.visAnchorKey = ""
	m.visAnchors = nil
	m.anchorMu.Unlock()

	m.mu.Lock()
	m.cache = nil
	m.indexMismatch = false
	m.indexMismatchReason = ""
	m.indexedEmbedSpec = ""
	m.lastErr = ""
	m.mcpErr = ""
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
	m.invalidateCountsCache()

	m.syncMu.Lock()
	m.userPaused = false
	m.syncState = SyncProgress{Stage: "idle"}
	m.syncMu.Unlock()
	m.emitSync(SyncProgress{Stage: "idle"})
	return storePath, nil
}

// ClearStore deletes the active profile's RelateDB graph, HNSW vector indexes, analytics cache,
// and anchor caches completely (0 B on disk, no RelateDB process running). A fresh store is
// created on demand when the user next starts a sync or full rebuild.
func (m *Manager) ClearStore(ctx context.Context) error {
	if m == nil {
		return errors.New("知识图谱管理器未初始化")
	}
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	_, err := m.wipeStoreLocked()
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
			return err
		}
		needStart = true
	}

	if needStart {
		if err := m.startActiveStoreLocked(ctx, true); err != nil {
			return err
		}
	}

	client, emb, cfg, ds, docOpts := m.snapshotRuntime()
	if client == nil {
		return errors.New("本地索引服务尚未就绪")
	}
	if ds == nil {
		return errors.New("数据源未就绪")
	}

	m.syncMu.Lock()
	m.userPaused = false
	m.syncMu.Unlock()

	return m.launchSync(client, emb, cfg, ds, docOpts, fullRebuild, false)
}

func (m *Manager) launchSync(
	client *relateClient,
	emb embedderPort,
	cfg Config,
	ds DataSource,
	docOpts docindex.Options,
	fullRebuild bool,
	isAuto bool,
) error {
	m.syncMu.Lock()
	if m.syncDone != nil || m.syncState.Running {
		m.syncMu.Unlock()
		return errors.New("索引正在同步中，请稍候")
	}
	sctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})
	m.syncCancel = cancel
	m.syncDone = doneCh
	prevState := m.syncState
	var initProg SyncProgress
	if !isAuto {
		stageLabel := "正在准备同步数据"
		if fullRebuild {
			stageLabel = "正在清空旧数据并重新构建"
		}
		initProg = SyncProgress{
			Running:      true,
			Stage:        "scan",
			StageLabel:   stageLabel,
			Percent:      1,
			LastSyncUnix: m.syncState.LastSyncUnix,
			LastSyncText: m.syncState.LastSyncText,
			LastSyncedID: m.syncState.LastSyncedID,
		}
		m.syncState = initProg
	}
	m.syncMu.Unlock()
	m.invalidateCountsCache()

	if !isAuto {
		m.emitSync(initProg)
	}

	go func() {
		defer close(doneCh)
		defer cancel()

		var lastEmit time.Time
		var lastStage string
		var lastLabel string
		finalProg, noOp, err := runIncrementalSync(sctx, client, emb, ds, cfg, docOpts, fullRebuild, isAuto, func(p SyncProgress) {
			now := time.Now()
			m.syncMu.Lock()
			if p.LastSyncUnix == 0 {
				p.LastSyncUnix = m.syncState.LastSyncUnix
				p.LastSyncText = m.syncState.LastSyncText
				p.LastSyncedID = m.syncState.LastSyncedID
			}
			m.syncState = p
			stageChanged := p.Stage != lastStage
			labelChanged := p.StageLabel != lastLabel
			shouldEmit := !p.Running || stageChanged || labelChanged || p.Percent == 100 || now.Sub(lastEmit) >= 250*time.Millisecond
			if shouldEmit {
				lastStage = p.Stage
				lastLabel = p.StageLabel
				lastEmit = now
			}
			m.syncMu.Unlock()

			if stageChanged {
				m.invalidateCountsCache()
			}
			if shouldEmit {
				m.emitSync(p)
			}
		})

		if err != nil {
			m.syncMu.Lock()
			pausedByUser := m.userPaused
			m.syncMu.Unlock()

			if isAuto && errors.Is(err, context.Canceled) && !pausedByUser {
				m.invalidateCountsCache()
				m.syncMu.Lock()
				wasRunning := m.syncState.Running
				m.syncState = prevState
				m.syncCancel = nil
				m.syncDone = nil
				m.syncMu.Unlock()
				if wasRunning {
					m.emitSync(prevState)
				}
				return
			}
			stage := "error"
			label := "同步失败"
			detail := err.Error()
			lastErr := err.Error()
			if errors.Is(err, context.Canceled) {
				if pausedByUser {
					stage = "paused"
					label = "已暂停"
					detail = "进度已保存并释放模型内存，可随时继续"
					lastErr = ""
					cpCtx, cpCancel := context.WithTimeout(context.Background(), 3*time.Second)
					_, _ = client.Query(cpCtx, `
						MERGE (m:SyncMeta {key: 'watermark'})
						SET m.user_paused = true
					`, nil)
					_ = client.Checkpoint(cpCtx)
					cpCancel()
					if m.localRunner != nil {
						m.localRunner.Stop()
					}
				} else {
					stage = "canceled"
					label = "已取消同步"
				}
			}
			m.invalidateCountsCache()
			m.syncMu.Lock()
			errProg := SyncProgress{
				Running:      false,
				Stage:        stage,
				StageLabel:   label,
				Percent:      m.syncState.Percent,
				Done:         m.syncState.Done,
				Total:        m.syncState.Total,
				Detail:       detail,
				LastError:    lastErr,
				LastSyncUnix: m.syncState.LastSyncUnix,
				LastSyncText: m.syncState.LastSyncText,
				LastSyncedID: m.syncState.LastSyncedID,
			}
			m.syncState = errProg
			m.syncCancel = nil
			m.syncDone = nil
			m.syncMu.Unlock()
			m.emitSync(errProg)
			return
		}

		m.invalidateCountsCache()
		m.syncMu.Lock()
		if !(isAuto && noOp) {
			m.syncState = finalProg
		}
		m.syncCancel = nil
		m.syncDone = nil
		m.syncMu.Unlock()

		// Invalidate stale analytics cache & warm current-year ego intelligence in background for 0ms UI open.
		if !noOp {
			m.mu.Lock()
			c := m.cache
			m.mu.Unlock()
			if c != nil {
				c.Invalidate()
			}
			m.launchBackgroundPrecompute()
		}
	}()

	return nil
}

func (m *Manager) snapshotRuntime() (*relateClient, embedderPort, Config, DataSource, docindex.Options) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var client *relateClient
	if m.proc != nil {
		client = m.proc.client
	}
	return client, m.embedder, m.cfg, m.ds, docindex.Options{
		AnydocBin:      m.anydocBin,
		PDFRenderer:    m.pdfRenderer,
		MaxVisualPages: m.cfg.MaxDocVisualPages,
	}
}

// CancelSync pauses an active background sync if running, saving already-flushed batches and sleeping local llama-server.
func (m *Manager) CancelSync() {
	if m == nil {
		return
	}
	m.syncMu.Lock()
	cancel := m.syncCancel
	if cancel != nil || m.syncState.Running {
		m.userPaused = true
	}
	m.syncMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// CancelSyncAndWait cancels any running sync and waits for it to finish.
func (m *Manager) CancelSyncAndWait() {
	if m == nil {
		return
	}
	m.syncMu.Lock()
	cancel := m.syncCancel
	done := m.syncDone
	m.syncMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (m *Manager) emitSync(p SyncProgress) {
	if m.onProgress != nil {
		m.onProgress(p)
	}
}

func (m *Manager) cancelPrecomputeAndWait() {
	m.precomputeMu.Lock()
	cancel := m.precomputeCancel
	done := m.precomputeDone
	m.precomputeCancel = nil
	m.precomputeDone = nil
	m.precomputeMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (m *Manager) launchBackgroundPrecompute() {
	m.precomputeMu.Lock()
	if m.precomputeDone != nil {
		m.precomputeMu.Unlock()
		return
	}
	pctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	doneCh := make(chan struct{})
	m.precomputeCancel = cancel
	m.precomputeDone = doneCh
	m.precomputeMu.Unlock()

	go func() {
		defer close(doneCh)
		defer cancel()
		defer func() {
			m.precomputeMu.Lock()
			if m.precomputeDone == doneCh {
				m.precomputeCancel = nil
				m.precomputeDone = nil
			}
			m.precomputeMu.Unlock()
		}()
		curYear := strconv.Itoa(time.Now().In(time.FixedZone("CST", 8*3600)).Year())
		_, _ = m.Intelligence(pctx, curYear, "ego", false)
	}()
}

func (m *Manager) resolveSelfUID(ctx context.Context, client *relateClient, ds DataSource) string {
	if ds != nil {
		if uid := ds.SelfUID(); uid > 0 {
			return strconv.FormatInt(uid, 10)
		}
	}
	if client != nil {
		if qr, err := client.Query(ctx, "MATCH (m:SyncMeta {key: 'watermark'}) RETURN COALESCE(m.self_uid, '') AS suid", nil); err == nil && qr != nil && len(qr.Rows) > 0 {
			if s := strings.TrimSpace(asString(qr.Rows[0]["suid"])); s != "" && s != "0" {
				return s
			}
		}
	}
	return ""
}

func (m *Manager) currentWatermark() (int64, int64) {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	return m.syncState.LastSyncedID, m.syncState.LastSyncUnix
}

// Search executes unified 5-modality & inline-prefiltered hybrid WRRF search across Episodes, DocUnits, and Assets.
func (m *Manager) Search(ctx context.Context, req SearchReq) (SearchResult, error) {
	if m == nil {
		return SearchResult{}, errors.New("知识图谱未初始化")
	}
	client, emb, _, ds, _ := m.snapshotRuntime()
	if client == nil {
		return SearchResult{}, errors.New("请先在「图谱与搜索」设置中启用知识图谱并完成同步")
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

// QueryTopicDossier builds a real-time (<120ms) cross-modal dossier (timeline, docs, images, media, experts) for any topic.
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

// PersonCollab builds a real-time (<15ms DB) colleague relationship intelligence card with shared semantic workstreams.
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

// GraphExplorer builds a bounded interactive entity/relationship graph for the "协作生态" ("ego") or
// "存储模型" ("schema") view, or expands 1-hop real neighbors around req.FocusNodeID.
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

// Intelligence returns the unified v2 analytics payload (Louvain cross-modal Topic Dossiers,
// 6-axis Enterprise Work Archetypes + monthly evolution, Zero-OCR Visual Taxonomy, DocUnit Resonance
// & Semantic Lineages, Multi-Sender File Cascades, and Ego/L2-Dept SNA), backed by sync-versioned caching.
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
	lastLID, lastSyncUnix := m.currentWatermark()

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

	// Execute independent heavy intelligence tracks concurrently!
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

	// Track 1: Louvain Topic Evolution + Cross-Modal Dossier Attachment
	wg.Add(1)
	go func() {
		defer wg.Done()
		if len(corpus.Episodes) == 0 || corpus.Dim == 0 {
			return
		}
		months, topics, topicMetas, drifts = discoverTopicEvolution(corpus.Episodes, corpus.Dim, corpus.KnownNames, corpus.KnownDepts...)
		attachDossierAssets(ctx, client, ds, corpus.Episodes, topics, topicMetas, corpus.EgoConvs, selfUID, year, normScope)
	}()

	// Track 2: 6-Axis Enterprise Work Archetypes + Monthly Evolution
	wg.Add(1)
	go func() {
		defer wg.Done()
		if len(corpus.Episodes) == 0 || corpus.Dim == 0 {
			return
		}
		// Compute local sorted months directly so we don't wait on Track 1.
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

	// Track 3: Zero-OCR Image Visual Taxonomy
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

	// Track 4: DocUnit Semantic Version Lineage + Document Resonance
	wg.Add(1)
	go func() {
		defer wg.Done()
		lineages, resSummary, resonances = computeDocLineageAndResonance(ctx, client, ds, corpus.Episodes, corpus.EgoConvs, year, normScope)
	}()

	// Track 5: Multi-Sender File Propagation Chains
	wg.Add(1)
	go func() {
		defer wg.Done()
		cascades, broadcasts = computeAssetPropagations(ctx, client, selfUID, year)
	}()

	// Track 6: Ego-Centric Directed SNA + Structural Brokers + L2 Dept Matrix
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

// InvalidateProbeCache clears the cached embedding reachability result so the
// next ProbeEmbeddingFast performs a live check.
func (m *Manager) InvalidateProbeCache() {
	if m == nil {
		return
	}
	m.probeMu.Lock()
	m.probeAt = time.Time{}
	m.probeMu.Unlock()
}

// ProbeEmbeddingFast checks embedding service reachability with a short bounded timeout (<=1.8s)
// and caches the result for 20s per endpoint so switching Glimmer scopes offline stays instant.
func (m *Manager) ProbeEmbeddingFast(ctx context.Context) (kgState string, embeddingOnline bool) {
	if m == nil {
		return "disabled", false
	}
	m.mu.Lock()
	state := m.state
	emb := m.embedder
	endpoint := m.cfg.Endpoint
	if m.cfg.EmbedMode == platform.KGEmbedModeLocal {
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
	prompts := make([]string, len(enterpriseArchetypes))
	for i, spec := range enterpriseArchetypes {
		prompts[i] = spec.Prompt
	}
	cacheKey := anchorPromptKey("arch", cfg, prompts)
	m.anchorMu.Lock()
	if m.anchorKey == cacheKey && len(m.anchorVecs) == len(enterpriseArchetypes) {
		cached := m.anchorVecs
		m.anchorMu.Unlock()
		return cached, nil
	}
	m.anchorMu.Unlock()

	storePath := m.storePathSnapshot()
	if diskVecs, ok := loadPersistedAnchors(storePath, cacheKey, len(enterpriseArchetypes)); ok {
		m.anchorMu.Lock()
		m.anchorKey = cacheKey
		m.anchorVecs = diskVecs
		m.anchorMu.Unlock()
		return diskVecs, nil
	}

	if emb == nil {
		return nil, errors.New("向量客户端未初始化")
	}
	vecs, err := emb.EmbedTexts(ctx, prompts)
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(enterpriseArchetypes) {
		return nil, errors.New("原型锚点向量数量不匹配")
	}
	res := make(map[string][]float64, len(enterpriseArchetypes))
	for i, spec := range enterpriseArchetypes {
		res[spec.Key] = normalizeVec(vecs[i], 0)
	}
	savePersistedAnchors(storePath, cacheKey, res)
	m.anchorMu.Lock()
	m.anchorKey = cacheKey
	m.anchorVecs = res
	m.anchorMu.Unlock()
	return res, nil
}

func (m *Manager) resolveVisualAnchors(ctx context.Context, emb embedderPort, cfg Config) (map[string][]float64, error) {
	prompts := make([]string, len(visualTaxonomySpecs))
	for i, spec := range visualTaxonomySpecs {
		prompts[i] = spec.Prompt
	}
	cacheKey := anchorPromptKey("vis", cfg, prompts)
	m.anchorMu.Lock()
	if m.visAnchorKey == cacheKey && len(m.visAnchors) == len(visualTaxonomySpecs) {
		cached := m.visAnchors
		m.anchorMu.Unlock()
		return cached, nil
	}
	m.anchorMu.Unlock()

	storePath := m.storePathSnapshot()
	if diskVecs, ok := loadPersistedAnchors(storePath, cacheKey, len(visualTaxonomySpecs)); ok {
		m.anchorMu.Lock()
		m.visAnchorKey = cacheKey
		m.visAnchors = diskVecs
		m.anchorMu.Unlock()
		return diskVecs, nil
	}

	if emb == nil {
		return nil, errors.New("向量客户端未初始化")
	}
	vecs, err := emb.EmbedTexts(ctx, prompts)
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(visualTaxonomySpecs) {
		return nil, errors.New("视觉分类锚点数量不匹配")
	}
	res := make(map[string][]float64, len(visualTaxonomySpecs))
	for i, spec := range visualTaxonomySpecs {
		res[spec.Key] = normalizeVec(vecs[i], 0)
	}
	savePersistedAnchors(storePath, cacheKey, res)
	m.anchorMu.Lock()
	m.visAnchorKey = cacheKey
	m.visAnchors = res
	m.anchorMu.Unlock()
	return res, nil
}

// TestMCP probes the running local hardened RelateDB read-only Streamable HTTP MCP proxy with `initialize` + `tools/list`.
func (m *Manager) TestMCP(ctx context.Context) MCPProbeResp {
	if m == nil {
		return MCPProbeResp{ReadOnly: true, Tools: []MCPToolInfo{}, Error: "知识图谱未初始化"}
	}
	m.mu.Lock()
	mcpURL := ""
	mcpToken := ""
	if m.mcpGate != nil {
		mcpURL = m.mcpGate.url
		mcpToken = m.mcpGate.token
	}
	mcpErr := m.mcpErr
	m.mu.Unlock()

	if mcpURL == "" && mcpErr != "" {
		return MCPProbeResp{ReadOnly: true, Tools: []MCPToolInfo{}, Error: mcpErr}
	}
	return probeMCPServer(ctx, mcpURL, mcpToken)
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

// StartLocalAIInstall downloads the pinned llama-server runtime (Cloudflare R2) and
// WeMM-Embedding-Omni-0.9B-GGUF (Q4_K_M + mmproj.gguf from ModelScope) with resumable progress.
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
	m.localInstallCancel = cancel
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

	go func() {
		defer func() {
			m.localInstallMu.Lock()
			m.localInstallCancel = nil
			m.localInstallMu.Unlock()
			cancel()
		}()
		err := installLocalAI(dlCtx, localRoot, customDir, func(p LocalAIInstallProgress) {
			m.emitLocalInstall(p)
		})
		if err != nil {
			stage := "error"
			label := "下载失败"
			if errors.Is(err, context.Canceled) {
				stage = "canceled"
				label = "已暂停下载（保留断点续传进度）"
			}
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

// CancelLocalAIInstall cancels an in-progress local AI download while preserving `.wememo.part` files for resume.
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

// ClearLocalAI stops the managed llama-server, removes WeMemo's private runtime (~25 MB),
// and optionally removes only the WeMM-0.9B-GGUF weights from the active/shared model cache.
func (m *Manager) ClearLocalAI(deleteModel bool) error {
	if m == nil {
		return nil
	}
	_ = m.CancelLocalAIInstall()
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
