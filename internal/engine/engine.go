package engine

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"wememo/internal/analytics"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/offline"
	"wememo/internal/platform"
	"wememo/internal/protobuf"
	"wememo/internal/storage"
)

// Options configures a direct-DB Engine instance.
type Options struct {
	Manager           *mirror.Manager
	Resolver          *media.Resolver
	MediaServer       *media.MediaServer
	InsightsCachePath string
	AvatarCacheDir    string
}

type convKey struct {
	rid      int64
	convType int
}

type deptRecord struct {
	RID       int64
	ParentRID int64
	Name      string
	UserCount int
	HasChild  bool
	DispOrder int
}

type convIndex struct {
	lid              int64
	rid              int64
	peerUID          int64
	summary          ConvSummary
	creatorUID       int64
	extras           protobuf.ConvExtras
	members          []protobuf.ConvMember
	memberSearchBlob string
	titlePinyin      *pinyinIndex
	remarkPinyin     *pinyinIndex
	memberPinyins    []*pinyinIndex
}

// engineState is an immutable in-memory snapshot swapped atomically on Reload.
type engineState struct {
	selfUID          int64
	userNames        map[int64]string
	userJobs         map[int64]string
	userAvatars      map[int64]string
	userMobiles      map[int64]string
	userPhones       map[int64]string
	userRemarks      map[int64]string
	userWorkStatuses map[int64]string
	userPrimaryDept  map[int64]int64

	deptByRID          map[int64]deptRecord
	appInfoToLID       map[string]int64
	convList           []*convIndex
	convByLID          map[int64]*convIndex
	convByKey          map[convKey]*convIndex
	dmConvByPeerUID    map[int64]int64
	groupConvsByMember map[int64][]int64

	userPinyinOnce    sync.Once
	userNamePinyins   map[int64]*pinyinIndex
	userRemarkPinyins map[int64]*pinyinIndex

	hasVMContent bool
	counts       EngineCounts
}

func newEmptyState() *engineState {
	return &engineState{
		userNames:          make(map[int64]string),
		userJobs:           make(map[int64]string),
		userAvatars:        make(map[int64]string),
		userMobiles:        make(map[int64]string),
		userPhones:         make(map[int64]string),
		userRemarks:        make(map[int64]string),
		userWorkStatuses:   make(map[int64]string),
		userPrimaryDept:    make(map[int64]int64),
		deptByRID:          make(map[int64]deptRecord),
		appInfoToLID:       make(map[string]int64),
		convByLID:          make(map[int64]*convIndex),
		convByKey:          make(map[convKey]*convIndex),
		dmConvByPeerUID:    make(map[int64]int64),
		groupConvsByMember: make(map[int64][]int64),
	}
}

func (st *engineState) ensureUserPinyins() {
	st.userPinyinOnce.Do(func() {
		st.userNamePinyins = make(map[int64]*pinyinIndex, len(st.userNames))
		for uid, name := range st.userNames {
			if p := buildPinyinIndex(name); p != nil {
				st.userNamePinyins[uid] = p
			}
		}
		st.userRemarkPinyins = make(map[int64]*pinyinIndex, len(st.userRemarks))
		for uid, rem := range st.userRemarks {
			if p := buildPinyinIndex(rem); p != nil {
				st.userRemarkPinyins[uid] = p
			}
		}
	})
}

// Engine executes direct SQL queries over mirrored WeCom SQLite databases and
// maintains fast lightweight in-memory lookup indexes for sub-millisecond UI responsiveness.
type Engine struct {
	mu                sync.RWMutex
	reloadMu          sync.Mutex
	mgr               *mirror.Manager
	resolver          *media.Resolver
	mediaServer       *media.MediaServer
	ownsMediaServer   bool
	offlineMediaDB    *sql.DB
	offlineBundleDir  string
	insightsCachePath string
	avatarCacheDir    string
	state             *engineState
	stateEpoch        uint64
	glimmerStats     *analytics.Stats
}

// New constructs a new Engine backed by opts.Manager. Call Open(ctx) before querying.
func New(opts Options) *Engine {
	cachePath := strings.TrimSpace(opts.InsightsCachePath)
	if cachePath == "" {
		cachePath = analytics.DefaultCachePath()
	}
	avatarCacheDir := strings.TrimSpace(opts.AvatarCacheDir)
	if avatarCacheDir == "" {
		avatarCacheDir = platform.AvatarCacheDir()
	}
	return &Engine{
		mgr:               opts.Manager,
		resolver:          opts.Resolver,
		mediaServer:       opts.MediaServer,
		insightsCachePath: cachePath,
		avatarCacheDir:    avatarCacheDir,
		state:             newEmptyState(),
	}
}

// Open initializes the underlying mirror manager (if uninitialized or recovering from error),
// media resolver, loopback media server, and warm in-memory lookup indexes.
func (e *Engine) Open(ctx context.Context) error {
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()

	if e.mgr != nil {
		state := e.mgr.Status().State
		if state == mirror.StateUninitialized || state == mirror.StateError {
			if err := e.mgr.Open(ctx); err != nil {
				return err
			}
		}
	}
	return e.reloadLocked(ctx)
}

func (e *Engine) ensureMedia() error {
	e.mu.RLock()
	mgr := e.mgr
	res := e.resolver
	srv := e.mediaServer
	curOffDir := e.offlineBundleDir
	curOffDB := e.offlineMediaDB
	avatarCacheDir := e.avatarCacheDir
	e.mu.RUnlock()

	if mgr != nil && mgr.IsOffline() {
		bundleDir := mgr.OfflineBundleDir()
		createdRes := false
		if res == nil {
			res = media.NewResolver(media.ResolverConfig{})
			createdRes = true
		}
		var newSrv *media.MediaServer
		if srv == nil {
			var err error
			newSrv, err = media.NewMediaServer(res)
			if err != nil {
				return err
			}
			srv = newSrv
		}

		needOpenOffDB := curOffDir != bundleDir || curOffDB == nil
		var openedOffDB *sql.DB
		if needOpenOffDB && bundleDir != "" {
			idxPath := filepath.Join(bundleDir, "db", "offline_media.sqlite")
			if db, err := openOfflineReadOnlySQLite(idxPath); err == nil {
				openedOffDB = db
			}
		}

		var oldOffDB *sql.DB
		var unusedSrv *media.MediaServer
		e.mu.Lock()
		if createdRes && e.resolver == nil {
			e.resolver = res
		} else if e.resolver != nil {
			res = e.resolver
		}
		if newSrv != nil {
			if e.mediaServer == nil {
				e.mediaServer = newSrv
				e.ownsMediaServer = true
				srv = newSrv
			} else {
				unusedSrv = newSrv
				srv = e.mediaServer
			}
		}
		if needOpenOffDB {
			oldOffDB = e.offlineMediaDB
			e.offlineMediaDB = openedOffDB
			e.offlineBundleDir = bundleDir
		} else {
			openedOffDB = e.offlineMediaDB
		}
		e.mu.Unlock()

		if oldOffDB != nil {
			_ = oldOffDB.Close()
		}
		if unusedSrv != nil {
			_ = unusedSrv.Close()
		}

		res.SetOfflineBundle(bundleDir, openedOffDB)
		if srv != nil {
			srv.SetOfflineMode(true, filepath.Join(bundleDir, "avatars"))
			srv.SetVideoCacheDir(platform.VideoCacheDir())
		}
		return nil
	}

	// Live mode: release any previously opened offline media index handle.
	if curOffDB != nil || curOffDir != "" {
		e.mu.Lock()
		oldOffDB := e.offlineMediaDB
		e.offlineMediaDB = nil
		e.offlineBundleDir = ""
		e.mu.Unlock()
		if oldOffDB != nil {
			_ = oldOffDB.Close()
		}
	}

	var fmDB, siDB *sql.DB
	var layout *platform.WeComLayout
	if mgr != nil {
		fmDB = mgr.DB(mirror.DBFileMapping)
		siDB = mgr.DB(mirror.DBLocalStorageIndex)
		layout = mgr.Layout()
	}

	// Construct or reconfigure Resolver OUTSIDE e.mu.Lock() so RefreshIndex() WalkDir never blocks readers.
	// On routine 30s Reload() when resolver is already live and configured, only SetDBs() runs (no WalkDir).
	createdRes := false
	if res == nil {
		var cfg media.ResolverConfig
		if layout != nil {
			cfg.ContainerRoot = layout.ContainerRoot
			cfg.WeComRoot = layout.WeComRoot
			cfg.ProfileDir = layout.ProfileDir
			cfg.CacheDir = layout.CacheDir
		}
		cfg.FileMappingDB = fmDB
		cfg.StorageIndexDB = siDB
		res = media.NewResolver(cfg)
		createdRes = true
	} else {
		wasOffline := res.IsOffline()
		if layout != nil && (wasOffline || res.ContainerRoot() == "") {
			res.ConfigureLive(media.ResolverConfig{
				ContainerRoot:  layout.ContainerRoot,
				WeComRoot:      layout.WeComRoot,
				ProfileDir:     layout.ProfileDir,
				CacheDir:       layout.CacheDir,
				FileMappingDB:  fmDB,
				StorageIndexDB: siDB,
			})
		} else {
			if wasOffline {
				res.ClearOfflineBundle()
			}
			res.SetDBs(fmDB, siDB)
		}
	}

	var newSrv *media.MediaServer
	if srv == nil && res != nil {
		var err error
		newSrv, err = media.NewMediaServer(res)
		if err != nil {
			return err
		}
		srv = newSrv
	}

	var unusedSrv *media.MediaServer
	e.mu.Lock()
	if createdRes && e.resolver == nil {
		e.resolver = res
	} else if e.resolver != nil {
		res = e.resolver
	}
	if newSrv != nil {
		if e.mediaServer == nil {
			e.mediaServer = newSrv
			e.ownsMediaServer = true
			srv = newSrv
		} else {
			unusedSrv = newSrv
			srv = e.mediaServer
		}
	}
	e.mu.Unlock()

	if unusedSrv != nil {
		_ = unusedSrv.Close()
	}

	if srv != nil {
		srv.SetOfflineMode(false, "")
		if avatarCacheDir != "" {
			srv.SetAvatarCacheDir(avatarCacheDir)
		}
		srv.SetVideoCacheDir(platform.VideoCacheDir())
	}
	return nil
}

func openOfflineReadOnlySQLite(path string) (*sql.DB, error) {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return nil, os.ErrNotExist
	}
	return storage.OpenReadOnlySQLite(context.Background(), path, 4, 2)
}

// SwitchToOffline validates bundleDir, opens its plaintext SQLite databases read-only,
// reconfigures media/avatar delivery into air-gapped offline mode, and reloads in-memory indexes.
func (e *Engine) SwitchToOffline(ctx context.Context, bundleDir string) (*offline.Manifest, error) {
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()

	if e.mgr == nil {
		return nil, errors.New("镜像管理器未初始化")
	}
	manifest, err := offline.ValidateBundleDir(bundleDir)
	if err != nil {
		return nil, err
	}
	if err := e.mgr.OpenOfflineBundle(ctx, bundleDir); err != nil {
		return nil, err
	}

	e.mu.Lock()
	oldOffDB := e.offlineMediaDB
	e.offlineMediaDB = nil
	e.offlineBundleDir = ""
	e.stateEpoch++
	e.glimmerStats = nil
	e.mu.Unlock()
	if oldOffDB != nil {
		_ = oldOffDB.Close()
	}

	if err := e.reloadLocked(ctx); err != nil {
		return nil, err
	}
	return manifest, nil
}

// SwitchToLive switches the underlying Manager back to live WeCom mirror mode,
// closes any offline media index handle, reconfigures live media resolution, and reloads indexes.
func (e *Engine) SwitchToLive(ctx context.Context) error {
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()

	if e.mgr == nil {
		return errors.New("镜像管理器未初始化")
	}
	if err := e.mgr.SwitchToLive(ctx); err != nil {
		return err
	}

	e.mu.Lock()
	oldOffDB := e.offlineMediaDB
	e.offlineMediaDB = nil
	e.offlineBundleDir = ""
	e.stateEpoch++
	e.glimmerStats = nil
	e.mu.Unlock()
	if oldOffDB != nil {
		_ = oldOffDB.Close()
	}

	return e.reloadLocked(ctx)
}

// Close releases resources owned by Engine (such as the loopback MediaServer and offline media index DB).
// It does not close mirror.Manager because ownership stays with the caller.
func (e *Engine) Close() error {
	e.mu.Lock()
	srv := e.mediaServer
	owns := e.ownsMediaServer
	offDB := e.offlineMediaDB
	e.mediaServer = nil
	e.ownsMediaServer = false
	e.offlineMediaDB = nil
	e.offlineBundleDir = ""
	e.mu.Unlock()

	var firstErr error
	if offDB != nil {
		if err := offDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if owns && srv != nil {
		if err := srv.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Resolver returns the container media Resolver.
func (e *Engine) Resolver() *media.Resolver {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.resolver
}

// MediaServer returns the loopback HTTP/1.1 MediaServer.
func (e *Engine) MediaServer() *media.MediaServer {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.mediaServer
}

// MediaBaseURL returns the active loopback MediaServer origin URL.
func (e *Engine) MediaBaseURL() string {
	e.mu.RLock()
	srv := e.mediaServer
	e.mu.RUnlock()
	if srv == nil {
		return ""
	}
	return srv.BaseURL()
}

// IsOffline reports whether the underlying mirror manager is serving a portable offline bundle.
func (e *Engine) IsOffline() bool {
	if e == nil || e.mgr == nil {
		return false
	}
	return e.mgr.IsOffline()
}

// OfflineBundleDir returns the active offline bundle directory, or "" in live mode.
func (e *Engine) OfflineBundleDir() string {
	if e == nil || e.mgr == nil {
		return ""
	}
	return e.mgr.OfflineBundleDir()
}

// Layout returns the active discovered WeCom layout, or nil if unavailable.
func (e *Engine) Layout() *platform.WeComLayout {
	if e == nil || e.mgr == nil {
		return nil
	}
	return e.mgr.Layout()
}

// MirrorStatus returns a snapshot of the underlying mirror manager status.
func (e *Engine) MirrorStatus() mirror.MirrorStatus {
	if e == nil || e.mgr == nil {
		return mirror.MirrorStatus{}
	}
	return e.mgr.Status()
}

// SyncMediaIndexes refreshes the on-disk media cache index when file mapping or storage index DBs changed.
func (e *Engine) SyncMediaIndexes(changedDBs []string) {
	if e == nil || len(changedDBs) == 0 {
		return
	}
	for _, dbName := range changedDBs {
		if dbName == mirror.DBFileMapping || dbName == mirror.DBLocalStorageIndex {
			if r := e.Resolver(); r != nil {
				_ = r.RefreshIndex()
			}
			return
		}
	}
}

// RefreshAndReload refreshes mirrored WeCom DBs, updates media indexes when relevant DBs changed,
// and reloads warm in-memory lookup indexes.
func (e *Engine) RefreshAndReload(ctx context.Context) ([]string, error) {
	if e == nil || e.mgr == nil {
		return nil, errors.New("镜像管理器未初始化")
	}
	changed, err := e.mgr.Refresh(ctx)
	if err != nil {
		return nil, err
	}
	e.SyncMediaIndexes(changed)
	if err := e.Reload(ctx); err != nil {
		return nil, err
	}
	return changed, nil
}

// WatchMirror runs the underlying mirror watcher and invokes onChanged after syncing media indexes
// and reloading the engine snapshot whenever one or more mirrored DBs update live.
func (e *Engine) WatchMirror(ctx context.Context, period time.Duration, onChanged func(changed []string)) {
	if e == nil || e.mgr == nil {
		return
	}
	e.mgr.Watch(ctx, period, func(changed []string) {
		if len(changed) == 0 || e.mgr.IsOffline() || ctx.Err() != nil {
			return
		}
		if err := e.Reload(ctx); err != nil {
			return
		}
		e.SyncMediaIndexes(changed)
		if onChanged != nil {
			onChanged(changed)
		}
	})
}

// ExportOfflineBundle exports a portable offline bundle from the active live mirror,
// automatically precomputing Glimmer (拾光) stats and passing Engine's media resolver & avatar fetcher.
func (e *Engine) ExportOfflineBundle(ctx context.Context, opts offline.ExportOptions) (*offline.Manifest, error) {
	if e == nil || e.mgr == nil {
		return nil, errors.New("镜像管理器未初始化")
	}
	insights, _ := e.GetGlimmerStats()
	return offline.ExportBundle(
		ctx,
		e.mgr,
		e.Resolver(),
		e.MediaServer(),
		insights,
		opts,
	)
}

// Counts returns high-level entity counts from the latest loaded snapshot.
func (e *Engine) Counts() EngineCounts {
	return e.snapshot().counts
}

// SelfUID returns the detected current user UID.
func (e *Engine) SelfUID() int64 {
	return e.snapshot().selfUID
}

// SelfUser returns the resolved profile summary (including avatar URL) for the current user.
func (e *Engine) SelfUser() *MiniUser {
	st := e.snapshot()
	if st.selfUID <= 0 {
		return nil
	}
	u := e.miniUser(st, st.selfUID)
	return &u
}

func (e *Engine) snapshot() *engineState {
	e.mu.RLock()
	st := e.state
	e.mu.RUnlock()
	if st == nil {
		return newEmptyState()
	}
	return st
}

// Reload rebuilds the lightweight in-memory lookup indexes from the currently mirrored
// SQLite handles and atomically swaps them into service.
func (e *Engine) Reload(ctx context.Context) error {
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()
	return e.reloadLocked(ctx)
}

func (e *Engine) reloadLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.ensureMedia(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	e.mu.RLock()
	mgr := e.mgr
	resolver := e.resolver
	mediaSrv := e.mediaServer
	e.mu.RUnlock()

	if mgr == nil {
		return nil
	}

	isOffline := mgr.IsOffline()
	if resolver != nil && !isOffline {
		resolver.SetDBs(mgr.DB(mirror.DBFileMapping), mgr.DB(mirror.DBLocalStorageIndex))
	}

	st := newEmptyState()
	infoDB := mgr.DB(mirror.DBInfo)
	sessDB := mgr.DB(mirror.DBSession)

	if infoDB != nil {
		if err := infoDB.PingContext(ctx); err != nil {
			return err
		}
	}

	// Load Session.db, Info.db independent indexes, temp avatar listing, and favorites count concurrently.
	var (
		wg         sync.WaitGroup
		msgCounts  map[convKey]int
		totalMsgs  int
		tempFiles  map[string]struct{}
		appInfoErr error
		countsErr  error
	)

	// Task A: Session.db (USER, DEPARTMENT, MYHEAD)
	if sessDB != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			loadUsers(ctx, sessDB, st)
			loadDepartments(ctx, sessDB, st)
			loadPrimaryDepts(ctx, sessDB, st)
		}()
	}

	// Task B: Info.db MSG_APPINFO + VMCONTENT check
	if infoDB != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st.hasVMContent = tableExists(infoDB, "VMCONTENT_content")
			appInfoErr = loadAppInfoIndex(ctx, infoDB, st)
		}()

		// Task C: Info.db MESSAGE per-conversation counts + selfUID
		wg.Add(1)
		go func() {
			defer wg.Done()
			msgCounts, totalMsgs, countsErr = loadMessageCounts(ctx, infoDB)
			st.selfUID = analytics.DetectSelfUID(infoDB, sessDB)
		}()
	} else if sessDB != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st.selfUID = analytics.DetectSelfUID(nil, sessDB)
		}()
	}

	// Task D: Single ReadDir snapshot of Cache/temp filenames to avoid thousands of negative stat/EvalSymlinks calls
	if resolver != nil && !isOffline {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tempFiles = listTempAvatarNames(resolver.CacheDir())
		}()
	}

	// Task E: Lightweight favorites count
	wg.Add(1)
	go func() {
		defer wg.Done()
		if colDB := mgr.DB(mirror.DBCollection); colDB != nil && tableExists(colDB, "tb_favorite") {
			_ = colDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tb_favorite`).Scan(&st.counts.Favorites)
		}
	}()

	wg.Wait()

	if err := ctx.Err(); err != nil {
		return err
	}
	if appInfoErr != nil {
		return appInfoErr
	}
	if countsErr != nil {
		return countsErr
	}

	// Load CONVERSATION after USER + msgCounts + tempFiles are ready.
	if infoDB != nil {
		st.counts.Messages = totalMsgs
		if err := e.loadConversations(ctx, infoDB, msgCounts, tempFiles, resolver, mediaSrv, st); err != nil {
			return err
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	st.counts.Users = len(st.userNames)
	st.counts.Departments = len(st.deptByRID)
	st.counts.Conversations = len(st.convList)

	e.mu.Lock()
	e.state = st
	e.stateEpoch++
	e.glimmerStats = nil
	e.mu.Unlock()
	return nil
}

func loadUsers(ctx context.Context, sessDB *sql.DB, st *engineState) {
	if !tableExists(sessDB, "USER") {
		return
	}
	hasJob := columnExists(sessDB, "USER", "job")
	hasAlias := columnExists(sessDB, "USER", "alias")
	hasAvatar := columnExists(sessDB, "USER", "avatarurl")
	hasMobile := columnExists(sessDB, "USER", "mobile")
	hasPhone := columnExists(sessDB, "USER", "phone")
	hasExtras := columnExists(sessDB, "USER", "extras")

	selJob := "''"
	if hasJob {
		selJob = "COALESCE(job, '')"
	}
	selAlias := "''"
	if hasAlias {
		selAlias = "COALESCE(alias, '')"
	}
	selAvatar := "''"
	if hasAvatar {
		selAvatar = "COALESCE(avatarurl, '')"
	}
	selMobile := "''"
	if hasMobile {
		selMobile = "COALESCE(mobile, '')"
	}
	selPhone := "''"
	if hasPhone {
		selPhone = "COALESCE(phone, '')"
	}
	selExtras := "NULL"
	if hasExtras {
		selExtras = "extras"
	}

	st.userNames = make(map[int64]string, 55000)
	st.userJobs = make(map[int64]string, 32000)
	st.userAvatars = make(map[int64]string, 40000)
	st.userMobiles = make(map[int64]string, 48000)
	st.userPhones = make(map[int64]string, 12000)

	q := `SELECT RID, COALESCE(name, ''), ` + selJob + `, ` + selAlias + `, ` + selAvatar + `, ` + selMobile + `, ` + selPhone + `, ` + selExtras + ` FROM USER`
	rows, err := sessDB.QueryContext(ctx, q)
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var rid int64
		var name, job, alias, avatar, mobile, phone string
		var extras []byte
		if err := rows.Scan(&rid, &name, &job, &alias, &avatar, &mobile, &phone, &extras); err != nil {
			continue
		}
		cleanName := fastTrimClean(name)
		if cleanName == "" {
			cleanName = fastTrimClean(alias)
		}
		if cleanName != "" {
			st.userNames[rid] = cleanName
		}
		if job != "" {
			if cleanJob := fastTrimClean(job); cleanJob != "" {
				st.userJobs[rid] = cleanJob
			}
		}
		if avatar != "" {
			st.userAvatars[rid] = strings.TrimSpace(avatar)
		}
		if mobile != "" {
			if cleanMobile := fastTrimClean(mobile); cleanMobile != "" {
				st.userMobiles[rid] = cleanMobile
			}
		}
		if phone != "" {
			if cleanPhone := fastTrimClean(phone); cleanPhone != "" {
				st.userPhones[rid] = cleanPhone
			}
		}
		if len(extras) > 0 {
			remark, workStatus := extractUserExtrasFast(extras)
			if remark != "" {
				st.userRemarks[rid] = remark
			}
			if workStatus != "" {
				st.userWorkStatuses[rid] = workStatus
			}
		}
	}
}

func fastTrimClean(s string) string {
	if s == "" {
		return ""
	}
	if !strings.ContainsRune(s, '\u200b') && !strings.ContainsRune(s, '\ufeff') {
		return strings.TrimSpace(s)
	}
	return protobuf.StripInvisibles(s)
}

// extractUserExtrasFast reads #21 (work status text) and #35 (remark)
// directly from raw protobuf wire bytes with minimal allocations for fast 52k-user warmup.
func extractUserExtrasFast(buf []byte) (remark, workStatus string) {
	off := 0
	n := len(buf)
	for off < n {
		tag, nextOff, err := protobuf.DecodeVarint(buf, off)
		if err != nil {
			return
		}
		off = nextOff
		num := int(tag >> 3)
		wt := int(tag & 7)
		switch wt {
		case protobuf.WireVarint:
			_, no, err := protobuf.DecodeVarint(buf, off)
			if err != nil {
				return
			}
			off = no
		case protobuf.WireFixed64:
			if off+8 > n {
				return
			}
			off += 8
		case protobuf.WireFixed32:
			if off+4 > n {
				return
			}
			off += 4
		case protobuf.WireBytes:
			sz, no, err := protobuf.DecodeVarint(buf, off)
			if err != nil {
				return
			}
			off = no
			if sz > uint64(n-off) {
				return
			}
			end := off + int(sz)
			if num == 35 && remark == "" {
				remark = protobuf.StripInvisibles(protobuf.DecodeUTF8(buf[off:end]))
			} else if num == 21 && workStatus == "" {
				wm := protobuf.FieldMap(buf[off:end])
				workStatus = protobuf.StripInvisibles(protobuf.FirstString(wm, 2))
			}
			off = end
		default:
			return
		}
	}
	return
}

func loadDepartments(ctx context.Context, sessDB *sql.DB, st *engineState) {
	if !tableExists(sessDB, "DEPARTMENT") {
		return
	}
	whereDel := ""
	if columnExists(sessDB, "DEPARTMENT", "to_be_del") {
		whereDel = " WHERE COALESCE(to_be_del, 0) = 0"
	}
	q := `SELECT RID, COALESCE(name, ''), COALESCE(parent_RID, 0), COALESCE(usercount, 0), COALESCE(haschild, 0), COALESCE(disporder, 0) FROM DEPARTMENT` + whereDel
	rows, err := sessDB.QueryContext(ctx, q)
	if err != nil {
		return
	}
	defer rows.Close()

	st.deptByRID = make(map[int64]deptRecord, 12000)
	for rows.Next() {
		var rec deptRecord
		var hasChild int
		if err := rows.Scan(&rec.RID, &rec.Name, &rec.ParentRID, &rec.UserCount, &hasChild, &rec.DispOrder); err != nil {
			continue
		}
		rec.Name = fastTrimClean(rec.Name)
		rec.HasChild = hasChild != 0
		st.deptByRID[rec.RID] = rec
	}
}

func loadPrimaryDepts(ctx context.Context, sessDB *sql.DB, st *engineState) {
	if !tableExists(sessDB, "MYHEAD") {
		return
	}
	whereDel := ""
	if columnExists(sessDB, "MYHEAD", "to_be_del") {
		whereDel = " WHERE COALESCE(to_be_del, 0) = 0"
	}
	rows, err := sessDB.QueryContext(ctx, `SELECT UID, departmentid FROM MYHEAD`+whereDel)
	if err != nil {
		return
	}
	defer rows.Close()

	st.userPrimaryDept = make(map[int64]int64, 55000)
	for rows.Next() {
		var uid, deptID int64
		if err := rows.Scan(&uid, &deptID); err != nil {
			continue
		}
		if uid > 0 && deptID > 0 {
			if _, exists := st.userPrimaryDept[uid]; !exists {
				st.userPrimaryDept[uid] = deptID
			}
		}
	}
}

func loadAppInfoIndex(ctx context.Context, infoDB *sql.DB, st *engineState) error {
	if !tableExists(infoDB, "MSG_APPINFO") {
		return nil
	}
	rows, err := infoDB.QueryContext(ctx, `SELECT lid, appinfo FROM MSG_APPINFO WHERE appinfo IS NOT NULL AND length(appinfo) > 0`)
	if err != nil {
		return err
	}
	defer rows.Close()

	st.appInfoToLID = make(map[string]int64, 140000)
	for rows.Next() {
		var lid int64
		var raw []byte
		if err := rows.Scan(&lid, &raw); err != nil || lid <= 0 || len(raw) == 0 {
			continue
		}
		key := decodeAppInfoBytesFast(raw)
		if key != "" {
			st.appInfoToLID[key] = lid
		}
	}
	return rows.Err()
}

func decodeAppInfoBytesFast(raw []byte) string {
	return protobuf.DecodeAppInfoKey(raw)
}

func loadMessageCounts(ctx context.Context, infoDB *sql.DB) (map[convKey]int, int, error) {
	msgCounts := make(map[convKey]int, 1024)
	totalMsgs := 0
	if !tableExists(infoDB, "MESSAGE") {
		return msgCounts, 0, nil
	}
	cRows, err := infoDB.QueryContext(ctx, `SELECT conv_id, COALESCE(message_type, 0), COUNT(*) FROM MESSAGE GROUP BY conv_id, message_type`)
	if err != nil {
		return nil, 0, err
	}
	defer cRows.Close()
	for cRows.Next() {
		var cid int64
		var mt, cnt int
		if err := cRows.Scan(&cid, &mt, &cnt); err == nil {
			msgCounts[convKey{rid: cid, convType: mt}] = cnt
			totalMsgs += cnt
		}
	}
	if err := cRows.Err(); err != nil {
		return nil, 0, err
	}
	return msgCounts, totalMsgs, nil
}

func listTempAvatarNames(cacheDir string) map[string]struct{} {
	if cacheDir == "" {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(cacheDir, "temp"))
	if err != nil {
		return nil
	}
	out := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			out[e.Name()] = struct{}{}
		}
	}
	return out
}

func (e *Engine) loadConversations(ctx context.Context, infoDB *sql.DB, msgCounts map[convKey]int, tempFiles map[string]struct{}, resolver *media.Resolver, mediaSrv *media.MediaServer, st *engineState) error {
	if !tableExists(infoDB, "CONVERSATION") {
		return nil
	}

	hasCreater := columnExists(infoDB, "CONVERSATION", "creater_id")
	hasSticky := columnExists(infoDB, "CONVERSATION", "is_sticky")
	hasExited := columnExists(infoDB, "CONVERSATION", "exited")
	hasHidden := columnExists(infoDB, "CONVERSATION", "hidden")
	hasSortTime := columnExists(infoDB, "CONVERSATION", "sort_time")
	hasModifyTime := columnExists(infoDB, "CONVERSATION", "modify_time")
	hasLastMsg := columnExists(infoDB, "CONVERSATION", "last_message_content")
	hasExtras := columnExists(infoDB, "CONVERSATION", "extras")
	hasMembers := columnExists(infoDB, "CONVERSATION", "member_bin")

	selCreater := "0"
	if hasCreater {
		selCreater = "COALESCE(creater_id, 0)"
	}
	selSticky := "0"
	if hasSticky {
		selSticky = "COALESCE(is_sticky, 0)"
	}
	selExited := "0"
	if hasExited {
		selExited = "COALESCE(exited, 0)"
	}
	selHidden := "0"
	if hasHidden {
		selHidden = "COALESCE(hidden, 0)"
	}
	selSort := "0"
	switch {
	case hasSortTime && hasModifyTime:
		selSort = "COALESCE(NULLIF(sort_time, 0), modify_time, 0)"
	case hasSortTime:
		selSort = "COALESCE(sort_time, 0)"
	case hasModifyTime:
		selSort = "COALESCE(modify_time, 0)"
	}
	selLastMsg := "NULL"
	if hasLastMsg {
		selLastMsg = "last_message_content"
	}
	selExtras := "NULL"
	if hasExtras {
		selExtras = "extras"
	}
	selMembers := "NULL"
	if hasMembers {
		selMembers = "member_bin"
	}

	q := `SELECT LID, RID, COALESCE(name, ''), ` + selCreater + `, ` + selSticky + ` AS _sticky, COALESCE(conversationtype, 0), ` +
		selExited + `, ` + selHidden + `, ` + selSort + ` AS _sort, ` + selLastMsg + `, ` + selExtras + `, ` + selMembers +
		` FROM CONVERSATION ORDER BY _sticky DESC, _sort DESC, LID ASC`

	rows, err := infoDB.QueryContext(ctx, q)
	if err != nil {
		return err
	}
	defer rows.Close()

	memberPinyinCache := make(map[string]*pinyinIndex, 2048)
	getCachedPinyin := func(s string) *pinyinIndex {
		if s == "" {
			return nil
		}
		if p, ok := memberPinyinCache[s]; ok {
			return p
		}
		p := buildPinyinIndex(s)
		memberPinyinCache[s] = p
		return p
	}

	for rows.Next() {
		var lid, rid, creatorUID, sortTime int64
		var rawName string
		var sticky, convType, exited, hidden int
		var lastMsgBlob, extrasBlob, memberBlob []byte
		if err := rows.Scan(&lid, &rid, &rawName, &creatorUID, &sticky, &convType, &exited, &hidden, &sortTime, &lastMsgBlob, &extrasBlob, &memberBlob); err != nil {
			continue
		}

		extras := protobuf.DecodeConvExtras(extrasBlob)
		members := protobuf.DecodeMemberBin(memberBlob)

		// Resolve display title
		title := protobuf.StripInvisibles(rawName)
		if title == "" && convType == 0 {
			title = st.userNames[rid]
		}
		if title == "" && extras.WeDocThread != nil && extras.WeDocThread.Title != "" {
			title = extras.WeDocThread.Title
		}

		// Sort a copy of members by JoinTime ASC, tie-break UID ASC for deterministic collage avatar & title synthesis
		sortedMembers := make([]protobuf.ConvMember, len(members))
		copy(sortedMembers, members)
		sort.Slice(sortedMembers, func(i, j int) bool {
			if sortedMembers[i].JoinTime != sortedMembers[j].JoinTime {
				return sortedMembers[i].JoinTime < sortedMembers[j].JoinTime
			}
			return sortedMembers[i].UID < sortedMembers[j].UID
		})

		// Collect member search names & avatar URLs
		var memberNames []string
		var avatarURLs []string
		seenMemberName := make(map[string]struct{}, 16)
		for _, m := range sortedMembers {
			if m.UID > 0 {
				if av := st.userAvatars[m.UID]; av != "" {
					avatarURLs = append(avatarURLs, av)
				}
			}
			mn := m.Nickname
			if mn == "" {
				mn = st.userNames[m.UID]
			}
			if mn != "" {
				if _, dup := seenMemberName[mn]; !dup {
					seenMemberName[mn] = struct{}{}
					memberNames = append(memberNames, mn)
				}
			}
		}

		// Synthesize unnamed group titles from top 3-4 member names (excluding self first)
		if title == "" && len(sortedMembers) > 0 {
			var synth []string
			seenSynth := make(map[string]struct{}, 4)
			for _, m := range sortedMembers {
				if m.UID == st.selfUID {
					continue
				}
				n := st.userNames[m.UID]
				if n == "" {
					n = m.Nickname
				}
				if n == "" {
					continue
				}
				if _, dup := seenSynth[n]; dup {
					continue
				}
				seenSynth[n] = struct{}{}
				synth = append(synth, n)
				if len(synth) == 4 {
					break
				}
			}
			if len(synth) == 0 {
				for _, mn := range memberNames {
					synth = append(synth, mn)
					if len(synth) == 4 {
						break
					}
				}
			}
			if len(synth) > 0 {
				title = strings.Join(synth, "、")
			}
		}
		if title == "" {
			switch convType {
			case 0:
				title = "单聊 " + strconv.FormatInt(rid, 10)
			case 1:
				title = "群聊 " + strconv.FormatInt(rid, 10)
			case 6:
				title = "应用通知 " + strconv.FormatInt(rid, 10)
			case 103:
				title = "文档讨论"
			default:
				title = "系统会话 " + strconv.FormatInt(rid, 10)
			}
		}

		category := classifyConvCategory(convType, title)

		// Collect raw-order avatar URLs as fallback alongside sorted-order avatar URLs
		var rawAvatarURLs []string
		var convMemberAvatarURLs []string
		var convMemberNames []string
		if convType == 1 && len(members) > 0 {
			rawAvatarURLs = make([]string, 0, min(len(members), 9))
			for _, m := range members {
				if av := st.userAvatars[m.UID]; av != "" {
					rawAvatarURLs = append(rawAvatarURLs, av)
					if len(rawAvatarURLs) == 9 {
						break
					}
				}
			}

			seenAvatarUID := make(map[int64]struct{}, 9)
			for _, m := range sortedMembers {
				if m.UID <= 0 {
					continue
				}
				if _, dup := seenAvatarUID[m.UID]; dup {
					continue
				}
				seenAvatarUID[m.UID] = struct{}{}
				if u := e.userAvatarURL(st, m.UID); u != "" {
					convMemberAvatarURLs = append(convMemberAvatarURLs, u)
					nm := st.userNames[m.UID]
					if nm == "" {
						nm = m.Nickname
					}
					convMemberNames = append(convMemberNames, nm)
					if len(convMemberAvatarURLs) == 9 {
						break
					}
				}
			}
			if len(convMemberAvatarURLs) == 0 {
				for _, mn := range memberNames {
					convMemberNames = append(convMemberNames, mn)
					if len(convMemberNames) == 4 {
						break
					}
				}
			} else if len(convMemberNames) < 4 {
				seenSummaryName := make(map[string]struct{}, 4)
				for _, existing := range convMemberNames {
					if existing != "" {
						seenSummaryName[existing] = struct{}{}
					}
				}
				for _, mn := range memberNames {
					if _, dup := seenSummaryName[mn]; dup {
						continue
					}
					seenSummaryName[mn] = struct{}{}
					convMemberNames = append(convMemberNames, mn)
					if len(convMemberNames) == 4 {
						break
					}
				}
			}
		}

		// Resolve conversation avatar URL:
		//   DM (0)      -> always full-bleed colleague portrait via remote avatar proxy (never local _80 collage)
		//   Group (1)   -> local _80 collage PNG when >= 2 members match; frontend falls back to MemberAvatarURLs grid
		//   CorpApp (6) -> local static icon cache or remote avatar proxy
		avatarURL := e.resolveConvAvatarURL(st, convType, rid, extras.AppIconURL, avatarURLs, rawAvatarURLs, tempFiles, resolver, mediaSrv)

		// Decode last_message_content preview & timestamp
		var lastPreview, lastTimeText, lastSenderName string
		if len(lastMsgBlob) > 0 {
			if snap := protobuf.DecodeMessageSnapshot(lastMsgBlob, st.userNames); snap != nil {
				if snap.SendTime > protobuf.MinValidTimestamp && snap.SendTime < protobuf.MaxValidTimestamp {
					lastTimeText = formatConvTimeText(snap.SendTime)
					if sortTime == 0 {
						sortTime = snap.SendTime
					}
				}
				if snap.SenderUID > 0 {
					lastSenderName = st.resolveUserName(snap.SenderUID, snap.Extras.SenderName)
				}
				snapRevoked := protobuf.IsRevoked(snap.Flag) || (snap.Decoded != nil && snap.Decoded.Kind == "已撤回")
				if snapRevoked {
					isSelf := st.selfUID > 0 && snap.SenderUID == st.selfUID
					rawTxt := ""
					if snap.Decoded != nil {
						rawTxt = snap.Decoded.Text
					}
					lastPreview = formatRevokedNotice(isSelf, snap.SenderUID, lastSenderName, rawTxt)
					lastSenderName = ""
				} else if snap.Decoded != nil {
					lastPreview = buildPreviewText(snap.Decoded, snap.SenderUID, st.userNames)
					if snap.Decoded.SystemEvent != nil {
						lastSenderName = ""
					}
				}
			}
		}
		if lastTimeText == "" && sortTime > protobuf.MinValidTimestamp && sortTime < protobuf.MaxValidTimestamp {
			lastTimeText = formatConvTimeText(sortTime)
		}

		memberCount := len(members)
		if memberCount == 0 && convType == 0 {
			memberCount = 2
		}

		summary := ConvSummary{
			LID:              formatID(lid),
			RID:              formatID(rid),
			ConvType:         convType,
			Category:         category,
			Title:            title,
			AvatarURL:        avatarURL,
			MemberAvatarURLs: convMemberAvatarURLs,
			MemberNames:      convMemberNames,
			MemberCount:      memberCount,
			MessageCount:     msgCounts[convKey{rid: rid, convType: convType}],
			IsSticky:         sticky != 0,
			IsMuted:          extras.IsMuted,
			IsExited:         exited != 0,
			IsHidden:         hidden != 0,
			SortTime:         sortTime,
			LastTimeText:     lastTimeText,
			LastPreview:      lastPreview,
			LastSenderName:   lastSenderName,
			Draft:            extras.Draft,
			MentionCount:     len(extras.MentionAppInfos),
			HasAnnouncement:  extras.Announcement != nil && extras.Announcement.Text != "",
			PinnedCount:      len(extras.PinnedMessages),
		}

		peerUID := int64(0)
		if convType == 0 && rid > 0 {
			peerUID = rid
			summary.PeerUID = formatID(rid)
			summary.PeerJob = st.userJobs[rid]
			summary.PeerRemark = st.userRemarks[rid]
			summary.PeerWorkStatus = st.userWorkStatuses[rid]
			summary.PeerDeptShort = st.shortDeptForUser(rid)
			summary.PeerMobile = st.userMobiles[rid]
			summary.PeerPhone = st.userPhones[rid]
		}
		if extras.WeDocThread != nil {
			summary.WeDocURL = extras.WeDocThread.URL
			summary.WeDocTitle = extras.WeDocThread.Title
		}

		var memberPinyins []*pinyinIndex
		if convType == 1 && len(memberNames) > 0 {
			memberPinyins = make([]*pinyinIndex, 0, len(memberNames))
			for _, mn := range memberNames {
				if mp := getCachedPinyin(mn); mp != nil {
					memberPinyins = append(memberPinyins, mp)
				}
			}
		}

		idx := &convIndex{
			lid:              lid,
			rid:              rid,
			peerUID:          peerUID,
			summary:          summary,
			creatorUID:       creatorUID,
			extras:           extras,
			members:          members,
			memberSearchBlob: strings.ToLower(strings.Join(memberNames, " ")),
			titlePinyin:      getCachedPinyin(title),
			remarkPinyin:     getCachedPinyin(summary.PeerRemark),
			memberPinyins:    memberPinyins,
		}

		st.convList = append(st.convList, idx)
		st.convByLID[lid] = idx
		ck := convKey{rid: rid, convType: convType}
		if prev, exists := st.convByKey[ck]; !exists || (prev.summary.IsExited && !idx.summary.IsExited) {
			st.convByKey[ck] = idx
		}

		if convType == 0 && rid > 0 {
			if prevLID, exists := st.dmConvByPeerUID[rid]; !exists || (st.convByLID[prevLID] != nil && st.convByLID[prevLID].summary.IsExited && !idx.summary.IsExited) {
				st.dmConvByPeerUID[rid] = lid
			}
		}
		if convType == 1 && exited == 0 {
			seenM := make(map[int64]struct{}, len(members))
			for _, m := range members {
				if m.UID <= 0 {
					continue
				}
				if _, dup := seenM[m.UID]; dup {
					continue
				}
				seenM[m.UID] = struct{}{}
				st.groupConvsByMember[m.UID] = append(st.groupConvsByMember[m.UID], lid)
			}
		}
	}
	return rows.Err()
}

func classifyConvCategory(convType int, title string) string {
	switch convType {
	case 0:
		return "dm"
	case 1:
		return "group"
	case 6:
		return "app"
	case 103:
		return "wedoc"
	case 3, 4, 7:
		if strings.Contains(title, "文件传输助手") || strings.Contains(title, "文件助手") {
			return "filehelper"
		}
		return "system"
	default:
		return "system"
	}
}

var groupAvatarCheckSuffixes = []string{"_80", "_64", "_96", "_112", "_40"}

func hasGroupAvatarInTemp(urls []string, tempFiles map[string]struct{}) bool {
	if len(urls) < 2 || len(tempFiles) == 0 {
		return false
	}
	nonEmpty := 0
	for _, u := range urls {
		if media.NormalizeAvatarURL(u) != "" {
			nonEmpty++
			if nonEmpty >= 2 {
				break
			}
		}
	}
	if nonEmpty < 2 {
		return false
	}
	hash := media.GroupAvatarMD5(urls)
	if hash == "" {
		return false
	}
	for _, sfx := range groupAvatarCheckSuffixes {
		if _, ok := tempFiles[hash+sfx]; ok {
			return true
		}
	}
	return false
}

func hasStaticIconInTemp(rawURL string, tempFiles map[string]struct{}) bool {
	u := strings.TrimSpace(rawURL)
	if u == "" || len(tempFiles) == 0 {
		return false
	}
	sum := md5.Sum([]byte(u))
	_, ok := tempFiles[hex.EncodeToString(sum[:])]
	return ok
}

func (e *Engine) userAvatarURL(st *engineState, uid int64) string {
	if st == nil || uid <= 0 {
		return ""
	}
	e.mu.RLock()
	mediaSrv := e.mediaServer
	mgr := e.mgr
	e.mu.RUnlock()
	if mediaSrv == nil {
		return ""
	}
	key := "u_" + strconv.FormatInt(uid, 10)
	if mgr != nil && mgr.IsOffline() {
		return mediaSrv.OfflineAvatarURL(key)
	}
	raw := st.userAvatars[uid]
	if raw == "" {
		return ""
	}
	return mediaSrv.RegisterRemoteAvatar(key, raw)
}

func (e *Engine) remoteIconURL(key, rawURL string) string {
	e.mu.RLock()
	resolver := e.resolver
	mediaSrv := e.mediaServer
	mgr := e.mgr
	e.mu.RUnlock()
	if mediaSrv == nil {
		return ""
	}
	if mgr != nil && mgr.IsOffline() {
		return mediaSrv.OfflineAvatarURL(key)
	}
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return ""
	}
	if resolver != nil {
		if p := resolver.ResolveStaticIcon(u); p != "" {
			if localURL, err := mediaSrv.AvatarURL(p); err == nil {
				return localURL
			}
		}
	}
	return mediaSrv.RegisterRemoteAvatar(key, u)
}

func (e *Engine) resolveContactCardAvatar(st *engineState, cc *protobuf.ContactCardMeta) string {
	if cc == nil {
		return ""
	}
	if cc.UID > 0 {
		if u := e.userAvatarURL(st, cc.UID); u != "" {
			return u
		}
	}
	if strings.TrimSpace(cc.AvatarURL) == "" {
		return ""
	}
	key := "cc_" + strconv.FormatInt(cc.UID, 10)
	if cc.UID <= 0 {
		sum := md5.Sum([]byte(strings.TrimSpace(cc.AvatarURL)))
		key = "cc_" + hex.EncodeToString(sum[:8])
	}
	return e.remoteIconURL(key, cc.AvatarURL)
}

func hasAtLeastTwoAvatarURLs(urls []string) bool {
	if len(urls) < 2 {
		return false
	}
	nonEmpty := 0
	for _, u := range urls {
		if media.NormalizeAvatarURL(u) != "" {
			nonEmpty++
			if nonEmpty >= 2 {
				return true
			}
		}
	}
	return false
}

func (e *Engine) resolveConvAvatarURL(
	st *engineState,
	convType int,
	rid int64,
	appIconURL string,
	sortedAvatarURLs []string,
	rawAvatarURLs []string,
	tempFiles map[string]struct{},
	resolver *media.Resolver,
	mediaSrv *media.MediaServer,
) string {
	if mediaSrv == nil {
		return ""
	}
	isOffline := e.mgr != nil && e.mgr.IsOffline()
	switch convType {
	case 0:
		return e.userAvatarURL(st, rid)
	case 1:
		if isOffline {
			if hasAtLeastTwoAvatarURLs(sortedAvatarURLs) {
				if hash := media.GroupAvatarMD5(sortedAvatarURLs); hash != "" {
					if u := mediaSrv.OfflineAvatarURL("grp_" + hash); u != "" {
						return u
					}
				}
			}
			if hasAtLeastTwoAvatarURLs(rawAvatarURLs) {
				if hash := media.GroupAvatarMD5(rawAvatarURLs); hash != "" {
					if u := mediaSrv.OfflineAvatarURL("grp_" + hash); u != "" {
						return u
					}
				}
			}
			return ""
		}
		if resolver == nil || len(tempFiles) == 0 {
			return ""
		}
		if hasGroupAvatarInTemp(sortedAvatarURLs, tempFiles) {
			if p := resolver.ResolveGroupAvatar(sortedAvatarURLs); p != "" {
				if u, err := mediaSrv.AvatarURL(p); err == nil {
					return u
				}
			}
		}
		if hasGroupAvatarInTemp(rawAvatarURLs, tempFiles) {
			if p := resolver.ResolveGroupAvatar(rawAvatarURLs); p != "" {
				if u, err := mediaSrv.AvatarURL(p); err == nil {
					return u
				}
			}
		}
	case 6:
		if isOffline {
			return mediaSrv.OfflineAvatarURL("app_" + strconv.FormatInt(rid, 10))
		}
		u := strings.TrimSpace(appIconURL)
		if u == "" {
			return ""
		}
		if resolver != nil && hasStaticIconInTemp(u, tempFiles) {
			if p := resolver.ResolveStaticIcon(u); p != "" {
				if localURL, err := mediaSrv.AvatarURL(p); err == nil {
					return localURL
				}
			}
		}
		return mediaSrv.RegisterRemoteAvatar("app_"+strconv.FormatInt(rid, 10), u)
	}
	return ""
}

func formatRevokedNotice(isSelf bool, senderUID int64, senderName string, rawText string) string {
	if isSelf {
		return "你撤回了一条消息"
	}
	name := strings.TrimSpace(senderName)
	if name != "" && name != "系统" && name != "未知成员" && !strings.HasPrefix(name, "成员 ") {
		return name + "撤回了一条消息"
	}
	raw := strings.TrimSpace(rawText)
	if raw != "" && raw != "该消息已被撤回" && strings.Contains(raw, "撤回") {
		return raw
	}
	if senderUID > 0 && name != "" && name != "系统" && name != "未知成员" {
		return name + "撤回了一条消息"
	}
	return "该消息已被撤回"
}

func buildPreviewText(dec *protobuf.DecodedMessage, senderUID int64, users map[int64]string) string {
	if dec == nil {
		return ""
	}
	if dec.SystemEvent != nil {
		if rendered := protobuf.RenderSystemEvent(dec.SystemEvent, senderUID, users); rendered != "" {
			return truncatePreview(rendered, 100)
		}
	}
	switch dec.Kind {
	case "图片":
		return "[图片]"
	case "语音":
		if dec.Text != "" {
			return "[语音 " + dec.Text + "]"
		}
		return "[语音]"
	case "视频":
		if dec.Text != "" {
			return "[视频 " + dec.Text + "]"
		}
		return "[视频]"
	case "表情":
		if dec.Text != "" {
			return "[表情 " + dec.Text + "]"
		}
		return "[表情]"
	case "文件":
		if dec.Media != nil && dec.Media.FileName != "" {
			return "[文件] " + truncatePreview(dec.Media.FileName, 80)
		}
		return "[文件]"
	case "合并转发":
		if dec.Forward != nil && dec.Forward.Title != "" {
			return "[聊天记录] " + truncatePreview(dec.Forward.Title, 80)
		}
		return "[聊天记录]"
	case "链接", "应用卡片":
		if dec.Card != nil && dec.Card.Title != "" {
			return "[" + dec.Kind + "] " + truncatePreview(dec.Card.Title, 80)
		}
	case "位置":
		if dec.Location != nil {
			loc := dec.Location.POIName
			if loc == "" {
				loc = dec.Location.Address
			}
			if loc != "" {
				return "[位置] " + truncatePreview(loc, 80)
			}
		}
		return "[位置]"
	case "名片":
		if dec.ContactCard != nil && dec.ContactCard.Name != "" {
			return "[名片] " + dec.ContactCard.Name
		}
		return "[名片]"
	case "群公告":
		if dec.Text != "" {
			return "[群公告] " + truncatePreview(dec.Text, 80)
		}
		return "[群公告]"
	}
	if dec.Text != "" {
		return truncatePreview(strings.ReplaceAll(dec.Text, "\n", " "), 100)
	}
	if dec.Kind != "" {
		return "[" + dec.Kind + "]"
	}
	return ""
}

func truncatePreview(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func formatConvTimeText(ts int64) string {
	if ts <= protobuf.MinValidTimestamp || ts >= protobuf.MaxValidTimestamp {
		return ""
	}
	t := time.Unix(ts, 0).In(protobuf.BeijingTZ)
	now := time.Now().In(protobuf.BeijingTZ)
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	if t.Year() == now.Year() {
		return t.Format("01/02")
	}
	return t.Format("2006/01/02")
}

func (st *engineState) resolveUserName(uid int64, fallback string) string {
	if uid > 0 {
		if n := st.userNames[uid]; n != "" {
			return n
		}
	}
	if fb := protobuf.StripInvisibles(fallback); fb != "" {
		return fb
	}
	if uid > 0 {
		return "成员 " + strconv.FormatInt(uid, 10)
	}
	return "系统"
}

func (st *engineState) deptFullPath(deptID int64) string {
	if deptID <= 0 {
		return ""
	}
	var parts []string
	visited := make(map[int64]struct{}, 12)
	cur := deptID
	for cur > 0 {
		if _, loop := visited[cur]; loop {
			break
		}
		visited[cur] = struct{}{}
		rec, ok := st.deptByRID[cur]
		if !ok {
			break
		}
		if rec.Name != "" {
			parts = append(parts, rec.Name)
		}
		if rec.ParentRID == 0 || rec.ParentRID == cur {
			break
		}
		cur = rec.ParentRID
	}
	// Reverse root -> leaf
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, " / ")
}

func (st *engineState) shortDeptForUser(uid int64) string {
	deptID := st.userPrimaryDept[uid]
	if deptID <= 0 {
		return ""
	}
	if rec, ok := st.deptByRID[deptID]; ok {
		return rec.Name
	}
	return ""
}

func (e *Engine) miniUser(st *engineState, uid int64) MiniUser {
	return MiniUser{
		UID:        formatID(uid),
		Name:       st.resolveUserName(uid, ""),
		AvatarURL:  e.userAvatarURL(st, uid),
		Job:        st.userJobs[uid],
		Remark:     st.userRemarks[uid],
		WorkStatus: st.userWorkStatuses[uid],
		DeptShort:  st.shortDeptForUser(uid),
	}
}

func (e *Engine) resolveMedia(lid int64, meta *protobuf.MediaMeta) *MessageMedia {
	if meta == nil {
		return nil
	}
	out := &MessageMedia{
		FileName:    meta.FileName,
		FileSize:    meta.Size,
		Width:       meta.Width,
		Height:      meta.Height,
		Duration:    meta.Duration,
		ExternalURL: meta.ExternalURL,
		ThumbURL:    meta.ThumbURL,
		WeDriveKey:  meta.WeDriveKey,
	}

	e.mu.RLock()
	resolver := e.resolver
	mediaSrv := e.mediaServer
	e.mu.RUnlock()

	if resolver == nil {
		return out
	}
	res := resolver.ResolveMessageMedia(lid, meta)
	if !res.Exists {
		return out
	}

	out.MediaExists = true
	out.MediaMime = res.MimeType
	out.LocalPath = res.LocalPath
	out.IsPosterOnly = res.IsPosterOnly
	if out.FileSize == 0 {
		out.FileSize = res.Size
	}
	if out.FileName == "" && res.LocalPath != "" {
		out.FileName = filepath.Base(res.LocalPath)
	}
	if mediaSrv != nil {
		if res.LocalPath != "" {
			if u, err := mediaSrv.MediaTokenURL(res.LocalPath); err == nil {
				out.MediaURL = u
			}
		}
		if res.AudioWavPath != "" {
			if u, err := mediaSrv.MediaTokenURL(res.AudioWavPath); err == nil {
				out.AudioWavURL = u
			}
		}
	}
	return out
}

func tableExists(db *sql.DB, tableName string) bool {
	return storage.TableExists(db, tableName)
}

func columnExists(db *sql.DB, tableName, colName string) bool {
	return storage.ColumnExists(db, tableName, colName)
}

func escapeLikePattern(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
