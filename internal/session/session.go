package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"wememo/internal/assistant"
	"wememo/internal/crypto"
	"wememo/internal/docindex"
	"wememo/internal/engine"
	"wememo/internal/glimmer"
	"wememo/internal/kg"
	"wememo/internal/mcpgateway"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/openexport"
	"wememo/internal/platform"
	"wememo/internal/protobuf"
	"wememo/internal/storage"
)

const statusProbeCacheTTL = 5 * time.Second

// LiveUpdate is emitted whenever one or more mirrored databases refresh.
type LiveUpdate struct {
	ChangedDBs      []string            `json:"changedDbs"`
	LastRefreshUnix int64               `json:"lastRefreshUnix"`
	LastRefreshText string              `json:"lastRefreshText"`
	Counts          engine.EngineCounts `json:"counts"`
}

// AppStatus reports runtime client state, mirror readiness, key guidance, media origin URL, and live counts.
type AppStatus struct {
	Client          platform.ClientStatus      `json:"client"`
	MirrorState     mirror.MirrorState         `json:"mirrorState"`
	Ready           bool                       `json:"ready"`
	NeedsKey        bool                       `json:"needsKey"`
	KeyHint         string                     `json:"keyHint,omitempty"`
	KeyExtractCmd   string                     `json:"keyExtractCmd,omitempty"`
	SIPStatus       string                     `json:"sipStatus,omitempty"`
	SIPBlocking     bool                       `json:"sipBlocking"`
	ProfileHash     string                     `json:"profileHash,omitempty"`
	SaasHash        string                     `json:"saasHash,omitempty"`
	MediaBaseURL    string                     `json:"mediaBaseUrl,omitempty"`
	LastRefreshUnix int64                      `json:"lastRefreshUnix"`
	LastRefreshText string                     `json:"lastRefreshText,omitempty"`
	LastRefreshMs   int64                      `json:"lastRefreshMs"`
	Counts          engine.EngineCounts        `json:"counts"`
	SelfUser        *engine.MiniUser           `json:"selfUser,omitempty"`
	DBStatuses      map[string]mirror.DBStatus `json:"dbStatuses,omitempty"`
	LastError       string                     `json:"lastError,omitempty"`
	LastExportDir   string                     `json:"lastExportDir,omitempty"`
}

// RefreshResult reports the outcome of a manual RefreshLive invocation.
type RefreshResult struct {
	Changed         []string            `json:"changed"`
	ElapsedMs       int64               `json:"elapsedMs"`
	LastRefreshUnix int64               `json:"lastRefreshUnix"`
	LastRefreshText string              `json:"lastRefreshText"`
	Counts          engine.EngineCounts `json:"counts"`
}

// Options configures a runtime session Controller.
type Options struct {
	MirrorOpts           mirror.Options
	InsightsCachePath    string
	AvatarCacheDir       string
	ConfigPath           string
	DisableWatch         bool
	WatchInterval        time.Duration
	ClientProbe          func() platform.ClientStatus
	OpenPath             func(string) error
	RevealPath           func(string) error
	OnLiveUpdate         func(LiveUpdate)
	OnOpenExportProgress func(openexport.OpenExportProgress)
	OnKGSyncProgress               func(kg.SyncProgress)
	OnKGLocalInstallProgress       func(kg.LocalAIInstallProgress)
	OnGlimmerEnriched              func(glimmer.Archive)
	OnAssistantStream              func(assistant.StreamEvent)
	OnAssistantModelInstall        func(assistant.ModelInstallProgress)
}

// Controller is the single deep runtime session module owning live mirror lifecycle,
// watcher scheduling, AppConfig persistence, cached client/doctor probing,
// path-sandboxed file actions, and cancellable open-data / HTML export.
type Controller struct {
	mu                   sync.Mutex
	mgr                  *mirror.Manager
	eng                  *engine.Engine
	kgMgr                *kg.Manager
	mcpGW                *mcpgateway.Gateway
	asstMgr              *assistant.Manager
	openExporter         *OpenExportRunner
	watchCancel          context.CancelFunc
	watchDone            chan struct{}
	disableWatch         bool
	watchPeriod          time.Duration
	configStore          *platform.ConfigStore
	probeCache           platform.ClientStatus
	probeCacheAt         time.Time
	doctorCacheKey       string
	doctorCacheReport    crypto.DoctorReport
	doctorCacheAt        time.Time
	customSourceRoot     string
	targetPID            int
	clientProbe          func() platform.ClientStatus
	openPathFn           func(string) error
	revealPathFn         func(string) error
	onLiveUpdate         func(LiveUpdate)
	onOpenExportProgress func(openexport.OpenExportProgress)
	onGlimmerEnriched    func(glimmer.Archive)

	glimmerMu        sync.Mutex
	glimmerCancel    context.CancelFunc
	glimmerCachePath string
	glimmerBase      *glimmer.BaseStore
	glimmerEpoch     uint64
}

// New creates a session Controller wired to a fresh mirror.Manager and engine.Engine.
func New(opts Options) *Controller {
	mgr := mirror.NewManager(opts.MirrorOpts)
	eng := engine.New(engine.Options{
		Manager:        mgr,
		AvatarCacheDir: opts.AvatarCacheDir,
	})
	glimmerCachePath := strings.TrimSpace(opts.InsightsCachePath)
	if glimmerCachePath == "" {
		glimmerCachePath = glimmer.DefaultBaseCachePath()
	}
	period := opts.WatchInterval
	if period <= 0 {
		period = 30 * time.Second
	}
	cfgStore := platform.NewConfigStore(opts.ConfigPath)
	initialKG := kg.DefaultConfig()
	if ok, err := cfgStore.LoadSection("kg", &initialKG); err == nil && ok {
		initialKG = kg.NormalizeConfig(initialKG)
	}
	initialAsst := assistant.DefaultConfig()
	if ok, err := cfgStore.LoadSection("assistant", &initialAsst); err == nil && ok {
		initialAsst = assistant.NormalizeConfig(initialAsst)
	}
	ctrl := &Controller{
		mgr:                  mgr,
		eng:                  eng,
		openExporter:         NewOpenExportRunner(),
		disableWatch:         opts.DisableWatch,
		watchPeriod:          period,
		configStore:          cfgStore,
		customSourceRoot:     strings.TrimSpace(opts.MirrorOpts.CustomRoot),
		targetPID:            opts.MirrorOpts.TargetPID,
		clientProbe:          opts.ClientProbe,
		openPathFn:           opts.OpenPath,
		revealPathFn:         opts.RevealPath,
		onLiveUpdate:         opts.OnLiveUpdate,
		onOpenExportProgress: opts.OnOpenExportProgress,
		onGlimmerEnriched:    opts.OnGlimmerEnriched,
		glimmerCachePath:     glimmerCachePath,
	}
	sharedDocExtractor := docindex.NewExtractor()
	ctrl.kgMgr = kg.NewManager(kg.ManagerOptions{
		DataSource:    NewKGDataSource(eng),
		DocExtractor:  sharedDocExtractor,
		InitialConfig: initialKG,
		PersistConfig: func(next kg.Config) error {
			return cfgStore.SaveSection("kg", kg.NormalizeConfig(next))
		},
		OnSyncProgress:         opts.OnKGSyncProgress,
		OnLocalInstallProgress: opts.OnKGLocalInstallProgress,
		OnLifecycleChanged: func(ctx context.Context, cfg kg.Config, ready bool) {
			if ctrl.mcpGW != nil {
				ctrl.mcpGW.ReconcileExternal(ctx, cfg.Enabled && cfg.EnableMCP && ready, cfg.MCPPort, cfg.MCPToken)
			}
		},
		DisableAutoSync: opts.DisableWatch,
	})
	ctrl.mcpGW = mcpgateway.New(mcpgateway.Options{
		Archive:      eng,
		KG:           newMCPKGAdapter(ctrl.kgMgr),
		DocExtractor: sharedDocExtractor,
	})
	ctrl.asstMgr = assistant.NewManager(assistant.ManagerOptions{
		InitialConfig: initialAsst,
		PersistConfig: func(next assistant.Config) error {
			return cfgStore.SaveSection("assistant", assistant.NormalizeConfig(next))
		},
		EnsureMCP: func(ctx context.Context) (string, string, error) {
			return ctrl.mcpGW.EnsureInternal(ctx)
		},
		SelfUserName: func() string {
			if u := ctrl.eng.SelfUser(); u != nil {
				return u.Name
			}
			return ""
		},
		OnStreamEvent:          opts.OnAssistantStream,
		OnModelInstallProgress: opts.OnAssistantModelInstall,
	})
	return ctrl
}

// Engine returns the underlying query Engine for read-only data RPCs.
func (c *Controller) Engine() *engine.Engine {
	return c.eng
}

// KG returns the underlying Knowledge Graph Manager (nil-safe on read/query methods).
func (c *Controller) KG() *kg.Manager {
	if c == nil {
		return nil
	}
	return c.kgMgr
}

// Assistant returns the built-in Pi Agent Assistant Manager.
func (c *Controller) Assistant() *assistant.Manager {
	if c == nil {
		return nil
	}
	return c.asstMgr
}

// MCP returns the standalone read-only MCP Gateway.
func (c *Controller) MCP() *mcpgateway.Gateway {
	if c == nil {
		return nil
	}
	return c.mcpGW
}

// EnrichKGStatus attaches the live external MCP gateway URL, token, and startup error onto a kg.Status snapshot.
func (c *Controller) EnrichKGStatus(st kg.Status) kg.Status {
	if c == nil || c.mcpGW == nil {
		return st
	}
	ext := c.mcpGW.ExternalStatus()
	st.MCPReadOnly = true
	st.MCPURL = ext.URL
	if ext.Token != "" {
		st.MCPToken = ext.Token
	}
	st.MCPError = ext.Error
	return st
}

// CustomSourceRoot returns the custom source root configured via --source (if any).
func (c *Controller) CustomSourceRoot() string {
	return c.customSourceRoot
}

// TargetPID returns the explicit WeCom process ID configured via --pid (0 = auto-detect).
func (c *Controller) TargetPID() int {
	if c == nil {
		return 0
	}
	return c.targetPID
}

// CachedDoctor runs crypto.RunDoctor with the controller's 5s TTL cache and configured targetPID.
func (c *Controller) CachedDoctor(lockedPaths []string) crypto.DoctorReport {
	sorted := append([]string(nil), lockedPaths...)
	sort.Strings(sorted)
	cacheKey := strings.Join(sorted, "\x00")
	if c == nil {
		return crypto.RunDoctor(sorted, 0)
	}
	c.mu.Lock()
	useCached := c.doctorCacheKey == cacheKey && !c.doctorCacheAt.IsZero() && time.Since(c.doctorCacheAt) < statusProbeCacheTTL
	cachedRep := c.doctorCacheReport
	c.mu.Unlock()
	if useCached {
		return cachedRep
	}
	rep := crypto.RunDoctor(sorted, c.targetPID)
	c.mu.Lock()
	c.doctorCacheKey = cacheKey
	c.doctorCacheReport = rep
	c.doctorCacheAt = time.Now()
	c.mu.Unlock()
	return rep
}

func (c *Controller) emitLiveUpdate(payload LiveUpdate) {
	if c.onLiveUpdate != nil {
		c.onLiveUpdate(payload)
	}
}

// Init opens live WeCom read-only mirrors, starts the periodic watcher, and opens the KG manager.
func (c *Controller) Init(ctx context.Context) error {
	// Reap any orphaned (PPID==1) child processes left behind by a previous SIGKILL / crash / dev hot-restart
	// before opening RelateDB or local AI runtimes so `.relate.writer` locks and GPU/RAM are reclaimed immediately.
	platform.ReapOrphanedChildProcesses(platform.KGDataDir(), platform.LocalAIDir())

	if err := c.eng.Open(ctx); err != nil {
		return err
	}
	c.StartWatcher()
	profileHash := c.eng.MirrorStatus().ProfileHash
	_ = c.kgMgr.OpenLive(ctx, profileHash)
	if c.asstMgr != nil {
		c.asstMgr.OpenProfile(profileHash)
	}
	return nil
}

// StartWatcher starts the periodic live mirror watcher if enabled.
func (c *Controller) StartWatcher() {
	c.mu.Lock()
	if c.disableWatch || c.watchCancel != nil {
		c.mu.Unlock()
		return
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})
	c.watchCancel = cancel
	c.watchDone = doneCh
	period := c.watchPeriod
	c.mu.Unlock()

	go func() {
		defer close(doneCh)
		c.eng.WatchMirror(watchCtx, period, func(changed []string) {
			ms := c.eng.MirrorStatus()
			c.emitLiveUpdate(LiveUpdate{
				ChangedDBs:      changed,
				LastRefreshUnix: ms.LastRefreshUnix,
				LastRefreshText: formatRefreshTime(ms.LastRefreshUnix),
				Counts:          c.eng.Counts(),
			})
		})
	}()
}

// StopWatcher stops the live mirror watcher and waits for it to exit.
func (c *Controller) StopWatcher() {
	c.mu.Lock()
	cancel := c.watchCancel
	done := c.watchDone
	c.watchCancel = nil
	c.watchDone = nil
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Shutdown stops background watchers and exports, and closes KG, Engine, and mirror.Manager cleanly.
func (c *Controller) Shutdown() {
	c.cancelGlimmerEnrich()
	c.StopWatcher()
	c.openExporter.CancelAndWait()
	var wg sync.WaitGroup
	if c.asstMgr != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.asstMgr.Close()
		}()
	}
	if c.mcpGW != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.mcpGW.Close()
		}()
	}
	if c.kgMgr != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.kgMgr.Close()
		}()
	}
	wg.Wait()
	_ = c.eng.Close()
	_ = c.mgr.Close()
}

func (c *Controller) invalidateProbeCache() {
	c.mu.Lock()
	c.probeCacheAt = time.Time{}
	c.doctorCacheAt = time.Time{}
	c.mu.Unlock()
}

func (c *Controller) probeClient() platform.ClientStatus {
	c.mu.Lock()
	probe := c.clientProbe
	cached := c.probeCache
	cachedAt := c.probeCacheAt
	c.mu.Unlock()
	if probe != nil {
		return probe()
	}
	if !cachedAt.IsZero() && time.Since(cachedAt) < statusProbeCacheTTL {
		return cached
	}
	fresh := platform.DetectXingyunClient()
	c.mu.Lock()
	c.probeCache = fresh
	c.probeCacheAt = time.Now()
	c.mu.Unlock()
	return fresh
}

// GetAppStatus builds the unified runtime status snapshot for desktop UI consumers.
func (c *Controller) GetAppStatus() AppStatus {
	client := c.probeClient()
	ms := c.eng.MirrorStatus()

	exePath := "./wememo"
	if p, err := os.Executable(); err == nil && p != "" {
		exePath = p
	}

	st := AppStatus{
		Client:          client,
		MirrorState:     ms.State,
		Ready:           ms.Ready,
		NeedsKey:        ms.NeedsKey,
		KeyExtractCmd:   crypto.KeyExtractCommand(exePath),
		ProfileHash:     ms.ProfileHash,
		SaasHash:        ms.SaasHash,
		MediaBaseURL:    c.eng.MediaBaseURL(),
		LastRefreshUnix: ms.LastRefreshUnix,
		LastRefreshText: formatRefreshTime(ms.LastRefreshUnix),
		LastRefreshMs:   ms.LastRefreshMs,
		Counts:          c.eng.Counts(),
		SelfUser:        c.eng.SelfUser(),
		DBStatuses:      ms.DBStatuses,
		LastError:       ms.LastError,
		LastExportDir:   c.configStore.GetString("lastExportDir"),
	}

	if ms.NeedsKey {
		var lockedPaths []string
		for _, ds := range ms.DBStatuses {
			if ds.Mode == "locked" && ds.SourcePath != "" {
				lockedPaths = append(lockedPaths, ds.SourcePath)
			}
		}
		if len(lockedPaths) > 0 {
			rep := c.CachedDoctor(lockedPaths)
			st.KeyHint = rep.Advice
			st.SIPStatus = rep.SIPStatus
			st.SIPBlocking = rep.SIPBlocking
		}
	}
	return st
}

// RefreshLive triggers an immediate read-only WAL/mirror refresh, reloads warm indexes, and emits LiveUpdate.
func (c *Controller) RefreshLive(ctx context.Context) (RefreshResult, error) {
	start := time.Now()
	c.invalidateProbeCache()
	ms := c.eng.MirrorStatus()

	var changed []string
	var err error
	if ms.State == mirror.StateUninitialized || ms.State == mirror.StateError {
		err = c.eng.Open(ctx)
		if err != nil {
			return RefreshResult{}, err
		}
		c.StartWatcher()
		profileHash := c.eng.MirrorStatus().ProfileHash
		if c.kgMgr != nil {
			_ = c.kgMgr.OpenLive(ctx, profileHash)
		}
		if c.asstMgr != nil {
			c.asstMgr.OpenProfile(profileHash)
		}
		changed = []string{mirror.DBInfo}
	} else {
		changed, err = c.eng.RefreshAndReload(ctx)
		if err != nil {
			return RefreshResult{}, err
		}
	}

	after := c.eng.MirrorStatus()
	res := RefreshResult{
		Changed:         changed,
		ElapsedMs:       time.Since(start).Milliseconds(),
		LastRefreshUnix: after.LastRefreshUnix,
		LastRefreshText: formatRefreshTime(after.LastRefreshUnix),
		Counts:          c.eng.Counts(),
	}
	if res.Changed == nil {
		res.Changed = []string{}
	}
	c.emitLiveUpdate(LiveUpdate{
		ChangedDBs:      res.Changed,
		LastRefreshUnix: res.LastRefreshUnix,
		LastRefreshText: res.LastRefreshText,
		Counts:          res.Counts,
	})
	return res, nil
}

// LaunchXingyun opens the local Xingyun desktop client.
func (c *Controller) LaunchXingyun() error {
	c.invalidateProbeCache()
	st := c.probeClient()
	return platform.LaunchXingyunApp(st.AppPath)
}

// InspectZip inspects a ZIP archive after validating localPath inside the allowed media root.
func (c *Controller) InspectZip(localPath string) (media.ZipListing, error) {
	r := c.eng.Resolver()
	if r == nil {
		return media.ZipListing{}, errors.New("媒体解析器未就绪")
	}
	return r.InspectZip(localPath)
}

// OpenLocalFile validates localPath strictly inside the allowed container and opens it.
func (c *Controller) OpenLocalFile(localPath string) error {
	r := c.eng.Resolver()
	if r == nil {
		return errors.New("媒体解析器未就绪")
	}
	valid, err := r.ValidateAllowedPath(localPath)
	if err != nil {
		return err
	}
	return c.openPath(valid)
}

// RevealLocalFile validates localPath strictly inside the allowed container and reveals it.
func (c *Controller) RevealLocalFile(localPath string) error {
	r := c.eng.Resolver()
	if r == nil {
		return errors.New("媒体解析器未就绪")
	}
	valid, err := r.ValidateAllowedPath(localPath)
	if err != nil {
		return err
	}
	return c.revealPath(valid)
}

// OpenWeComContainerDir reveals the read-only WeCom container root directory.
func (c *Controller) OpenWeComContainerDir() error {
	layout := c.eng.Layout()
	if layout == nil {
		discovered, err := platform.DiscoverWeComLayout("")
		if err != nil {
			return err
		}
		layout = discovered
	}
	target := strings.TrimSpace(layout.WeComRoot)
	if target == "" {
		target = strings.TrimSpace(layout.ContainerRoot)
	}
	if target == "" {
		return errors.New("未定位到本地行云数据目录")
	}
	return c.openPath(target)
}

func (c *Controller) openPath(target string) error {
	c.mu.Lock()
	fn := c.openPathFn
	c.mu.Unlock()
	if fn != nil {
		return fn(target)
	}
	return platform.OpenPath(target)
}

func (c *Controller) revealPath(target string) error {
	c.mu.Lock()
	fn := c.revealPathFn
	c.mu.Unlock()
	if fn != nil {
		return fn(target)
	}
	return platform.RevealPath(target)
}

func formatRefreshTime(unixTS int64) string {
	if unixTS <= 0 {
		return ""
	}
	return time.Unix(unixTS, 0).In(protobuf.BeijingTZ).Format("15:04:05")
}

func hasAppBundleSegment(p string) bool {
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(p)), "/") {
		if strings.HasSuffix(strings.ToLower(part), ".app") {
			return true
		}
	}
	return false
}

func sameResolvedDir(a, b string) bool {
	ra := resolvePathWithAncestors(a)
	rb := resolvePathWithAncestors(b)
	if ra == "" || rb == "" {
		return false
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.EqualFold(ra, rb)
	}
	return ra == rb
}

func resolvePathWithAncestors(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	resolved, err := storage.ResolvePathWithSymlinks(p)
	if err != nil {
		return ""
	}
	return resolved
}

func uniqueNonEmptyStrings(items ...string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
