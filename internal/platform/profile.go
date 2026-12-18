package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ProfileCandidate describes one discovered account/message profile directory under Profiles/ or Saas/.
type ProfileCandidate struct {
	Scope       string `json:"scope"` // "Profiles", "Saas", or "Direct"
	Hash        string `json:"hash"`
	Dir         string `json:"dir"`
	InfoDB      string `json:"infoDb"`
	SessionDB   string `json:"sessionDb,omitempty"`
	SizeBytes   int64  `json:"sizeBytes"`
	ModTimeUnix int64  `json:"modTimeUnix"`
	HasWAL      bool   `json:"hasWal"`
	HasSHM      bool   `json:"hasShm"`
	LiveScore   int    `json:"liveScore"`
	Selected    bool   `json:"selected"`
}

// WeComLayout describes all discovered read-only database and media paths inside
// a WeCom / Xingyun container directory. Missing optional files are left empty.
type WeComLayout struct {
	ContainerRoot string `json:"containerRoot"`
	WeComRoot     string `json:"wecomRoot"`
	ProfileHash   string `json:"profileHash"`
	ProfileDir    string `json:"profileDir"`
	SaasHash      string `json:"saasHash,omitempty"`
	SaasDir       string `json:"saasDir,omitempty"`

	// All message-capable profile directories discovered under WeComRoot (ordered by activity priority).
	CandidateProfiles []ProfileCandidate `json:"candidateProfiles,omitempty"`

	// Main profile databases
	InfoDB        string `json:"infoDb,omitempty"`
	SessionDB     string `json:"sessionDb,omitempty"`
	CollectionDB  string `json:"collectionDb,omitempty"`
	CorpAppDB     string `json:"corpAppDb,omitempty"`
	QyDiskDB      string `json:"qyDiskDb,omitempty"`
	FileMappingDB string `json:"fileMappingDb,omitempty"`
	SessionFTSDB  string `json:"sessionFtsDb,omitempty"`
	CalendarDB    string `json:"calendarDb,omitempty"`

	// SaaS profile databases
	SaasCalendarDB string `json:"saasCalendarDb,omitempty"`

	// Container-level & sibling plaintext databases
	LocalStorageIndexDB string `json:"localStorageIndexDb,omitempty"`
	WeDriveLocalDB      string `json:"weDriveLocalDb,omitempty"`

	// Profile media cache directory
	CacheDir string `json:"cacheDir,omitempty"`
}

// DiscoverWeComLayout inspects the WeCom container strictly read-only and returns
// the resolved active profile layout. If customRoot is non-empty, it may point to
// a container root (.../Data), a bundle container dir (.../<bundleID>), a WeComRoot
// (.../com.tencent.wecom), or directly to a profile directory.
func DiscoverWeComLayout(customRoot string) (*WeComLayout, error) {
	trimmed := strings.TrimSpace(customRoot)
	if trimmed != "" {
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			return nil, fmt.Errorf("resolve custom root: %w", err)
		}
		return discoverFromRoot(abs)
	}

	roots := DefaultWeComRoots()
	if len(roots) == 0 {
		return nil, errors.New("未找到本地三峡行云数据目录，请确认已安装并登录三峡行云客户端")
	}

	var best *WeComLayout
	var bestCand ProfileCandidate
	for _, root := range roots {
		layout, err := discoverFromRoot(root)
		if err != nil {
			continue
		}
		cand := buildProfileCandidate("Direct", layout.ProfileHash, layout.ProfileDir, layout.InfoDB)
		if best == nil || isBetterProfileCandidate(cand, bestCand) {
			best = layout
			bestCand = cand
		}
	}
	if best == nil {
		return nil, errors.New("未在本地数据目录中找到有效的三峡行云聊天数据库 (Messages1/Info.db)")
	}
	return best, nil
}

func discoverFromRoot(root string) (*WeComLayout, error) {
	if isFile(root) && strings.EqualFold(filepath.Base(root), "Info.db") {
		root = filepath.Dir(root)
	}
	if !isDir(root) {
		return nil, fmt.Errorf("目录不存在: %s", root)
	}
	if sub := filepath.Join(root, "本地副本"); isDir(sub) &&
		(isDir(filepath.Join(sub, "Profiles")) || isDir(filepath.Join(sub, "Saas")) || findMessagesDB(sub, "Info.db") != "") {
		root = sub
	}

	containerRoot, wecomRoot, directProfileDir := classifyRoot(root)
	layout := &WeComLayout{
		ContainerRoot: containerRoot,
		WeComRoot:     wecomRoot,
	}

	allCands := collectAllProfileCandidates(wecomRoot)
	if directProfileDir != "" {
		layout.ProfileDir = directProfileDir
		layout.ProfileHash = filepath.Base(directProfileDir)
		if len(allCands) == 0 {
			if infoPath := findMessagesDB(directProfileDir, "Info.db"); infoPath != "" {
				cand := buildProfileCandidate("Direct", layout.ProfileHash, directProfileDir, infoPath)
				cand.Selected = true
				allCands = []ProfileCandidate{cand}
			}
		} else {
			cleanDirect := filepath.Clean(directProfileDir)
			matchedDirect := false
			for i := range allCands {
				if sameCleanPath(allCands[i].Dir, cleanDirect) {
					allCands[i].Selected = true
					matchedDirect = true
				}
			}
			if !matchedDirect {
				if infoPath := findMessagesDB(directProfileDir, "Info.db"); infoPath != "" {
					cand := buildProfileCandidate("Direct", layout.ProfileHash, directProfileDir, infoPath)
					cand.Selected = true
					allCands = append([]ProfileCandidate{cand}, allCands...)
				}
			}
		}
		layout.CandidateProfiles = allCands
	} else {
		if len(allCands) == 0 {
			return nil, fmt.Errorf("未在 %s 中找到包含 Messages1/Info.db 的账号目录", filepath.Join(wecomRoot, "Profiles"))
		}
		allCands[0].Selected = true
		layout.ProfileHash = allCands[0].Hash
		layout.ProfileDir = allCands[0].Dir
		layout.CandidateProfiles = allCands
	}
	if wecomRoot != "" {
		saasHash, saasDir := selectActiveSaas(filepath.Join(wecomRoot, "Saas"))
		layout.SaasHash = saasHash
		layout.SaasDir = saasDir
	}

	populateProfileDBs(layout)
	populateSaasDBs(layout)

	if layout.WeComRoot != "" {
		layout.LocalStorageIndexDB = existingFile(filepath.Join(layout.WeComRoot, "local_storage_index.db"))
	}
	if layout.ContainerRoot != "" {
		layout.WeDriveLocalDB = discoverWeDriveLocalDB(layout.ContainerRoot)
	}
	if layout.ProfileDir != "" {
		layout.CacheDir = filepath.Join(layout.ProfileDir, "Cache")
	}
	return layout, nil
}

func classifyRoot(root string) (containerRoot, wecomRoot, directProfileDir string) {
	// Normalize if user selected Messages1/ or Cache/ inside a profile directory.
	baseLower := strings.ToLower(filepath.Base(root))
	if strings.HasPrefix(baseLower, "messages") && isFile(filepath.Join(root, "Info.db")) {
		root = filepath.Dir(root)
	} else if baseLower == "cache" && findMessagesDB(filepath.Dir(root), "Info.db") != "" {
		root = filepath.Dir(root)
	}

	// Case 1: .../Data (macOS ContainerRoot)
	candidateWecom := filepath.Join(root, "Library", "Application Support", "com.tencent.wecom")
	if isDir(candidateWecom) {
		return root, candidateWecom, ""
	}
	// Case 2: .../com.tencent.WxWorkMacEntCustomized (macOS bundle dir containing Data/)
	candidateData := filepath.Join(root, "Data")
	candidateDataWecom := filepath.Join(candidateData, "Library", "Application Support", "com.tencent.wecom")
	if isDir(candidateDataWecom) {
		return candidateData, candidateDataWecom, ""
	}
	// Case 2b: Windows container containing Data/Profiles or Data/Saas
	if isDir(filepath.Join(candidateData, "Profiles")) || isDir(filepath.Join(candidateData, "Saas")) {
		return root, candidateData, ""
	}
	// Case 2c: Parent dir containing WXWorkLocal_data/{Profiles,Saas}
	candidateWXData := filepath.Join(root, "WXWorkLocal_data")
	if isDir(filepath.Join(candidateWXData, "Profiles")) || isDir(filepath.Join(candidateWXData, "Saas")) {
		return root, candidateWXData, ""
	}
	// Case 3: .../WXWorkLocal_data or .../com.tencent.wecom (WeComRoot directly)
	if isDir(filepath.Join(root, "Profiles")) || isDir(filepath.Join(root, "Saas")) {
		inferredContainer := inferContainerFromWeComRoot(root)
		return inferredContainer, root, ""
	}
	// Case 3b: Direct Profiles/ or Saas/ directory
	if strings.EqualFold(filepath.Base(root), "Profiles") || strings.EqualFold(filepath.Base(root), "Saas") {
		wRoot := filepath.Dir(root)
		return inferContainerFromWeComRoot(wRoot), wRoot, ""
	}
	// Case 4: direct profile dir containing Messages*/Info.db
	if findMessagesDB(root, "Info.db") != "" {
		parent := filepath.Dir(root)
		if strings.EqualFold(filepath.Base(parent), "Profiles") || strings.EqualFold(filepath.Base(parent), "Saas") {
			wRoot := filepath.Dir(parent)
			return inferContainerFromWeComRoot(wRoot), wRoot, root
		}
		return filepath.Dir(root), filepath.Dir(root), root
	}
	return root, root, ""
}

func inferContainerFromWeComRoot(wecomRoot string) string {
	appSupport := filepath.Dir(wecomRoot)
	libDir := filepath.Dir(appSupport)
	if strings.EqualFold(filepath.Base(appSupport), "Application Support") &&
		strings.EqualFold(filepath.Base(libDir), "Library") {
		return filepath.Dir(libDir)
	}
	return filepath.Dir(wecomRoot)
}

const profileRecencyTieWindowSec = 600 // 10 minutes

func sameCleanPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func buildProfileCandidate(scope, hash, dir, infoPath string) ProfileCandidate {
	cand := ProfileCandidate{
		Scope:  scope,
		Hash:   hash,
		Dir:    dir,
		InfoDB: infoPath,
	}
	if infoPath == "" {
		return cand
	}
	if st, err := os.Stat(infoPath); err == nil && !st.IsDir() {
		cand.SizeBytes = st.Size()
		cand.ModTimeUnix = st.ModTime().Unix()
	}
	if walSt, err := os.Stat(infoPath + "-wal"); err == nil && !walSt.IsDir() {
		cand.HasWAL = true
		cand.LiveScore++
		cand.SizeBytes += walSt.Size()
		if mt := walSt.ModTime().Unix(); mt > cand.ModTimeUnix {
			cand.ModTimeUnix = mt
		}
	}
	if shmSt, err := os.Stat(infoPath + "-shm"); err == nil && !shmSt.IsDir() {
		cand.HasSHM = true
		cand.LiveScore++
	}
	if sessPath := findMessagesDB(dir, "Session.db"); sessPath != "" {
		cand.SessionDB = sessPath
		if st, err := os.Stat(sessPath); err == nil && !st.IsDir() {
			if mt := st.ModTime().Unix(); mt > cand.ModTimeUnix {
				cand.ModTimeUnix = mt
			}
		}
		if walSt, err := os.Stat(sessPath + "-wal"); err == nil && !walSt.IsDir() {
			cand.LiveScore++
			if mt := walSt.ModTime().Unix(); mt > cand.ModTimeUnix {
				cand.ModTimeUnix = mt
			}
		}
		if shmSt, err := os.Stat(sessPath + "-shm"); err == nil && !shmSt.IsDir() {
			cand.LiveScore++
		}
	}
	return cand
}

// isBetterProfileCandidate returns true if a should be ranked ahead of b.
// Priority:
//  1. Active WAL/SHM sidecar presence (live open DB beats dormant historical DB).
//  2. Recency when ModTimeUnix differs by more than 10 minutes.
//  3. Higher LiveScore (more active sidecars across Info.db & Session.db).
//  4. Larger Info.db + WAL size.
//  5. "Profiles" scope before "Saas", then deterministic Hash order.
func isBetterProfileCandidate(a, b ProfileCandidate) bool {
	aLive := a.HasWAL || a.HasSHM
	bLive := b.HasWAL || b.HasSHM
	if aLive != bLive {
		return aLive
	}
	aBucket := a.ModTimeUnix / profileRecencyTieWindowSec
	bBucket := b.ModTimeUnix / profileRecencyTieWindowSec
	if aBucket != bBucket {
		return aBucket > bBucket
	}
	if a.LiveScore != b.LiveScore {
		return a.LiveScore > b.LiveScore
	}
	if a.SizeBytes != b.SizeBytes {
		return a.SizeBytes > b.SizeBytes
	}
	if a.Scope != b.Scope {
		return a.Scope == "Profiles"
	}
	return a.Hash < b.Hash
}

func collectProfileCandidatesIn(scope, parentDir string) []ProfileCandidate {
	entries, err := os.ReadDir(parentDir)
	if err != nil {
		return nil
	}
	var out []ProfileCandidate
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		candDir := filepath.Join(parentDir, e.Name())
		infoPath := findMessagesDB(candDir, "Info.db")
		if infoPath == "" {
			continue
		}
		if st, err := os.Stat(infoPath); err != nil || st.IsDir() {
			continue
		}
		out = append(out, buildProfileCandidate(scope, e.Name(), candDir, infoPath))
	}
	return out
}

func collectAllProfileCandidates(wecomRoot string) []ProfileCandidate {
	if wecomRoot == "" {
		return nil
	}
	var all []ProfileCandidate
	all = append(all, collectProfileCandidatesIn("Profiles", filepath.Join(wecomRoot, "Profiles"))...)
	all = append(all, collectProfileCandidatesIn("Saas", filepath.Join(wecomRoot, "Saas"))...)
	sort.Slice(all, func(i, j int) bool {
		return isBetterProfileCandidate(all[i], all[j])
	})
	return all
}

func selectActiveProfile(parentDir string) (hash string, dir string) {
	cands := collectProfileCandidatesIn(filepath.Base(parentDir), parentDir)
	if len(cands) == 0 {
		return "", ""
	}
	sort.Slice(cands, func(i, j int) bool {
		return isBetterProfileCandidate(cands[i], cands[j])
	})
	return cands[0].Hash, cands[0].Dir
}

func selectActiveSaas(parentDir string) (hash string, dir string) {
	if h, d := selectActiveProfile(parentDir); d != "" {
		return h, d
	}
	entries, err := os.ReadDir(parentDir)
	if err != nil {
		return "", ""
	}
	var bestHash, bestDir string
	var bestSize int64 = -1
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		candDir := filepath.Join(parentDir, e.Name())
		var sz int64
		for _, p := range []string{
			findCalendarDB(candDir),
			existingFile(filepath.Join(candDir, "CorpAppService", "CorpAppService.db")),
			findMessagesDB(candDir, "Session.db"),
		} {
			if p == "" {
				continue
			}
			if st, serr := os.Stat(p); serr == nil && !st.IsDir() {
				sz += st.Size()
			}
		}
		if sz == 0 {
			continue
		}
		if bestDir == "" || sz > bestSize || (sz == bestSize && e.Name() < bestHash) {
			bestHash = e.Name()
			bestDir = candDir
			bestSize = sz
		}
	}
	return bestHash, bestDir
}

func populateProfileDBs(l *WeComLayout) {
	if l.ProfileDir == "" {
		return
	}
	l.InfoDB = findMessagesDB(l.ProfileDir, "Info.db")
	l.SessionDB = findMessagesDB(l.ProfileDir, "Session.db")
	l.SessionFTSDB = findMessagesDB(l.ProfileDir, "SessionFTS.db")
	l.CollectionDB = existingFirst(
		filepath.Join(l.ProfileDir, "collection", "Collection.db"),
		filepath.Join(l.ProfileDir, "Collection", "Collection.db"),
	)
	l.CorpAppDB = existingFile(filepath.Join(l.ProfileDir, "CorpAppService", "CorpAppService.db"))
	l.QyDiskDB = existingFile(filepath.Join(l.ProfileDir, "QyDisk", "qydiskv3.db"))
	l.FileMappingDB = existingFile(filepath.Join(l.ProfileDir, "FileMapping", "file_mapping.db"))
	l.CalendarDB = findCalendarDB(l.ProfileDir)
}

func populateSaasDBs(l *WeComLayout) {
	if l.SaasDir == "" {
		return
	}
	l.SaasCalendarDB = findCalendarDB(l.SaasDir)
}

func findMessagesDB(profileDir, filename string) string {
	direct := filepath.Join(profileDir, "Messages1", filename)
	if isFile(direct) {
		return direct
	}
	entries, err := os.ReadDir(profileDir)
	if err != nil {
		return ""
	}
	var matches []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "Messages") {
			continue
		}
		cand := filepath.Join(profileDir, e.Name(), filename)
		if isFile(cand) {
			matches = append(matches, cand)
		}
	}
	if len(matches) == 0 {
		return ""
	}
	sort.Strings(matches)
	return matches[0]
}

func findCalendarDB(profileDir string) string {
	calDir := filepath.Join(profileDir, "Calendar")
	direct := filepath.Join(calDir, "Calendar_tmp19.db")
	if isFile(direct) {
		return direct
	}
	entries, err := os.ReadDir(calDir)
	if err != nil {
		return ""
	}
	// Prefer the largest Calendar*.db file if version suffix changes.
	var best string
	var bestSize int64 = -1
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "Calendar") || !strings.HasSuffix(name, ".db") {
			continue
		}
		m := filepath.Join(calDir, name)
		st, err := os.Stat(m)
		if err != nil || st.IsDir() {
			continue
		}
		if best == "" || st.Size() > bestSize || (st.Size() == bestSize && m < best) {
			best = m
			bestSize = st.Size()
		}
	}
	return best
}

func discoverWeDriveLocalDB(containerRoot string) string {
	dirs := []string{
		filepath.Join(containerRoot, "Library", "Application Support", "Tencent", "WXWorkLocal", "WXDriveLocal", "sqlite3"),
		filepath.Join(containerRoot, "WXDriveLocal", "sqlite3"),
		filepath.Join(containerRoot, "Tencent", "WXWorkLocal", "WXDriveLocal", "sqlite3"),
	}
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "Tencent", "WXWorkLocal", "WXDriveLocal", "sqlite3"))
		}
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			dirs = append(dirs, filepath.Join(localAppData, "Tencent", "WXWorkLocal", "WXDriveLocal", "sqlite3"))
		}
	}

	var best string
	var bestSize int64 = -1
	for _, sqliteDir := range dirs {
		entries, err := os.ReadDir(sqliteDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, "uin") || !strings.HasSuffix(name, ".sqlite") {
				continue
			}
			m := filepath.Join(sqliteDir, name)
			st, err := os.Stat(m)
			if err != nil || st.IsDir() {
				continue
			}
			sz := st.Size()
			if walSt, err := os.Stat(m + "-wal"); err == nil && !walSt.IsDir() {
				sz += walSt.Size()
			}
			if best == "" || sz > bestSize || (sz == bestSize && m < best) {
				best = m
				bestSize = sz
			}
		}
	}
	return best
}

func existingFile(p string) string {
	if isFile(p) {
		return p
	}
	return ""
}

func existingFirst(paths ...string) string {
	for _, p := range paths {
		if isFile(p) {
			return p
		}
	}
	return ""
}
