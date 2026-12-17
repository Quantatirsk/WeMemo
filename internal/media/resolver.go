package media

import (
	"bytes"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"wememo/internal/protobuf"
	"wememo/internal/storage"
)

// Path validation sentinel errors.
var (
	ErrPathOutsideRoot = errors.New("path escapes allowed container root")
	ErrInvalidPath     = errors.New("invalid media path")
	ErrIsDirectory     = errors.New("path is a directory")
	ErrNotRegular      = errors.New("path is not a regular file")
)

var md5InNameRe = regexp.MustCompile(`[0-9a-f]{32}`)

// ResolvedMedia describes a resolved local attachment inside the WeCom container.
type ResolvedMedia struct {
	LocalPath    string `json:"localPath,omitempty"`
	AudioWavPath string `json:"audioWavPath,omitempty"`
	MimeType     string `json:"mimeType,omitempty"`
	Size         int64  `json:"size,omitempty"`
	Exists       bool   `json:"exists"`
	IsPosterOnly bool   `json:"isPosterOnly,omitempty"`
}

// ResolverConfig configures a read-only container media & avatar Resolver.
type ResolverConfig struct {
	ContainerRoot  string
	WeComRoot      string
	ProfileDir     string
	CacheDir       string
	FileMappingDB  *sql.DB
	StorageIndexDB *sql.DB
}

type nameSizeKey struct {
	lowerName string
	size      int64
}

type indexedFile struct {
	path string
	size int64
}

// Resolver provides concurrent-safe, zero-copy, strictly read-only media and
// avatar resolution against a WeCom container directory or a portable offline bundle.
type Resolver struct {
	mu             sync.RWMutex
	containerRoot  string // cleaned abs path
	realRoot       string // symlink-resolved containerRoot
	wecomRoot      string
	profileDir     string
	cacheDir       string
	tempDir        string
	fileMappingDB  *sql.DB
	storageIndexDB *sql.DB

	offlineMode      bool
	offlineBundleDir string
	realOfflineDir   string
	offlineMediaDB   *sql.DB

	refreshMu       sync.Mutex
	refreshDone     chan struct{}
	refreshCacheDir string

	byNameSize map[nameSizeKey][]indexedFile
	byName     map[string][]indexedFile
	byMD5      map[string][]indexedFile
}

// NewResolver initializes a Resolver and indexes <CacheDir>/chat/{file,image,video,voice}.
func NewResolver(cfg ResolverConfig) *Resolver {
	profileDir := cleanAbs(cfg.ProfileDir)
	wecomRoot := cleanAbs(cfg.WeComRoot)
	cacheDir := cleanAbs(cfg.CacheDir)
	if cacheDir == "" && profileDir != "" {
		cacheDir = filepath.Join(profileDir, "Cache")
	}
	containerRoot := cleanAbs(cfg.ContainerRoot)
	if containerRoot == "" {
		switch {
		case wecomRoot != "":
			containerRoot = wecomRoot
		case profileDir != "":
			containerRoot = profileDir
		case cacheDir != "":
			containerRoot = cacheDir
		}
	}
	realRoot := resolveDirReal(containerRoot)
	tempDir := ""
	if cacheDir != "" {
		tempDir = filepath.Join(cacheDir, "temp")
	}

	r := &Resolver{
		containerRoot:  containerRoot,
		realRoot:       realRoot,
		wecomRoot:      wecomRoot,
		profileDir:     profileDir,
		cacheDir:       cacheDir,
		tempDir:        tempDir,
		fileMappingDB:  cfg.FileMappingDB,
		storageIndexDB: cfg.StorageIndexDB,
		byNameSize:     make(map[nameSizeKey][]indexedFile),
		byName:         make(map[string][]indexedFile),
		byMD5:          make(map[string][]indexedFile),
	}
	_ = r.RefreshIndex()
	return r
}

func cleanAbs(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func resolveDirReal(dir string) string {
	if dir == "" {
		return ""
	}
	if resolved, err := storage.ResolvePathWithSymlinks(dir); err == nil {
		return resolved
	}
	return filepath.Clean(dir)
}

// ContainerRoot returns the cleaned root directory enforced by ValidateAllowedPath
// (the offline bundle directory when offline mode is active, otherwise the live WeCom container root).
func (r *Resolver) ContainerRoot() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.offlineMode {
		return r.offlineBundleDir
	}
	return r.containerRoot
}

// CacheDir returns the profile Cache directory.
func (r *Resolver) CacheDir() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cacheDir
}

// IsOffline reports whether the Resolver is confined to an offline bundle directory.
func (r *Resolver) IsOffline() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.offlineMode
}

// OfflineBundleDir returns the active offline bundle directory, or "" when in live mode.
func (r *Resolver) OfflineBundleDir() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.offlineMode {
		return ""
	}
	return r.offlineBundleDir
}

// SetOfflineBundle switches the Resolver into air-gapped offline bundle mode strictly confined
// to bundleDir and backed by the read-only offline_media.sqlite handle (if non-nil).
func (r *Resolver) SetOfflineBundle(bundleDir string, offlineMediaDB *sql.DB) {
	clean := cleanAbs(bundleDir)
	realDir := resolveDirReal(clean)
	r.mu.Lock()
	r.offlineMode = true
	r.offlineBundleDir = clean
	r.realOfflineDir = realDir
	r.offlineMediaDB = offlineMediaDB
	r.mu.Unlock()
}

// ClearOfflineBundle exits offline bundle mode and returns to live container resolution.
func (r *Resolver) ClearOfflineBundle() {
	r.mu.Lock()
	r.offlineMode = false
	r.offlineBundleDir = ""
	r.realOfflineDir = ""
	r.offlineMediaDB = nil
	r.mu.Unlock()
}

// ConfigureLive updates live container paths and DB handles (used when transitioning from
// offline startup into live mode) and refreshes the chat cache index if CacheDir changed.
func (r *Resolver) ConfigureLive(cfg ResolverConfig) {
	profileDir := cleanAbs(cfg.ProfileDir)
	wecomRoot := cleanAbs(cfg.WeComRoot)
	cacheDir := cleanAbs(cfg.CacheDir)
	if cacheDir == "" && profileDir != "" {
		cacheDir = filepath.Join(profileDir, "Cache")
	}
	containerRoot := cleanAbs(cfg.ContainerRoot)
	if containerRoot == "" {
		switch {
		case wecomRoot != "":
			containerRoot = wecomRoot
		case profileDir != "":
			containerRoot = profileDir
		case cacheDir != "":
			containerRoot = cacheDir
		}
	}
	realRoot := resolveDirReal(containerRoot)
	tempDir := ""
	if cacheDir != "" {
		tempDir = filepath.Join(cacheDir, "temp")
	}

	r.mu.Lock()
	cacheChanged := r.cacheDir != cacheDir || (cacheDir != "" && len(r.byName) == 0)
	r.offlineMode = false
	r.offlineBundleDir = ""
	r.realOfflineDir = ""
	r.offlineMediaDB = nil
	r.containerRoot = containerRoot
	r.realRoot = realRoot
	r.wecomRoot = wecomRoot
	r.profileDir = profileDir
	r.cacheDir = cacheDir
	r.tempDir = tempDir
	r.fileMappingDB = cfg.FileMappingDB
	r.storageIndexDB = cfg.StorageIndexDB
	r.mu.Unlock()

	if cacheChanged {
		_ = r.RefreshIndex()
	}
}

// SetDBs atomically updates the read-only SQLite handles used for Tiers 2 and 3.
func (r *Resolver) SetDBs(fileMappingDB, storageIndexDB *sql.DB) {
	r.mu.Lock()
	r.fileMappingDB = fileMappingDB
	r.storageIndexDB = storageIndexDB
	r.mu.Unlock()
}

// RefreshIndex scans <CacheDir>/chat/{file,image,video,voice} into the in-memory lookup index.
// Concurrent invocations for the same CacheDir coalesce onto the in-progress scan.
func (r *Resolver) RefreshIndex() error {
	r.mu.RLock()
	cacheDir := r.cacheDir
	r.mu.RUnlock()

	r.refreshMu.Lock()
	for r.refreshDone != nil {
		sameDir := r.refreshCacheDir == cacheDir
		ch := r.refreshDone
		r.refreshMu.Unlock()
		<-ch
		if sameDir {
			return nil
		}
		r.mu.RLock()
		cacheDir = r.cacheDir
		r.mu.RUnlock()
		r.refreshMu.Lock()
	}
	ch := make(chan struct{})
	r.refreshDone = ch
	r.refreshCacheDir = cacheDir
	r.refreshMu.Unlock()
	defer func() {
		r.refreshMu.Lock()
		r.refreshDone = nil
		r.refreshCacheDir = ""
		r.refreshMu.Unlock()
		close(ch)
	}()

	byNameSize := make(map[nameSizeKey][]indexedFile)
	byName := make(map[string][]indexedFile)
	byMD5 := make(map[string][]indexedFile)

	if cacheDir != "" {
		chatRoot := filepath.Join(cacheDir, "chat")
		cats := []string{"file", "image", "video", "voice"}
		for _, cat := range cats {
			dir := filepath.Join(chatRoot, cat)
			st, err := os.Stat(dir)
			if err != nil || !st.IsDir() {
				continue
			}
			_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return nil
				}
				if d.Type()&os.ModeSymlink != 0 {
					return nil
				}
				if d.IsDir() {
					if p != dir && strings.HasPrefix(d.Name(), ".") {
						return filepath.SkipDir
					}
					return nil
				}
				if strings.HasPrefix(d.Name(), ".") {
					return nil
				}
				info, err := d.Info()
				if err != nil || info.Size() <= 0 {
					return nil
				}
				lowerName := strings.ToLower(d.Name())
				entry := indexedFile{path: p, size: info.Size()}
				key := nameSizeKey{lowerName: lowerName, size: info.Size()}
				byNameSize[key] = append(byNameSize[key], entry)
				byName[lowerName] = append(byName[lowerName], entry)
				if m := md5InNameRe.FindString(lowerName); m != "" {
					byMD5[m] = append(byMD5[m], entry)
				}
				return nil
			})
		}
	}

	r.mu.Lock()
	r.byNameSize = byNameSize
	r.byName = byName
	r.byMD5 = byMD5
	r.mu.Unlock()
	return nil
}

func isWithinDir(base, target string) bool {
	return storage.IsWithinDir(base, target)
}

// ValidateAllowedPath strictly verifies that absPath resolves (including across symlinks)
// to an existing regular file inside the active root (offlineBundleDir in offline mode,
// otherwise live ContainerRoot).
func (r *Resolver) ValidateAllowedPath(absPath string) (string, error) {
	if absPath == "" || strings.ContainsRune(absPath, 0) {
		return "", ErrInvalidPath
	}
	r.mu.RLock()
	root := r.containerRoot
	realRoot := r.realRoot
	if r.offlineMode {
		root = r.offlineBundleDir
		realRoot = r.realOfflineDir
	}
	r.mu.RUnlock()

	if root == "" || realRoot == "" {
		return "", ErrPathOutsideRoot
	}
	clean, err := filepath.Abs(absPath)
	if err != nil {
		return "", ErrInvalidPath
	}
	clean = filepath.Clean(clean)

	// Reject lexical escapes immediately before probing the filesystem.
	if !isWithinDir(root, clean) && !isWithinDir(realRoot, clean) {
		return "", ErrPathOutsideRoot
	}

	realTarget, err := filepath.EvalSymlinks(clean)
	if err != nil {
		if os.IsNotExist(err) {
			// Check if leaf itself is a dangling symlink pointing outside ContainerRoot.
			if lst, lerr := os.Lstat(clean); lerr == nil && lst.Mode()&os.ModeSymlink != 0 {
				if linkDest, rerr := os.Readlink(clean); rerr == nil {
					if !filepath.IsAbs(linkDest) {
						linkDest = filepath.Join(filepath.Dir(clean), linkDest)
					}
					resolvedDest := resolveDirReal(filepath.Clean(linkDest))
					if !isWithinDir(realRoot, resolvedDest) {
						return "", ErrPathOutsideRoot
					}
				} else {
					return "", ErrPathOutsideRoot
				}
			}
			// Verify no ancestor symlink escaped outside ContainerRoot even if leaf doesn't exist.
			resolvedAncestor := resolveDirReal(clean)
			if !isWithinDir(realRoot, resolvedAncestor) {
				return "", ErrPathOutsideRoot
			}
			return "", os.ErrNotExist
		}
		return "", err
	}
	realTarget = filepath.Clean(realTarget)
	if !isWithinDir(realRoot, realTarget) {
		return "", ErrPathOutsideRoot
	}

	st, err := os.Stat(realTarget)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", ErrIsDirectory
	}
	if !st.Mode().IsRegular() {
		return "", ErrNotRegular
	}
	return realTarget, nil
}

// ValidateRelativePath resolves a container-relative path safely inside ContainerRoot.
// Absolute paths, backslashes, drive-relative paths, and ".." traversal segments are rejected with ErrPathOutsideRoot.
func (r *Resolver) ValidateRelativePath(relPath string) (string, error) {
	if relPath == "" || strings.ContainsRune(relPath, 0) {
		return "", ErrInvalidPath
	}
	if strings.HasPrefix(relPath, "/") || strings.Contains(relPath, "\\") {
		return "", ErrPathOutsideRoot
	}
	if len(relPath) >= 2 && ((relPath[0] >= 'A' && relPath[0] <= 'Z') || (relPath[0] >= 'a' && relPath[0] <= 'z')) && relPath[1] == ':' {
		return "", ErrPathOutsideRoot
	}
	for _, seg := range strings.Split(relPath, "/") {
		if seg == ".." {
			return "", ErrPathOutsideRoot
		}
	}
	cleaned := filepath.Clean(filepath.FromSlash(relPath))
	if cleaned == "." || cleaned == ".." || filepath.IsAbs(cleaned) || filepath.VolumeName(cleaned) != "" || strings.HasPrefix(cleaned, ".."+string(os.PathSeparator)) {
		return "", ErrPathOutsideRoot
	}
	r.mu.RLock()
	root := r.containerRoot
	if r.offlineMode {
		root = r.offlineBundleDir
	}
	r.mu.RUnlock()
	if root == "" {
		return "", ErrPathOutsideRoot
	}
	return r.ValidateAllowedPath(filepath.Join(root, cleaned))
}

// ValidateTempAvatarFile strictly validates that basename refers to a regular file
// directly inside <CacheDir>/temp/ without any directory traversal or symlink escape.
func (r *Resolver) ValidateTempAvatarFile(basename string) (string, error) {
	if basename == "" || strings.ContainsRune(basename, 0) {
		return "", ErrInvalidPath
	}
	if strings.ContainsAny(basename, "/\\") || basename == "." || basename == ".." || strings.Contains(basename, "..") {
		return "", ErrPathOutsideRoot
	}
	r.mu.RLock()
	offline := r.offlineMode
	tempDir := r.tempDir
	r.mu.RUnlock()

	if offline || tempDir == "" {
		return "", os.ErrNotExist
	}
	candidate := filepath.Join(tempDir, basename)
	realTarget, err := r.ValidateAllowedPath(candidate)
	if err != nil {
		return "", err
	}
	actualRealTemp := resolveDirReal(tempDir)
	if actualRealTemp == "" || !isWithinDir(actualRealTemp, realTarget) || filepath.Dir(realTarget) != actualRealTemp {
		return "", ErrPathOutsideRoot
	}
	return realTarget, nil
}

func isForeignOSPath(p string) bool {
	// Windows drive letter paths (e.g. C:\..., D:/...) are foreign on non-Windows hosts.
	if runtime.GOOS != "windows" && len(p) >= 2 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' {
		return true
	}
	// Android paths
	if strings.HasPrefix(p, "/data/user/") || strings.HasPrefix(p, "/storage/emulated/") {
		return true
	}
	return false
}

func (r *Resolver) resolveCandidatePath(rawPath string) (string, os.FileInfo, bool) {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" || isForeignOSPath(rawPath) {
		return "", nil, false
	}

	if filepath.IsAbs(rawPath) {
		if valid, err := r.ValidateAllowedPath(rawPath); err == nil {
			if st, serr := os.Stat(valid); serr == nil && st.Mode().IsRegular() {
				return valid, st, true
			}
		}
		return "", nil, false
	}

	normRel := strings.ReplaceAll(rawPath, "\\", "/")
	normRel = filepath.FromSlash(strings.TrimPrefix(normRel, "./"))
	r.mu.RLock()
	bases := []string{r.wecomRoot, r.profileDir, r.cacheDir, r.containerRoot}
	r.mu.RUnlock()

	seen := make(map[string]struct{}, len(bases))
	for _, base := range bases {
		if base == "" {
			continue
		}
		if _, dup := seen[base]; dup {
			continue
		}
		seen[base] = struct{}{}
		joined := filepath.Join(base, normRel)
		if valid, err := r.ValidateAllowedPath(joined); err == nil {
			if st, serr := os.Stat(valid); serr == nil && st.Mode().IsRegular() {
				return valid, st, true
			}
		}
	}
	return "", nil, false
}

func isVideoExt(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".mp4", ".mov", ".m4v", ".avi", ".mkv", ".webm", ".wmv", ".flv":
		return true
	default:
		return false
	}
}

func isVideoMeta(meta *protobuf.MediaMeta, p string) bool {
	if isVideoExt(p) {
		return true
	}
	if meta != nil {
		if isVideoExt(meta.FileName) {
			return true
		}
		if meta.ThumbMD5 != "" {
			return true
		}
	}
	return false
}

func readFileHead(path string, n int) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, n)
	readN, _ := io.ReadFull(f, buf)
	return buf[:readN]
}

func isJPEGMagic(hdr []byte) bool {
	return len(hdr) >= 3 && hdr[0] == 0xff && hdr[1] == 0xd8 && hdr[2] == 0xff
}

// ResolveMessageMedia resolves a message's local attachment.
// In offline bundle mode, it queries ONLY db/offline_media.sqlite confined strictly to bundleDir
// (never touching live WeCom container paths).
// In live mode, it runs the 4-tier chain:
//  1. meta.LocalPaths (#202/#203/#3)
//  2. file_mapping.db (businesstype = 1 AND businessid = lid)
//  3. local_storage_index.db (md5 = meta.MD5)
//  4. In-memory Cache/chat/{file,image,video,voice} index
func (r *Resolver) ResolveMessageMedia(lid int64, meta *protobuf.MediaMeta) ResolvedMedia {
	r.mu.RLock()
	offline := r.offlineMode
	bundleDir := r.offlineBundleDir
	offlineDB := r.offlineMediaDB
	r.mu.RUnlock()
	if offline {
		return r.resolveOfflineMessageMedia(bundleDir, offlineDB, lid, meta)
	}

	var posterFallback *ResolvedMedia

	checkCandidate := func(path string, st os.FileInfo, allowPosterFallback bool) (ResolvedMedia, bool) {
		hdr := readFileHead(path, 32)
		if isVideoMeta(meta, path) && isJPEGMagic(hdr) {
			if allowPosterFallback && posterFallback == nil {
				fb := r.finalizeResolved(path, st, hdr, true)
				posterFallback = &fb
			}
			return ResolvedMedia{}, false
		}
		return r.finalizeResolved(path, st, hdr, false), true
	}

	// Tier 1: Direct local paths from MESSAGE.content (#202/#203/#3/#1)
	if meta != nil {
		for _, lp := range meta.LocalPaths {
			if valid, st, ok := r.resolveCandidatePath(lp); ok {
				if res, done := checkCandidate(valid, st, true); done {
					return res
				}
			}
		}
	}

	r.mu.RLock()
	fmDB := r.fileMappingDB
	siDB := r.storageIndexDB
	r.mu.RUnlock()

	// Tier 2: file_mapping.db (businesstype = 1 AND businessid = MESSAGE.LID)
	if fmDB != nil && lid > 0 {
		rows, err := fmDB.Query(`SELECT filepath FROM file_mapping WHERE businesstype = 1 AND businessid = ?`, lid)
		if err == nil {
			var bestNonPoster string
			var bestNonPosterSt os.FileInfo
			var bestNonPosterHdr []byte
			for rows.Next() {
				var fp string
				if err := rows.Scan(&fp); err != nil {
					continue
				}
				valid, st, ok := r.resolveCandidatePath(fp)
				if !ok {
					continue
				}
				hdr := readFileHead(valid, 32)
				if isVideoMeta(meta, valid) && isJPEGMagic(hdr) {
					if posterFallback == nil {
						fb := r.finalizeResolved(valid, st, hdr, true)
						posterFallback = &fb
					}
					continue
				}
				// Prefer the largest non-poster match when multiple rows exist for one LID.
				if bestNonPoster == "" || st.Size() > bestNonPosterSt.Size() {
					bestNonPoster = valid
					bestNonPosterSt = st
					bestNonPosterHdr = hdr
				}
			}
			rows.Close()
			if bestNonPoster != "" {
				return r.finalizeResolved(bestNonPoster, bestNonPosterSt, bestNonPosterHdr, false)
			}
		}
	}

	// Tier 3: local_storage_index.db (MD5Record WHERE md5 = ?)
	if siDB != nil && meta != nil && meta.MD5 != "" {
		md5Key := strings.ToLower(strings.TrimSpace(meta.MD5))
		var relPath string
		if err := siDB.QueryRow(`SELECT rel_path FROM MD5Record WHERE md5 = ?`, md5Key).Scan(&relPath); err == nil && relPath != "" {
			if valid, st, ok := r.resolveCandidatePath(relPath); ok {
				if res, done := checkCandidate(valid, st, true); done {
					return res
				}
			}
		}
	}

	// Tier 4: In-memory Cache/chat/{file,image,video,voice} index
	if meta != nil {
		r.mu.RLock()
		var candidates []indexedFile
		lowerName := strings.ToLower(strings.TrimSpace(meta.FileName))
		if lowerName != "" && meta.Size > 0 {
			candidates = append(candidates, r.byNameSize[nameSizeKey{lowerName: lowerName, size: meta.Size}]...)
		}
		if len(candidates) == 0 && meta.MD5 != "" {
			candidates = append(candidates, r.byMD5[strings.ToLower(strings.TrimSpace(meta.MD5))]...)
		}
		if len(candidates) == 0 && lowerName != "" {
			candidates = append(candidates, r.byName[lowerName]...)
		}
		r.mu.RUnlock()

		for _, c := range candidates {
			if valid, st, ok := r.resolveCandidatePath(c.path); ok {
				if res, done := checkCandidate(valid, st, true); done {
					return res
				}
			}
		}
	}

	// Optional poster fallback via ThumbMD5 in local_storage_index.db if no primary file existed
	if posterFallback == nil && siDB != nil && meta != nil && meta.ThumbMD5 != "" {
		thumbKey := strings.ToLower(strings.TrimSpace(meta.ThumbMD5))
		var relPath string
		if err := siDB.QueryRow(`SELECT rel_path FROM MD5Record WHERE md5 = ?`, thumbKey).Scan(&relPath); err == nil && relPath != "" {
			if valid, st, ok := r.resolveCandidatePath(relPath); ok {
				hdr := readFileHead(valid, 32)
				fb := r.finalizeResolved(valid, st, hdr, isVideoMeta(meta, valid))
				posterFallback = &fb
			}
		}
	}

	if posterFallback != nil {
		return *posterFallback
	}
	return ResolvedMedia{}
}

func (r *Resolver) finalizeResolved(validPath string, st os.FileInfo, hdr []byte, isPosterOnly bool) ResolvedMedia {
	res := ResolvedMedia{
		LocalPath:    validPath,
		MimeType:     SniffBytesMime(hdr, filepath.Ext(validPath)),
		Size:         st.Size(),
		Exists:       true,
		IsPosterOnly: isPosterOnly,
	}
	lower := strings.ToLower(validPath)
	if strings.HasSuffix(lower, ".silk.wav") {
		res.AudioWavPath = validPath
	} else if strings.HasSuffix(lower, ".silk") {
		if wavPath, err := r.ValidateAllowedPath(validPath + ".wav"); err == nil {
			res.AudioWavPath = wavPath
		}
	}
	return res
}

func (r *Resolver) resolveOfflineMessageMedia(bundleDir string, db *sql.DB, lid int64, meta *protobuf.MediaMeta) ResolvedMedia {
	if bundleDir == "" || db == nil {
		return ResolvedMedia{}
	}

	type offlineRow struct {
		relPath    string
		wavRelPath string
		md5        string
		mime       string
		isPoster   int
	}

	queryByLID := func(id int64) (offlineRow, bool) {
		var row offlineRow
		err := db.QueryRow(
			`SELECT rel_path, COALESCE(wav_rel_path, ''), COALESCE(md5, ''), COALESCE(mime, ''), COALESCE(is_poster_only, 0) FROM offline_media WHERE msg_lid = ?`,
			id,
		).Scan(&row.relPath, &row.wavRelPath, &row.md5, &row.mime, &row.isPoster)
		if err != nil || strings.TrimSpace(row.relPath) == "" {
			return offlineRow{}, false
		}
		return row, true
	}

	queryByMD5 := func(md5Val string) (offlineRow, bool) {
		key := strings.ToLower(strings.TrimSpace(md5Val))
		if key == "" {
			return offlineRow{}, false
		}
		var row offlineRow
		err := db.QueryRow(
			`SELECT rel_path, COALESCE(wav_rel_path, ''), COALESCE(md5, ''), COALESCE(mime, ''), COALESCE(is_poster_only, 0) FROM offline_media WHERE md5 = ? LIMIT 1`,
			key,
		).Scan(&row.relPath, &row.wavRelPath, &row.md5, &row.mime, &row.isPoster)
		if err != nil || strings.TrimSpace(row.relPath) == "" {
			return offlineRow{}, false
		}
		return row, true
	}

	var matched offlineRow
	found := false

	metaMD5 := ""
	metaThumbMD5 := ""
	if meta != nil {
		metaMD5 = strings.ToLower(strings.TrimSpace(meta.MD5))
		metaThumbMD5 = strings.ToLower(strings.TrimSpace(meta.ThumbMD5))
	}

	if lid > 0 {
		if row, ok := queryByLID(lid); ok {
			// When a multi-attachment message (e.g. ct=123) queries a secondary segment whose MD5
			// differs from the primary msg_lid row, fall back to exact MD5 lookup instead of
			// returning the mismatched primary attachment.
			rowMD5 := strings.ToLower(strings.TrimSpace(row.md5))
			if metaMD5 == "" || rowMD5 == "" || rowMD5 == metaMD5 {
				matched = row
				found = true
			}
		}
	}
	if !found && metaMD5 != "" {
		if row, ok := queryByMD5(metaMD5); ok {
			matched = row
			found = true
		}
	}
	if !found && metaThumbMD5 != "" {
		if row, ok := queryByMD5(metaThumbMD5); ok {
			matched = row
			found = true
		}
	}
	if !found {
		return ResolvedMedia{}
	}

	rel := strings.TrimPrefix(strings.TrimSpace(matched.relPath), "./")
	validPath, err := r.ValidateRelativePath(rel)
	if err != nil {
		return ResolvedMedia{}
	}
	st, err := os.Stat(validPath)
	if err != nil || st.IsDir() {
		return ResolvedMedia{}
	}

	hdr := readFileHead(validPath, 512)
	mimeType := SniffBytesMime(hdr, filepath.Ext(validPath))
	if mimeType == "application/octet-stream" && strings.TrimSpace(matched.mime) != "" {
		mimeType = strings.TrimSpace(matched.mime)
	}

	res := ResolvedMedia{
		LocalPath:    validPath,
		MimeType:     mimeType,
		Size:         st.Size(),
		Exists:       true,
		IsPosterOnly: matched.isPoster != 0,
	}

	if wavRel := strings.TrimPrefix(strings.TrimSpace(matched.wavRelPath), "./"); wavRel != "" {
		if wavValid, werr := r.ValidateRelativePath(wavRel); werr == nil {
			res.AudioWavPath = wavValid
		}
	}
	if res.AudioWavPath == "" {
		lower := strings.ToLower(validPath)
		if strings.HasSuffix(lower, ".silk.wav") {
			res.AudioWavPath = validPath
		} else if strings.HasSuffix(lower, ".silk") {
			if wavValid, werr := r.ValidateAllowedPath(validPath + ".wav"); werr == nil {
				res.AudioWavPath = wavValid
			}
		}
	}
	return res
}

// ResolveOfflineAvatar locates a bundled avatar strictly inside the active offline bundle.
// It checks offline_avatars in db/offline_media.sqlite first, then falls back to
// <bundleDir>/avatars/<key>.img and <bundleDir>/avatars/<key>.png.
func (r *Resolver) ResolveOfflineAvatar(key string) string {
	if !isSafeAvatarKey(key) {
		return ""
	}
	r.mu.RLock()
	offline := r.offlineMode
	bundleDir := r.offlineBundleDir
	db := r.offlineMediaDB
	r.mu.RUnlock()
	if !offline || bundleDir == "" {
		return ""
	}

	if db != nil {
		var relPath string
		if err := db.QueryRow(`SELECT rel_path FROM offline_avatars WHERE avatar_key = ?`, key).Scan(&relPath); err == nil && strings.TrimSpace(relPath) != "" {
			rel := strings.TrimPrefix(strings.TrimSpace(relPath), "./")
			if valid, verr := r.ValidateRelativePath(rel); verr == nil {
				if st, serr := os.Stat(valid); serr == nil && !st.IsDir() && st.Size() > 0 {
					return valid
				}
			}
		}
	}

	for _, ext := range []string{".img", ".png"} {
		cand := filepath.Join(bundleDir, "avatars", key+ext)
		if valid, verr := r.ValidateAllowedPath(cand); verr == nil {
			if st, serr := os.Stat(valid); serr == nil && !st.IsDir() && st.Size() > 0 {
				return valid
			}
		}
	}
	return ""
}

// NormalizeAvatarURL applies WeCom's exact group-avatar URL normalization rule:
//   - rewrite http://wwlocal.qq.com or https://wwlocal.qq.com -> https://qywx.ctg.com.cn:50443
//   - preserve qywxdfs.ctg.com.cn:50443 and other hosts unchanged
//   - replace trailing /0 with /100
func NormalizeAvatarURL(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return ""
	}
	switch {
	case strings.HasPrefix(u, "http://wwlocal.qq.com"):
		u = "https://qywx.ctg.com.cn:50443" + strings.TrimPrefix(u, "http://wwlocal.qq.com")
	case strings.HasPrefix(u, "https://wwlocal.qq.com"):
		u = "https://qywx.ctg.com.cn:50443" + strings.TrimPrefix(u, "https://wwlocal.qq.com")
	}
	if strings.HasSuffix(u, "/0") {
		u = u[:len(u)-2] + "/100"
	}
	return u
}

// GroupAvatarMD5 computes WeCom's deterministic group collage avatar MD5 key from
// up to 9 non-empty member avatar URLs (caller should sort members by join_time asc, tie-break uid).
func GroupAvatarMD5(memberAvatarURLs []string) string {
	urls := make([]string, 0, 9)
	for _, raw := range memberAvatarURLs {
		norm := NormalizeAvatarURL(raw)
		if norm == "" {
			continue
		}
		urls = append(urls, norm)
		if len(urls) == 9 {
			break
		}
	}
	if len(urls) == 0 {
		return ""
	}
	sum := md5.Sum([]byte(strings.Join(urls, ";")))
	return hex.EncodeToString(sum[:])
}

var groupAvatarSuffixes = []string{"_80", "_64", "_96", "_112", "_40"}

// ResolveGroupAvatar locates the locally cached PNG group collage avatar in <CacheDir>/temp/
// using WeCom's verified MD5 formula, checking _80, _64, _96, _112, _40 in priority order.
// Requires at least 2 non-empty normalized member avatar URLs so 1-member padded collages are never matched.
func (r *Resolver) ResolveGroupAvatar(memberAvatarURLs []string) string {
	nonEmpty := 0
	for _, raw := range memberAvatarURLs {
		if NormalizeAvatarURL(raw) != "" {
			nonEmpty++
			if nonEmpty >= 2 {
				break
			}
		}
	}
	if nonEmpty < 2 {
		return ""
	}
	hash := GroupAvatarMD5(memberAvatarURLs)
	if hash == "" {
		return ""
	}
	for _, suffix := range groupAvatarSuffixes {
		if valid, err := r.ValidateTempAvatarFile(hash + suffix); err == nil {
			return valid
		}
	}
	return ""
}

// ResolveStaticIcon locates a cached static CDN icon in <CacheDir>/temp/<md5(url)>.
func (r *Resolver) ResolveStaticIcon(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return ""
	}
	sum := md5.Sum([]byte(u))
	name := hex.EncodeToString(sum[:])
	if valid, err := r.ValidateTempAvatarFile(name); err == nil {
		return valid
	}
	return ""
}

// InspectZip validates absPath against ContainerRoot and inspects its ZIP Central Directory.
func (r *Resolver) InspectZip(absPath string) (ZipListing, error) {
	valid, err := r.ValidateAllowedPath(absPath)
	if err != nil {
		return ZipListing{}, err
	}
	return InspectZip(valid)
}

// SniffBytesMime determines the true MIME type from leading file bytes and optional extension.
func SniffBytesMime(hdr []byte, ext string) string {
	lowerExt := strings.ToLower(ext)

	// Explicit image magic first (WeCom often names PNG/GIF/WebP files as .jpg)
	switch {
	case len(hdr) >= 8 && bytes.Equal(hdr[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case isJPEGMagic(hdr):
		return "image/jpeg"
	case len(hdr) >= 6 && (bytes.HasPrefix(hdr, []byte("GIF87a")) || bytes.HasPrefix(hdr, []byte("GIF89a"))):
		return "image/gif"
	case len(hdr) >= 12 && bytes.HasPrefix(hdr, []byte("RIFF")):
		switch string(hdr[8:12]) {
		case "WEBP":
			return "image/webp"
		case "WAVE":
			return "audio/wav"
		case "AVI ":
			return "video/x-msvideo"
		}
	case len(hdr) >= 2 && bytes.HasPrefix(hdr, []byte("BM")):
		return "image/bmp"
	case len(hdr) >= 4 && (bytes.Equal(hdr[:4], []byte{'I', 'I', '*', 0x00}) || bytes.Equal(hdr[:4], []byte{'M', 'M', 0x00, '*'})):
		return "image/tiff"
	case len(hdr) >= 12 && bytes.Equal(hdr[4:8], []byte("ftyp")):
		brand := string(hdr[8:12])
		switch brand {
		case "heic", "heix", "hevc", "hevx", "mif1", "msf1":
			return "image/heic"
		case "qt  ":
			return "video/quicktime"
		case "M4A ":
			return "audio/mp4"
		default:
			return "video/mp4"
		}
	case len(hdr) >= 4 && bytes.Equal(hdr[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		if lowerExt == ".mkv" {
			return "video/x-matroska"
		}
		return "video/webm"
	case len(hdr) >= 4 && bytes.HasPrefix(hdr, []byte("OggS")):
		return "audio/ogg"
	case len(hdr) >= 4 && bytes.HasPrefix(hdr, []byte("fLaC")):
		return "audio/flac"
	case len(hdr) >= 3 && bytes.HasPrefix(hdr, []byte("ID3")):
		return "audio/mpeg"
	case len(hdr) >= 2 && hdr[0] == 0xff && (hdr[1] == 0xfb || hdr[1] == 0xf3 || hdr[1] == 0xf2):
		return "audio/mpeg"
	case len(hdr) >= 5 && bytes.HasPrefix(hdr, []byte("#!AMR")):
		return "audio/amr"
	case len(hdr) >= 6 && (bytes.HasPrefix(hdr, []byte("#!SILK")) || bytes.HasPrefix(hdr, []byte{0x02, '#', '!', 'S', 'I', 'L'})):
		return "audio/silk"
	case len(hdr) >= 5 && bytes.HasPrefix(hdr, []byte("%PDF-")):
		return "application/pdf"
	case len(hdr) >= 4 && bytes.Equal(hdr[:4], []byte{'P', 'K', 0x03, 0x04}):
		switch lowerExt {
		case ".docx":
			return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		case ".xlsx":
			return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		case ".pptx":
			return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
		default:
			return "application/zip"
		}
	}

	if lowerExt != "" {
		if mt := mime.TypeByExtension(lowerExt); mt != "" {
			return mt
		}
	}
	if len(hdr) > 0 {
		return http.DetectContentType(hdr)
	}
	return "application/octet-stream"
}
