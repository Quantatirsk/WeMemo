package mirror

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"wememo/internal/crypto"
	"wememo/internal/platform"
	"wememo/internal/storage"
)

// Canonical mirror database keys exposed by Manager (aliased to platform catalog).
const (
	DBInfo              = platform.DBInfo
	DBSession           = platform.DBSession
	DBCollection        = platform.DBCollection
	DBCorpApp           = platform.DBCorpApp
	DBQyDisk            = platform.DBQyDisk
	DBFileMapping       = platform.DBFileMapping
	DBLocalStorageIndex = platform.DBLocalStorageIndex
	DBWeDriveLocal      = platform.DBWeDriveLocal
	DBSaasCalendar      = platform.DBSaasCalendar
	DBCalendar          = platform.DBCalendar
	DBSessionFTS        = platform.DBSessionFTS
)

// MirrorState summarizes the overall readiness of the mirror manager.
type MirrorState string

const (
	StateUninitialized      MirrorState = "uninitialized"
	StateNeedsKeyExtraction MirrorState = "needs_key_extraction"
	StateReady              MirrorState = "ready"
	StateError              MirrorState = "error"
)

// ErrDBUnavailable is returned by WithDB when the requested database is not open.
var ErrDBUnavailable = errors.New("目标镜像数据库当前不可用")

// DBStatus describes the state of a single mirrored database.
type DBStatus struct {
	Name         string `json:"name"`
	SourcePath   string `json:"sourcePath,omitempty"`
	MirrorPath   string `json:"mirrorPath,omitempty"`
	Exists       bool   `json:"exists"`
	Readable     bool   `json:"readable"`
	Mode         string `json:"mode"` // "sm4", "aes", "plaintext", "locked", "missing", "error"
	SourceSize   int64  `json:"sourceSize"`
	WALSize      int64  `json:"walSize"`
	MirrorSize   int64  `json:"mirrorSize"`
	LastSyncMode string `json:"lastSyncMode,omitempty"` // "full", "wal_patch", "copy", "unchanged"
	LastSyncMs   int64  `json:"lastSyncMs"`
	Error        string `json:"error,omitempty"`
}

// MirrorStatus reports manager readiness, key state, timings, and per-DB status.
type MirrorStatus struct {
	State            MirrorState         `json:"state"`
	Ready            bool                `json:"ready"`
	NeedsKey         bool                `json:"needsKey"`
	DataSourceMode   string              `json:"dataSourceMode"`
	OfflineBundleDir string              `json:"offlineBundleDir,omitempty"`
	ProfileHash      string              `json:"profileHash"`
	SaasHash         string              `json:"saasHash,omitempty"`
	CacheDir         string              `json:"cacheDir"`
	LastRefreshUnix  int64               `json:"lastRefreshUnix"`
	LastRefreshMs    int64               `json:"lastRefreshMs"`
	DBStatuses       map[string]DBStatus `json:"dbStatuses"`
	MissingKeyDBs    []string            `json:"missingKeyDbs,omitempty"`
	LastError        string              `json:"lastError,omitempty"`
}

// Options configures a mirror Manager.
type Options struct {
	Layout                *platform.WeComLayout
	CustomRoot            string
	CacheDir              string
	KeyStore              *crypto.KeyStore
	GracePeriod           time.Duration
	DisableAutoKeyExtract bool
	KeyExtractor          func(dbPaths []string, check func() error) (map[string]crypto.DBKey, string)
}

type dbSignature struct {
	baseSize    int64
	baseModTime time.Time
	walSize     int64
	walModTime  time.Time
	hasWAL      bool
	walSalt1    uint32
	walSalt2    uint32
	walOffset   int64
}

type dbSlot struct {
	name        string
	required    bool
	srcPath     string
	key         *crypto.DBKey
	plaintext   bool
	pageSize    int
	mirrorPath  string
	ownedMirror bool
	gen         uint64
	db          *sql.DB
	sig         dbSignature
	status      DBStatus
}

type retiredHandle struct {
	db         *sql.DB
	path       string
	removeFile bool
	expireAt   time.Time
}

type dbSpec struct {
	name     string
	path     string
	required bool
}

// Manager maintains auto-refreshing, read-only local SQLite mirrors of WeCom databases.
// Source databases in the WeCom container are accessed strictly O_RDONLY with zero SQLite locks.
type Manager struct {
	opts        Options
	cacheRoot   string
	keyStore    *crypto.KeyStore
	gracePeriod time.Duration

	refreshMu sync.Mutex
	reapMu    sync.Mutex

	mu               sync.RWMutex
	mode             string
	offlineBundleDir string
	layout           *platform.WeComLayout
	mirrorDir        string
	slots            map[string]*dbSlot
	retired          []retiredHandle
	nextGen          uint64
	reapTimer        *time.Timer
	state            MirrorState
	lastRefreshUnix  int64
	lastRefreshMs    int64
	lastError        string
	closed           bool
}

// NewManager creates a new mirror Manager. Call Open(ctx) or OpenOfflineBundle(ctx, dir) to initialize.
func NewManager(opts Options) *Manager {
	cacheRoot := strings.TrimSpace(opts.CacheDir)
	if cacheRoot == "" {
		cacheRoot = platform.MirrorCacheDir()
	}
	ks := opts.KeyStore
	if ks == nil {
		ks = crypto.NewKeyStore()
	}
	grace := opts.GracePeriod
	if grace <= 0 {
		grace = 15 * time.Second
	}
	return &Manager{
		opts:        opts,
		cacheRoot:   cacheRoot,
		keyStore:    ks,
		gracePeriod: grace,
		mode:        platform.DataSourceLive,
		layout:      opts.Layout,
		slots:       make(map[string]*dbSlot),
		state:       StateUninitialized,
	}
}

func (m *Manager) allocGen() uint64 {
	m.mu.Lock()
	m.nextGen++
	gen := m.nextGen
	m.mu.Unlock()
	return gen
}

func (m *Manager) stopReapTimerLocked() {
	if m.reapTimer != nil {
		m.reapTimer.Stop()
		m.reapTimer = nil
	}
}

func (m *Manager) scheduleRetiredReapLocked() {
	m.stopReapTimerLocked()
	if m.closed || len(m.retired) == 0 {
		return
	}
	delay := m.gracePeriod + 200*time.Millisecond
	m.reapTimer = time.AfterFunc(delay, func() {
		m.reapRetired(false)
	})
}

// IsOffline reports whether the Manager is currently serving a portable offline bundle.
func (m *Manager) IsOffline() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.mode == platform.DataSourceOffline
}

// OfflineBundleDir returns the active offline bundle directory, or "" when in live mode.
func (m *Manager) OfflineBundleDir() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.mode != platform.DataSourceOffline {
		return ""
	}
	return m.offlineBundleDir
}

// Layout returns the discovered WeComLayout (may be nil before Open).
func (m *Manager) Layout() *platform.WeComLayout {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.layout == nil {
		return nil
	}
	cp := *m.layout
	return &cp
}

// Open discovers the WeCom layout (if not provided in Options), resolves cached keys,
// decrypts/mirrors available databases in parallel, and opens read-only *sql.DB handles.
// If required databases ("info" or "session") are encrypted and no matching key is cached,
// Open does not fail; instead Status() reports StateNeedsKeyExtraction (NeedsKey=true, Ready=false).
func (m *Manager) Open(ctx context.Context) error {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	start := time.Now()
	m.reapRetired(false)

	m.mu.RLock()
	closed := m.closed
	layout := m.layout
	m.mu.RUnlock()
	if closed {
		return errors.New("mirror manager 已关闭")
	}

	if layout == nil {
		discovered, err := platform.DiscoverWeComLayout(m.opts.CustomRoot)
		if err != nil {
			m.mu.Lock()
			m.state = StateError
			m.lastError = err.Error()
			m.lastRefreshUnix = time.Now().Unix()
			m.lastRefreshMs = time.Since(start).Milliseconds()
			m.mu.Unlock()
			return err
		}
		layout = discovered
	}

	return m.openLiveLocked(ctx, layout, start)
}

// SwitchToLive resets offline mode back to live mode, re-discovers WeComLayout
// (or restores Options.Layout when explicitly configured), and opens live mirrors.
func (m *Manager) SwitchToLive(ctx context.Context) error {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	start := time.Now()
	m.reapRetired(false)

	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return errors.New("mirror manager 已关闭")
	}

	var layout *platform.WeComLayout
	if m.opts.Layout != nil {
		cp := *m.opts.Layout
		layout = &cp
	} else {
		discovered, err := platform.DiscoverWeComLayout(m.opts.CustomRoot)
		if err != nil {
			return err
		}
		layout = discovered
	}

	return m.openLiveLocked(ctx, layout, start)
}

func (m *Manager) openLiveLocked(ctx context.Context, layout *platform.WeComLayout, start time.Time) error {
	// On Windows (or when a custom KeyExtractor is injected), automatically attempt
	// unprivileged read-only key extraction across the selected layout and any sibling
	// candidate profiles in a single process-memory scan.
	extractPaths := collectCandidateExtractPaths(layout)
	m.tryAutoExtractKeys(ctx, extractPaths)

	// If multiple message profiles exist on disk and the heuristically top-ranked profile's
	// Info.db is still locked while a sibling candidate is already readable (plaintext or has
	// a verified cached/extracted key), automatically pivot to that verified active profile.
	if m.opts.Layout == nil && len(layout.CandidateProfiles) > 1 && !m.isDBReadable(layout.InfoDB) {
		for _, cand := range layout.CandidateProfiles {
			if cand.InfoDB == "" || cand.InfoDB == layout.InfoDB {
				continue
			}
			if m.isDBReadable(cand.InfoDB) {
				if alt, err := platform.DiscoverWeComLayout(cand.Dir); err == nil && alt != nil {
					alt.CandidateProfiles = markSelectedCandidate(layout.CandidateProfiles, cand.Dir)
					layout = alt
				}
				break
			}
		}
	}

	profDirName := layout.ProfileHash
	if profDirName == "" {
		profDirName = "default"
	}
	mirrorDir := filepath.Join(m.cacheRoot, profDirName)
	if err := os.MkdirAll(mirrorDir, 0o700); err != nil {
		m.mu.Lock()
		m.state = StateError
		m.lastError = err.Error()
		m.mu.Unlock()
		return err
	}
	_ = os.Chmod(mirrorDir, 0o700)

	specs := m.buildSpecs(layout)

	// Clean stale leftover generation files from previous process runs that are not active.
	m.mu.Lock()
	activeFiles := make(map[string]bool)
	for _, s := range m.slots {
		if s.ownedMirror && s.mirrorPath != "" {
			activeFiles[s.mirrorPath] = true
		}
	}
	for _, r := range m.retired {
		if r.removeFile && r.path != "" {
			activeFiles[r.path] = true
		}
	}
	m.layout = layout
	m.mirrorDir = mirrorDir
	m.mu.Unlock()
	cleanupStaleMirrorFiles(mirrorDir, activeFiles)

	// Build/rebuild all specs concurrently (bounded to avoid excessive memory pressure).
	results := make([]*dbSlot, len(specs))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup

	for i, sp := range specs {
		if err := ctx.Err(); err != nil {
			break
		}
		wg.Add(1)
		go func(idx int, spec dbSpec) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			results[idx] = m.buildSlotFromScratch(ctx, mirrorDir, spec, m.allocGen())
		}(i, sp)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		// Clean up any handles opened before cancellation.
		for _, slot := range results {
			if slot != nil {
				if slot.db != nil {
					_ = slot.db.Close()
				}
				if slot.ownedMirror && slot.mirrorPath != "" {
					_ = os.Remove(slot.mirrorPath)
				}
			}
		}
		return err
	}

	now := time.Now()
	m.mu.Lock()
	// Retire any previously open slots if Open was re-invoked or switching from offline mode.
	for _, old := range m.slots {
		if old.db != nil || (old.ownedMirror && old.mirrorPath != "") {
			m.retired = append(m.retired, retiredHandle{
				db:         old.db,
				path:       old.mirrorPath,
				removeFile: old.ownedMirror,
				expireAt:   now.Add(m.gracePeriod),
			})
		}
	}
	newSlots := make(map[string]*dbSlot, len(results))
	for _, slot := range results {
		if slot != nil {
			newSlots[slot.name] = slot
		}
	}
	m.slots = newSlots
	m.mode = platform.DataSourceLive
	m.offlineBundleDir = ""
	m.lastRefreshUnix = now.Unix()
	m.lastRefreshMs = time.Since(start).Milliseconds()
	m.recomputeStateLocked()
	m.scheduleRetiredReapLocked()
	m.mu.Unlock()

	return nil
}

// OpenOfflineBundle opens plaintext SQLite databases from a portable offline bundle directory
// strictly read-only without requiring keys.json or a local WeCom installation.
func (m *Manager) OpenOfflineBundle(ctx context.Context, bundleDir string) error {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	m.reapRetired(false)

	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return errors.New("mirror manager 已关闭")
	}

	dir := strings.TrimSpace(bundleDir)
	if dir == "" {
		return errors.New("离线副本目录路径为空")
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = filepath.Clean(abs)
	} else {
		dir = filepath.Clean(dir)
	}
	st, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("无法访问离线副本目录: %w", err)
	}
	if !st.IsDir() {
		return errors.New("离线副本路径不是目录")
	}

	dbDir := filepath.Join(dir, "db")
	for _, reqName := range []string{DBInfo, DBSession} {
		reqPath := filepath.Join(dbDir, reqName+".sqlite")
		if !crypto.IsPlaintextSQLite(reqPath) {
			return fmt.Errorf("离线副本缺少或损坏明文数据库: db/%s.sqlite", reqName)
		}
	}

	canonical := platform.CanonicalDBNames()
	specs := make([]dbSpec, 0, len(canonical))
	for _, name := range canonical {
		specs = append(specs, dbSpec{
			name:     name,
			path:     filepath.Join(dbDir, name+".sqlite"),
			required: platform.IsRequiredDB(name),
		})
	}

	newSlots := make(map[string]*dbSlot, len(specs))
	closeOpened := func() {
		for _, slot := range newSlots {
			if slot != nil && slot.db != nil {
				_ = slot.db.Close()
			}
		}
	}

	for _, sp := range specs {
		if err := ctx.Err(); err != nil {
			closeOpened()
			return err
		}

		slotStart := time.Now()
		slot := &dbSlot{
			name:        sp.name,
			required:    sp.required,
			srcPath:     sp.path,
			plaintext:   true,
			ownedMirror: false,
			status: DBStatus{
				Name:       sp.name,
				SourcePath: sp.path,
			},
		}

		fst, serr := os.Stat(sp.path)
		if serr != nil || fst.IsDir() {
			if sp.required {
				closeOpened()
				return fmt.Errorf("离线副本缺少必需数据库: db/%s.sqlite", sp.name)
			}
			slot.status.Mode = "missing"
			newSlots[sp.name] = slot
			continue
		}

		slot.status.Exists = true
		slot.status.SourceSize = fst.Size()

		if !crypto.IsPlaintextSQLite(sp.path) {
			if sp.required {
				closeOpened()
				return fmt.Errorf("离线副本数据库不是有效的明文 SQLite: db/%s.sqlite", sp.name)
			}
			slot.status.Mode = "error"
			slot.status.Error = "非明文 SQLite 数据库"
			slot.status.LastSyncMs = time.Since(slotStart).Milliseconds()
			newSlots[sp.name] = slot
			continue
		}

		db, oerr := openMirrorSQLite(ctx, sp.path)
		if oerr != nil {
			if sp.required {
				closeOpened()
				return fmt.Errorf("打开离线数据库 db/%s.sqlite 失败: %w", sp.name, oerr)
			}
			slot.status.Mode = "error"
			slot.status.Error = oerr.Error()
			slot.status.LastSyncMs = time.Since(slotStart).Milliseconds()
			newSlots[sp.name] = slot
			continue
		}

		slot.db = db
		slot.mirrorPath = sp.path
		slot.status = DBStatus{
			Name:         sp.name,
			SourcePath:   sp.path,
			MirrorPath:   sp.path,
			Exists:       true,
			Readable:     true,
			Mode:         "plaintext",
			SourceSize:   fst.Size(),
			MirrorSize:   fst.Size(),
			LastSyncMode: "offline",
			LastSyncMs:   time.Since(slotStart).Milliseconds(),
		}
		newSlots[sp.name] = slot
	}

	now := time.Now()
	m.mu.Lock()
	for _, old := range m.slots {
		if old.db != nil || (old.ownedMirror && old.mirrorPath != "") {
			m.retired = append(m.retired, retiredHandle{
				db:         old.db,
				path:       old.mirrorPath,
				removeFile: old.ownedMirror,
				expireAt:   now.Add(m.gracePeriod),
			})
		}
	}
	m.slots = newSlots
	m.mode = platform.DataSourceOffline
	m.offlineBundleDir = dir
	m.layout = nil
	m.state = StateReady
	m.lastRefreshUnix = now.Unix()
	m.lastRefreshMs = time.Since(start).Milliseconds()
	m.lastError = ""
	m.scheduleRetiredReapLocked()
	m.mu.Unlock()

	return nil
}

// Refresh checks os.Stat on every tracked source DB and its -wal file (zero SQLite locks).
// If only the WAL grew and its salt is unchanged, it performs a fast incremental WAL-only patch
// onto a cloned generation file; if the base DB changed (checkpoint) or WAL salt reset, it falls
// back cleanly to parallel full decryption and atomic handle swap.
func (m *Manager) Refresh(ctx context.Context) ([]string, error) {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	start := time.Now()
	m.reapRetired(false)

	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return nil, errors.New("mirror manager 已关闭")
	}
	if m.mode == platform.DataSourceOffline {
		m.mu.RUnlock()
		return nil, nil
	}
	mirrorDir := m.mirrorDir
	if mirrorDir == "" || len(m.slots) == 0 {
		m.mu.RUnlock()
		return nil, nil
	}
	// Snapshot slot state to inspect without holding m.mu during file I/O.
	type slotSnapshot struct {
		name       string
		required   bool
		srcPath    string
		key        *crypto.DBKey
		plaintext  bool
		pageSize   int
		mirrorPath string
		gen        uint64
		sig        dbSignature
		readable   bool
		mode       string
	}
	snaps := make([]slotSnapshot, 0, len(m.slots))
	for _, s := range m.slots {
		var keyCopy *crypto.DBKey
		if s.key != nil {
			kc := DBKeyCopy(*s.key)
			keyCopy = &kc
		}
		snaps = append(snaps, slotSnapshot{
			name:       s.name,
			required:   s.required,
			srcPath:    s.srcPath,
			key:        keyCopy,
			plaintext:  s.plaintext,
			pageSize:   s.pageSize,
			mirrorPath: s.mirrorPath,
			gen:        s.gen,
			sig:        s.sig,
			readable:   s.status.Readable,
			mode:       s.status.Mode,
		})
	}
	m.mu.RUnlock()

	type refreshOutcome struct {
		name      string
		changed   bool
		newDB     *sql.DB
		newPath   string
		newGen    uint64
		newKey    *crypto.DBKey
		plaintext bool
		pageSize  int
		newSig    dbSignature
		newStatus DBStatus
		keepOldDB bool
	}

	// On Windows (or when a custom KeyExtractor is injected), attempt automatic unprivileged
	// key extraction for any previously locked DB slots before probing KeyStore again.
	var lockedPaths []string
	for _, snap := range snaps {
		if !snap.readable && snap.mode == "locked" && snap.srcPath != "" {
			lockedPaths = append(lockedPaths, snap.srcPath)
		}
	}
	if len(lockedPaths) > 0 {
		m.tryAutoExtractKeys(ctx, lockedPaths)
	}

	outcomes := make([]*refreshOutcome, len(snaps))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup

	for i, snap := range snaps {
		if snap.srcPath == "" {
			continue
		}
		if ctx.Err() != nil {
			break
		}

		baseSt, baseErr := os.Stat(snap.srcPath)
		if baseErr != nil {
			continue
		}
		var walSize int64
		var walMod time.Time
		walPath := snap.srcPath + "-wal"
		if walSt, err := os.Stat(walPath); err == nil && !walSt.IsDir() {
			walSize = walSt.Size()
			walMod = walSt.ModTime()
		}

		// Fast skip when source base and WAL stat signatures are completely unchanged.
		if snap.readable &&
			baseSt.Size() == snap.sig.baseSize &&
			baseSt.ModTime().Equal(snap.sig.baseModTime) &&
			walSize == snap.sig.walSize &&
			walMod.Equal(snap.sig.walModTime) {
			continue
		}

		// If previously locked, check whether a key is now available in KeyStore.
		if !snap.readable && snap.mode == "locked" {
			if !crypto.IsPlaintextSQLite(snap.srcPath) {
				if _, err := m.keyStore.FindMatchingKey(snap.srcPath); err != nil {
					continue
				}
			}
		}

		wg.Add(1)
		go func(idx int, sn slotSnapshot, bSize int64, bMod time.Time, wSize int64, wMod time.Time) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			dbStart := time.Now()
			wPath := sn.srcPath + "-wal"
			nextGen := m.allocGen()
			nextPath := filepath.Join(mirrorDir, fmt.Sprintf("%s_%d.sqlite", sn.name, nextGen))

			baseChanged := bSize != sn.sig.baseSize || !bMod.Equal(sn.sig.baseModTime)

			// Tier 1: Fast incremental WAL-only patch when base DB is untouched and WAL grew with matching salt.
			if sn.readable && !baseChanged && sn.mirrorPath != "" && wSize >= 32 && wSize >= sn.sig.walSize {
				hdr, herr := crypto.ReadWALHeader(wPath)
				saltOK := herr == nil && !hdr.Empty && hdr.PageSize == sn.pageSize &&
					(!sn.sig.hasWAL || (hdr.Salt1 == sn.sig.walSalt1 && hdr.Salt2 == sn.sig.walSalt2))

				if saltOK {
					if cerr := cloneOrCopyFile(sn.mirrorPath, nextPath); cerr == nil {
						newOff, patched, needFull, perr := crypto.PatchMirrorFromWALWithSalt(
							wPath, nextPath, sn.key, sn.pageSize,
							sn.sig.walOffset, sn.sig.walSalt1, sn.sig.walSalt2, sn.sig.hasWAL,
						)
						if perr == nil && !needFull {
							if patched == 0 {
								// Only uncommitted frames or WAL header appeared; keep existing open DB.
								_ = os.Remove(nextPath)
								sig := sn.sig
								sig.walSize = wSize
								sig.walModTime = wMod
								sig.hasWAL = true
								sig.walSalt1 = hdr.Salt1
								sig.walSalt2 = hdr.Salt2
								sig.walOffset = newOff
								outcomes[idx] = &refreshOutcome{
									name:      sn.name,
									changed:   false,
									keepOldDB: true,
									newSig:    sig,
								}
								return
							}

							newDB, oerr := openMirrorSQLite(ctx, nextPath)
							if oerr == nil {
								var mirrorSize int64
								if mst, merr := os.Stat(nextPath); merr == nil {
									mirrorSize = mst.Size()
								}
								sig := dbSignature{
									baseSize:    bSize,
									baseModTime: bMod,
									walSize:     wSize,
									walModTime:  wMod,
									hasWAL:      true,
									walSalt1:    hdr.Salt1,
									walSalt2:    hdr.Salt2,
									walOffset:   newOff,
								}
								outcomes[idx] = &refreshOutcome{
									name:      sn.name,
									changed:   true,
									newDB:     newDB,
									newPath:   nextPath,
									newGen:    nextGen,
									newKey:    sn.key,
									plaintext: sn.plaintext,
									pageSize:  sn.pageSize,
									newSig:    sig,
									newStatus: DBStatus{
										Name:         sn.name,
										SourcePath:   sn.srcPath,
										MirrorPath:   nextPath,
										Exists:       true,
										Readable:     true,
										Mode:         modeForKey(sn.key, sn.plaintext),
										SourceSize:   bSize,
										WALSize:      wSize,
										MirrorSize:   mirrorSize,
										LastSyncMode: "wal_patch",
										LastSyncMs:   time.Since(dbStart).Milliseconds(),
									},
								}
								return
							}
						}
						_ = os.Remove(nextPath)
					}
				}
			}

			// Tier 2: Parallel full decrypt / copy + atomic swap.
			built := m.buildSlotFromScratch(ctx, mirrorDir, dbSpec{
				name:     sn.name,
				path:     sn.srcPath,
				required: sn.required,
			}, nextGen)
			if built == nil {
				return
			}
			outcomes[idx] = &refreshOutcome{
				name:      sn.name,
				changed:   built.status.Readable,
				newDB:     built.db,
				newPath:   built.mirrorPath,
				newGen:    built.gen,
				newKey:    built.key,
				plaintext: built.plaintext,
				pageSize:  built.pageSize,
				newSig:    built.sig,
				newStatus: built.status,
			}
		}(i, snap, baseSt.Size(), baseSt.ModTime(), walSize, walMod)
	}

	wg.Wait()

	if err := ctx.Err(); err != nil {
		for _, out := range outcomes {
			if out != nil && !out.keepOldDB {
				if out.newDB != nil {
					_ = out.newDB.Close()
				}
				if out.newPath != "" {
					_ = os.Remove(out.newPath)
				}
			}
		}
		return nil, err
	}

	now := time.Now()
	var changed []string

	m.mu.Lock()
	for _, out := range outcomes {
		if out == nil {
			continue
		}
		slot, ok := m.slots[out.name]
		if !ok {
			if out.newDB != nil {
				_ = out.newDB.Close()
			}
			if out.newPath != "" {
				_ = os.Remove(out.newPath)
			}
			continue
		}
		if out.keepOldDB {
			slot.sig = out.newSig
			slot.status.WALSize = out.newSig.walSize
			continue
		}
		if out.newDB != nil {
			if slot.db != nil || (slot.ownedMirror && slot.mirrorPath != "") {
				m.retired = append(m.retired, retiredHandle{
					db:         slot.db,
					path:       slot.mirrorPath,
					removeFile: slot.ownedMirror,
					expireAt:   now.Add(m.gracePeriod),
				})
			}
			slot.db = out.newDB
			slot.mirrorPath = out.newPath
			slot.ownedMirror = true
			slot.gen = out.newGen
			slot.key = out.newKey
			slot.plaintext = out.plaintext
			slot.pageSize = out.pageSize
			slot.sig = out.newSig
			slot.status = out.newStatus
			if out.changed {
				changed = append(changed, out.name)
			}
		} else {
			// Failed rebuild — preserve existing readable handle if one exists, only record error if unreadable.
			if slot.db == nil {
				slot.status = out.newStatus
			}
		}
	}
	m.lastRefreshUnix = now.Unix()
	m.lastRefreshMs = time.Since(start).Milliseconds()
	m.recomputeStateLocked()
	m.mu.Unlock()

	sort.Strings(changed)
	return changed, nil
}

// Watch runs a lightweight polling loop every interval (default 2s) until ctx is cancelled,
// invoking onChanged whenever one or more mirrored databases update.
func (m *Manager) Watch(ctx context.Context, interval time.Duration, onChanged func(changed []string)) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			changed, err := m.Refresh(ctx)
			if err == nil && len(changed) > 0 && onChanged != nil {
				onChanged(changed)
			}
		}
	}
}

// DB returns the current read-only *sql.DB handle for name, or nil if unavailable.
// Replaced generation handles remain valid during the grace period so in-flight queries finish cleanly.
func (m *Manager) DB(name string) *sql.DB {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil
	}
	slot, ok := m.slots[name]
	if !ok {
		return nil
	}
	return slot.db
}

// WithDB looks up the current read-only *sql.DB for name under a brief read lock,
// releases the lock, and then invokes fn with that handle. Replaced handles remain
// open for the grace period so in-flight callbacks finish cleanly without blocking swaps.
func (m *Manager) WithDB(name string, fn func(db *sql.DB) error) error {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return ErrDBUnavailable
	}
	slot, ok := m.slots[name]
	var db *sql.DB
	if ok {
		db = slot.db
	}
	m.mu.RUnlock()
	if db == nil {
		return fmt.Errorf("%w: %s", ErrDBUnavailable, name)
	}
	return fn(db)
}

// Status returns a point-in-time snapshot of mirror readiness and per-DB status.
func (m *Manager) Status() MirrorStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	statuses := make(map[string]DBStatus, len(m.slots))
	var missingKeys []string
	for name, slot := range m.slots {
		statuses[name] = slot.status
		if slot.status.Mode == "locked" {
			missingKeys = append(missingKeys, name)
		}
	}
	sort.Strings(missingKeys)

	var profHash, saasHash string
	if m.layout != nil {
		profHash = m.layout.ProfileHash
		saasHash = m.layout.SaasHash
	}

	mode := m.mode
	if mode == "" {
		mode = platform.DataSourceLive
	}
	return MirrorStatus{
		State:            m.state,
		Ready:            m.state == StateReady,
		NeedsKey:         m.state == StateNeedsKeyExtraction,
		DataSourceMode:   mode,
		OfflineBundleDir: m.offlineBundleDir,
		ProfileHash:      profHash,
		SaasHash:         saasHash,
		CacheDir:         m.mirrorDir,
		LastRefreshUnix:  m.lastRefreshUnix,
		LastRefreshMs:    m.lastRefreshMs,
		DBStatuses:       statuses,
		MissingKeyDBs:    missingKeys,
		LastError:        m.lastError,
	}
}

// Close closes all active and retired SQLite connections and cleans up local mirror files.
// Never touches any source WeCom files or user offline bundle files.
func (m *Manager) Close() error {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	m.reapMu.Lock()
	m.mu.Lock()
	m.closed = true
	m.stopReapTimerLocked()
	toClose := make([]retiredHandle, 0, len(m.slots)+len(m.retired))
	for _, slot := range m.slots {
		if slot.db != nil || (slot.ownedMirror && slot.mirrorPath != "") {
			toClose = append(toClose, retiredHandle{
				db:         slot.db,
				path:       slot.mirrorPath,
				removeFile: slot.ownedMirror,
			})
			slot.db = nil
			slot.mirrorPath = ""
			slot.ownedMirror = false
		}
	}
	toClose = append(toClose, m.retired...)
	m.retired = nil
	m.mu.Unlock()
	m.reapMu.Unlock()

	var firstErr error
	for _, h := range toClose {
		if h.db != nil {
			if err := h.db.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if h.removeFile && h.path != "" {
			_ = os.Remove(h.path)
			_ = os.Remove(h.path + ".tmp")
		}
	}
	return firstErr
}

func (m *Manager) tryAutoExtractKeys(ctx context.Context, paths []string) int {
	if len(paths) == 0 || m.opts.DisableAutoKeyExtract {
		return 0
	}
	extractor := m.opts.KeyExtractor
	if extractor == nil {
		if !crypto.SupportsUnprivilegedKeyExtract() {
			return 0
		}
		extractor = crypto.LocalSession
	}

	seen := make(map[string]struct{}, len(paths))
	var missing []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		if crypto.IsPlaintextSQLite(p) {
			continue
		}
		if _, err := m.keyStore.FindMatchingKey(p); err == nil {
			continue
		}
		missing = append(missing, p)
	}
	if len(missing) == 0 {
		return 0
	}

	check := func() error {
		if ctx != nil {
			return ctx.Err()
		}
		return nil
	}
	found, _ := extractor(missing, check)
	if len(found) == 0 {
		return 0
	}
	_, _ = m.keyStore.SaveKeys(found)
	return len(found)
}

func (m *Manager) isDBReadable(dbPath string) bool {
	if dbPath == "" {
		return false
	}
	if st, err := os.Stat(dbPath); err != nil || st.IsDir() {
		return false
	}
	if crypto.IsPlaintextSQLite(dbPath) {
		return true
	}
	_, err := m.keyStore.FindMatchingKey(dbPath)
	return err == nil
}

func collectCandidateExtractPaths(layout *platform.WeComLayout) []string {
	if layout == nil {
		return nil
	}
	var out []string
	seen := make(map[string]struct{})
	add := func(p string) {
		if p == "" {
			return
		}
		if _, dup := seen[p]; dup {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, d := range layout.DBDescriptors() {
		add(d.Path)
	}
	for _, cand := range layout.CandidateProfiles {
		add(cand.InfoDB)
		add(cand.SessionDB)
		if cand.Dir != "" {
			if alt, err := platform.DiscoverWeComLayout(cand.Dir); err == nil && alt != nil {
				for _, d := range alt.DBDescriptors() {
					add(d.Path)
				}
			}
		}
	}
	return out
}

func markSelectedCandidate(cands []platform.ProfileCandidate, selectedDir string) []platform.ProfileCandidate {
	out := make([]platform.ProfileCandidate, len(cands))
	cleanSel := filepath.Clean(selectedDir)
	for i, c := range cands {
		c.Selected = strings.EqualFold(filepath.Clean(c.Dir), cleanSel)
		out[i] = c
	}
	return out
}

func (m *Manager) buildSpecs(layout *platform.WeComLayout) []dbSpec {
	descs := layout.DBDescriptors()
	specs := make([]dbSpec, 0, len(descs))
	for _, d := range descs {
		specs = append(specs, dbSpec{name: d.Name, path: d.Path, required: d.Required})
	}
	return specs
}

func (m *Manager) buildSlotFromScratch(ctx context.Context, mirrorDir string, spec dbSpec, gen uint64) *dbSlot {
	start := time.Now()
	slot := &dbSlot{
		name:     spec.name,
		required: spec.required,
		srcPath:  spec.path,
		gen:      gen,
		status: DBStatus{
			Name:       spec.name,
			SourcePath: spec.path,
		},
	}

	if spec.path == "" {
		slot.status.Mode = "missing"
		return slot
	}
	st, err := os.Stat(spec.path)
	if err != nil || st.IsDir() {
		slot.status.Mode = "missing"
		return slot
	}
	slot.status.Exists = true
	slot.status.SourceSize = st.Size()
	if walSt, werr := os.Stat(spec.path + "-wal"); werr == nil && !walSt.IsDir() {
		slot.status.WALSize = walSt.Size()
	}

	isPlain := crypto.IsPlaintextSQLite(spec.path)
	var key *crypto.DBKey
	if !isPlain {
		k, kerr := m.keyStore.FindMatchingKey(spec.path)
		if kerr != nil || k == nil {
			slot.status.Mode = "locked"
			slot.status.Error = "需要提取本机解密密钥"
			slot.status.LastSyncMs = time.Since(start).Milliseconds()
			return slot
		}
		key = k
	}

	dstPath := filepath.Join(mirrorDir, fmt.Sprintf("%s_%d.sqlite", spec.name, gen))
	info, err := crypto.DecryptToFileParallelWithInfo(spec.path, dstPath, key)
	if err != nil {
		_ = os.Remove(dstPath)
		slot.status.Mode = "error"
		slot.status.Error = err.Error()
		slot.status.LastSyncMs = time.Since(start).Milliseconds()
		return slot
	}

	db, err := openMirrorSQLite(ctx, dstPath)
	if err != nil {
		_ = os.Remove(dstPath)
		slot.status.Mode = "error"
		slot.status.Error = err.Error()
		slot.status.LastSyncMs = time.Since(start).Milliseconds()
		return slot
	}

	var mirrorSize int64
	if mst, merr := os.Stat(dstPath); merr == nil {
		mirrorSize = mst.Size()
	}

	syncMode := "full"
	if info.Plaintext {
		syncMode = "copy"
	}

	slot.key = key
	slot.plaintext = info.Plaintext
	slot.pageSize = info.PageSize
	slot.mirrorPath = dstPath
	slot.ownedMirror = true
	slot.db = db
	slot.sig = dbSignature{
		baseSize:    info.BaseSize,
		baseModTime: info.BaseModTime,
		walSize:     info.WALSize,
		walModTime:  info.WALModTime,
		hasWAL:      info.HasWAL,
		walSalt1:    info.WALSalt1,
		walSalt2:    info.WALSalt2,
		walOffset:   info.WALCommittedOffset,
	}
	slot.status = DBStatus{
		Name:         spec.name,
		SourcePath:   spec.path,
		MirrorPath:   dstPath,
		Exists:       true,
		Readable:     true,
		Mode:         modeForKey(key, info.Plaintext),
		SourceSize:   info.BaseSize,
		WALSize:      info.WALSize,
		MirrorSize:   mirrorSize,
		LastSyncMode: syncMode,
		LastSyncMs:   time.Since(start).Milliseconds(),
	}
	return slot
}

func (m *Manager) recomputeStateLocked() {
	infoSlot := m.slots[DBInfo]
	sessSlot := m.slots[DBSession]

	needsKey := false
	if infoSlot != nil && infoSlot.status.Mode == "locked" {
		needsKey = true
	}
	if sessSlot != nil && sessSlot.status.Mode == "locked" {
		needsKey = true
	}

	if needsKey {
		m.state = StateNeedsKeyExtraction
		m.lastError = ""
		return
	}
	if infoSlot != nil && infoSlot.status.Readable && (sessSlot == nil || !sessSlot.status.Exists || sessSlot.status.Readable) {
		m.state = StateReady
		m.lastError = ""
		return
	}
	m.state = StateError
	switch {
	case infoSlot != nil && infoSlot.status.Error != "":
		m.lastError = infoSlot.status.Error
	case sessSlot != nil && sessSlot.status.Error != "":
		m.lastError = sessSlot.status.Error
	case m.lastError == "":
		m.lastError = "核心数据库镜像不可用"
	}
}

func (m *Manager) isActiveMirrorPath(path string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, slot := range m.slots {
		if slot != nil && slot.mirrorPath == path {
			return true
		}
	}
	return false
}

func (m *Manager) reapRetired(forceAll bool) {
	m.reapMu.Lock()
	defer m.reapMu.Unlock()

	now := time.Now()
	m.mu.Lock()
	activePaths := make(map[string]bool, len(m.slots))
	for _, slot := range m.slots {
		if slot != nil && slot.mirrorPath != "" {
			activePaths[slot.mirrorPath] = true
		}
	}
	var remaining []retiredHandle
	var toClose []retiredHandle
	for _, h := range m.retired {
		if forceAll || !now.Before(h.expireAt) {
			if h.removeFile && h.path != "" && activePaths[h.path] {
				h.removeFile = false
			}
			toClose = append(toClose, h)
		} else {
			remaining = append(remaining, h)
		}
	}
	m.retired = remaining
	m.mu.Unlock()

	for _, h := range toClose {
		if h.db != nil {
			storage.EvictSchemaCache(h.db)
			_ = h.db.Close()
		}
		if h.removeFile && h.path != "" && !m.isActiveMirrorPath(h.path) {
			_ = os.Remove(h.path)
		}
	}
}

func openMirrorSQLite(ctx context.Context, path string) (*sql.DB, error) {
	return storage.OpenReadOnlySQLite(ctx, path, 8, 4)
}

func cloneOrCopyFile(src, dst string) error {
	return storage.CloneOrCopyAtomic(context.Background(), src, dst, 0o600)
}

func cleanupStaleMirrorFiles(dir string, active map[string]bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".sqlite") && !strings.HasSuffix(name, ".tmp") {
			continue
		}
		full := filepath.Join(dir, name)
		if active[full] {
			continue
		}
		_ = os.Remove(full)
	}
}

func modeForKey(key *crypto.DBKey, plaintext bool) string {
	if plaintext || key == nil {
		return "plaintext"
	}
	if key.Alg == "local" {
		return "sm4"
	}
	return "aes"
}

// DBKeyCopy returns a defensive copy of key.
func DBKeyCopy(key crypto.DBKey) crypto.DBKey {
	b := make([]byte, len(key.Key))
	copy(b, key.Key)
	return crypto.DBKey{Alg: key.Alg, Key: b}
}
