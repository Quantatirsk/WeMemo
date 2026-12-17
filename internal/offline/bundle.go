package offline

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"wememo/internal/analytics"
	"wememo/internal/crypto"
	"wememo/internal/media"
	"wememo/internal/mirror"
	"wememo/internal/platform"
	"wememo/internal/protobuf"
	"wememo/internal/storage"
)

const (
	// ManifestVersion is the current portable offline bundle schema version.
	ManifestVersion = 1

	// DefaultMaxLightFileBytes is the default 20 MiB per-file threshold when IncludeLargeFiles is false.
	DefaultMaxLightFileBytes int64 = 20 * 1024 * 1024

	// DefaultMaxAvatarFetch caps the number of priority user avatars archived per export.
	DefaultMaxAvatarFetch = 1500

	dbExportWorkerCount        = 4
	avatarWorkerCount          = 32
	avatarFetchTimeout         = 3500 * time.Millisecond
	avatarCircuitColdFailLimit = 12
	avatarCircuitWarmFailLimit = 32
	mediaMinWorkerCount        = 4
	mediaMaxWorkerCount        = 8
	maxAvatarBodyBytes         = 4 << 20 // 4 MiB
	copyBufferSize             = 256 << 10
)

var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, copyBufferSize)
		return &b
	},
}

var canonicalDBNames = platform.CanonicalDBNames()

// Manifest describes the contents, counts, and metadata of a portable offline bundle.
type Manifest struct {
	FormatVersion     int      `json:"formatVersion"`
	AppVersion        string   `json:"appVersion"`
	CreatedAt         int64    `json:"createdAt"`
	UpdatedAt         int64    `json:"updatedAt"`
	UpdatedAtText     string   `json:"updatedAtText"`
	CreatedOnOS       string   `json:"createdOnOs"`
	ProfileHash       string   `json:"profileHash,omitempty"`
	IncludeLargeFiles bool     `json:"includeLargeFiles"`
	MaxFileSizeBytes  int64    `json:"maxFileSizeBytes"`
	DBFiles           []string `json:"dbFiles"`
	Conversations     int      `json:"conversations"`
	Messages          int      `json:"messages"`
	Users             int      `json:"users"`
	Departments       int      `json:"departments"`
	Favorites         int      `json:"favorites"`
	WeDriveFiles      int      `json:"weDriveFiles"`
	MediaCount        int      `json:"mediaCount"`
	MediaBytes        int64    `json:"mediaBytes"`
	AvatarCount       int      `json:"avatarCount"`
	SkippedLargeFiles int      `json:"skippedLargeFiles"`
	HasInsights       bool     `json:"hasInsights"`
}

// ExportOptions configures portable offline bundle export behavior.
type ExportOptions struct {
	TargetDir          string               `json:"targetDir,omitempty"`
	IncludeLargeFiles  bool                 `json:"includeLargeFiles"`
	MaxLightFileBytes  int64                `json:"maxLightFileBytes,omitempty"`
	MaxAvatarFetch     int                  `json:"maxAvatarFetch,omitempty"`
	AvatarCacheDir     string               `json:"avatarCacheDir,omitempty"`
	SkipNetworkAvatars bool                 `json:"skipNetworkAvatars,omitempty"`
	OnProgress         func(ExportProgress) `json:"-"`
}

// ExportProgress reports live stage progress during ExportBundle.
type ExportProgress struct {
	Stage      string `json:"stage"` // "db"|"avatars"|"media"|"insights"|"done"|"error"|"canceled"
	StageLabel string `json:"stageLabel"`
	Percent    int    `json:"percent"`
	Detail     string `json:"detail"`
	Done       int    `json:"done"`
	Total      int    `json:"total"`
	ElapsedMs  int64  `json:"elapsedMs"`
	BundleDir  string `json:"bundleDir"`
	Error      string `json:"error,omitempty"`
}

// ValidateBundleDir verifies that dir is a readable portable offline bundle containing
// a valid manifest.json (FormatVersion >= 1) and plaintext SQLite db/info.sqlite & db/session.sqlite.
func ValidateBundleDir(dir string) (*Manifest, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("离线副本目录路径为空")
	}
	st, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("无法访问离线副本目录: %w", err)
	}
	if !st.IsDir() {
		return nil, errors.New("离线副本路径不是目录")
	}

	manifestPath := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("缺少或无法读取 manifest.json: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest.json 格式无效: %w", err)
	}
	if m.FormatVersion < 1 {
		return nil, fmt.Errorf("manifest.json 版本无效: %d", m.FormatVersion)
	}

	for _, reqDB := range []string{"info.sqlite", "session.sqlite"} {
		dbPath := filepath.Join(dir, "db", reqDB)
		if !crypto.IsPlaintextSQLite(dbPath) {
			return nil, fmt.Errorf("缺少或损坏的明文数据库: db/%s", reqDB)
		}
	}

	return &m, nil
}

// AvatarFetcher resolves remote avatar URLs in-process without requiring a loopback HTTP hop.
// *media.MediaServer satisfies this interface directly; tests may pass a lightweight fake adapter.
type AvatarFetcher interface {
	FetchRemoteAvatar(ctx context.Context, key, rawURL string) (body []byte, cachePath string, ok bool)
}

// ExportBundle exports the active decrypted SQLite mirrors, priority avatars, media attachments,
// and optional precomputed Annual Insights into a self-contained, cross-platform offline bundle.
// It is strictly read-only with respect to the WeCom container and supports incremental re-export.
func ExportBundle(
	ctx context.Context,
	mgr *mirror.Manager,
	resolver *media.Resolver,
	avatarFetcher AvatarFetcher,
	insights *analytics.Stats,
	opts ExportOptions,
) (*Manifest, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()

	targetDir := strings.TrimSpace(opts.TargetDir)
	if targetDir == "" {
		targetDir = platform.DefaultOfflineBundleDir()
	}
	if abs, err := filepath.Abs(targetDir); err == nil {
		targetDir = filepath.Clean(abs)
	} else {
		targetDir = filepath.Clean(targetDir)
	}

	emit := func(stage, label string, pct, done, total int, detail, errMsg string) {
		if opts.OnProgress == nil {
			return
		}
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		opts.OnProgress(ExportProgress{
			Stage:      stage,
			StageLabel: label,
			Percent:    pct,
			Detail:     detail,
			Done:       done,
			Total:      total,
			ElapsedMs:  time.Since(start).Milliseconds(),
			BundleDir:  targetDir,
			Error:      errMsg,
		})
	}

	fail := func(err error) (*Manifest, error) {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			emit("canceled", "已取消导出", 0, 0, 0, "导出操作已取消", err.Error())
		} else {
			emit("error", "导出失败", 0, 0, 0, err.Error(), err.Error())
		}
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if mgr == nil {
		return fail(errors.New("镜像管理器未初始化"))
	}

	// Safety guard: never write inside the WeCom container directory.
	if layout := mgr.Layout(); layout != nil {
		for _, protected := range []string{layout.ContainerRoot, layout.WeComRoot, layout.ProfileDir} {
			if protected != "" && isPathWithin(protected, targetDir) {
				return fail(errors.New("导出目录不能位于企微数据目录内部"))
			}
		}
	}

	maxLightBytes := opts.MaxLightFileBytes
	if maxLightBytes <= 0 {
		maxLightBytes = DefaultMaxLightFileBytes
	}
	maxAvatarFetch := opts.MaxAvatarFetch
	if maxAvatarFetch <= 0 {
		maxAvatarFetch = DefaultMaxAvatarFetch
	}
	avatarCacheDir := strings.TrimSpace(opts.AvatarCacheDir)
	if avatarCacheDir == "" {
		avatarCacheDir = platform.AvatarCacheDir()
	}

	// Preserve CreatedAt from an existing manifest when updating incrementally.
	var prevCreatedAt int64
	if existingRaw, err := os.ReadFile(filepath.Join(targetDir, "manifest.json")); err == nil {
		var prev Manifest
		if json.Unmarshal(existingRaw, &prev) == nil && prev.CreatedAt > 0 {
			prevCreatedAt = prev.CreatedAt
		}
	}

	// Ensure bundle directory structure.
	for _, sub := range []string{"", "db", "avatars", "media"} {
		dir := targetDir
		if sub != "" {
			dir = filepath.Join(targetDir, sub)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fail(fmt.Errorf("创建离线副本目录失败: %w", err))
		}
	}

	// =========================================================================
	// Stage 1: Database export ("db", 0..25%) — staged to .stage-* for atomicity
	// =========================================================================
	dbDir := filepath.Join(targetDir, "db")
	committed := false
	stagedFiles := make([]string, 0, len(canonicalDBNames)+2)
	defer func() {
		if !committed {
			for _, p := range stagedFiles {
				_ = os.Remove(p)
				_ = os.Remove(p + "-journal")
				_ = os.Remove(p + "-wal")
				_ = os.Remove(p + "-shm")
			}
		}
	}()

	emit("db", "导出数据库", 0, 0, len(canonicalDBNames), "正在复制明文 SQLite 镜像…", "")

	type stagedDB struct {
		name       string
		filename   string
		stagedPath string
		finalPath  string
	}

	type dbCopyJob struct {
		slot       int
		name       string
		mirrorPath string
		filename   string
		stagedPath string
		finalPath  string
	}

	status := mgr.Status()
	dbJobs := make([]dbCopyJob, 0, len(canonicalDBNames))
	for _, name := range canonicalDBNames {
		ds, ok := status.DBStatuses[name]
		if !ok || !ds.Readable || strings.TrimSpace(ds.MirrorPath) == "" {
			continue
		}
		if !crypto.IsPlaintextSQLite(ds.MirrorPath) {
			continue
		}
		filename := name + ".sqlite"
		stagedPath := filepath.Join(dbDir, ".stage-"+filename)
		finalPath := filepath.Join(dbDir, filename)
		stagedFiles = append(stagedFiles, stagedPath)
		dbJobs = append(dbJobs, dbCopyJob{
			slot:       len(dbJobs),
			name:       name,
			mirrorPath: ds.MirrorPath,
			filename:   filename,
			stagedPath: stagedPath,
			finalPath:  finalPath,
		})
	}

	stagedDBs := make([]stagedDB, len(dbJobs))
	exportedDBPaths := make(map[string]string, len(dbJobs))
	dbFiles := make([]string, len(dbJobs))

	if len(dbJobs) > 0 {
		dbCtx, cancelDB := context.WithCancel(ctx)
		defer cancelDB()

		var (
			dbErrOnce sync.Once
			dbErr     error
			dbDone    atomic.Int64
			emitMu    sync.Mutex
		)
		recordDBErr := func(err error) {
			dbErrOnce.Do(func() {
				dbErr = err
				cancelDB()
			})
		}

		dbCh := make(chan dbCopyJob, len(dbJobs))
		for _, job := range dbJobs {
			dbCh <- job
		}
		close(dbCh)

		workers := dbExportWorkerCount
		if len(dbJobs) < workers {
			workers = len(dbJobs)
		}
		var dbWG sync.WaitGroup
		for w := 0; w < workers; w++ {
			dbWG.Add(1)
			go func() {
				defer dbWG.Done()
				for job := range dbCh {
					if err := dbCtx.Err(); err != nil {
						recordDBErr(err)
						return
					}
					if err := cloneOrCopyAtomic(dbCtx, job.mirrorPath, job.stagedPath); err != nil {
						recordDBErr(fmt.Errorf("导出数据库 %s 失败: %w", job.name, err))
						return
					}
					if !crypto.IsPlaintextSQLite(job.stagedPath) {
						recordDBErr(fmt.Errorf("导出的数据库 %s 校验失败", job.name))
						return
					}
					stagedDBs[job.slot] = stagedDB{
						name:       job.name,
						filename:   job.filename,
						stagedPath: job.stagedPath,
						finalPath:  job.finalPath,
					}
					dbFiles[job.slot] = job.filename
					done := int(dbDone.Add(1))
					pct := 2 + (done * 18 / len(dbJobs))
					emitMu.Lock()
					emit("db", "导出数据库", pct, done, len(dbJobs), fmt.Sprintf("已导出 db/%s.sqlite", job.name), "")
					emitMu.Unlock()
				}
			}()
		}
		dbWG.Wait()
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if dbErr != nil {
			return fail(dbErr)
		}
		for _, sdb := range stagedDBs {
			exportedDBPaths[sdb.name] = sdb.stagedPath
		}
	}

	if exportedDBPaths[mirror.DBInfo] == "" {
		return fail(errors.New("缺少可读的 info.sqlite 镜像，无法导出离线副本"))
	}
	if exportedDBPaths[mirror.DBSession] == "" {
		return fail(errors.New("缺少可读的 session.sqlite 镜像，无法导出离线副本"))
	}

	// Open exported DBs strictly read-only for subsequent stages.
	openHandles := make(map[string]*sql.DB)
	closeHandles := func() {
		for k, db := range openHandles {
			if db != nil {
				_ = db.Close()
			}
			delete(openHandles, k)
		}
	}
	defer closeHandles()

	openExported := func(name string) (*sql.DB, error) {
		p, ok := exportedDBPaths[name]
		if !ok || p == "" {
			return nil, nil
		}
		db, err := openReadOnlySQLite(ctx, p)
		if err != nil {
			return nil, err
		}
		openHandles[name] = db
		return db, nil
	}

	infoDB, err := openExported(mirror.DBInfo)
	if err != nil {
		return fail(fmt.Errorf("打开导出的 info.sqlite 失败: %w", err))
	}
	sessDB, err := openExported(mirror.DBSession)
	if err != nil {
		return fail(fmt.Errorf("打开导出的 session.sqlite 失败: %w", err))
	}
	colDB, _ := openExported(mirror.DBCollection)
	wdDB, _ := openExported(mirror.DBWeDriveLocal)
	qyDB, _ := openExported(mirror.DBQyDisk)
	ftsDB, _ := openExported(mirror.DBSessionFTS)
	corpAppDB, _ := openExported(mirror.DBCorpApp)

	// Quick entity totals for Manifest.
	var (
		convCount    int
		msgCount     int
		userCount    int
		deptCount    int
		favCount     int
		weDriveCount int
	)
	if tableExists(infoDB, "CONVERSATION") {
		_ = infoDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM CONVERSATION`).Scan(&convCount)
	}
	if tableExists(infoDB, "MESSAGE") {
		_ = infoDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM MESSAGE`).Scan(&msgCount)
	}
	if tableExists(sessDB, "USER") {
		_ = sessDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM USER`).Scan(&userCount)
	}
	if tableExists(sessDB, "DEPARTMENT") {
		whereDel := ""
		if columnExists(sessDB, "DEPARTMENT", "to_be_del") {
			whereDel = " WHERE COALESCE(to_be_del, 0) = 0"
		}
		_ = sessDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM DEPARTMENT`+whereDel).Scan(&deptCount)
	}
	if colDB != nil && tableExists(colDB, "tb_favorite") {
		_ = colDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tb_favorite`).Scan(&favCount)
	}
	if wdDB != nil && tableExists(wdDB, "File") {
		_ = wdDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM File`).Scan(&weDriveCount)
	} else if qyDB != nil && tableExists(qyDB, "file") {
		_ = qyDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM file`).Scan(&weDriveCount)
	}

	emit("db", "导出数据库", 25, len(dbFiles), len(dbFiles), fmt.Sprintf("已导出 %d 个数据库（%d 条消息）", len(dbFiles), msgCount), "")

	// =========================================================================
	// Stage 2: Priority avatars & collages ("avatars", 25..55%)
	// =========================================================================
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	emit("avatars", "打包头像与群图标", 25, 0, 0, "正在收集优先联系人与群头像…", "")

	avatarMap, err := exportAvatars(
		ctx,
		targetDir,
		avatarCacheDir,
		infoDB,
		sessDB,
		ftsDB,
		corpAppDB,
		resolver,
		avatarFetcher,
		maxAvatarFetch,
		opts.SkipNetworkAvatars,
		func(done, total int, detail string) {
			pct := 25
			if total > 0 {
				pct = 25 + (done * 30 / total)
				if pct > 55 {
					pct = 55
				}
			}
			emit("avatars", "打包头像与群图标", pct, done, total, detail, "")
		},
	)
	if err != nil {
		return fail(err)
	}
	emit("avatars", "打包头像与群图标", 55, len(avatarMap), len(avatarMap), fmt.Sprintf("已打包 %d 个头像资源", len(avatarMap)), "")

	// =========================================================================
	// Stage 3: Media attachments & offline_media.sqlite ("media", 55..90%)
	// =========================================================================
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	emit("media", "归档聊天附件", 55, 0, 0, "正在扫描图片、语音、视频与文档…", "")

	stagedMediaIndexPath := filepath.Join(dbDir, ".stage-offline_media.sqlite")
	stagedFiles = append(stagedFiles, stagedMediaIndexPath)

	mediaRes, err := exportMediaAndIndex(
		ctx,
		targetDir,
		stagedMediaIndexPath,
		infoDB,
		colDB,
		resolver,
		avatarMap,
		opts.IncludeLargeFiles,
		maxLightBytes,
		func(pct, done, total int, detail string) {
			emit("media", "归档聊天附件", pct, done, total, detail, "")
		},
	)
	if err != nil {
		return fail(err)
	}

	// Release all read-only DB handles before finalizing Stage 4 so no file locks linger on Windows.
	closeHandles()

	emit("media", "归档聊天附件", 90, mediaRes.mediaCount, mediaRes.mediaCount,
		fmt.Sprintf("已归档 %d 个附件文件（跳过大文件 %d 个）", mediaRes.mediaCount, mediaRes.skippedLarge), "")

	// =========================================================================
	// Stage 4: Insights, atomic commit & manifest.json ("insights", 90..100%)
	// =========================================================================
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	emit("insights", "写入拾光数据与清单", 92, 0, 2, "正在生成离线索引清单…", "")

	insightsPath := filepath.Join(targetDir, "insights.json")
	stagedInsightsPath := ""
	hasInsights := false
	if insights != nil {
		fp := computeFinalDBFingerprint(exportedDBPaths[mirror.DBInfo], exportedDBPaths[mirror.DBSession])
		stagedInsightsPath = filepath.Join(targetDir, ".stage-insights.json")
		stagedFiles = append(stagedFiles, stagedInsightsPath)
		if err := writeInsightsFileAtomic(stagedInsightsPath, fp, insights); err != nil {
			return fail(fmt.Errorf("写入 insights.json 失败: %w", err))
		}
		hasInsights = true
	} else {
		// Preserve any existing insights.json during incremental re-export when no new stats are provided.
		hasInsights = nonEmptyFile(insightsPath)
	}

	emit("insights", "写入拾光数据与清单", 96, 1, 2, "正在提交离线副本与清单…", "")

	now := time.Now()
	createdAt := now.Unix()
	if prevCreatedAt > 0 {
		createdAt = prevCreatedAt
	}
	var manifestMaxBytes int64
	if !opts.IncludeLargeFiles {
		manifestMaxBytes = maxLightBytes
	}

	manifest := Manifest{
		FormatVersion:     ManifestVersion,
		AppVersion:        platform.AppVersion,
		CreatedAt:         createdAt,
		UpdatedAt:         now.Unix(),
		UpdatedAtText:     now.In(protobuf.BeijingTZ).Format("2006-01-02 15:04:05"),
		CreatedOnOS:       platform.PlatformLabel(),
		ProfileHash:       status.ProfileHash,
		IncludeLargeFiles: opts.IncludeLargeFiles,
		MaxFileSizeBytes:  manifestMaxBytes,
		DBFiles:           dbFiles,
		Conversations:     convCount,
		Messages:          msgCount,
		Users:             userCount,
		Departments:       deptCount,
		Favorites:         favCount,
		WeDriveFiles:      weDriveCount,
		MediaCount:        mediaRes.mediaCount,
		MediaBytes:        mediaRes.mediaBytes,
		AvatarCount:       len(avatarMap),
		SkippedLargeFiles: mediaRes.skippedLarge,
		HasInsights:       hasInsights,
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fail(fmt.Errorf("序列化 manifest.json 失败: %w", err))
	}
	manifestBytes = append(manifestBytes, '\n')

	if err := ctx.Err(); err != nil {
		return fail(err)
	}

	// Final atomic commit: only promote staged DBs, media index, insights, and manifest
	// after Stages 1-3 and serialization have all succeeded.
	for _, sdb := range stagedDBs {
		if err := os.Rename(sdb.stagedPath, sdb.finalPath); err != nil {
			return fail(fmt.Errorf("提交数据库 %s 失败: %w", sdb.name, err))
		}
		_ = os.Chmod(sdb.finalPath, 0o600)
	}
	finalMediaIndexPath := filepath.Join(dbDir, "offline_media.sqlite")
	if err := os.Rename(stagedMediaIndexPath, finalMediaIndexPath); err != nil {
		return fail(fmt.Errorf("提交离线媒体索引失败: %w", err))
	}
	_ = os.Chmod(finalMediaIndexPath, 0o600)

	if stagedInsightsPath != "" {
		if err := os.Rename(stagedInsightsPath, insightsPath); err != nil {
			return fail(fmt.Errorf("提交 insights.json 失败: %w", err))
		}
		_ = os.Chmod(insightsPath, 0o600)
	}

	if err := writeBytesAtomic(filepath.Join(targetDir, "manifest.json"), manifestBytes, 0o600); err != nil {
		return fail(fmt.Errorf("写入 manifest.json 失败: %w", err))
	}
	committed = true

	emit("done", "导出完成", 100, mediaRes.mediaCount, mediaRes.mediaCount,
		fmt.Sprintf("已成功导出离线副本（%d 数据库 · %d 附件 · %d 头像）", len(dbFiles), mediaRes.mediaCount, len(avatarMap)), "")

	return &manifest, nil
}

// =============================================================================
// Stage 2: Avatar Collection & Concurrent Archiving
// =============================================================================

type avatarJob struct {
	key          string
	rawURL       string
	localSrcPath string
	dstFilename  string
}

type groupCollageCandidate struct {
	sortedUIDs []int64
	rawUIDs    []int64
}

type appIconCandidate struct {
	key string
	url string
}

func exportAvatars(
	ctx context.Context,
	targetDir string,
	avatarCacheDir string,
	infoDB *sql.DB,
	sessDB *sql.DB,
	ftsDB *sql.DB,
	corpAppDB *sql.DB,
	resolver *media.Resolver,
	avatarFetcher AvatarFetcher,
	maxAvatarFetch int,
	skipNetwork bool,
	onProgress func(done, total int, detail string),
) (map[string]string, error) {
	priorityUIDs := make([]int64, 0, min(maxAvatarFetch, 1024))
	seenUID := make(map[int64]struct{}, min(maxAvatarFetch, 1024))
	addPriorityUID := func(uid int64) {
		if uid <= 0 || len(priorityUIDs) >= maxAvatarFetch {
			return
		}
		if _, dup := seenUID[uid]; dup {
			return
		}
		seenUID[uid] = struct{}{}
		priorityUIDs = append(priorityUIDs, uid)
	}

	var groups []groupCollageCandidate
	var appIcons []appIconCandidate

	// 1. Scan CONVERSATION for DM peers, group members (up to 9 per group), and app icons (ct=6).
	if infoDB != nil && tableExists(infoDB, "CONVERSATION") {
		selSticky := "0"
		if columnExists(infoDB, "CONVERSATION", "is_sticky") {
			selSticky = "COALESCE(is_sticky, 0)"
		}
		selSort := "0"
		hasSort := columnExists(infoDB, "CONVERSATION", "sort_time")
		hasMod := columnExists(infoDB, "CONVERSATION", "modify_time")
		switch {
		case hasSort && hasMod:
			selSort = "COALESCE(NULLIF(sort_time, 0), modify_time, 0)"
		case hasSort:
			selSort = "COALESCE(sort_time, 0)"
		case hasMod:
			selSort = "COALESCE(modify_time, 0)"
		}
		selMembers := "NULL"
		if columnExists(infoDB, "CONVERSATION", "member_bin") {
			selMembers = "member_bin"
		}
		selExtras := "NULL"
		if columnExists(infoDB, "CONVERSATION", "extras") {
			selExtras = "extras"
		}

		q := `SELECT COALESCE(RID, 0), COALESCE(conversationtype, 0), ` + selMembers + `, ` + selExtras +
			` FROM CONVERSATION ORDER BY ` + selSticky + ` DESC, ` + selSort + ` DESC, LID ASC`
		rows, err := infoDB.QueryContext(ctx, q)
		if err == nil {
			for rows.Next() {
				if err := ctx.Err(); err != nil {
					rows.Close()
					return nil, err
				}
				var rid int64
				var convType int
				var memberBlob, extrasBlob []byte
				if err := rows.Scan(&rid, &convType, &memberBlob, &extrasBlob); err != nil {
					continue
				}
				switch convType {
				case 0:
					addPriorityUID(rid)
				case 1:
					if len(memberBlob) == 0 {
						continue
					}
					members := protobuf.DecodeMemberBin(memberBlob)
					if len(members) == 0 {
						continue
					}
					sortedMembers := make([]protobuf.ConvMember, len(members))
					copy(sortedMembers, members)
					sort.Slice(sortedMembers, func(i, j int) bool {
						if sortedMembers[i].JoinTime != sortedMembers[j].JoinTime {
							return sortedMembers[i].JoinTime < sortedMembers[j].JoinTime
						}
						return sortedMembers[i].UID < sortedMembers[j].UID
					})

					sortedUIDs := make([]int64, 0, len(sortedMembers))
					addedForGroup := 0
					for _, m := range sortedMembers {
						if m.UID <= 0 {
							continue
						}
						sortedUIDs = append(sortedUIDs, m.UID)
						if addedForGroup < 9 {
							addPriorityUID(m.UID)
							addedForGroup++
						}
					}
					rawUIDs := make([]int64, 0, len(members))
					for _, m := range members {
						if m.UID > 0 {
							rawUIDs = append(rawUIDs, m.UID)
						}
					}
					if len(sortedUIDs) >= 2 || len(rawUIDs) >= 2 {
						groups = append(groups, groupCollageCandidate{
							sortedUIDs: sortedUIDs,
							rawUIDs:    rawUIDs,
						})
					}
				case 6:
					if rid > 0 && len(extrasBlob) > 0 {
						ex := protobuf.DecodeConvExtras(extrasBlob)
						if u := strings.TrimSpace(ex.AppIconURL); u != "" {
							appIcons = append(appIcons, appIconCandidate{
								key: "app_" + strconv.FormatInt(rid, 10),
								url: u,
							})
						}
					}
				}
			}
			rows.Close()
		}
	}

	// 2. Hot contacts from session_fts.sqlite FTS5_HOT_USER2_content.
	if ftsDB != nil && len(priorityUIDs) < maxAvatarFetch && tableExists(ftsDB, "FTS5_HOT_USER2_content") {
		rows, err := ftsDB.QueryContext(ctx, `SELECT id FROM FTS5_HOT_USER2_content`)
		if err == nil {
			for rows.Next() {
				if err := ctx.Err(); err != nil {
					rows.Close()
					return nil, err
				}
				var uid int64
				if err := rows.Scan(&uid); err == nil {
					addPriorityUID(uid)
					if len(priorityUIDs) >= maxAvatarFetch {
						break
					}
				}
			}
			rows.Close()
		}
	}

	// 3. Distinct MESSAGE.sender_id from info.sqlite.
	if infoDB != nil && len(priorityUIDs) < maxAvatarFetch && tableExists(infoDB, "MESSAGE") {
		rows, err := infoDB.QueryContext(ctx, `SELECT DISTINCT sender_id FROM MESSAGE WHERE sender_id > 0`)
		if err == nil {
			for rows.Next() {
				if err := ctx.Err(); err != nil {
					rows.Close()
					return nil, err
				}
				var uid int64
				if err := rows.Scan(&uid); err == nil {
					addPriorityUID(uid)
					if len(priorityUIDs) >= maxAvatarFetch {
						break
					}
				}
			}
			rows.Close()
		}
	}

	// 4. Enterprise workbench app icons from corpapp.sqlite CORPAPPDETAIL.
	if corpAppDB != nil && tableExists(corpAppDB, "CORPAPPDETAIL") {
		rows, err := corpAppDB.QueryContext(ctx, `SELECT id, blob FROM CORPAPPDETAIL`)
		if err == nil {
			for rows.Next() {
				var rowID int64
				var blob []byte
				if err := rows.Scan(&rowID, &blob); err != nil {
					continue
				}
				m := protobuf.FieldMap(blob)
				if u := strings.TrimSpace(protobuf.FirstString(m, 7)); u != "" {
					var appKeyID int64
					if v, ok := protobuf.FirstVarint(m, 2); ok {
						appKeyID = int64(v)
					}
					if appKeyID <= 0 {
						appKeyID = rowID
					}
					if appKeyID > 0 {
						appIcons = append(appIcons, appIconCandidate{
							key: "capp_" + strconv.FormatInt(appKeyID, 10),
							url: u,
						})
					}
				}
			}
			rows.Close()
		}
	}

	// 5. Load USER (RID, avatarurl) from session.sqlite.
	userAvatarURLs := make(map[int64]string, len(priorityUIDs))
	if sessDB != nil && tableExists(sessDB, "USER") && columnExists(sessDB, "USER", "avatarurl") {
		rows, err := sessDB.QueryContext(ctx, `SELECT RID, COALESCE(avatarurl, '') FROM USER WHERE avatarurl IS NOT NULL AND avatarurl != ''`)
		if err == nil {
			for rows.Next() {
				if err := ctx.Err(); err != nil {
					rows.Close()
					return nil, err
				}
				var rid int64
				var av string
				if err := rows.Scan(&rid, &av); err == nil && rid > 0 {
					av = strings.TrimSpace(av)
					if av != "" {
						userAvatarURLs[rid] = av
					}
				}
			}
			rows.Close()
		}
	}

	// 6. Build deduplicated job list.
	jobs := make([]avatarJob, 0, len(priorityUIDs)+len(groups)+len(appIcons))
	seenJobKey := make(map[string]struct{}, len(priorityUIDs)+len(groups)+len(appIcons))
	addJob := func(j avatarJob) {
		if j.key == "" || j.dstFilename == "" {
			return
		}
		if _, dup := seenJobKey[j.key]; dup {
			return
		}
		seenJobKey[j.key] = struct{}{}
		jobs = append(jobs, j)
	}

	avatarsDir := filepath.Join(targetDir, "avatars")
	existingAvatars := listNonEmptyFiles(avatarsDir)
	cachedAvatars := listNonEmptyFiles(avatarCacheDir)

	for _, uid := range priorityUIDs {
		key := "u_" + strconv.FormatInt(uid, 10)
		rawURL := userAvatarURLs[uid]
		dstFilename := key + ".img"
		if rawURL == "" {
			// Still include if already cached locally or previously exported incrementally.
			hasExisting := existingAvatars[dstFilename]
			hasCache := avatarCacheDir != "" && cachedAvatars[key+".img"]
			if !hasExisting && !hasCache {
				continue
			}
		}
		addJob(avatarJob{
			key:         key,
			rawURL:      rawURL,
			dstFilename: dstFilename,
		})
	}

	// Group collages (matching WeCom's sorted-order and raw-order MD5 lookup).
	collectURLs := func(uids []int64) []string {
		urls := make([]string, 0, 9)
		for _, uid := range uids {
			if av := userAvatarURLs[uid]; av != "" {
				urls = append(urls, av)
				if len(urls) == 9 {
					break
				}
			}
		}
		return urls
	}
	tryAddGroupCollage := func(urls []string) bool {
		if len(urls) < 2 {
			return false
		}
		hash := media.GroupAvatarMD5(urls)
		if hash == "" {
			return false
		}
		key := "grp_" + hash
		dstFilename := key + ".png"
		if existingAvatars[dstFilename] {
			addJob(avatarJob{key: key, dstFilename: dstFilename})
			return true
		}
		if resolver != nil {
			if localPath := resolver.ResolveGroupAvatar(urls); localPath != "" {
				addJob(avatarJob{
					key:          key,
					localSrcPath: localPath,
					dstFilename:  dstFilename,
				})
				return true
			}
		}
		return false
	}
	for _, grp := range groups {
		sortedURLs := collectURLs(grp.sortedUIDs)
		if !tryAddGroupCollage(sortedURLs) {
			rawURLs := collectURLs(grp.rawUIDs)
			tryAddGroupCollage(rawURLs)
		}
	}

	// Enterprise app icons (app_<rid> & capp_<id>).
	for _, ai := range appIcons {
		localSrc := ""
		if resolver != nil {
			localSrc = resolver.ResolveStaticIcon(ai.url)
		}
		addJob(avatarJob{
			key:          ai.key,
			rawURL:       ai.url,
			localSrcPath: localSrc,
			dstFilename:  ai.key + ".img",
		})
	}

	totalJobs := len(jobs)
	if totalJobs == 0 {
		return map[string]string{}, nil
	}

	// 7. Process jobs concurrently with a 32-worker pool, URL deduplication, and
	// unreachable-network circuit breaking so offline/intranet exports never stall.
	type avatarURLFlight struct {
		done      chan struct{}
		body      []byte
		cachePath string
		ok        bool
	}

	result := make(map[string]string, totalJobs)
	var resultMu sync.Mutex
	var doneCount atomic.Int64
	var netSuccess atomic.Int64
	var consecutiveNetFail atomic.Int64
	var networkTripped atomic.Bool
	var progressMu sync.Mutex
	lastEmit := time.Time{}

	var urlFlightsMu sync.Mutex
	urlFlights := make(map[string]*avatarURLFlight, 128)

	workerCtx, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()
	var errOnce sync.Once
	var fatalErr error
	recordFatal := func(err error) {
		errOnce.Do(func() {
			fatalErr = err
			cancelWorkers()
		})
	}

	fetchAvatarDedup := func(job avatarJob) ([]byte, string, bool) {
		if networkTripped.Load() {
			return nil, "", false
		}
		normKey := media.NormalizeAvatarURL(job.rawURL)
		if normKey == "" {
			normKey = strings.TrimSpace(job.rawURL)
		}

		urlFlightsMu.Lock()
		fl, joined := urlFlights[normKey]
		if !joined {
			fl = &avatarURLFlight{done: make(chan struct{})}
			urlFlights[normKey] = fl
		}
		urlFlightsMu.Unlock()

		if joined {
			select {
			case <-fl.done:
				return fl.body, fl.cachePath, fl.ok
			case <-workerCtx.Done():
				return nil, "", false
			}
		}

		defer close(fl.done)
		if networkTripped.Load() {
			return nil, "", false
		}

		fetchCtx, cancelFetch := context.WithTimeout(workerCtx, avatarFetchTimeout)
		body, cachePath, ok := avatarFetcher.FetchRemoteAvatar(fetchCtx, job.key, job.rawURL)
		cancelFetch()

		fl.body = body
		fl.cachePath = cachePath
		fl.ok = ok

		if ok {
			netSuccess.Add(1)
			consecutiveNetFail.Store(0)
		} else if workerCtx.Err() == nil {
			fails := consecutiveNetFail.Add(1)
			if (netSuccess.Load() == 0 && fails >= avatarCircuitColdFailLimit) || fails >= avatarCircuitWarmFailLimit {
				networkTripped.Store(true)
			}
		}
		return body, cachePath, ok
	}

	jobCh := make(chan avatarJob, avatarWorkerCount*2)
	var wg sync.WaitGroup

	workerCount := avatarWorkerCount
	if totalJobs < workerCount {
		workerCount = totalJobs
	}

	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobCh {
				if workerCtx.Err() != nil {
					return
				}
				dstPath := filepath.Join(avatarsDir, job.dstFilename)
				relPath := "avatars/" + job.dstFilename // always POSIX forward slash

				archived := false
				switch {
				case existingAvatars[job.dstFilename]:
					// Incremental reuse: target already exists & size > 0.
					archived = true
				case job.localSrcPath != "":
					if err := cloneOrCopyAtomic(workerCtx, job.localSrcPath, dstPath); err == nil {
						archived = true
					} else if workerCtx.Err() != nil {
						return
					} else if !isSourceNotExist(job.localSrcPath, err) {
						recordFatal(fmt.Errorf("写入头像文件 %s 失败: %w", relPath, err))
						return
					}
				}

				if !archived && avatarCacheDir != "" && cachedAvatars[job.key+".img"] {
					cachePath := filepath.Join(avatarCacheDir, job.key+".img")
					if err := cloneOrCopyAtomic(workerCtx, cachePath, dstPath); err == nil {
						archived = true
					} else if workerCtx.Err() != nil {
						return
					} else if !isSourceNotExist(cachePath, err) {
						recordFatal(fmt.Errorf("写入头像文件 %s 失败: %w", relPath, err))
						return
					}
				}

				if !archived && !skipNetwork && avatarFetcher != nil && job.rawURL != "" && !networkTripped.Load() {
					if body, cachePath, ok := fetchAvatarDedup(job); ok {
						if len(body) > 0 {
							if err := writeBytesAtomic(dstPath, body, 0o600); err == nil {
								archived = true
							} else {
								recordFatal(fmt.Errorf("写入头像文件 %s 失败: %w", relPath, err))
								return
							}
						} else if cachePath != "" && nonEmptyFile(cachePath) {
							if err := cloneOrCopyAtomic(workerCtx, cachePath, dstPath); err == nil {
								archived = true
							} else if workerCtx.Err() != nil {
								return
							} else if !isSourceNotExist(cachePath, err) {
								recordFatal(fmt.Errorf("写入头像文件 %s 失败: %w", relPath, err))
								return
							}
						}
					}
				}

				if archived {
					resultMu.Lock()
					result[job.key] = relPath
					resultMu.Unlock()
				}

				cur := int(doneCount.Add(1))
				if onProgress != nil && (cur == totalJobs || cur%20 == 0) {
					progressMu.Lock()
					if cur == totalJobs || time.Since(lastEmit) >= 100*time.Millisecond {
						lastEmit = time.Now()
						detail := fmt.Sprintf("正在打包头像 %d / %d", cur, totalJobs)
						if networkTripped.Load() {
							detail = fmt.Sprintf("远程头像暂不可达，已跳过联网下载 (%d / %d)", cur, totalJobs)
						}
						onProgress(cur, totalJobs, detail)
					}
					progressMu.Unlock()
				}
			}
		}()
	}

feedLoop:
	for _, job := range jobs {
		select {
		case <-workerCtx.Done():
			break feedLoop
		case jobCh <- job:
		}
	}
	close(jobCh)
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fatalErr != nil {
		return nil, fatalErr
	}
	return result, nil
}

// =============================================================================
// Stage 3: Media Archiving & offline_media.sqlite
// =============================================================================

type fileHashInfo struct {
	sha256Hex string
	size      int64
}

type offlineMediaRow struct {
	msgLID       int64
	relPath      string
	wavRelPath   string
	md5          string
	fileName     string
	fileSize     int64
	mime         string
	isPosterOnly bool
}

type mediaExportResult struct {
	mediaCount   int
	mediaBytes   int64
	skippedLarge int
}

type prevMediaRow struct {
	msgLID     int64
	relPath    string
	wavRelPath string
	md5        string
	fileSize   int64
}

type existingMediaIndex struct {
	byLID map[int64]prevMediaRow
	byMD5 map[string]prevMediaRow
}

func loadExistingMediaIndex(ctx context.Context, targetDir string) *existingMediaIndex {
	prevPath := filepath.Join(targetDir, "db", "offline_media.sqlite")
	if !crypto.IsPlaintextSQLite(prevPath) {
		return nil
	}
	db, err := openReadOnlySQLite(ctx, prevPath)
	if err != nil {
		return nil
	}
	defer db.Close()
	if !tableExists(db, "offline_media") {
		return nil
	}
	rows, err := db.QueryContext(ctx, `SELECT msg_lid, COALESCE(rel_path, ''), COALESCE(wav_rel_path, ''), COALESCE(md5, ''), COALESCE(file_size, 0) FROM offline_media`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	idx := &existingMediaIndex{
		byLID: make(map[int64]prevMediaRow, 1024),
		byMD5: make(map[string]prevMediaRow, 1024),
	}
	for rows.Next() {
		var r prevMediaRow
		if err := rows.Scan(&r.msgLID, &r.relPath, &r.wavRelPath, &r.md5, &r.fileSize); err != nil {
			continue
		}
		r.relPath = strings.TrimSpace(r.relPath)
		r.wavRelPath = strings.TrimSpace(r.wavRelPath)
		r.md5 = strings.ToLower(strings.TrimSpace(r.md5))
		if r.relPath == "" || r.fileSize <= 0 {
			continue
		}
		if r.msgLID > 0 {
			idx.byLID[r.msgLID] = r
		}
		if r.md5 != "" {
			if _, exists := idx.byMD5[r.md5]; !exists {
				idx.byMD5[r.md5] = r
			}
		}
	}
	if len(idx.byLID) == 0 && len(idx.byMD5) == 0 {
		return nil
	}
	return idx
}

func listNonEmptyFiles(dir string) map[string]bool {
	out := make(map[string]bool)
	if strings.TrimSpace(dir) == "" {
		return out
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			out[entry.Name()] = true
		}
	}
	return out
}

func exportMediaAndIndex(
	ctx context.Context,
	targetDir string,
	indexOutputPath string,
	infoDB *sql.DB,
	colDB *sql.DB,
	resolver *media.Resolver,
	avatarMap map[string]string,
	includeLarge bool,
	maxLightBytes int64,
	onProgress func(pct, done, total int, detail string),
) (mediaExportResult, error) {
	type mediaFileJob struct {
		absPath    string
		exts       []string
		extSet     map[string]struct{}
		hash       fileHashInfo
		copiedExts map[string]string // ext -> POSIX relPath
		ok         bool
	}

	type mediaArchiveTask struct {
		targetLID        int64
		allowPrimary     bool
		displayName      string
		md5Str           string
		mime             string
		isPosterOnly     bool
		localPath        string
		ext              string
		reusedRelPath    string
		reusedSize       int64
		wavPath          string
		wavSameAsPrimary bool
		reusedWavRelPath string
		reusedWavSize    int64
	}

	prevIndex := loadExistingMediaIndex(ctx, targetDir)
	verifiedExisting := make(map[string]int64, 512) // POSIX relPath -> verified size (-1 = invalid)
	verifyExistingRel := func(relPath string) (int64, bool) {
		relPath = strings.TrimPrefix(strings.TrimSpace(relPath), "./")
		if relPath == "" {
			return 0, false
		}
		if sz, ok := verifiedExisting[relPath]; ok {
			return sz, sz > 0
		}
		dstPath := filepath.Join(targetDir, filepath.FromSlash(relPath))
		if !isPathWithin(targetDir, dstPath) {
			verifiedExisting[relPath] = -1
			return 0, false
		}
		st, err := os.Stat(dstPath)
		if err != nil || st.IsDir() || st.Size() <= 0 {
			verifiedExisting[relPath] = -1
			return 0, false
		}
		verifiedExisting[relPath] = st.Size()
		return st.Size(), true
	}

	fileJobsMap := make(map[string]*mediaFileJob, 1024)
	fileJobsOrder := make([]*mediaFileJob, 0, 1024)
	registerFileJob := func(absPath, ext string) {
		fj, ok := fileJobsMap[absPath]
		if !ok {
			fj = &mediaFileJob{
				absPath: absPath,
				extSet:  make(map[string]struct{}, 2),
			}
			fileJobsMap[absPath] = fj
			fileJobsOrder = append(fileJobsOrder, fj)
		}
		if _, dup := fj.extSet[ext]; !dup {
			fj.extSet[ext] = struct{}{}
			fj.exts = append(fj.exts, ext)
		}
	}

	tasks := make([]mediaArchiveTask, 0, 1024)
	skippedLarge := 0

	planOne := func(targetLID int64, allowPrimary bool, ct int, kind string, meta *protobuf.MediaMeta) error {
		if resolver == nil || meta == nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		resolveLID := targetLID
		if resolveLID < 0 {
			resolveLID = 0
		}
		res := resolver.ResolveMessageMedia(resolveLID, meta)
		if !res.Exists || res.LocalPath == "" {
			return nil
		}

		if !includeLarge && res.Size > maxLightBytes && !isImageOrVoice(ct, kind, res.MimeType) {
			skippedLarge++
			return nil
		}

		displayName := strings.TrimSpace(meta.FileName)
		extSource := displayName
		if extSource == "" {
			extSource = filepath.Base(res.LocalPath)
		}
		if displayName == "" {
			displayName = filepath.Base(res.LocalPath)
		}
		ext := safeASCIIExt(extSource, res.MimeType)
		md5Str := strings.ToLower(strings.TrimSpace(meta.MD5))

		task := mediaArchiveTask{
			targetLID:    targetLID,
			allowPrimary: allowPrimary,
			displayName:  displayName,
			md5Str:       md5Str,
			mime:         res.MimeType,
			isPosterOnly: res.IsPosterOnly,
			localPath:    res.LocalPath,
			ext:          ext,
			wavPath:      res.AudioWavPath,
		}

		// Incremental zero-rehash fast path: if previous offline_media.sqlite already
		// indexed this exact message/MD5 with matching file size and extension and the
		// archived blob is still intact on disk, skip re-reading & re-hashing multi-GB files.
		var matchedPrev prevMediaRow
		hasPrev := false
		if prevIndex != nil && res.Size > 0 {
			if allowPrimary && targetLID > 0 {
				if p, ok := prevIndex.byLID[targetLID]; ok && p.fileSize == res.Size && p.md5 == md5Str && strings.EqualFold(filepath.Ext(p.relPath), ext) {
					if sz, ok2 := verifyExistingRel(p.relPath); ok2 && sz == res.Size {
						matchedPrev = p
						hasPrev = true
					}
				}
			}
			if !hasPrev && md5Str != "" {
				if p, ok := prevIndex.byMD5[md5Str]; ok && p.fileSize == res.Size && strings.EqualFold(filepath.Ext(p.relPath), ext) {
					if sz, ok2 := verifyExistingRel(p.relPath); ok2 && sz == res.Size {
						matchedPrev = p
						hasPrev = true
					}
				}
			}
		}

		if hasPrev {
			task.reusedRelPath = matchedPrev.relPath
			task.reusedSize = res.Size
		} else {
			registerFileJob(res.LocalPath, ext)
		}

		if res.AudioWavPath != "" {
			if res.AudioWavPath == res.LocalPath && ext == ".wav" {
				task.wavSameAsPrimary = true
			} else {
				reusedWav := false
				if hasPrev && matchedPrev.wavRelPath != "" {
					if wavSt, err := os.Stat(res.AudioWavPath); err == nil && !wavSt.IsDir() && wavSt.Size() > 0 {
						if sz, ok := verifyExistingRel(matchedPrev.wavRelPath); ok && sz == wavSt.Size() {
							task.reusedWavRelPath = matchedPrev.wavRelPath
							task.reusedWavSize = sz
							reusedWav = true
						}
					}
				}
				if !reusedWav {
					registerFileJob(res.AudioWavPath, ".wav")
				}
			}
		}

		tasks = append(tasks, task)
		return nil
	}

	// Step 3a: Fast sequential metadata scan & local path resolution.
	if resolver != nil && infoDB != nil && tableExists(infoDB, "MESSAGE") {
		var totalMsgs int
		_ = infoDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM MESSAGE WHERE content_type IN (`+protobuf.MediaContentTypesSQL+`)`).Scan(&totalMsgs)

		rows, err := infoDB.QueryContext(ctx,
			`SELECT LID, COALESCE(content_type, 0), content FROM MESSAGE WHERE content_type IN (`+protobuf.MediaContentTypesSQL+`) ORDER BY LID ASC`,
		)
		if err != nil {
			return mediaExportResult{}, fmt.Errorf("扫描媒体消息失败: %w", err)
		}

		scanned := 0
		lastEmit := time.Time{}
		for rows.Next() {
			if err := ctx.Err(); err != nil {
				rows.Close()
				return mediaExportResult{}, err
			}
			var lid int64
			var ct int
			var content []byte
			if err := rows.Scan(&lid, &ct, &content); err != nil {
				continue
			}

			dec := protobuf.DecodeMessage(ct, content, nil)
			for _, ref := range protobuf.ExtractMediaRefs(ct, &dec) {
				targetLID := int64(0)
				if ref.IsTopLevel {
					targetLID = lid
				}
				if err := planOne(targetLID, ref.IsTopLevel, ref.ContentType, ref.Kind, ref.Meta); err != nil {
					rows.Close()
					return mediaExportResult{}, err
				}
			}

			scanned++
			if onProgress != nil && totalMsgs > 0 && (scanned == totalMsgs || scanned%100 == 0) {
				if scanned == totalMsgs || time.Since(lastEmit) >= 120*time.Millisecond {
					lastEmit = time.Now()
					pct := 55 + (scanned * 5 / totalMsgs)
					if pct > 60 {
						pct = 60
					}
					onProgress(pct, scanned, totalMsgs, fmt.Sprintf("正在索引附件 %d / %d", scanned, totalMsgs))
				}
			}
		}
		rows.Close()
	}

	// Scan Collection.db tb_favorite embedded media if present.
	if resolver != nil && colDB != nil && tableExists(colDB, "tb_favorite") {
		appInfoToLID := loadAppInfoMap(ctx, infoDB)

		rows, err := colDB.QueryContext(ctx, `SELECT COALESCE(appinfo, ''), data FROM tb_favorite WHERE data IS NOT NULL AND length(data) > 0`)
		if err == nil {
			for rows.Next() {
				if err := ctx.Err(); err != nil {
					rows.Close()
					return mediaExportResult{}, err
				}
				var colAppInfo string
				var blob []byte
				if err := rows.Scan(&colAppInfo, &blob); err != nil {
					continue
				}
				fav := protobuf.DecodeFavoriteBlob(blob)
				if fav.EmbeddedMsg == nil {
					continue
				}
				var targetLID int64
				for _, appKey := range []string{protobuf.StripInvisibles(colAppInfo), fav.AppInfo} {
					if appKey != "" {
						if lid, ok := appInfoToLID[appKey]; ok && lid > 0 {
							targetLID = lid
							break
						}
					}
				}

				for _, ref := range protobuf.ExtractMediaRefs(fav.EmbeddedMsg.ContentType, fav.EmbeddedMsg) {
					lidForRow := int64(0)
					recordRow := false
					if ref.IsTopLevel && targetLID > 0 {
						lidForRow = targetLID
						recordRow = true
					}
					if err := planOne(lidForRow, recordRow, ref.ContentType, ref.Kind, ref.Meta); err != nil {
						rows.Close()
						return mediaExportResult{}, err
					}
				}
			}
			rows.Close()
		}
	}

	if err := ctx.Err(); err != nil {
		return mediaExportResult{}, err
	}

	// Step 3b: Parallel SHA-256 hashing + copy-on-write archiving of unique uncached source files.
	totalFileJobs := len(fileJobsOrder)
	if totalFileJobs > 0 {
		workerCtx, cancelWorkers := context.WithCancel(ctx)
		defer cancelWorkers()

		var (
			errOnce    sync.Once
			fatalErr   error
			doneFiles  atomic.Int64
			progressMu sync.Mutex
			lastEmit   time.Time
		)
		recordFatal := func(err error) {
			errOnce.Do(func() {
				fatalErr = err
				cancelWorkers()
			})
		}

		// Per-relPath singleflight lock so identical-content files from different source paths
		// never race writing the same content-addressed destination path.
		type dstClaim struct {
			done chan struct{}
			err  error
		}
		var dstClaimsMu sync.Mutex
		dstClaims := make(map[string]*dstClaim, totalFileJobs)

		copyToContentAddressed := func(srcPath, relPath string, size int64) error {
			dstClaimsMu.Lock()
			if cl, exists := dstClaims[relPath]; exists {
				dstClaimsMu.Unlock()
				select {
				case <-cl.done:
					return cl.err
				case <-workerCtx.Done():
					return workerCtx.Err()
				}
			}
			cl := &dstClaim{done: make(chan struct{})}
			dstClaims[relPath] = cl
			dstClaimsMu.Unlock()

			defer close(cl.done)

			dstPath := filepath.Join(targetDir, filepath.FromSlash(relPath))
			if st, err := os.Stat(dstPath); err == nil && !st.IsDir() && st.Size() == size {
				return nil
			}
			err := cloneOrCopyAtomic(workerCtx, srcPath, dstPath)
			cl.err = err
			return err
		}

		workerCount := runtime.NumCPU()
		if workerCount < mediaMinWorkerCount {
			workerCount = mediaMinWorkerCount
		}
		if workerCount > mediaMaxWorkerCount {
			workerCount = mediaMaxWorkerCount
		}
		if totalFileJobs < workerCount {
			workerCount = totalFileJobs
		}

		jobCh := make(chan *mediaFileJob, workerCount*2)
		var wg sync.WaitGroup
		for w := 0; w < workerCount; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for fj := range jobCh {
					if workerCtx.Err() != nil {
						return
					}
					h, err := hashFileSHA256(workerCtx, fj.absPath)
					if err != nil {
						if workerCtx.Err() != nil {
							return
						}
						// Source vanished or unreadable while WeCom rotated cache; skip gracefully.
					} else {
						copied := make(map[string]string, len(fj.exts))
						allOK := true
						for _, ext := range fj.exts {
							relPath := "media/" + h.sha256Hex[:2] + "/" + h.sha256Hex + ext
							if cerr := copyToContentAddressed(fj.absPath, relPath, h.size); cerr != nil {
								if workerCtx.Err() != nil {
									return
								}
								if isSourceNotExist(fj.absPath, cerr) {
									allOK = false
									break
								}
								recordFatal(fmt.Errorf("写入媒体文件 %s 失败: %w", relPath, cerr))
								return
							}
							copied[ext] = relPath
						}
						if allOK {
							fj.hash = h
							fj.copiedExts = copied
							fj.ok = true
						}
					}

					cur := int(doneFiles.Add(1))
					if onProgress != nil && (cur == totalFileJobs || cur%16 == 0) {
						progressMu.Lock()
						if cur == totalFileJobs || time.Since(lastEmit) >= 100*time.Millisecond {
							lastEmit = time.Now()
							pct := 60 + (cur * 24 / totalFileJobs)
							if pct > 84 {
								pct = 84
							}
							onProgress(pct, cur, totalFileJobs, fmt.Sprintf("正在归档附件 %d / %d", cur, totalFileJobs))
						}
						progressMu.Unlock()
					}
				}
			}()
		}

	feedMediaLoop:
		for _, fj := range fileJobsOrder {
			select {
			case <-workerCtx.Done():
				break feedMediaLoop
			case jobCh <- fj:
			}
		}
		close(jobCh)
		wg.Wait()

		if err := ctx.Err(); err != nil {
			return mediaExportResult{}, err
		}
		if fatalErr != nil {
			return mediaExportResult{}, fatalErr
		}
	}

	// Step 3c: Deterministic sequential assembly of offline_media rows.
	archivedFiles := make(map[string]int64, len(tasks))
	mediaRows := make(map[int64]offlineMediaRow, len(tasks))
	recordedMD5 := make(map[string]bool, len(tasks))
	nextSyntheticLID := int64(-1)

	for _, task := range tasks {
		var relPath string
		var fileSize int64
		if task.reusedRelPath != "" {
			relPath = task.reusedRelPath
			fileSize = task.reusedSize
		} else {
			fj := fileJobsMap[task.localPath]
			if fj == nil || !fj.ok {
				continue
			}
			relPath = fj.copiedExts[task.ext]
			if relPath == "" {
				continue
			}
			fileSize = fj.hash.size
		}
		archivedFiles[relPath] = fileSize

		wavRelPath := ""
		if task.wavPath != "" {
			switch {
			case task.wavSameAsPrimary:
				wavRelPath = relPath
			case task.reusedWavRelPath != "":
				wavRelPath = task.reusedWavRelPath
				archivedFiles[wavRelPath] = task.reusedWavSize
			default:
				if wfj := fileJobsMap[task.wavPath]; wfj != nil && wfj.ok {
					if wp := wfj.copiedExts[".wav"]; wp != "" {
						wavRelPath = wp
						archivedFiles[wavRelPath] = wfj.hash.size
					}
				}
			}
		}

		row := offlineMediaRow{
			relPath:      relPath,
			wavRelPath:   wavRelPath,
			md5:          task.md5Str,
			fileName:     task.displayName,
			fileSize:     fileSize,
			mime:         task.mime,
			isPosterOnly: task.isPosterOnly,
		}

		if task.allowPrimary && task.targetLID > 0 {
			if _, exists := mediaRows[task.targetLID]; !exists {
				row.msgLID = task.targetLID
				mediaRows[task.targetLID] = row
				if task.md5Str != "" {
					recordedMD5[task.md5Str] = true
				}
				continue
			}
		}

		if task.md5Str != "" && recordedMD5[task.md5Str] {
			continue
		}
		row.msgLID = nextSyntheticLID
		nextSyntheticLID--
		mediaRows[row.msgLID] = row
		if task.md5Str != "" {
			recordedMD5[task.md5Str] = true
		}
	}

	if err := ctx.Err(); err != nil {
		return mediaExportResult{}, err
	}

	if onProgress != nil {
		onProgress(86, len(mediaRows), len(mediaRows), "正在写入离线媒体索引数据库…")
	}

	// Atomically write staged offline_media.sqlite (DELETE journal mode, single transaction).
	if err := writeOfflineMediaDB(ctx, indexOutputPath, mediaRows, avatarMap); err != nil {
		return mediaExportResult{}, err
	}

	var totalBytes int64
	for _, sz := range archivedFiles {
		totalBytes += sz
	}

	return mediaExportResult{
		mediaCount:   len(archivedFiles),
		mediaBytes:   totalBytes,
		skippedLarge: skippedLarge,
	}, nil
}

func loadAppInfoMap(ctx context.Context, infoDB *sql.DB) map[string]int64 {
	out := make(map[string]int64)
	if infoDB == nil || !tableExists(infoDB, "MSG_APPINFO") {
		return out
	}
	rows, err := infoDB.QueryContext(ctx, `SELECT lid, appinfo FROM MSG_APPINFO WHERE appinfo IS NOT NULL AND length(appinfo) > 0`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var lid int64
		var raw []byte
		if err := rows.Scan(&lid, &raw); err != nil || lid <= 0 || len(raw) == 0 {
			continue
		}
		key := protobuf.DecodeAppInfoKey(raw)
		if key != "" {
			out[key] = lid
		}
	}
	return out
}

func writeOfflineMediaDB(
	ctx context.Context,
	finalPath string,
	mediaRows map[int64]offlineMediaRow,
	avatarMap map[string]string,
) error {
	tmpPath := finalPath + ".tmp"
	cleanupTmp := func() {
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + "-journal")
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
	}
	cleanupTmp()

	absTmp, err := filepath.Abs(tmpPath)
	if err != nil {
		return fmt.Errorf("解析离线媒体索引路径失败: %w", err)
	}
	slashPath := filepath.ToSlash(absTmp)
	if runtime.GOOS == "windows" && !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	dsn := (&url.URL{
		Scheme: "file",
		Path:   slashPath,
	}).String()

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		cleanupTmp()
		return fmt.Errorf("创建离线媒体索引失败: %w", err)
	}
	db.SetMaxOpenConns(1)

	closeDB := func() error {
		if db == nil {
			return nil
		}
		cerr := db.Close()
		db = nil
		return cerr
	}
	defer func() {
		_ = closeDB()
	}()
	failCleanup := func(err error) error {
		_ = closeDB()
		cleanupTmp()
		return err
	}

	setupSQL := `
PRAGMA journal_mode=DELETE;
PRAGMA synchronous=OFF;
PRAGMA temp_store=MEMORY;
CREATE TABLE offline_media (
  msg_lid INTEGER PRIMARY KEY,
  rel_path TEXT NOT NULL,
  wav_rel_path TEXT DEFAULT '',
  md5 TEXT DEFAULT '',
  file_name TEXT DEFAULT '',
  file_size INTEGER DEFAULT 0,
  mime TEXT DEFAULT '',
  is_poster_only INTEGER DEFAULT 0
);
CREATE INDEX idx_offline_media_md5 ON offline_media(md5);
CREATE TABLE offline_avatars (
  avatar_key TEXT PRIMARY KEY,
  rel_path TEXT NOT NULL
);`
	if _, err := db.ExecContext(ctx, setupSQL); err != nil {
		return failCleanup(fmt.Errorf("初始化离线媒体索引表失败: %w", err))
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return failCleanup(fmt.Errorf("开启离线媒体索引事务失败: %w", err))
	}

	mediaStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO offline_media (msg_lid, rel_path, wav_rel_path, md5, file_name, file_size, mime, is_poster_only)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return failCleanup(err)
	}

	// Deterministic insert order.
	lids := make([]int64, 0, len(mediaRows))
	for lid := range mediaRows {
		lids = append(lids, lid)
	}
	sort.Slice(lids, func(i, j int) bool { return lids[i] < lids[j] })

	for _, lid := range lids {
		r := mediaRows[lid]
		posterInt := 0
		if r.isPosterOnly {
			posterInt = 1
		}
		if _, err := mediaStmt.ExecContext(ctx, r.msgLID, r.relPath, r.wavRelPath, r.md5, r.fileName, r.fileSize, r.mime, posterInt); err != nil {
			_ = mediaStmt.Close()
			_ = tx.Rollback()
			return failCleanup(err)
		}
	}
	_ = mediaStmt.Close()

	avStmt, err := tx.PrepareContext(ctx, `INSERT INTO offline_avatars (avatar_key, rel_path) VALUES (?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return failCleanup(err)
	}
	avKeys := make([]string, 0, len(avatarMap))
	for k := range avatarMap {
		avKeys = append(avKeys, k)
	}
	sort.Strings(avKeys)
	for _, k := range avKeys {
		if _, err := avStmt.ExecContext(ctx, k, avatarMap[k]); err != nil {
			_ = avStmt.Close()
			_ = tx.Rollback()
			return failCleanup(err)
		}
	}
	_ = avStmt.Close()

	if err := tx.Commit(); err != nil {
		return failCleanup(fmt.Errorf("提交离线媒体索引失败: %w", err))
	}

	if err := closeDB(); err != nil {
		cleanupTmp()
		return err
	}

	_ = os.Remove(tmpPath + "-journal")
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		cleanupTmp()
		return fmt.Errorf("重命名离线媒体索引失败: %w", err)
	}
	_ = os.Chmod(finalPath, 0o600)
	return nil
}

// =============================================================================
// Portable Naming, Hashing, File Copy & SQLite Helpers
// =============================================================================

func isImageOrVoice(contentType int, kind, mimeType string) bool {
	switch contentType {
	case protobuf.MsgLocalImage, protobuf.MsgImageLegacy, protobuf.MsgImage,
		protobuf.MsgExternalImage, protobuf.MsgSticker, protobuf.MsgVoice:
		return true
	}
	if kind == "图片" || kind == "语音" || kind == "表情" {
		return true
	}
	mt := strings.ToLower(strings.TrimSpace(mimeType))
	return strings.HasPrefix(mt, "image/") || strings.HasPrefix(mt, "audio/")
}

// safeASCIIExt returns a guaranteed portable lowercase ASCII extension (e.g. ".pdf", ".jpg",
// ".png", ".mp4", ".silk", ".bin"), strictly matching `^\.[a-z0-9]{1,8}$`.
func safeASCIIExt(fileName, mimeType string) string {
	mimeExt := extFromMime(mimeType)
	fileExt := cleanASCIIExt(fileName)

	if fileExt != "" {
		// Override opaque cache extensions when MIME sniffing identifies a concrete format.
		if mimeExt != "" && isOpaqueExt(fileExt) {
			return mimeExt
		}
		return fileExt
	}
	if mimeExt != "" {
		return mimeExt
	}
	return ".bin"
}

func isOpaqueExt(ext string) bool {
	switch ext {
	case ".tmp", ".dat", ".bin", ".pic", ".cache", ".img", ".0", ".bak":
		return true
	default:
		return false
	}
}

func cleanASCIIExt(name string) string {
	ext := filepath.Ext(strings.TrimSpace(name))
	if len(ext) < 2 || len(ext) > 9 {
		return ""
	}
	raw := strings.ToLower(ext[1:])
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return ""
		}
	}
	return "." + raw
}

func extFromMime(mimeType string) string {
	mt := strings.ToLower(strings.TrimSpace(mimeType))
	if idx := strings.IndexByte(mt, ';'); idx >= 0 {
		mt = strings.TrimSpace(mt[:idx])
	}
	switch mt {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/bmp":
		return ".bmp"
	case "image/tiff":
		return ".tif"
	case "image/heic", "image/heif":
		return ".heic"
	case "image/svg+xml":
		return ".svg"
	case "video/mp4":
		return ".mp4"
	case "video/quicktime":
		return ".mov"
	case "video/webm":
		return ".webm"
	case "video/x-matroska":
		return ".mkv"
	case "video/x-msvideo":
		return ".avi"
	case "audio/silk":
		return ".silk"
	case "audio/wav", "audio/x-wav":
		return ".wav"
	case "audio/mpeg":
		return ".mp3"
	case "audio/mp4":
		return ".m4a"
	case "audio/ogg":
		return ".ogg"
	case "audio/flac":
		return ".flac"
	case "audio/amr":
		return ".amr"
	case "application/pdf":
		return ".pdf"
	case "application/zip":
		return ".zip"
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		return ".docx"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		return ".xlsx"
	case "application/vnd.openxmlformats-officedocument.presentationml.presentation":
		return ".pptx"
	case "application/msword":
		return ".doc"
	case "application/vnd.ms-excel":
		return ".xls"
	case "application/vnd.ms-powerpoint":
		return ".ppt"
	case "text/plain":
		return ".txt"
	case "text/csv":
		return ".csv"
	case "text/html":
		return ".html"
	case "application/json":
		return ".json"
	default:
		return ""
	}
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (cr *ctxReader) Read(p []byte) (int, error) {
	if err := cr.ctx.Err(); err != nil {
		return 0, err
	}
	return cr.r.Read(p)
}

func hashFileSHA256(ctx context.Context, path string) (fileHashInfo, error) {
	if err := ctx.Err(); err != nil {
		return fileHashInfo{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return fileHashInfo{}, err
	}
	defer f.Close()

	h := sha256.New()
	bufPtr := copyBufPool.Get().(*[]byte)
	defer copyBufPool.Put(bufPtr)
	n, err := io.CopyBuffer(h, &ctxReader{ctx: ctx, r: f}, *bufPtr)
	if err != nil {
		return fileHashInfo{}, err
	}
	return fileHashInfo{
		sha256Hex: hex.EncodeToString(h.Sum(nil)),
		size:      n,
	}, nil
}

func cloneOrCopyAtomic(ctx context.Context, src, dst string) error {
	return storage.CloneOrCopyAtomic(ctx, src, dst, 0o600)
}

func writeBytesAtomic(dst string, data []byte, perm os.FileMode) error {
	return storage.WriteFileAtomic(dst, data, perm)
}

func computeFinalDBFingerprint(stagedInfoPath, stagedSessPath string) string {
	return analytics.ComputeNamedDBFingerprint([]analytics.NamedDBPath{
		{CanonicalName: mirror.DBInfo + ".sqlite", ActualPath: stagedInfoPath},
		{CanonicalName: mirror.DBSession + ".sqlite", ActualPath: stagedSessPath},
	})
}

func writeInsightsFileAtomic(dst string, fingerprint string, stats *analytics.Stats) error {
	return analytics.SaveInsightsFile(dst, fingerprint, stats)
}

func isSourceNotExist(srcPath string, err error) bool {
	if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	var pe *os.PathError
	if errors.As(err, &pe) {
		if pe.Path == srcPath {
			return true
		}
		if pe.Path != "" {
			return false
		}
	}
	_, statErr := os.Stat(srcPath)
	return errors.Is(statErr, os.ErrNotExist)
}

func nonEmptyFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func openReadOnlySQLite(ctx context.Context, path string) (*sql.DB, error) {
	return storage.OpenReadOnlySQLite(ctx, path, 4, 2)
}

func tableExists(db *sql.DB, table string) bool {
	return storage.TableExists(db, table)
}

func columnExists(db *sql.DB, table, column string) bool {
	return storage.ColumnExists(db, table, column)
}

func isPathWithin(base, target string) bool {
	return storage.IsWithinDir(base, target)
}
