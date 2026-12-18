package kg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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

	baseDir     string
	ds          DataSource
	onProgress  func(SyncProgress)
	cfg         Config
	relateBin   string
	relateVer   string
	anydocBin   string
	anydocVer   string
	pdfRenderer docindex.PDFRenderer
	profileHash string
	storePath   string
	dimMismatch bool
	state       string // "disabled" | "starting" | "ready" | "error"
	lastErr     string
	mcpErr      string

	proc     *serveProcess
	mcpProc  *serveProcess // private ephemeral --read-only[=live] --safe follower with RELATE_AUTH
	mcpGate  *mcpProxy     // hardened loopback proxy enforcing Host, no-Origin, and Bearer token
	embedder *embedClient

	anchorMu   sync.Mutex
	anchorKey  string
	anchorVecs map[string][]float64

	syncMu     sync.Mutex
	syncState  SyncProgress
	syncCancel context.CancelFunc
	syncDone   chan struct{}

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
	OnSyncProgress           func(SyncProgress)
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
	return &Manager{
		baseDir:          baseDir,
		ds:               opts.DataSource,
		onProgress:       opts.OnSyncProgress,
		cfg:              cfg,
		relateBin:        bin,
		relateVer:        ver,
		anydocBin:        anydocBin,
		anydocVer:        anydocVer,
		pdfRenderer:      pdfRend,
		state:            "disabled",
		embedder:         newEmbedClient(cfg),
		syncState:        SyncProgress{Stage: "idle", StageLabel: "未开始同步"},
		disableAutoSync:  opts.DisableAutoSync,
		autoInitialDelay: opts.AutoSyncInitialDelay,
		autoIntervalTest: opts.AutoSyncIntervalOverride,
	}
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

	return m.startActiveStoreLocked(ctx)
}

// Configure updates KG settings, restarting or stopping the managed RelateDB process as needed.
func (m *Manager) Configure(ctx context.Context, cfg Config) error {
	if m == nil {
		return errors.New("知识图谱管理器未初始化")
	}
	norm := platform.NormalizeKGConfig(cfg)

	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	m.stopAutoSyncLoop()
	m.CancelSyncAndWait()
	m.ensureRelateBinary(ctx)
	m.stopProcs(true)

	m.mu.Lock()
	m.cfg = norm
	m.embedder = newEmbedClient(norm)
	if !norm.Enabled {
		m.state = "disabled"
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
	m.mu.Unlock()

	return m.startActiveStoreLocked(ctx)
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
func (m *Manager) startActiveStoreLocked(ctx context.Context) error {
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
	m.state = "starting"
	m.dimMismatch = false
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

	if sp.client != nil {
		if serr := sp.client.EnsureSchema(ctx, cfg.Dimensions); serr != nil {
			sp.Stop(false)
			m.mu.Lock()
			m.state = "error"
			m.dimMismatch = errors.Is(serr, errDimensionMismatch)
			m.lastErr = serr.Error()
			m.mu.Unlock()
			return serr
		}
		if qr, qerr := sp.client.Query(ctx, "MATCH (m:SyncMeta {key:'watermark'}) RETURN m.last_lid AS lid, m.last_sync_unix AS ts", nil); qerr == nil && len(qr.Rows) > 0 {
			lid := asInt64(qr.Rows[0]["lid"])
			ts := asInt64(qr.Rows[0]["ts"])
			m.syncMu.Lock()
			m.syncState.LastSyncedID = lid
			m.syncState.LastSyncUnix = ts
			m.syncState.LastSyncText = FormatUnixBeijing(ts)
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
				Search:      m.Search,
				FindExperts: m.FindExperts,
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
	m.state = "ready"
	m.lastErr = ""
	shouldAutoSync := !m.disableAutoSync && m.cfg.Enabled && m.cfg.AutoSyncMinutes > 0
	m.mu.Unlock()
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
	ready := m.state == "ready" && m.cfg.Enabled && m.cfg.AutoSyncMinutes > 0
	m.mu.Unlock()
	if !ready {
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
}

// Close cancels any active sync, checkpoints the live store, and terminates child processes cleanly.
func (m *Manager) Close() {
	if m == nil {
		return
	}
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
		MCPReadOnly:     true,
		MCPError:        m.mcpErr,
		LastError:       m.lastErr,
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

	if st.StorePath != "" {
		st.Counts.StoreBytes = dirOrFileSize(st.StorePath)
	}

	if client != nil && st.State == "ready" {
		qctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		st.Counts = m.queryCounts(qctx, client, st.Counts.StoreBytes)
		cancel()
	}

	if probeEndpoint && emb != nil {
		pr := emb.ProbeWithAuthCheck(ctx)
		st.EndpointHealthy = pr.Healthy
		st.EndpointModel = pr.ModelName
		st.EndpointLatency = pr.LatencyMs
		st.EndpointError = pr.Error
	}

	return st
}

func (m *Manager) queryCounts(ctx context.Context, client *relateClient, storeBytes int64) Counts {
	c := Counts{StoreBytes: storeBytes}
	if qr, err := client.Query(ctx, `
		CALL db.stats.retrieve('GRAPH COUNTS') YIELD data
		RETURN data
	`, nil); err == nil && len(qr.Rows) > 0 {
		if data, ok := qr.Rows[0]["data"].(map[string]any); ok {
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
	if qr, err := client.Query(ctx, `
		OPTIONAL MATCH (e:Episode) WHERE e.embedding IS NOT NULL
		WITH count(e) AS ep_emb
		OPTIONAL MATCH (a:Asset) WHERE a.embedding IS NOT NULL
		WITH ep_emb,
		     sum(CASE WHEN a.modality = 'image' THEN 1 ELSE 0 END) AS img_emb,
		     sum(CASE WHEN a.modality = 'audio' THEN 1 ELSE 0 END) AS aud_emb,
		     sum(CASE WHEN a.modality = 'video' THEN 1 ELSE 0 END) AS vid_emb
		OPTIONAL MATCH (u:DocUnit) WHERE u.embedding IS NOT NULL
		RETURN ep_emb, img_emb, aud_emb, vid_emb,
		       count(u) AS doc_units,
		       sum(CASE WHEN u.unit_kind = 'text' THEN 1 ELSE 0 END) AS doc_txt,
		       sum(CASE WHEN u.unit_kind = 'visual_page' THEN 1 ELSE 0 END) AS doc_vpage,
		       sum(CASE WHEN u.unit_kind = 'embedded_image' THEN 1 ELSE 0 END) AS doc_eimg
	`, nil); err == nil && len(qr.Rows) > 0 {
		r := qr.Rows[0]
		c.EmbeddedEpisodes = asInt(r["ep_emb"])
		c.EmbeddedImages = asInt(r["img_emb"])
		c.EmbeddedAudios = asInt(r["aud_emb"])
		c.EmbeddedVideos = asInt(r["vid_emb"])
		c.DocUnits = asInt(r["doc_units"])
		c.DocTextChunks = asInt(r["doc_txt"])
		c.DocVisualPages = asInt(r["doc_vpage"])
		c.DocEmbeddedImages = asInt(r["doc_eimg"])
	}
	return c
}

// StartSync launches an asynchronous, cancellable incremental (or full) KG & multimodal vector sync.
func (m *Manager) StartSync(ctx context.Context, fullRebuild bool) error {
	if m == nil {
		return errors.New("知识图谱管理器未初始化")
	}
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	m.mu.Lock()
	if !m.cfg.Enabled {
		m.cfg.Enabled = true
	}
	storePath := m.storePath
	needWipe := fullRebuild && storePath != ""
	needStart := m.proc == nil || m.state != "ready"
	m.mu.Unlock()

	if needWipe {
		m.stopAutoSyncLoop()
		m.CancelSyncAndWait()
		m.stopProcs(false)
		m.mu.Lock()
		m.dimMismatch = false
		m.state = "starting"
		m.mu.Unlock()
		if err := os.RemoveAll(storePath); err != nil {
			return fmt.Errorf("清理旧图谱目录失败: %w", err)
		}
		if err := os.MkdirAll(storePath, 0o700); err != nil {
			return fmt.Errorf("重建图谱目录失败: %w", err)
		}
		m.syncMu.Lock()
		m.syncState.LastSyncedID = 0
		m.syncState.LastSyncUnix = 0
		m.syncState.LastSyncText = ""
		m.syncMu.Unlock()
		needStart = true
	}

	if needStart {
		if err := m.startActiveStoreLocked(ctx); err != nil {
			return err
		}
	}

	client, emb, cfg, ds, docOpts := m.snapshotRuntime()
	if client == nil {
		return errors.New("RelateDB 图谱引擎未就绪")
	}
	if ds == nil {
		return errors.New("数据源未就绪")
	}

	return m.launchSync(client, emb, cfg, ds, docOpts, fullRebuild, false)
}

func (m *Manager) launchSync(
	client *relateClient,
	emb *embedClient,
	cfg Config,
	ds DataSource,
	docOpts docindex.Options,
	fullRebuild bool,
	isAuto bool,
) error {
	m.syncMu.Lock()
	if m.syncDone != nil || m.syncState.Running {
		m.syncMu.Unlock()
		return errors.New("知识图谱正在同步中，请稍候")
	}
	sctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})
	m.syncCancel = cancel
	m.syncDone = doneCh
	prevState := m.syncState
	var initProg SyncProgress
	if !isAuto {
		initProg = SyncProgress{
			Running:      true,
			Stage:        "scan",
			StageLabel:   "开始增量同步",
			Percent:      1,
			LastSyncUnix: m.syncState.LastSyncUnix,
			LastSyncText: m.syncState.LastSyncText,
			LastSyncedID: m.syncState.LastSyncedID,
		}
		m.syncState = initProg
	}
	m.syncMu.Unlock()

	if !isAuto {
		m.emitSync(initProg)
	}

	go func() {
		defer close(doneCh)
		defer cancel()

		var lastEmit time.Time
		var lastStage string
		finalProg, noOp, err := runIncrementalSync(sctx, client, emb, ds, cfg, docOpts, fullRebuild, isAuto, func(p SyncProgress) {
			now := time.Now()
			m.syncMu.Lock()
			if p.LastSyncUnix == 0 {
				p.LastSyncUnix = m.syncState.LastSyncUnix
				p.LastSyncText = m.syncState.LastSyncText
				p.LastSyncedID = m.syncState.LastSyncedID
			}
			m.syncState = p
			shouldEmit := !p.Running || p.Stage != lastStage || p.Percent == 100 || now.Sub(lastEmit) >= 250*time.Millisecond
			if shouldEmit {
				lastStage = p.Stage
				lastEmit = now
			}
			m.syncMu.Unlock()

			if shouldEmit {
				m.emitSync(p)
			}
		})

		if err != nil {
			if isAuto && errors.Is(err, context.Canceled) {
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
			if errors.Is(err, context.Canceled) {
				stage = "canceled"
				label = "已取消同步"
			}
			m.syncMu.Lock()
			errProg := SyncProgress{
				Running:      false,
				Stage:        stage,
				StageLabel:   label,
				Percent:      m.syncState.Percent,
				Detail:       err.Error(),
				LastError:    err.Error(),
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

		m.syncMu.Lock()
		if !(isAuto && noOp) {
			m.syncState = finalProg
		}
		m.syncCancel = nil
		m.syncDone = nil
		m.syncMu.Unlock()
	}()

	return nil
}

func (m *Manager) snapshotRuntime() (*relateClient, *embedClient, Config, DataSource, docindex.Options) {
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

// CancelSync cancels an active background sync if running (including during auto-sync initial scan).
func (m *Manager) CancelSync() {
	if m == nil {
		return
	}
	m.syncMu.Lock()
	cancel := m.syncCancel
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

// Search executes unified 5-modality & hybrid WRRF search across Episodes, DocUnits, and Assets.
func (m *Manager) Search(ctx context.Context, req SearchReq) (SearchResult, error) {
	if m == nil {
		return SearchResult{}, errors.New("知识图谱未初始化")
	}
	client, emb, _, ds, _ := m.snapshotRuntime()
	if client == nil {
		return SearchResult{}, errors.New("请先在「图谱与搜索」设置中启用知识图谱并完成同步")
	}
	return search(ctx, client, emb, ds, req)
}

// Insights returns SNA collaboration pairs, cross-group bridges, MD5 propagations, and version lineages.
func (m *Manager) Insights(ctx context.Context) (InsightsResp, error) {
	if m == nil {
		return InsightsResp{}, errors.New("知识图谱未初始化")
	}
	client, _, _, _, _ := m.snapshotRuntime()
	if client == nil {
		return InsightsResp{}, errors.New("请先启用并同步知识图谱")
	}
	return queryInsights(ctx, client)
}

// FindExperts locates top domain experts for a free-text topic using semantic vectors + graph participation.
func (m *Manager) FindExperts(ctx context.Context, topic string, limit int) (ExpertResp, error) {
	if m == nil {
		return ExpertResp{}, errors.New("知识图谱未初始化")
	}
	client, emb, _, _, _ := m.snapshotRuntime()
	if client == nil {
		return ExpertResp{}, errors.New("请先启用并同步知识图谱")
	}
	return findTopicExperts(ctx, client, emb, topic, limit)
}

// SemanticInsights computes Phase 3 Topic Evolution River, Monthly Drift, 5-Axis Operational Archetype Radar,
// and Cross-MD5 Visual Near-Duplicates from RelateDB's stored FLOAT16 vectors.
func (m *Manager) SemanticInsights(ctx context.Context, year string) (SemanticInsightsResp, error) {
	if m == nil {
		return SemanticInsightsResp{}, nil
	}
	client, emb, cfg, ds, _ := m.snapshotRuntime()
	if client == nil {
		return SemanticInsightsResp{Ready: false, Year: strings.TrimSpace(year)}, nil
	}
	return computeSemanticInsights(ctx, client, ds, year, func(rctx context.Context) (map[string][]float64, error) {
		return m.resolveArchetypeAnchors(rctx, emb, cfg)
	})
}

func (m *Manager) resolveArchetypeAnchors(ctx context.Context, emb *embedClient, cfg Config) (map[string][]float64, error) {
	if emb == nil {
		return nil, errors.New("向量客户端未初始化")
	}
	cacheKey := fmt.Sprintf("%s|%s|%d", cfg.Endpoint, cfg.Model, cfg.Dimensions)
	m.anchorMu.Lock()
	if m.anchorKey == cacheKey && len(m.anchorVecs) == len(operationalArchetypes) {
		cached := m.anchorVecs
		m.anchorMu.Unlock()
		return cached, nil
	}
	m.anchorMu.Unlock()

	prompts := make([]string, len(operationalArchetypes))
	for i, spec := range operationalArchetypes {
		prompts[i] = spec.Prompt
	}
	vecs, err := emb.EmbedTexts(ctx, prompts)
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(operationalArchetypes) {
		return nil, errors.New("原型锚点向量数量不匹配")
	}
	res := make(map[string][]float64, len(operationalArchetypes))
	for i, spec := range operationalArchetypes {
		res[spec.Key] = normalizeVec(vecs[i], 0)
	}
	m.anchorMu.Lock()
	m.anchorKey = cacheKey
	m.anchorVecs = res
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
