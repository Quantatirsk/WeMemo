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

	"wememo/internal/crypto"
	"wememo/internal/engine"
	"wememo/internal/glimmer"
	"wememo/internal/kg"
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
	OnKGSyncProgress         func(kg.SyncProgress)
	OnKGLocalInstallProgress func(kg.LocalAIInstallProgress)
	OnGlimmerEnriched        func(glimmer.Archive)
}

// Controller is the single deep runtime session module owning live mirror lifecycle,
// watcher scheduling, AppConfig persistence, cached client/doctor probing,
// path-sandboxed file actions, and cancellable open-data / HTML export.
type Controller struct {
	mu                   sync.Mutex
	configMu             sync.Mutex
	mgr                  *mirror.Manager
	eng                  *engine.Engine
	kgMgr                *kg.Manager
	openExporter         *OpenExportRunner
	watchCancel          context.CancelFunc
	watchDone            chan struct{}
	disableWatch         bool
	watchPeriod          time.Duration
	configPath           string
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

	glimmerMu     sync.Mutex
	glimmerCancel context.CancelFunc
}

// New creates a session Controller wired to a fresh mirror.Manager and engine.Engine.
func New(opts Options) *Controller {
	mgr := mirror.NewManager(opts.MirrorOpts)
	eng := engine.New(engine.Options{
		Manager:           mgr,
		InsightsCachePath: opts.InsightsCachePath,
		AvatarCacheDir:    opts.AvatarCacheDir,
	})
	period := opts.WatchInterval
	if period <= 0 {
		period = 30 * time.Second
	}
	cfgPath := strings.TrimSpace(opts.ConfigPath)
	if cfgPath == "" {
		cfgPath = platform.AppConfigPath()
	}
	initialCfg := platform.LoadAppConfigFrom(cfgPath)
	initialKG := initialCfg.EffectiveKG()
	ctrl := &Controller{
		mgr:                  mgr,
		eng:                  eng,
		openExporter:         NewOpenExportRunner(),
		disableWatch:         opts.DisableWatch,
		watchPeriod:          period,
		configPath:           cfgPath,
		customSourceRoot:     strings.TrimSpace(opts.MirrorOpts.CustomRoot),
		targetPID:            opts.MirrorOpts.TargetPID,
		clientProbe:          opts.ClientProbe,
		openPathFn:           opts.OpenPath,
		revealPathFn:         opts.RevealPath,
		onLiveUpdate:         opts.OnLiveUpdate,
		onOpenExportProgress: opts.OnOpenExportProgress,
		onGlimmerEnriched:    opts.OnGlimmerEnriched,
	}
	ctrl.kgMgr = kg.NewManager(kg.ManagerOptions{
		DataSource:    eng,
		InitialConfig: initialKG,
		PersistConfig: func(next kg.Config) error {
			return ctrl.updateAppConfig(func(appCfg *platform.AppConfig) {
				cp := next
				appCfg.KG = &cp
			})
		},
		OnSyncProgress:         opts.OnKGSyncProgress,
		OnLocalInstallProgress: opts.OnKGLocalInstallProgress,
		DisableAutoSync:        opts.DisableWatch,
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

func (c *Controller) updateAppConfig(fn func(*platform.AppConfig)) error {
	c.configMu.Lock()
	defer c.configMu.Unlock()
	cfg := c.loadAppConfig()
	fn(&cfg)
	return c.saveAppConfig(cfg)
}

// CustomSourceRoot returns the custom source root configured via --source (if any).
func (c *Controller) CustomSourceRoot() string {
	return c.customSourceRoot
}

func (c *Controller) loadAppConfig() platform.AppConfig {
	return platform.LoadAppConfigFrom(c.configPath)
}

func (c *Controller) saveAppConfig(cfg platform.AppConfig) error {
	return platform.SaveAppConfigTo(c.configPath, cfg)
}

func (c *Controller) emitLiveUpdate(payload LiveUpdate) {
	if c.onLiveUpdate != nil {
		c.onLiveUpdate(payload)
	}
}

// Init opens live WeCom read-only mirrors, starts the periodic watcher, and opens the KG manager.
func (c *Controller) Init(ctx context.Context) error {
	if err := c.eng.Open(ctx); err != nil {
		return err
	}
	c.StartWatcher()
	_ = c.kgMgr.OpenLive(ctx, c.eng.MirrorStatus().ProfileHash)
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
	if c.kgMgr != nil {
		c.kgMgr.Close()
	}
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
	appCfg := c.loadAppConfig()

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
		LastExportDir:   appCfg.LastExportDir,
	}

	if ms.NeedsKey {
		var lockedPaths []string
		for _, ds := range ms.DBStatuses {
			if ds.Mode == "locked" && ds.SourcePath != "" {
				lockedPaths = append(lockedPaths, ds.SourcePath)
			}
		}
		if len(lockedPaths) > 0 {
			sort.Strings(lockedPaths)
			cacheKey := strings.Join(lockedPaths, "\x00")
			c.mu.Lock()
			useCached := c.doctorCacheKey == cacheKey && !c.doctorCacheAt.IsZero() && time.Since(c.doctorCacheAt) < statusProbeCacheTTL
			cachedRep := c.doctorCacheReport
			c.mu.Unlock()
			if useCached {
				st.KeyHint = cachedRep.Advice
				st.SIPStatus = cachedRep.SIPStatus
				st.SIPBlocking = cachedRep.SIPBlocking
			} else {
				rep := crypto.RunDoctor(lockedPaths, c.targetPID)
				c.mu.Lock()
				c.doctorCacheKey = cacheKey
				c.doctorCacheReport = rep
				c.doctorCacheAt = time.Now()
				c.mu.Unlock()
				st.KeyHint = rep.Advice
				st.SIPStatus = rep.SIPStatus
				st.SIPBlocking = rep.SIPBlocking
			}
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
		if c.kgMgr != nil {
			_ = c.kgMgr.OpenLive(ctx, c.eng.MirrorStatus().ProfileHash)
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
