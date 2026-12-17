package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"wememo/internal/crypto"
	"wememo/internal/engine"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/offline"
	"wememo/internal/platform"
	"wememo/internal/protobuf"
	"wememo/internal/storage"
)

const statusProbeCacheTTL = 5 * time.Second

// LiveUpdate is emitted whenever one or more mirrored databases refresh or the data source switches.
type LiveUpdate struct {
	ChangedDBs      []string            `json:"changedDbs"`
	LastRefreshUnix int64               `json:"lastRefreshUnix"`
	LastRefreshText string              `json:"lastRefreshText"`
	Counts          engine.EngineCounts `json:"counts"`
}

// OfflineExportReq configures a desktop portable offline bundle export task.
type OfflineExportReq struct {
	TargetDir          string `json:"targetDir"`
	IncludeLargeFiles  bool   `json:"includeLargeFiles"`
	SkipNetworkAvatars bool   `json:"skipNetworkAvatars,omitempty"`
}

// AppStatus reports runtime client state, mirror readiness, key guidance, offline bundle status, and live counts.
type AppStatus struct {
	Client            platform.ClientStatus      `json:"client"`
	MirrorState       mirror.MirrorState         `json:"mirrorState"`
	Ready             bool                       `json:"ready"`
	NeedsKey          bool                       `json:"needsKey"`
	KeyHint           string                     `json:"keyHint,omitempty"`
	KeyExtractCmd     string                     `json:"keyExtractCmd,omitempty"`
	SIPStatus         string                     `json:"sipStatus,omitempty"`
	SIPBlocking       bool                       `json:"sipBlocking"`
	ProfileHash       string                     `json:"profileHash,omitempty"`
	SaasHash          string                     `json:"saasHash,omitempty"`
	MediaBaseURL      string                     `json:"mediaBaseUrl,omitempty"`
	LastRefreshUnix   int64                      `json:"lastRefreshUnix"`
	LastRefreshText   string                     `json:"lastRefreshText,omitempty"`
	LastRefreshMs     int64                      `json:"lastRefreshMs"`
	Counts            engine.EngineCounts        `json:"counts"`
	SelfUser          *engine.MiniUser           `json:"selfUser,omitempty"`
	DBStatuses        map[string]mirror.DBStatus `json:"dbStatuses,omitempty"`
	LastError         string                     `json:"lastError,omitempty"`
	DataSourceMode    string                     `json:"dataSourceMode"`
	OfflineBundleDir  string                     `json:"offlineBundleDir,omitempty"`
	DefaultOfflineDir string                     `json:"defaultOfflineDir"`
	LastExportDir     string                     `json:"lastExportDir,omitempty"`
	OfflineManifest   *offline.Manifest          `json:"offlineManifest,omitempty"`
	ExportingOffline  bool                       `json:"exportingOffline"`
	ExportProgress    *offline.ExportProgress    `json:"exportProgress,omitempty"`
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
	MirrorOpts         mirror.Options
	InsightsCachePath  string
	AvatarCacheDir     string
	ConfigPath         string
	InitialOfflineDir  string
	DefaultOfflineDir  string
	SkipNetworkAvatars bool
	DisableWatch       bool
	WatchInterval      time.Duration
	ClientProbe        func() platform.ClientStatus
	OpenPath           func(string) error
	RevealPath         func(string) error
	OnLiveUpdate       func(LiveUpdate)
	OnExportProgress   func(offline.ExportProgress)
}

// Controller is the single deep runtime session module owning active data-source lifecycle
// (live mirror vs offline bundle), watcher scheduling, AppConfig persistence, cached client/doctor
// probing, path-sandboxed file actions, and cancellable offline bundle export.
type Controller struct {
	mu                 sync.Mutex
	switchMu           sync.Mutex
	mgr                *mirror.Manager
	eng                *engine.Engine
	exporter           *ExportRunner
	watchCancel        context.CancelFunc
	watchWG            sync.WaitGroup
	disableWatch       bool
	watchPeriod        time.Duration
	configPath         string
	initialOfflineDir  string
	defaultOffDir      string
	avatarCacheDir     string
	skipNetworkAvatars bool
	activeManifest     *offline.Manifest
	initError          string
	probeCache         platform.ClientStatus
	probeCacheAt       time.Time
	doctorCacheKey     string
	doctorCacheReport  crypto.DoctorReport
	doctorCacheAt      time.Time
	customSourceRoot   string
	clientProbe        func() platform.ClientStatus
	openPathFn         func(string) error
	revealPathFn       func(string) error
	onLiveUpdate       func(LiveUpdate)
	onExportProgress   func(offline.ExportProgress)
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
	return &Controller{
		mgr:                mgr,
		eng:                eng,
		exporter:           NewExportRunner(),
		disableWatch:       opts.DisableWatch,
		watchPeriod:        period,
		configPath:         cfgPath,
		initialOfflineDir:  strings.TrimSpace(opts.InitialOfflineDir),
		defaultOffDir:      strings.TrimSpace(opts.DefaultOfflineDir),
		avatarCacheDir:     strings.TrimSpace(opts.AvatarCacheDir),
		skipNetworkAvatars: opts.SkipNetworkAvatars,
		customSourceRoot:   strings.TrimSpace(opts.MirrorOpts.CustomRoot),
		clientProbe:        opts.ClientProbe,
		openPathFn:         opts.OpenPath,
		revealPathFn:       opts.RevealPath,
		onLiveUpdate:       opts.OnLiveUpdate,
		onExportProgress:   opts.OnExportProgress,
	}
}

// Engine returns the underlying query Engine for read-only data RPCs.
func (c *Controller) Engine() *engine.Engine {
	return c.eng
}

// IsOffline reports whether the session is currently serving a portable offline bundle.
func (c *Controller) IsOffline() bool {
	return c.eng.IsOffline()
}

// CustomSourceRoot returns the custom source root configured via --source (if any).
func (c *Controller) CustomSourceRoot() string {
	return c.customSourceRoot
}

// DefaultOfflineDir returns the default portable offline bundle directory.
func (c *Controller) DefaultOfflineDir() string {
	if c.defaultOffDir != "" {
		return c.defaultOffDir
	}
	return platform.DefaultOfflineBundleDir()
}

// ResolvePickerDefaultDir returns the best existing initial directory for an OS folder picker.
func (c *Controller) ResolvePickerDefaultDir(isExport bool) string {
	appCfg := c.loadAppConfig()
	defDir := c.DefaultOfflineDir()
	var candidates []string
	if isExport {
		candidates = []string{appCfg.LastExportDir, filepath.Dir(defDir), platform.RealUserHome()}
	} else {
		candidates = []string{appCfg.OfflineBundleDir, appCfg.LastExportDir, defDir, filepath.Dir(defDir), platform.RealUserHome()}
	}
	for _, cand := range uniqueNonEmptyStrings(candidates...) {
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand
		}
	}
	return ""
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

func (c *Controller) emitExportProgress(p offline.ExportProgress) {
	if c.onExportProgress != nil {
		c.onExportProgress(p)
	}
}

// Init resolves the initial data source in priority order:
// 1) explicit --offline flag, 2) persisted AppConfig offline preference,
// 3) live WeCom mirrors (+ watcher), 4) auto-discovered local offline bundle when WeCom is absent.
func (c *Controller) Init(ctx context.Context) error {
	if c.initialOfflineDir != "" {
		manifest, err := c.eng.SwitchToOffline(ctx, c.initialOfflineDir)
		if err != nil {
			c.mu.Lock()
			c.initError = fmt.Sprintf("无法打开指定的离线副本 (%s): %v", c.initialOfflineDir, err)
			c.mu.Unlock()
			return err
		}
		c.mu.Lock()
		c.activeManifest = manifest
		c.initError = ""
		c.mu.Unlock()
		return nil
	}

	appCfg := c.loadAppConfig()
	if appCfg.DataSourceMode == platform.DataSourceOffline && appCfg.OfflineBundleDir != "" {
		if _, err := offline.ValidateBundleDir(appCfg.OfflineBundleDir); err == nil {
			if manifest, serr := c.eng.SwitchToOffline(ctx, appCfg.OfflineBundleDir); serr == nil {
				c.mu.Lock()
				c.activeManifest = manifest
				c.mu.Unlock()
				return nil
			}
		}
	}

	liveErr := c.eng.Open(ctx)
	if liveErr == nil {
		c.StartWatcher()
		return nil
	}

	if !c.probeClient().Installed {
		candidates := uniqueNonEmptyStrings(appCfg.OfflineBundleDir, appCfg.LastExportDir, c.DefaultOfflineDir())
		for _, cand := range candidates {
			if _, verr := offline.ValidateBundleDir(cand); verr != nil {
				continue
			}
			if manifest, serr := c.eng.SwitchToOffline(ctx, cand); serr == nil {
				c.mu.Lock()
				c.activeManifest = manifest
				c.mu.Unlock()
				return nil
			}
		}
	}

	return liveErr
}

// StartWatcher starts the periodic live mirror watcher if enabled and not in offline mode.
func (c *Controller) StartWatcher() {
	c.mu.Lock()
	if c.disableWatch || c.watchCancel != nil || c.eng.IsOffline() {
		c.mu.Unlock()
		return
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	c.watchCancel = cancel
	period := c.watchPeriod
	c.watchWG.Add(1)
	c.mu.Unlock()

	go func() {
		defer c.watchWG.Done()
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
	c.watchCancel = nil
	c.mu.Unlock()

	if cancel != nil {
		cancel()
		c.watchWG.Wait()
	}
}

// Shutdown stops background watchers and exports, and closes Engine and mirror.Manager cleanly.
func (c *Controller) Shutdown() {
	c.StopWatcher()
	c.exporter.CancelAndWait()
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
	defOffDir := c.DefaultOfflineDir()

	exePath := "./wememo"
	if p, err := os.Executable(); err == nil && p != "" {
		exePath = p
	}

	c.mu.Lock()
	activeManifest := cloneManifest(c.activeManifest)
	initErr := c.initError
	c.mu.Unlock()

	expState := c.exporter.State()

	mode := ms.DataSourceMode
	if mode == "" {
		mode = platform.DataSourceLive
	}

	var manifest *offline.Manifest
	if mode == platform.DataSourceOffline {
		if activeManifest != nil {
			manifest = activeManifest
		} else if ms.OfflineBundleDir != "" {
			if m, err := offline.ValidateBundleDir(ms.OfflineBundleDir); err == nil {
				manifest = m
			}
		}
	} else {
		for _, cand := range uniqueNonEmptyStrings(appCfg.LastExportDir, appCfg.OfflineBundleDir, defOffDir) {
			if m, err := offline.ValidateBundleDir(cand); err == nil {
				manifest = m
				break
			}
		}
	}

	profileHash := ms.ProfileHash
	if profileHash == "" && mode == platform.DataSourceOffline && manifest != nil {
		profileHash = manifest.ProfileHash
	}

	lastErr := ms.LastError
	if lastErr == "" && initErr != "" {
		lastErr = initErr
	}

	st := AppStatus{
		Client:            client,
		MirrorState:       ms.State,
		Ready:             ms.Ready,
		NeedsKey:          ms.NeedsKey,
		KeyExtractCmd:     crypto.KeyExtractCommand(exePath),
		ProfileHash:       profileHash,
		SaasHash:          ms.SaasHash,
		MediaBaseURL:      c.eng.MediaBaseURL(),
		LastRefreshUnix:   ms.LastRefreshUnix,
		LastRefreshText:   formatRefreshTime(ms.LastRefreshUnix),
		LastRefreshMs:     ms.LastRefreshMs,
		Counts:            c.eng.Counts(),
		SelfUser:          c.eng.SelfUser(),
		DBStatuses:        ms.DBStatuses,
		LastError:         lastErr,
		DataSourceMode:    mode,
		OfflineBundleDir:  ms.OfflineBundleDir,
		DefaultOfflineDir: defOffDir,
		LastExportDir:     appCfg.LastExportDir,
		OfflineManifest:   manifest,
		ExportingOffline:  expState.Running,
		ExportProgress:    expState.Progress,
	}

	if ms.NeedsKey && mode != platform.DataSourceOffline {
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
				rep := crypto.RunDoctor(lockedPaths)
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
	if c.eng.IsOffline() {
		after := c.eng.MirrorStatus()
		return RefreshResult{
			Changed:         []string{},
			ElapsedMs:       time.Since(start).Milliseconds(),
			LastRefreshUnix: after.LastRefreshUnix,
			LastRefreshText: formatRefreshTime(after.LastRefreshUnix),
			Counts:          c.eng.Counts(),
		}, nil
	}
	ms := c.eng.MirrorStatus()

	var changed []string
	var err error
	if ms.State == mirror.StateUninitialized || ms.State == mirror.StateError {
		err = c.eng.Open(ctx)
		if err != nil {
			return RefreshResult{}, err
		}
		c.mu.Lock()
		c.initError = ""
		c.mu.Unlock()
		c.StartWatcher()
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

// StartOfflineExport launches an asynchronous, cancellable portable offline bundle export from
// the active live mirrors, streaming throttled progress via OnExportProgress.
func (c *Controller) StartOfflineExport(_ context.Context, req OfflineExportReq) error {
	c.switchMu.Lock()
	defer c.switchMu.Unlock()

	if c.eng.IsOffline() {
		return errors.New("当前处于离线模式，请先切换回实时模式再导出离线副本")
	}
	if !c.eng.MirrorStatus().Ready {
		return errors.New("实时数据库尚未就绪，请先完成本机解密或刷新后再导出")
	}

	appCfg := c.loadAppConfig()
	targetDir := strings.TrimSpace(req.TargetDir)
	if targetDir == "" {
		targetDir = strings.TrimSpace(appCfg.LastExportDir)
	}
	if targetDir == "" {
		targetDir = c.DefaultOfflineDir()
	}
	if abs, err := filepath.Abs(targetDir); err == nil {
		targetDir = filepath.Clean(abs)
	} else {
		targetDir = filepath.Clean(targetDir)
	}

	if layout := c.eng.Layout(); layout != nil {
		for _, protected := range []string{layout.ContainerRoot, layout.WeComRoot, layout.ProfileDir} {
			if protected != "" && storage.IsWithinDir(protected, targetDir) {
				return errors.New("导出目录不能位于企微数据目录内部")
			}
		}
	}

	initProg := offline.ExportProgress{
		Stage:      "db",
		StageLabel: "准备导出",
		Percent:    0,
		Detail:     "正在初始化离线副本导出…",
		BundleDir:  targetDir,
	}

	return c.exporter.Start(
		initProg,
		100*time.Millisecond,
		c.emitExportProgress,
		func(_ *offline.Manifest, outDir string) {
			updatedCfg := c.loadAppConfig()
			updatedCfg.LastExportDir = outDir
			_ = c.saveAppConfig(updatedCfg)
		},
		func(exportCtx context.Context, report func(offline.ExportProgress)) (*offline.Manifest, string, error) {
			manifest, err := c.eng.ExportOfflineBundle(exportCtx, offline.ExportOptions{
				TargetDir:          targetDir,
				IncludeLargeFiles:  req.IncludeLargeFiles,
				AvatarCacheDir:     c.avatarCacheDir,
				SkipNetworkAvatars: c.skipNetworkAvatars || req.SkipNetworkAvatars,
				OnProgress:         report,
			})
			return manifest, targetDir, err
		},
	)
}

// CancelOfflineExport cancels an active background offline bundle export if one is running.
func (c *Controller) CancelOfflineExport() error {
	c.exporter.Cancel()
	return nil
}

// SwitchDataSource switches cleanly between "live" WeCom mirrors and "offline" portable bundle mode,
// persisting the user's choice in config.json and emitting LiveUpdate.
func (c *Controller) SwitchDataSource(ctx context.Context, mode string, bundleDir string) (AppStatus, error) {
	c.switchMu.Lock()
	defer c.switchMu.Unlock()
	c.invalidateProbeCache()

	if c.exporter.Running() {
		return AppStatus{}, errors.New("正在导出离线副本，请等待完成后再切换数据源")
	}

	targetMode := strings.ToLower(strings.TrimSpace(mode))
	switch targetMode {
	case platform.DataSourceOffline:
		appCfg := c.loadAppConfig()
		dir := strings.TrimSpace(bundleDir)
		if dir == "" {
			for _, cand := range uniqueNonEmptyStrings(appCfg.OfflineBundleDir, appCfg.LastExportDir, c.DefaultOfflineDir()) {
				if _, err := offline.ValidateBundleDir(cand); err == nil {
					dir = cand
					break
				}
			}
			if dir == "" {
				dir = c.DefaultOfflineDir()
			}
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = filepath.Clean(abs)
		} else {
			dir = filepath.Clean(dir)
		}

		if _, err := offline.ValidateBundleDir(dir); err != nil {
			return AppStatus{}, err
		}

		c.StopWatcher()
		manifest, err := c.eng.SwitchToOffline(ctx, dir)
		if err != nil {
			ms := c.eng.MirrorStatus()
			if !c.eng.IsOffline() && (ms.Ready || ms.NeedsKey) {
				c.StartWatcher()
			}
			return AppStatus{}, err
		}

		c.mu.Lock()
		c.activeManifest = manifest
		c.initError = ""
		c.mu.Unlock()

		appCfg.DataSourceMode = platform.DataSourceOffline
		appCfg.OfflineBundleDir = dir
		_ = c.saveAppConfig(appCfg)

		ms := c.eng.MirrorStatus()
		c.emitLiveUpdate(LiveUpdate{
			ChangedDBs:      []string{"datasource"},
			LastRefreshUnix: ms.LastRefreshUnix,
			LastRefreshText: formatRefreshTime(ms.LastRefreshUnix),
			Counts:          c.eng.Counts(),
		})
		return c.GetAppStatus(), nil

	case platform.DataSourceLive:
		if err := c.eng.SwitchToLive(ctx); err != nil {
			return AppStatus{}, err
		}

		c.mu.Lock()
		c.activeManifest = nil
		c.initError = ""
		c.mu.Unlock()

		ms := c.eng.MirrorStatus()
		if ms.Ready || ms.NeedsKey {
			c.StartWatcher()
		}

		appCfg := c.loadAppConfig()
		appCfg.DataSourceMode = platform.DataSourceLive
		_ = c.saveAppConfig(appCfg)

		c.emitLiveUpdate(LiveUpdate{
			ChangedDBs:      []string{"datasource"},
			LastRefreshUnix: ms.LastRefreshUnix,
			LastRefreshText: formatRefreshTime(ms.LastRefreshUnix),
			Counts:          c.eng.Counts(),
		})
		return c.GetAppStatus(), nil

	default:
		return AppStatus{}, fmt.Errorf("不支持的数据源模式: %s", mode)
	}
}

// OpenOfflineBundleDir opens the specified (or active/default) offline bundle directory in the OS file manager,
// strictly rejecting macOS .app bundles and arbitrary unvalidated directories.
func (c *Controller) OpenOfflineBundleDir(dir string) error {
	appCfg := c.loadAppConfig()
	knownDirs := uniqueNonEmptyStrings(c.eng.OfflineBundleDir(), appCfg.LastExportDir, appCfg.OfflineBundleDir, c.DefaultOfflineDir())

	target := strings.TrimSpace(dir)
	if target == "" {
		for _, cand := range knownDirs {
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				target = cand
				break
			}
		}
		if target == "" {
			target = c.DefaultOfflineDir()
		}
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return errors.New("无效的离线副本目录路径")
	}
	absTarget = filepath.Clean(absTarget)

	if hasAppBundleSegment(absTarget) {
		return errors.New("拒绝打开应用程序包路径")
	}
	st, err := os.Stat(absTarget)
	if err != nil || !st.IsDir() {
		return errors.New("离线副本目录不存在，请先导出或选择有效的离线副本")
	}
	realTarget := absTarget
	if resolved, rerr := filepath.EvalSymlinks(absTarget); rerr == nil {
		realTarget = filepath.Clean(resolved)
		if hasAppBundleSegment(realTarget) {
			return errors.New("拒绝打开应用程序包路径")
		}
	}

	allowed := false
	for _, cand := range knownDirs {
		if sameResolvedDir(cand, realTarget) {
			allowed = true
			break
		}
	}
	if !allowed {
		if _, verr := offline.ValidateBundleDir(realTarget); verr == nil {
			allowed = true
		}
	}
	if !allowed {
		return errors.New("仅允许打开已验证的离线副本目录")
	}

	return c.openPath(absTarget)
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

func cloneManifest(m *offline.Manifest) *offline.Manifest {
	if m == nil {
		return nil
	}
	cp := *m
	if len(m.DBFiles) > 0 {
		cp.DBFiles = append([]string(nil), m.DBFiles...)
	}
	return &cp
}
