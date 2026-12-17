package platform

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

const (
	AppName        = "企微拾光"
	AppNameEn      = "WeMemo"
	AppVersion     = "0.0.1"
	AppSlug        = "wememo"
	AppAuthor      = "Quant"
	AppAuthorEmail = "pengzhia@gmail.com"
	AppRepoURL     = "https://github.com/Quantatirsk/WeMemo"
	AppDisclaimer  = "仅供学习研究使用，严禁作为商业用途"

	primarySupportDirName = "企微拾光"
	offlineBundleDirName  = "企微拾光离线副本"
)

var macOSBundleIDs = []string{
	"com.tencent.WxWorkMacEntCustomized",
	"com.tencent.WxWorkMacGovUniform",
	"com.tencent.WxworkMacGovCustomized",
	"com.tencent.WeWorkMac",
}

// PlatformLabel returns a concise human-readable OS/arch label.
func PlatformLabel() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS (" + runtime.GOARCH + ")"
	case "windows":
		return "Windows " + runtime.GOARCH
	default:
		return runtime.GOOS + "/" + runtime.GOARCH
	}
}

// RealUserHome resolves the invoking non-root user's home directory even when run under sudo.
func RealUserHome() string {
	if runtime.GOOS != "windows" {
		if sudoUser := os.Getenv("SUDO_USER"); sudoUser != "" {
			if u, err := user.Lookup(sudoUser); err == nil && u.HomeDir != "" {
				return u.HomeDir
			}
		}
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	return "."
}

func appSupportDirFor(name string) string {
	home := RealUserHome()
	switch runtime.GOOS {
	case "windows":
		if base := os.Getenv("LOCALAPPDATA"); base != "" {
			return filepath.Join(base, name)
		}
		return filepath.Join(home, name)
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", name)
	default:
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			return filepath.Join(xdg, name)
		}
		return filepath.Join(home, ".local", "share", name)
	}
}

// MirrorCacheDir returns the local read-only SQLite mirror cache directory.
// On macOS this is ~/Library/Caches/企微拾光/mirror; on other OSes it uses
// os.UserCacheDir()/wememo/mirror.
func MirrorCacheDir() string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(RealUserHome(), "Library", "Caches", primarySupportDirName, "mirror")
	}
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		return filepath.Join(base, AppSlug, "mirror")
	}
	return filepath.Join(RealUserHome(), ".cache", AppSlug, "mirror")
}

// AvatarCacheDir returns the persistent local disk cache directory for fetched remote avatars.
// On macOS this is ~/Library/Caches/企微拾光/avatars; on other OSes it uses
// os.UserCacheDir()/wememo/avatars.
func AvatarCacheDir() string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(RealUserHome(), "Library", "Caches", primarySupportDirName, "avatars")
	}
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		return filepath.Join(base, AppSlug, "avatars")
	}
	return filepath.Join(RealUserHome(), ".cache", AppSlug, "avatars")
}

// VideoCacheDir returns the persistent local disk cache directory for transcoded
// WebView-compatible H.264/AAC MP4 video files.
func VideoCacheDir() string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(RealUserHome(), "Library", "Caches", primarySupportDirName, "video-cache")
	}
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		return filepath.Join(base, AppSlug, "video-cache")
	}
	return filepath.Join(RealUserHome(), ".cache", AppSlug, "video-cache")
}

// InsightsCachePath returns the OS-appropriate local cache file path for Annual Insights.
func InsightsCachePath() string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(RealUserHome(), "Library", "Caches", primarySupportDirName, "insights_cache.json")
	}
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		return filepath.Join(base, AppSlug, "insights_cache.json")
	}
	return filepath.Join(RealUserHome(), ".cache", AppSlug, "insights_cache.json")
}

// KeyStorePaths returns the keys.json lookup path for WeMemo (企微拾光).
func KeyStorePaths() []string {
	return []string{
		filepath.Join(appSupportDirFor(primarySupportDirName), "keys.json"),
	}
}

// PrimaryKeyStorePath returns the primary writable keys.json path.
func PrimaryKeyStorePath() string {
	return KeyStorePaths()[0]
}

// AppConfigPath returns the cross-platform app configuration file path.
func AppConfigPath() string {
	return filepath.Join(appSupportDirFor(primarySupportDirName), "config.json")
}

// DefaultOfflineBundleDir returns the default cross-platform offline bundle directory.
func DefaultOfflineBundleDir() string {
	if runtime.GOOS == "windows" {
		if docs := strings.TrimSpace(UserDocumentsDir()); docs != "" {
			return filepath.Join(docs, offlineBundleDirName)
		}
	}
	return defaultOfflineBundleDirFor(runtime.GOOS, RealUserHome(), os.Getenv("XDG_DOCUMENTS_DIR"))
}

func defaultOfflineBundleDirFor(goos, home, xdgDocs string) string {
	switch goos {
	case "darwin", "windows":
		return filepath.Join(home, "Documents", offlineBundleDirName)
	default:
		if xdg := strings.TrimSpace(xdgDocs); xdg != "" && filepath.IsAbs(xdg) {
			return filepath.Join(xdg, offlineBundleDirName)
		}
		return filepath.Join(home, "Documents", offlineBundleDirName)
	}
}

// ChownTreeToSudoUser recursively transfers ownership of root and all descendants back to
// SUDO_UID/SUDO_GID when run under sudo on Unix systems.
func ChownTreeToSudoUser(root string) {
	if runtime.GOOS == "windows" || os.Geteuid() != 0 || strings.TrimSpace(root) == "" {
		return
	}
	uidStr := os.Getenv("SUDO_UID")
	gidStr := os.Getenv("SUDO_GID")
	if uidStr == "" || gidStr == "" {
		return
	}
	uid, err1 := strconv.Atoi(uidStr)
	gid, err2 := strconv.Atoi(gidStr)
	if err1 != nil || err2 != nil {
		return
	}
	_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		_ = os.Lchown(p, uid, gid)
		return nil
	})
}

// ChownToSudoUser transfers file ownership back to SUDO_UID/SUDO_GID when run under sudo.
func ChownToSudoUser(path string) {
	if runtime.GOOS == "windows" || os.Geteuid() != 0 {
		return
	}
	uidStr := os.Getenv("SUDO_UID")
	gidStr := os.Getenv("SUDO_GID")
	if uidStr == "" || gidStr == "" {
		return
	}
	uid, err1 := strconv.Atoi(uidStr)
	gid, err2 := strconv.Atoi(gidStr)
	if err1 == nil && err2 == nil {
		_ = os.Chown(path, uid, gid)
	}
}

var cfBundleIDRe = regexp.MustCompile(`<key>CFBundleIdentifier</key>\s*<string>([^<]+)</string>`)

func macOSAppBundleIDs() []string {
	ids := make([]string, 0, len(macOSBundleIDs)+1)
	if data, err := os.ReadFile("/Applications/三峡行云.app/Contents/Info.plist"); err == nil {
		if m := cfBundleIDRe.FindSubmatch(data); len(m) == 2 {
			if bid := strings.TrimSpace(string(m[1])); bid != "" {
				ids = append(ids, bid)
			}
		}
	}
	for _, bid := range macOSBundleIDs {
		found := false
		for _, existing := range ids {
			if existing == bid {
				found = true
				break
			}
		}
		if !found {
			ids = append(ids, bid)
		}
	}
	return ids
}

// MacOSContainerRoots returns existing macOS WeCom/Xingyun sandbox Data roots.
func MacOSContainerRoots() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	containers := filepath.Join(RealUserHome(), "Library", "Containers")
	var out []string
	for _, bid := range macOSAppBundleIDs() {
		dataRoot := filepath.Join(containers, bid, "Data")
		wecomRoot := filepath.Join(dataRoot, "Library", "Application Support", "com.tencent.wecom")
		if isDir(wecomRoot) && (isDir(filepath.Join(wecomRoot, "Profiles")) || isDir(filepath.Join(wecomRoot, "Saas"))) {
			out = append(out, dataRoot)
		}
	}
	return out
}

// MacOSContainerAccessBlocked reports whether macOS TCC denied read access (EPERM/EACCES)
// when probing known WeCom/Xingyun container directories (indicating Full Disk Access is missing).
func MacOSContainerAccessBlocked() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	containers := filepath.Join(RealUserHome(), "Library", "Containers")
	for _, bid := range macOSAppBundleIDs() {
		dataRoot := filepath.Join(containers, bid, "Data")
		wecomRoot := filepath.Join(dataRoot, "Library", "Application Support", "com.tencent.wecom")
		for _, target := range []string{wecomRoot, dataRoot} {
			if _, err := os.ReadDir(target); err != nil && errors.Is(err, fs.ErrPermission) {
				return true
			}
		}
	}
	return false
}

// ResolveMacAppBundlePath resolves the enclosing `.app` bundle directory for execPath on macOS.
// Returns "" if execPath is not inside an existing `.app` bundle.
func ResolveMacAppBundlePath(execPath string) string {
	trimmed := strings.TrimSpace(execPath)
	if trimmed == "" {
		return ""
	}
	current := filepath.Clean(trimmed)
	for depth := 0; depth < 6; depth++ {
		if strings.HasSuffix(current, ".app") && isDir(current) {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return ""
}

func hasWeComDataRoot(dir string) bool {
	if !isDir(dir) {
		return false
	}
	if isDir(filepath.Join(dir, "Profiles")) || isDir(filepath.Join(dir, "Saas")) {
		return true
	}
	if isDir(filepath.Join(dir, "Data", "Profiles")) || isDir(filepath.Join(dir, "Data", "Saas")) {
		return true
	}
	if isDir(filepath.Join(dir, "WXWorkLocal_data", "Profiles")) || isDir(filepath.Join(dir, "WXWorkLocal_data", "Saas")) {
		return true
	}
	return isFile(filepath.Join(dir, "Messages1", "Info.db"))
}

func windowsDataRootsFor(docsDir, home, appData, localAppData string, extraRoots ...string) []string {
	var rawCandidates []string
	add := func(parts ...string) {
		if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
			return
		}
		rawCandidates = append(rawCandidates, filepath.Clean(filepath.Join(parts...)))
	}

	// Custom user-relocated roots (e.g. from Windows HKCU DataLocationPath) checked first.
	for _, r := range extraRoots {
		add(r)
	}
	// Primary default aligned with root Python compat/paths.py & core/discovery.py.
	add(docsDir, "WXWorkLocal_data")
	add(docsDir, "WXWorkLocal")
	add(docsDir, "WXWork")
	add(home, "Documents", "WXWorkLocal_data")
	add(home, "Documents", "WXWorkLocal")
	add(home, "Documents", "WXWork")
	add(appData, "Tencent", "WXWorkLocal", "Data")
	add(appData, "Tencent", "WXWorkLocal")
	add(appData, "Tencent", "WXWork", "Data")
	add(appData, "Tencent", "WXWork")
	add(localAppData, "Tencent", "WXWorkLocal", "Data")
	add(localAppData, "Tencent", "WXWorkLocal")
	add(localAppData, "Tencent", "WXWork")

	seen := make(map[string]struct{}, len(rawCandidates))
	var out []string
	for _, cand := range rawCandidates {
		key := strings.ToLower(cand)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if hasWeComDataRoot(cand) {
			out = append(out, cand)
		}
	}
	return out
}

// WindowsDataRoots returns existing Windows 三峡行云 / WXWorkLocal data roots.
func WindowsDataRoots() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	return windowsDataRootsFor(
		UserDocumentsDir(),
		RealUserHome(),
		os.Getenv("APPDATA"),
		os.Getenv("LOCALAPPDATA"),
		windowsRegistryDataRoots()...,
	)
}

func linuxDataRootsFor(home, xdgData, xdgConfig, xdgDocs string, extraRoots ...string) []string {
	var rawCandidates []string
	add := func(parts ...string) {
		if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
			return
		}
		rawCandidates = append(rawCandidates, filepath.Clean(filepath.Join(parts...)))
	}

	// Highest priority: live paths inferred from open /proc/*/fd handles.
	for _, r := range extraRoots {
		add(r)
	}

	// Standard Linux / UOS user document directories (English and Chinese locale).
	docDirs := []string{
		xdgDocs,
		filepath.Join(home, "Documents"),
		filepath.Join(home, "文档"),
	}
	names := []string{
		"WXWorkLocal_data",
		"WXWorkLocal",
		"WXWork",
		"UniWeCom",
		"com.tencent.wecom",
		"com.tencent.wxwork",
		"ctgxingyun",
		"xingyun",
	}
	for _, d := range docDirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		for _, n := range names {
			add(d, n)
			add(d, n, "Data")
		}
	}

	// XDG data & config directories for native Linux WeCom / Xingyun builds.
	dataDirs := []string{
		xdgData,
		filepath.Join(home, ".local", "share"),
		xdgConfig,
		filepath.Join(home, ".config"),
	}
	for _, base := range dataDirs {
		if strings.TrimSpace(base) == "" {
			continue
		}
		for _, n := range names {
			add(base, n)
			add(base, n, "Data")
			add(base, "Tencent", n)
			add(base, "Tencent", n, "Data")
		}
	}

	// Deepin-Wine / UOS-Wine / standard Wine containers (common on older UOS 20 builds).
	wineRoots := []string{
		filepath.Join(home, ".deepinwine"),
		filepath.Join(home, ".wine"),
	}
	for _, wr := range wineRoots {
		if !isDir(wr) {
			continue
		}
		var bottleDirs []string
		if filepath.Base(wr) == ".wine" {
			bottleDirs = []string{wr}
		} else if ents, err := os.ReadDir(wr); err == nil {
			for _, ent := range ents {
				if ent.IsDir() {
					bottleDirs = append(bottleDirs, filepath.Join(wr, ent.Name()))
				}
			}
		}
		for _, bottle := range bottleDirs {
			usersDir := filepath.Join(bottle, "drive_c", "users")
			uEnts, err := os.ReadDir(usersDir)
			if err != nil {
				continue
			}
			for _, ue := range uEnts {
				if !ue.IsDir() {
					continue
				}
				uPath := filepath.Join(usersDir, ue.Name())
				for _, sub := range []string{"Documents", "My Documents", "Application Data/Tencent", "AppData/Roaming/Tencent"} {
					for _, n := range []string{"WXWorkLocal_data", "WXWorkLocal", "WXWork"} {
						add(uPath, sub, n)
						add(uPath, sub, n, "Data")
					}
				}
			}
		}
	}

	seen := make(map[string]struct{}, len(rawCandidates))
	var out []string
	for _, cand := range rawCandidates {
		if _, dup := seen[cand]; dup {
			continue
		}
		seen[cand] = struct{}{}
		if hasWeComDataRoot(cand) {
			out = append(out, cand)
		}
	}
	return out
}

// LinuxDataRoots returns existing Linux / UOS 三峡行云 data roots (native and Wine containers).
func LinuxDataRoots() []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	return linuxDataRootsFor(
		RealUserHome(),
		os.Getenv("XDG_DATA_HOME"),
		os.Getenv("XDG_CONFIG_HOME"),
		os.Getenv("XDG_DOCUMENTS_DIR"),
		linuxOpenDBDataRoots()...,
	)
}

// DefaultWeComRoots returns platform-native auto-discovered WeCom / Xingyun data roots.
func DefaultWeComRoots() []string {
	switch runtime.GOOS {
	case "darwin":
		return MacOSContainerRoots()
	case "windows":
		return WindowsDataRoots()
	case "linux":
		return LinuxDataRoots()
	default:
		return nil
	}
}

func startAndReap(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go func(c *exec.Cmd) {
		_ = c.Wait()
	}(cmd)
	return nil
}

// OpenPath opens a file or directory using the OS default handler.
func OpenPath(target string) error {
	cleaned := strings.TrimSpace(target)
	if cleaned == "" {
		return errors.New("目标路径为空")
	}
	cleaned = filepath.Clean(cleaned)
	switch runtime.GOOS {
	case "darwin":
		return startAndReap(exec.Command("open", cleaned))
	case "windows":
		if err := startAndReap(exec.Command("rundll32", "url.dll,FileProtocolHandler", cleaned)); err == nil {
			return nil
		}
		return startAndReap(exec.Command("explorer", cleaned))
	default:
		return startAndReap(exec.Command("xdg-open", cleaned))
	}
}

// RevealPath opens the file manager with target selected.
func RevealPath(target string) error {
	cleaned := strings.TrimSpace(target)
	if cleaned == "" {
		return errors.New("目标路径为空")
	}
	cleaned = filepath.Clean(cleaned)
	switch runtime.GOOS {
	case "darwin":
		return startAndReap(exec.Command("open", "-R", cleaned))
	case "windows":
		return startAndReap(exec.Command("explorer", "/select,", cleaned))
	default:
		if isDir(cleaned) {
			return startAndReap(exec.Command("xdg-open", cleaned))
		}
		return startAndReap(exec.Command("xdg-open", filepath.Dir(cleaned)))
	}
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
